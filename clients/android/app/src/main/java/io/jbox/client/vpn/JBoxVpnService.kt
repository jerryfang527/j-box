package io.jbox.client.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import android.os.ParcelFileDescriptor
import androidx.core.app.NotificationCompat
import hev.htproxy.TProxyService
import io.jbox.client.MainActivity
import io.jbox.client.R
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.JBoxCoreBridge
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import java.io.File

enum class VpnStatus { DISCONNECTED, CONNECTING, CONNECTED, ERROR }

data class VpnRuntimeState(
    val status: VpnStatus = VpnStatus.DISCONNECTED,
    val kernel: String = ClientPrefs.KERNEL_SING_BOX,
    val profileName: String = "",
    val mixedPort: Int = 7890,
    val controllerAddr: String = "127.0.0.1:19090",
    val controllerSecret: String = "",
    val lastError: String = ""
)

/**
 * Zero-root Android VpnService supporting both Sing-Box and Mihomo kernels.
 * Uses addDisallowedApplication(packageName) so kernel child processes bypass TUN
 * without routing loops, and bridges TUN fd -> 127.0.0.1:<mixedPort> via hev-socks5-tunnel.
 */
class JBoxVpnService : VpnService() {

    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    private var tunInterface: ParcelFileDescriptor? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                serviceScope.launch { stopVpnInternal() }
                return START_NOT_STICKY
            }
            ACTION_SWITCH_KERNEL -> {
                val targetKernel = intent.getStringExtra(EXTRA_KERNEL) ?: ClientPrefs.KERNEL_SING_BOX
                serviceScope.launch { switchKernelInternal(targetKernel) }
                return START_STICKY
            }
            else -> {
                val requestedKernel = intent?.getStringExtra(EXTRA_KERNEL)
                startForegroundNotification("正在连接 J-Box...")
                serviceScope.launch { startVpnInternal(requestedKernel) }
                return START_STICKY
            }
        }
    }

    private suspend fun startVpnInternal(requestedKernel: String?) {
        try {
            val prefs = JBoxCoreBridge.getPrefs(this)
            val kernel = requestedKernel?.takeIf { it.isNotBlank() } ?: prefs.kernel

            _state.value = _state.value.copy(
                status = VpnStatus.CONNECTING,
                kernel = kernel,
                lastError = ""
            )

            val runtimeCfg = JBoxCoreBridge.buildRuntimeConfig(this, kernel)
            val workDir = File(filesDir, "runtime").apply { mkdirs() }

            val startRes = KernelProcessManager.start(
                context = this,
                kernel = runtimeCfg.kernel,
                configPath = runtimeCfg.configPath,
                workDir = workDir,
                mixedPort = runtimeCfg.mixedPort
            )
            startRes.getOrThrow()

            tunInterface?.close()
            val builder = Builder()
                .setSession("J-Box (${runtimeCfg.kernel})")
                .setMtu(8500)
                .addAddress("10.0.0.2", 30)
                .addRoute("0.0.0.0", 0)
                .addDnsServer("223.5.5.5")
                .addDnsServer("8.8.8.8")
                .addDisallowedApplication(packageName)

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                builder.setMetered(false)
            }

            val pfd = builder.establish()
                ?: error("系统拒绝创建 VPN 接口，请重新授予 VPN 权限")
            tunInterface = pfd

            val tunnelCfg = writeTunnelConfig(workDir, runtimeCfg.mixedPort)
            TProxyService.TProxyStartService(tunnelCfg.absolutePath, pfd.fd)
            KernelProcessManager.appendLog("[J-Box] TUN 隧道已启动 (fd=${pfd.fd} -> 127.0.0.1:${runtimeCfg.mixedPort})")

            _state.value = VpnRuntimeState(
                status = VpnStatus.CONNECTED,
                kernel = runtimeCfg.kernel,
                profileName = runtimeCfg.profileName,
                mixedPort = runtimeCfg.mixedPort,
                controllerAddr = runtimeCfg.controllerAddr,
                controllerSecret = runtimeCfg.controllerSecret,
                lastError = ""
            )
            startForegroundNotification("已连接 · ${runtimeCfg.profileName} (${runtimeCfg.kernel})")
        } catch (e: Throwable) {
            KernelProcessManager.appendLog("[J-Box] 连接失败: ${e.message}")
            cleanupResources()
            _state.value = _state.value.copy(
                status = VpnStatus.ERROR,
                lastError = e.message ?: "启动失败"
            )
            stopSelf()
        }
    }

    private suspend fun switchKernelInternal(targetKernel: String) {
        if (_state.value.status != VpnStatus.CONNECTED) {
            startVpnInternal(targetKernel)
            return
        }
        try {
            _state.value = _state.value.copy(status = VpnStatus.CONNECTING, kernel = targetKernel, lastError = "")
            val runtimeCfg = JBoxCoreBridge.buildRuntimeConfig(this, targetKernel)
            val workDir = File(filesDir, "runtime").apply { mkdirs() }
            KernelProcessManager.start(
                context = this,
                kernel = runtimeCfg.kernel,
                configPath = runtimeCfg.configPath,
                workDir = workDir,
                mixedPort = runtimeCfg.mixedPort
            ).getOrThrow()

            _state.value = _state.value.copy(
                status = VpnStatus.CONNECTED,
                kernel = runtimeCfg.kernel,
                profileName = runtimeCfg.profileName,
                mixedPort = runtimeCfg.mixedPort,
                controllerAddr = runtimeCfg.controllerAddr,
                controllerSecret = runtimeCfg.controllerSecret,
                lastError = ""
            )
            startForegroundNotification("已连接 · ${runtimeCfg.profileName} (${runtimeCfg.kernel})")
        } catch (e: Throwable) {
            KernelProcessManager.appendLog("[J-Box] 切换内核失败: ${e.message}")
            _state.value = _state.value.copy(status = VpnStatus.ERROR, lastError = e.message ?: "切换失败")
            cleanupResources()
            stopSelf()
        }
    }

    private fun writeTunnelConfig(workDir: File, mixedPort: Int): File {
        val yaml = """
            tunnel:
              mtu: 8500
            socks5:
              port: $mixedPort
              address: '127.0.0.1'
              udp: 'udp'
            misc:
              task-stack-size: 81920
              connect-timeout: 5000
              read-write-timeout: 60000
              log-level: warn
        """.trimIndent()
        return File(workDir, "hev-tunnel.yaml").apply { writeText(yaml) }
    }

    private fun stopVpnInternal() {
        cleanupResources()
        _state.value = _state.value.copy(status = VpnStatus.DISCONNECTED, lastError = "")
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun cleanupResources() {
        runCatching { TProxyService.TProxyStopService() }
        runCatching { tunInterface?.close() }
        tunInterface = null
        KernelProcessManager.stop()
    }

    override fun onRevoke() {
        cleanupResources()
        _state.value = _state.value.copy(status = VpnStatus.DISCONNECTED)
        super.onRevoke()
    }

    override fun onDestroy() {
        cleanupResources()
        serviceScope.cancel()
        super.onDestroy()
    }

    private fun startForegroundNotification(contentText: String) {
        val nm = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            "J-Box VPN 服务",
            NotificationManager.IMPORTANCE_LOW
        )
        nm.createNotificationChannel(channel)

        val openIntent = PendingIntent.getActivity(
            this,
            0,
            Intent(this, MainActivity::class.java),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val stopIntent = PendingIntent.getService(
            this,
            1,
            Intent(this, JBoxVpnService::class.java).apply { action = ACTION_STOP },
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )

        val notif: Notification = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(R.drawable.ic_jbox_tile)
            .setContentTitle("J-Box 代理运行中")
            .setContentText(contentText)
            .setOngoing(true)
            .setContentIntent(openIntent)
            .addAction(0, "断开连接", stopIntent)
            .build()

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(NOTIF_ID, notif, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
        } else {
            startForeground(NOTIF_ID, notif)
        }
    }

    companion object {
        const val ACTION_START = "io.jbox.client.action.START"
        const val ACTION_STOP = "io.jbox.client.action.STOP"
        const val ACTION_SWITCH_KERNEL = "io.jbox.client.action.SWITCH_KERNEL"
        const val EXTRA_KERNEL = "kernel"
        private const val CHANNEL_ID = "jbox_vpn_channel"
        private const val NOTIF_ID = 1001

        private val _state = MutableStateFlow(VpnRuntimeState())
        val state: StateFlow<VpnRuntimeState> = _state.asStateFlow()

        fun start(context: Context, kernel: String? = null) {
            val intent = Intent(context, JBoxVpnService::class.java).apply {
                action = ACTION_START
                if (kernel != null) putExtra(EXTRA_KERNEL, kernel)
            }
            context.startForegroundService(intent)
        }

        fun stop(context: Context) {
            val intent = Intent(context, JBoxVpnService::class.java).apply {
                action = ACTION_STOP
            }
            context.startService(intent)
        }

        fun switchKernel(context: Context, kernel: String) {
            val intent = Intent(context, JBoxVpnService::class.java).apply {
                action = ACTION_SWITCH_KERNEL
                putExtra(EXTRA_KERNEL, kernel)
            }
            context.startService(intent)
        }
    }
}
