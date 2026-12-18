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
import io.jbox.client.ui.theme.JBoxStrings
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.JBoxCoreBridge
import io.jbox.client.core.RuntimeConfigResult
import io.jbox.client.core.RuntimePortPatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.io.File
import java.net.InetAddress

/** PAUSED = parked TUN held on a trusted Wi-Fi: no kernel, no routes, auto-resume on leave. */
enum class VpnStatus { DISCONNECTED, CONNECTING, CONNECTED, PAUSED, ERROR }

/**
 * Runtime state of the VPN service. Ports are 0 unless a kernel is actually running
 * (ports are allocated dynamically on every start, see [KernelProcessManager]).
 */
data class VpnRuntimeState(
    val status: VpnStatus = VpnStatus.DISCONNECTED,
    val kernel: String = ClientPrefs.KERNEL_SING_BOX,
    val profileName: String = "",
    val mixedPort: Int = 0,
    val clashApiPort: Int = 0,
    val controllerAddr: String = "",
    val controllerSecret: String = "",
    val pausedSsid: String = "",
    val lastError: String = ""
)

/**
 * Zero-root Android VpnService supporting both Sing-Box and Mihomo kernels.
 *
 * Invariants:
 *  - Own package is always added via addDisallowedApplication: the kernel child process
 *    shares this app's UID, so routing the app through TUN would loop its own outbound
 *    traffic back into the tunnel. This is kept in every TUN (full and parked).
 *  - A kernel that dies on its own tears the TUN down immediately (no black hole).
 *  - Every data-plane transition is serialized by [opsMutex].
 */
class JBoxVpnService : VpnService() {

    private val serviceScope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /** Serializes start / switch / stop / pause / resume / crash recovery. */
    private val opsMutex = Mutex()

    private var tunInterface: ParcelFileDescriptor? = null
    private var wifiCallback: ConnectivityManager.NetworkCallback? = null
    private var pauseTargets: Set<String> = emptySet()

    /** True when the live full TUN really carries an IPv6 address + ::/0 route. */
    @Volatile
    private var tunIpv6Active: Boolean = false

    @Volatile
    private var pausedSsid: String = ""

    @Volatile
    private var lastActiveKernel: String = ClientPrefs.KERNEL_SING_BOX

    @Volatile
    private var destroyed: Boolean = false

    /** Notifications and error banners follow the persisted UI language, even when started from the tile. */
    private val strings: JBoxStrings get() = JBoxStrings.of(AndroidSettingsStore.load(this).language)

    override fun onCreate() {
        super.onCreate()
        // Reader thread of the kernel log: dispatch, never block here.
        KernelProcessManager.onUnexpectedExit = { exitCode, lastError ->
            serviceScope.launch { recoverFromKernelExit(exitCode, lastError) }
        }
    }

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
                startForegroundNotification(strings.vpnConnecting)
                serviceScope.launch { startVpnInternal(requestedKernel) }
                return START_STICKY
            }
        }
    }

    // ------------------------------------------------------------------ start

    private suspend fun startVpnInternal(requestedKernel: String?) = opsMutex.withLock {
        try {
            startVpnLocked(requestedKernel)
        } catch (e: Throwable) {
            failLocked(e)
        }
    }

    /** Full bring-up: new kernel (new ports) + new full TUN. Caller holds [opsMutex]. */
    private suspend fun startVpnLocked(requestedKernel: String?) {
        if (destroyed) return
        val prefs = JBoxCoreBridge.getPrefs(this)
        val kernel = requestedKernel?.takeIf { it.isNotBlank() } ?: prefs.kernel

        pausedSsid = ""
        publish(
            _state.value.copy(
                status = VpnStatus.CONNECTING,
                kernel = kernel,
                lastError = "",
                pausedSsid = "",
                mixedPort = 0,
                controllerAddr = "",
                controllerSecret = ""
            )
        )

        // Lockdown ("always-on VPN + block connections without VPN") makes Android ignore
        // addDisallowedApplication, so the kernel's own traffic would loop into the TUN.
        if (isLockdownEnabled) {
            throw IllegalStateException(strings.errLockdown)
        }

        // Also closes a parked TUN when resuming from a Wi-Fi pause.
        teardownDataPlane()

        val androidSettings = AndroidSettingsStore.load(this)
        val workDir = File(filesDir, "runtime").apply { mkdirs() }
        val baseCfg = JBoxCoreBridge.buildRuntimeConfig(this, kernel, androidSettings)
        val runtimeCfg = JBoxCoreBridge.withDynamicPorts(baseCfg)

        startKernel(runtimeCfg, workDir)
        if (destroyed) {
            KernelProcessManager.stop()
            return
        }

        val pfd = establishFullTun(runtimeCfg.kernel, androidSettings)
        tunInterface = pfd
        startTunnel(workDir, runtimeCfg.mixedPort, tunIpv6Active)
        ensureKernelAlive()

        lastActiveKernel = runtimeCfg.kernel
        registerWifiPauseWatcher(androidSettings)

        publish(
            _state.value.copy(
                status = VpnStatus.CONNECTED,
                kernel = runtimeCfg.kernel,
                profileName = runtimeCfg.profileName,
                mixedPort = runtimeCfg.mixedPort,
                controllerAddr = runtimeCfg.controllerAddr,
                controllerSecret = runtimeCfg.controllerSecret,
                pausedSsid = "",
                lastError = ""
            )
        )
        startForegroundNotification(strings.vpnConnected(runtimeCfg.profileName, runtimeCfg.kernel))
        notifyTileChanged()
    }

    /** Keep the existing TUN, replace kernel + tunnel (kernel switch gets a new mixed port). */
    private suspend fun switchKernelInternal(targetKernel: String) = opsMutex.withLock {
        if (_state.value.status == VpnStatus.PAUSED) {
            // A kernel switch while parked on a trusted Wi-Fi must not tear down the parked
            // TUN; just record the target so resumeFromWifiPause picks it up on leave.
            lastActiveKernel = targetKernel
            publish(_state.value.copy(kernel = targetKernel))
            return@withLock
        }
        if (_state.value.status != VpnStatus.CONNECTED) {
            try {
                startVpnLocked(targetKernel)
            } catch (e: Throwable) {
                failLocked(e)
            }
            return@withLock
        }
        if (destroyed) return@withLock
        try {
            publish(_state.value.copy(status = VpnStatus.CONNECTING, kernel = targetKernel, lastError = ""))
            val androidSettings = AndroidSettingsStore.load(this)
            val workDir = File(filesDir, "runtime").apply { mkdirs() }
            val baseCfg = JBoxCoreBridge.buildRuntimeConfig(this, targetKernel, androidSettings)
            val runtimeCfg = JBoxCoreBridge.withDynamicPorts(baseCfg)

            startKernel(runtimeCfg, workDir)
            if (destroyed) {
                KernelProcessManager.stop()
                return@withLock
            }
            val tun = tunInterface ?: error(strings.errTunLost)
            startTunnel(workDir, runtimeCfg.mixedPort, tunIpv6Active)
            ensureKernelAlive()

            lastActiveKernel = runtimeCfg.kernel
            publish(
                _state.value.copy(
                    status = VpnStatus.CONNECTED,
                    kernel = runtimeCfg.kernel,
                    profileName = runtimeCfg.profileName,
                    mixedPort = runtimeCfg.mixedPort,
                    controllerAddr = runtimeCfg.controllerAddr,
                    controllerSecret = runtimeCfg.controllerSecret,
                    pausedSsid = "",
                    lastError = ""
                )
            )
            startForegroundNotification(strings.vpnConnected(runtimeCfg.profileName, runtimeCfg.kernel))
            notifyTileChanged()
        } catch (e: Throwable) {
            KernelProcessManager.appendLog("[J-Box] " + strings.toastKernelSwitchFailed(e.message.orEmpty()))
            failLocked(e)
        }
    }

    private fun startKernel(cfg: RuntimeConfigResult, workDir: File) {
        KernelProcessManager.start(
            context = this,
            kernel = cfg.kernel,
            configPath = cfg.configPath,
            workDir = workDir,
            mixedPort = cfg.mixedPort
        ).getOrThrow()
    }

    private fun ensureKernelAlive() {
        if (!KernelProcessManager.isRunning()) {
            throw IllegalStateException(strings.errKernelDied)
        }
    }

    /**
     * Full TUN: default route(s) into the tunnel. Returns a non-null descriptor or throws;
     * establish() == null is treated as a hard failure so no half-open state is left behind.
     */
    private fun establishFullTun(kernel: String, androidSettings: AndroidSettings): ParcelFileDescriptor {
        val builder = Builder()
            .setSession("J-Box ($kernel)")
            .setMtu(TUN_MTU)
            .addAddress("172.19.0.1", 30)
            .addRoute("0.0.0.0", 0)
            .addDnsServer("223.5.5.5")
            .addDnsServer("8.8.8.8")

        if (androidSettings.ipv6Enabled) {
            // Dual-stack TUN: address and ::/0 route are added together on purpose. An IPv6
            // address *without* the default route would let v6 traffic escape around the
            // tunnel (leak), and a route without an address black-holes v6. If the platform
            // refuses either, abort the bring-up instead of running a half-open v6 path.
            try {
                builder.addAddress(IPV6_TUN_ADDRESS, IPV6_TUN_PREFIX)
                builder.addRoute("::", 0)
            } catch (t: Throwable) {
                throw IllegalStateException(
                    strings.errIpv6Refused(t.message?.take(80).orEmpty())
                )
            }
            // DNS is best-effort: a device that refuses a v6 resolver still works via v4 DNS.
            runCatching { builder.addDnsServer(IPV6_DNS) }
            tunIpv6Active = true
        } else {
            tunIpv6Active = false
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
            // Keep IPv6 link-local (LAN neighbours) out of the tunnel as well.
            if (tunIpv6Active) {
                runCatching { builder.excludeRoute(IpPrefix(InetAddress.getByName("fe80::"), 10)) }
            }
        }

        // Per-app VPN routing. MUST always keep own package outside the VPN: the kernel is a
        // child process of this app (same UID), routing it into the TUN creates a loop.
        val selected = androidSettings.selectedApps - packageName
        if (selected.isNotEmpty() && androidSettings.perAppMode == AndroidSettings.PER_APP_ALLOW) {
            // Allow-list mode: only listed apps use the VPN, own package is implicitly excluded.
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
            ?: throw IllegalStateException(strings.errVpnEstablishRefused)
        return pfd
    }

    /**
     * Parked TUN (Open-Box style): keeps the VPN slot occupied without routing anything,
     * so the system/app never falls off "VPN active" and no traffic enters a dead tunnel.
     */
    private fun establishParkedTun(): ParcelFileDescriptor? {
        tunIpv6Active = false
        val builder = Builder()
            .setSession("J-Box (Paused)")
            .addAddress("100.127.255.254", 32)
            .setMtu(PARKED_MTU)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            builder.setMetered(false)
        }
        // No addRoute here on purpose: nothing is routed into the parked TUN.
        builder.addDisallowedApplication(packageName)
        return builder.establish()
    }

    private fun startTunnel(workDir: File, mixedPort: Int, ipv6Enabled: Boolean) {
        val tunnelCfg = writeTunnelConfig(workDir, mixedPort, ipv6Enabled)
        val tun = tunInterface ?: error(strings.errTunLost)
        TProxyService.TProxyStopService()
        if (!TProxyService.TProxyStartService(tunnelCfg.absolutePath, tun.fd)) {
            throw IllegalStateException(strings.errTunnelStart)
        }
        KernelProcessManager.appendLog("[J-Box] " + strings.logTunnelStarted(tun.fd, mixedPort))
    }

    private fun writeTunnelConfig(workDir: File, mixedPort: Int, ipv6Enabled: Boolean): File {
        val ipv6Line = if (ipv6Enabled) "\n              ipv6: '$IPV6_TUN_ADDRESS'" else ""
        val yaml = """
            tunnel:
              mtu: $TUN_MTU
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

    // -------------------------------------------------------------- crash path

    /**
     * Kernel exited on its own while CONNECTED: drop the full TUN and every tunnel resource so
     * traffic can never be swallowed by a TUN that has no kernel behind it.
     */
    private suspend fun recoverFromKernelExit(exitCode: Int, lastError: String) = opsMutex.withLock {
        // A start/switch in progress owns the failure path; a live kernel means a stale event.
        if (destroyed || _state.value.status != VpnStatus.CONNECTED || KernelProcessManager.isRunning()) {
            return@withLock
        }
        val reason = if (lastError.isNotBlank()) strings.errKernelExitDetail(exitCode, lastError.take(200)) else strings.errKernelExit(exitCode)
        KernelProcessManager.appendLog("[J-Box] $reason")
        failLocked(IllegalStateException(reason))
    }

    /** Caller holds [opsMutex]. Tears everything down and surfaces the error to the UI. */
    private fun failLocked(e: Throwable) {
        val reason = e.message?.takeIf { it.isNotBlank() } ?: strings.vpnStartFailed(e.javaClass.simpleName)
        KernelProcessManager.appendLog("[J-Box] " + strings.vpnConnectFailedLog(reason))
        pausedSsid = ""
        teardownDataPlane()
        publish(
            _state.value.copy(
                status = VpnStatus.ERROR,
                lastError = reason,
                pausedSsid = "",
                mixedPort = 0,
                controllerAddr = "",
                controllerSecret = ""
            )
        )
        notifyTileChanged()
        stopSelf()
    }

    // -------------------------------------------------------------- Wi-Fi pause

    private fun registerWifiPauseWatcher(settings: AndroidSettings) {
        unregisterWifiPauseWatcher()
        val targets = settings.pauseWifiSsids
            .map { it.trim() }
            .filter { it.isNotEmpty() }
            .toSet()
        pauseTargets = targets
        if (!settings.wifiPauseEnabled || targets.isEmpty()) return
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return

        val cb = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            object : ConnectivityManager.NetworkCallback(FLAG_INCLUDE_LOCATION_INFO) {
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    onWifiCapabilities(caps)
                }

                override fun onLost(network: Network) {
                    onWifiLost()
                }
            }
        } else {
            object : ConnectivityManager.NetworkCallback() {
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    onWifiCapabilities(caps)
                }

                override fun onLost(network: Network) {
                    onWifiLost()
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
                    onWifiCapabilities(caps)
                }
            }
        }
    }

    private fun onWifiCapabilities(caps: NetworkCapabilities) {
        val ssid = extractSsid(caps) ?: return
        when {
            ssid in pauseTargets && pausedSsid.isEmpty() -> serviceScope.launch { pauseForWifi(ssid) }
            // Switched straight to a non-trusted Wi-Fi (no onLost for the old one).
            ssid !in pauseTargets && pausedSsid.isNotEmpty() -> serviceScope.launch { resumeFromWifiPause() }
        }
    }

    private fun onWifiLost() {
        if (pausedSsid.isNotEmpty()) {
            serviceScope.launch { resumeFromWifiPause() }
        }
    }

    /** Enter parked-TUN mode on a trusted Wi-Fi. Caller does NOT hold [opsMutex]. */
    private suspend fun pauseForWifi(ssid: String) = opsMutex.withLock {
        if (destroyed || _state.value.status != VpnStatus.CONNECTED || pausedSsid.isNotEmpty()) {
            return@withLock
        }
        // Establish the parked TUN first: if refused, the running connection stays untouched.
        val parked = runCatching { establishParkedTun() }.getOrNull()
        if (parked == null) {
            failLocked(IllegalStateException(strings.errParkedTunRefused))
            return@withLock
        }
        teardownDataPlane()
        tunInterface = parked
        pausedSsid = ssid
        KernelProcessManager.appendLog("[J-Box] " + strings.logPausedOnWifi(ssid))
        publish(
            _state.value.copy(
                status = VpnStatus.PAUSED,
                pausedSsid = ssid,
                mixedPort = 0,
                controllerAddr = "",
                controllerSecret = "",
                lastError = ""
            )
        )
        startForegroundNotification(strings.vpnPausedOnWifi(ssid))
        notifyTileChanged()
    }

    /** Leave parked mode and bring the full connection back. Caller does NOT hold [opsMutex]. */
    private suspend fun resumeFromWifiPause() = opsMutex.withLock {
        if (destroyed || pausedSsid.isEmpty()) return@withLock
        val current = currentWifiSsid()
        if (current != null && current in pauseTargets) return@withLock // still on the trusted Wi-Fi
        KernelProcessManager.appendLog("[J-Box] " + strings.logResumed)
        // Prefer the latest persisted kernel: a switch performed while PAUSED updated prefs,
        // so resume on whatever is now selected instead of the pre-pause kernel.
        val kernel = runCatching { JBoxCoreBridge.getPrefs(this).kernel }
            .getOrDefault(lastActiveKernel)
            .ifBlank { lastActiveKernel }
        lastActiveKernel = kernel
        try {
            startVpnLocked(kernel)
        } catch (e: Throwable) {
            failLocked(e)
        }
    }

    private fun currentWifiSsid(): String? {
        val cm = getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return null
        return runCatching {
            cm.activeNetwork
                ?.let { cm.getNetworkCapabilities(it) }
                ?.takeIf { it.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) }
                ?.let { extractSsid(it) }
        }.getOrNull()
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

    // ------------------------------------------------------------------ teardown

    /** Stops hev tunnel + closes TUN + stops kernel. Idempotent; never throws. */
    private fun teardownDataPlane() {
        runCatching { TProxyService.TProxyStopService() }
        runCatching { tunInterface?.close() }
        tunInterface = null
        KernelProcessManager.stop()
    }

    private suspend fun stopVpnInternal() = opsMutex.withLock {
        pausedSsid = ""
        cleanupResources()
        publish(_state.value.copy(status = VpnStatus.DISCONNECTED, lastError = "", pausedSsid = ""))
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
        teardownDataPlane()
    }

    override fun onRevoke() {
        pausedSsid = ""
        cleanupResources()
        publish(_state.value.copy(status = VpnStatus.DISCONNECTED, pausedSsid = ""))
        notifyTileChanged()
        super.onRevoke()
    }

    override fun onDestroy() {
        destroyed = true
        KernelProcessManager.onUnexpectedExit = null
        cleanupResources()
        serviceScope.cancel()
        super.onDestroy()
    }

    private fun startForegroundNotification(contentText: String) {
        val nm = getSystemService(NotificationManager::class.java)
        val channel = NotificationChannel(
            CHANNEL_ID,
            strings.notifChannelVpn,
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
            .setContentTitle(strings.notifTitleRunning)
            .setContentText(contentText)
            .setOngoing(true)
            .setContentIntent(openIntent)
            .addAction(0, strings.notifActionDisconnect, stopIntent)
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

        /** Full TUN MTU: 1500 is the safest value across Wi-Fi/IPv6 and UDP paths. */
        const val TUN_MTU = 1500
        const val PARKED_MTU = 1280

        /** Private IPv6 TUN address; the kernel-side tunnel mirrors the same address. */
        const val IPV6_TUN_ADDRESS = "fdfe:dcba:9876::1"
        const val IPV6_TUN_PREFIX = 126

        /** Cloudflare IPv6 resolver, reachable through the tunnel (not an in-tunnel fake). */
        const val IPV6_DNS = "2606:4700:4700::1111"
        private val _state = MutableStateFlow(VpnRuntimeState())
        val state: StateFlow<VpnRuntimeState> = _state.asStateFlow()

        @Volatile
        private var activeMixedPortField: Int = 0

        @Volatile
        private var activeClashApiPortField: Int = 0

        /** Loopback mixed (HTTP+SOCKS5) port of the running kernel, or 0 when not connected. */
        val activeMixedPort: Int get() = activeMixedPortField

        /** Loopback Clash API port of the running kernel, or 0 when not connected. */
        val activeClashApiPort: Int get() = activeClashApiPortField

        /** Single write path for runtime state: keeps the published ports in sync with it. */
        private fun publish(next: VpnRuntimeState) {
            val live = next.status == VpnStatus.CONNECTED
            val apiPort = if (live) RuntimePortPatcher.portOf(next.controllerAddr) ?: 0 else 0
            val resolved = next.copy(clashApiPort = apiPort, mixedPort = if (live) next.mixedPort else 0)
            _state.value = resolved
            activeMixedPortField = resolved.mixedPort
            activeClashApiPortField = apiPort
        }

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
