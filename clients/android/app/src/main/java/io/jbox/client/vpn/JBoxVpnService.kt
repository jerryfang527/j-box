package io.jbox.client.vpn

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.IpPrefix
import android.net.Network
import android.net.NetworkCapabilities
import android.net.NetworkRequest
import android.net.VpnService
import android.net.wifi.WifiInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.ParcelFileDescriptor
import android.service.quicksettings.TileService
import androidx.core.app.NotificationCompat
import hev.htproxy.TProxyService
import io.jbox.client.MainActivity
import io.jbox.client.R
import io.jbox.client.core.AndroidSettings
import io.jbox.client.core.AndroidSettingsStore
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.JBoxCoreBridge
import java.net.InetAddress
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
    private var wifiCallback: ConnectivityManager.NetworkCallback? = null
    @Volatile
    private var pausedByWifi: Boolean = false
    @Volatile
    private var lastActiveKernel: String = ClientPrefs.KERNEL_SING_BOX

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

            val androidSettings = AndroidSettingsStore.load(this)
            val runtimeCfg = JBoxCoreBridge.buildRuntimeConfig(this, kernel, androidSettings)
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
                .addAddress("172.19.0.1", 30)
                .addRoute("0.0.0.0", 0)
                .addDnsServer("223.5.5.5")
                .addDnsServer("8.8.8.8")

            if (androidSettings.ipv6Enabled) {
                builder.addAddress("fd00::2", 126)
                builder.addRoute("::", 0)
            }

            // Direct bypass core: exclude private LAN subnets on Android 13+ so LAN & direct
            // traffic never enters TUN or the proxy kernel (keeping 172.19.0.0/30 TUN intact).
            if (androidSettings.directBypassCore && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                val bypassCidrs = listOf(
                    "10.0.0.0" to 8,
                    "100.64.0.0" to 10,
                    "127.0.0.0" to 8,
                    "169.254.0.0" to 16,
                    "192.168.0.0" to 16,
                    "224.0.0.0" to 4
                )
                for ((ip, prefix) in bypassCidrs) {
                    runCatching { builder.excludeRoute(IpPrefix(InetAddress.getByName(ip), prefix)) }
                }
            }

            // Per-app VPN routing (always keep own package outside VPN to prevent kernel loop)
            val selected = androidSettings.selectedApps - packageName
            if (selected.isNotEmpty() && androidSettings.perAppMode == AndroidSettings.PER_APP_ALLOW) {
                for (pkg in selected) {
                    runCatching { builder.addAllowedApplication(pkg) }
                }
            } else {
                builder.addDisallowedApplication(packageName)
                if (selected.isNotEmpty()) {
                    for (pkg in selected) {
                        runCatching { builder.addDisallowedApplication(pkg) }
                    }
                }
            }

            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                builder.setMetered(false)
            }

            val pfd = builder.establish()
                ?: error("系统拒绝创建 VPN 接口，请重新授予 VPN 权限")
            tunInterface = pfd

            val tunnelCfg = writeTunnelConfig(workDir, runtimeCfg.mixedPort, androidSettings.ipv6Enabled)
            TProxyService.TProxyStartService(tunnelCfg.absolutePath, pfd.fd)
            KernelProcessManager.appendLog("[J-Box] TUN 隧道已启动 (fd=${pfd.fd} -> 127.0.0.1:${runtimeCfg.mixedPort})")

            lastActiveKernel = runtimeCfg.kernel
            pausedByWifi = false
            registerWifiPauseWatcher(androidSettings)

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
            notifyTileChanged()
        } catch (e: Throwable) {
            KernelProcessManager.appendLog("[J-Box] 连接失败: ${e.message}")
            cleanupResources()
            _state.value = _state.value.copy(
                status = VpnStatus.ERROR,
                lastError = e.message ?: "启动失败"
            )
            notifyTileChanged()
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
            val androidSettings = AndroidSettingsStore.load(this)
            val runtimeCfg = JBoxCoreBridge.buildRuntimeConfig(this, targetKernel, androidSettings)
            val workDir = File(filesDir, "runtime").apply { mkdirs() }
            KernelProcessManager.start(
                context = this,
                kernel = runtimeCfg.kernel,
                configPath = runtimeCfg.configPath,
                workDir = workDir,
                mixedPort = runtimeCfg.mixedPort
            ).getOrThrow()

            lastActiveKernel = runtimeCfg.kernel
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
            notifyTileChanged()
        } catch (e: Throwable) {
            KernelProcessManager.appendLog("[J-Box] 切换内核失败: ${e.message}")
            _state.value = _state.value.copy(status = VpnStatus.ERROR, lastError = e.message ?: "切换失败")
            cleanupResources()
            notifyTileChanged()
            stopSelf()
        }
    }

    private fun writeTunnelConfig(workDir: File, mixedPort: Int, ipv6Enabled: Boolean): File {
        val ipv6Line = if (ipv6Enabled) "\n              ipv6: 'fd00::2'" else ""
        val yaml = """
            tunnel:
              mtu: 8500
              ipv4: '172.19.0.1'$ipv6Line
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

    private fun registerWifiPauseWatcher(settings: AndroidSettings) {
        unregisterWifiPauseWatcher()
        if (!settings.wifiPauseEnabled || settings.pauseWifiSsids.isEmpty()) return
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return
        val targets = settings.pauseWifiSsids.map { it.trim() }.filter { it.isNotEmpty() }.toSet()
        if (targets.isEmpty()) return

        val handleCaps: (NetworkCapabilities) -> Unit = { caps ->
            val ssid = extractSsid(caps)
            if (ssid != null && ssid in targets && !pausedByWifi) {
                pausedByWifi = true
                KernelProcessManager.appendLog("[J-Box] 检测到指定 Wi-Fi「$ssid」，已自动暂停 VPN")
                serviceScope.launch {
                    cleanupTunnelOnly()
                    _state.value = _state.value.copy(status = VpnStatus.DISCONNECTED)
                    notifyTileChanged()
                    startForegroundNotification("已在 Wi-Fi「$ssid」下暂停，离开后自动恢复")
                }
            }
        }

        val cb = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            object : ConnectivityManager.NetworkCallback(FLAG_INCLUDE_LOCATION_INFO) {
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    handleCaps(caps)
                }

                override fun onLost(network: Network) {
                    if (pausedByWifi) {
                        pausedByWifi = false
                        KernelProcessManager.appendLog("[J-Box] 已离开指定 Wi-Fi，自动恢复 VPN 连接")
                        serviceScope.launch { startVpnInternal(lastActiveKernel) }
                    }
                }
            }
        } else {
            object : ConnectivityManager.NetworkCallback() {
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    handleCaps(caps)
                }

                override fun onLost(network: Network) {
                    if (pausedByWifi) {
                        pausedByWifi = false
                        KernelProcessManager.appendLog("[J-Box] 已离开指定 Wi-Fi，自动恢复 VPN 连接")
                        serviceScope.launch { startVpnInternal(lastActiveKernel) }
                    }
                }
            }
        }
        wifiCallback = cb
        val req = NetworkRequest.Builder()
            .addTransportType(NetworkCapabilities.TRANSPORT_WIFI)
            .build()
        runCatching { cm.registerNetworkCallback(req, cb) }

        // Check immediately if already connected to a target Wi-Fi
        runCatching {
            cm.activeNetwork?.let { cm.getNetworkCapabilities(it) }?.let { caps ->
                if (caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) {
                    handleCaps(caps)
                }
            }
        }
    }

    private fun unregisterWifiPauseWatcher() {
        val cb = wifiCallback ?: return
        wifiCallback = null
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return
        runCatching { cm.unregisterNetworkCallback(cb) }
    }

    @Suppress("DEPRECATION")
    private fun extractSsid(caps: NetworkCapabilities): String? {
        val raw = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            (caps.transportInfo as? WifiInfo)?.ssid
        } else {
            null
        } ?: (applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager)?.connectionInfo?.ssid
        val cleaned = raw?.trim()?.removePrefix("\"")?.removeSuffix("\"") ?: return null
        return if (cleaned.isBlank() || cleaned == "<unknown ssid>") null else cleaned
    }

    private fun cleanupTunnelOnly() {
        runCatching { TProxyService.TProxyStopService() }
        runCatching { tunInterface?.close() }
        tunInterface = null
        KernelProcessManager.stop()
    }

    private fun stopVpnInternal() {
        pausedByWifi = false
        unregisterWifiPauseWatcher()
        cleanupResources()
        _state.value = _state.value.copy(status = VpnStatus.DISCONNECTED, lastError = "")
        notifyTileChanged()
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun notifyTileChanged() {
        runCatching {
            TileService.requestListeningState(this, ComponentName(this, JBoxTileService::class.java))
        }
    }

    private fun cleanupResources() {
        unregisterWifiPauseWatcher()
        cleanupTunnelOnly()
    }

    override fun onRevoke() {
        cleanupResources()
        _state.value = _state.value.copy(status = VpnStatus.DISCONNECTED)
        notifyTileChanged()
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
