package io.jbox.client.ui

import android.app.Application
import android.content.pm.ApplicationInfo
import android.net.Uri
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import io.jbox.client.BuildConfig
import io.jbox.client.core.ActiveConnectionInfo
import io.jbox.client.core.AndroidSettings
import io.jbox.client.core.AndroidSettingsStore
import io.jbox.client.core.ClashApiClient
import io.jbox.client.core.ChainProxyRule
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.CustomRule
import io.jbox.client.core.JBoxCoreBridge
import io.jbox.client.core.LocalRefreshResult
import io.jbox.client.core.NodeUnlockBadge
import io.jbox.client.core.ProfileSummary
import io.jbox.client.core.ProxyGroupInfo
import io.jbox.client.core.RouteDiagnostics
import io.jbox.client.core.RouteTraceResult
import io.jbox.client.core.SubscriptionInfo
import io.jbox.client.core.SubscriptionRefreshScheduler
import io.jbox.client.core.TrafficSnapshot
import io.jbox.client.core.UpdateChecker
import io.jbox.client.core.UpdateInfo
import io.jbox.client.ui.theme.JBoxStrings
import io.jbox.client.vpn.JBoxVpnService
import io.jbox.client.vpn.KernelProcessManager
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.util.UUID

data class InstalledAppItem(
    val packageName: String,
    val label: String,
    val isSystem: Boolean
)

/** One point of a node's in-memory speed-test history (oldest first, max 5 kept per node). */
data class DelayHistoryEntry(
    val timestamp: Long,
    val delayMs: Int
)

data class MainUiState(
    val profiles: List<ProfileSummary> = emptyList(),
    val prefs: ClientPrefs = ClientPrefs(),
    val settings: AndroidSettings = AndroidSettings(),
    val groups: List<ProxyGroupInfo> = emptyList(),
    /** Node name → last ≤5 speed-test samples (process lifetime only). */
    val delayHistory: Map<String, List<DelayHistoryEntry>> = emptyMap(),
    val connections: List<ActiveConnectionInfo> = emptyList(),
    val subscriptions: List<SubscriptionInfo> = emptyList(),
    val traffic: TrafficSnapshot = TrafficSnapshot(),
    val ruleRoute: RouteTraceResult = RouteTraceResult(),
    val realRoute: RouteTraceResult = RouteTraceResult(),
    val probeMethod: String = "GET",
    val installedApps: List<InstalledAppItem> = emptyList(),
    val busy: Boolean = false,
    val testingGroup: String? = null,
    val toastMessage: String? = null,
    val pendingPairLink: String? = null,
    val availableUpdate: UpdateInfo? = null,
    val updateDownloading: Boolean = false,
    val updateProgress: Int = 0,
    /** Active profile's unlock snapshot: node name → badges (last sync only). */
    val unlockSnapshots: Map<String, List<NodeUnlockBadge>> = emptyMap()
)

class JBoxViewModel(application: Application) : AndroidViewModel(application) {
    private val app get() = getApplication<Application>()

    /** UI language for user-facing text produced outside composition (toasts, route diagnostics). */
    private val strings: JBoxStrings get() = JBoxStrings.of(_ui.value.settings.language)

    /** Last target probed on the Route tab; re-evaluated when the UI language changes. */
    private var lastRouteTarget: String = ""

    private val _ui = MutableStateFlow(MainUiState(settings = AndroidSettingsStore.load(application)))
    val ui: StateFlow<MainUiState> = _ui.asStateFlow()

    val vpnState: StateFlow<VpnRuntimeState> = JBoxVpnService.state
    val logs: StateFlow<List<String>> = KernelProcessManager.logs

    private var pollJob: Job? = null
    private var toastJob: Job? = null
    private var prevUp = 0L
    private var prevDown = 0L

    /** Per-node in-memory speed-test history, newest last, max 5 samples per node. */
    private var delayHistory: Map<String, List<DelayHistoryEntry>> = emptyMap()

    /** Clash API client bound to the live controller + the user's speed-test settings. */
    private fun clashClient(addr: String, secret: String): ClashApiClient {
        val st = _ui.value.settings
        return ClashApiClient(
            controllerAddr = addr,
            secret = secret,
            testUrl = st.speedtestUrl,
            testTimeoutMs = st.speedtestTimeoutMs
        )
    }

    /** Append successful samples (delay > 0) to the per-node ring buffer and publish it. */
    private fun recordDelayHistory(entries: Map<String, Int>) {
        val valid = entries.filterValues { it > 0 }
        if (valid.isEmpty()) return
        val now = System.currentTimeMillis()
        val next = delayHistory.toMutableMap()
        for ((node, delay) in valid) {
            next[node] = (next[node].orEmpty() + DelayHistoryEntry(now, delay)).takeLast(MAX_HISTORY_PER_NODE)
        }
        delayHistory = next
        _ui.value = _ui.value.copy(delayHistory = next)
    }

    init {
        refreshCoreState()
        viewModelScope.launch {
            vpnState.collect { st ->
                if (st.status == VpnStatus.CONNECTED) {
                    startPolling(st.controllerAddr, st.controllerSecret)
                    refreshProxies(st.controllerAddr, st.controllerSecret)
                } else {
                    stopPolling()
                    _ui.value = _ui.value.copy(
                        traffic = TrafficSnapshot(),
                        connections = emptyList()
                    )
                }
            }
        }
    }

    fun refreshCoreState() {
        viewModelScope.launch {
            runCatching {
                val profiles = JBoxCoreBridge.listProfiles(app)
                val prefs = JBoxCoreBridge.getPrefs(app)
                val settings = AndroidSettingsStore.load(app)
                // Snapshot belongs to the profile that is active right now; a stale map from
                // another profile would put wrong badges on same-named nodes.
                val snapshots = JBoxCoreBridge.loadUnlockSnapshots(app, prefs.activeProfileId)
                _ui.value = _ui.value.copy(
                    profiles = profiles,
                    prefs = prefs,
                    settings = settings,
                    unlockSnapshots = snapshots
                )
            }.onSuccess {
                loadSubscriptions()
            }.onFailure {
                showToast(strings.toastInitFailed(it.message.orEmpty()))
            }
        }
    }

    fun showToast(msg: String) {
        toastJob?.cancel()
        _ui.value = _ui.value.copy(toastMessage = msg)
        toastJob = viewModelScope.launch {
            delay(2600)
            _ui.value = _ui.value.copy(toastMessage = null)
        }
    }

    /** Reloads persisted settings, e.g. the bookkeeping written by the background refresh job. */
    fun refreshSettings() {
        _ui.value = _ui.value.copy(settings = AndroidSettingsStore.load(app))
    }

    fun setPendingPairLink(link: String?) {
        _ui.value = _ui.value.copy(pendingPairLink = link)
    }

    fun updateSettings(transform: (AndroidSettings) -> AndroidSettings) {
        applySettings(silentWhenConnected = false, transform = transform)
    }

    private fun applySettings(
        silentWhenConnected: Boolean,
        transform: (AndroidSettings) -> AndroidSettings
    ) {
        // The background refresh job writes lastAutoRefreshAt / lastAutoRefreshResult while the UI is
        // closed. Start from the copy on disk so those two fields are never clobbered by a stale one.
        val onDisk = AndroidSettingsStore.load(app)
        val prev = _ui.value.settings.copy(
            lastAutoRefreshAt = onDisk.lastAutoRefreshAt,
            lastAutoRefreshResult = onDisk.lastAutoRefreshResult
        )
        val next = AndroidSettings.sanitizeSpeedtest(transform(prev))
        AndroidSettingsStore.save(app, next)
        _ui.value = _ui.value.copy(settings = next)

        if (prev.autoRefreshHours != next.autoRefreshHours) {
            SubscriptionRefreshScheduler.apply(app, next.autoRefreshHours)
            showToast(
                if (next.autoRefreshHours > 0) {
                    strings.toastAutoRefreshOn(strings.autoRefreshLabel(next.autoRefreshHours))
                } else {
                    strings.toastAutoRefreshOff
                }
            )
        }
        if (prev.language != next.language && lastRouteTarget.isNotBlank()) {
            // Route results carry localized text: recompute them in the new language.
            runRouteQuery(lastRouteTarget)
        }

        if (!silentWhenConnected && vpnState.value.status == VpnStatus.CONNECTED) {
            val vpnChanged = prev.ipv6Enabled != next.ipv6Enabled ||
                prev.blockQuic != next.blockQuic ||
                prev.directBypassCore != next.directBypassCore ||
                prev.googleCnRewrite != next.googleCnRewrite ||
                prev.perAppMode != next.perAppMode ||
                prev.selectedApps != next.selectedApps ||
                prev.wifiPauseEnabled != next.wifiPauseEnabled ||
                prev.pauseWifiSsids != next.pauseWifiSsids ||
                prev.customRules != next.customRules ||
                prev.chainProxies != next.chainProxies
            if (vpnChanged) {
                showToast(strings.toastSavedReconnect)
            }
        }
    }

    fun addCustomRule(type: String, value: String, action: String) {
        val v = value.trim()
        if (v.isEmpty()) return
        val rule = CustomRule(
            id = UUID.randomUUID().toString(),
            type = type,
            value = v,
            action = action,
            isDefault = false
        )
        applySettings(silentWhenConnected = true) { it.copy(customRules = listOf(rule) + it.customRules) }
        showToast(strings.toastRuleAdded)
    }

    fun deleteCustomRule(id: String) {
        updateSettings { it.copy(customRules = it.customRules.filterNot { r -> r.id == id }) }
    }

    fun addChainProxy(name: String, frontTag: String, landingTag: String) {
        val front = frontTag.trim()
        val landing = landingTag.trim()
        if (front.isEmpty() || landing.isEmpty()) {
            showToast(strings.toastChainTagsRequired)
            return
        }
        if (front == landing) {
            showToast(strings.toastChainSameNode)
            return
        }
        // The core rejects cycles, so reject here as well instead of letting the next
        // connect fail on a config build error.
        val existing = AndroidSettingsStore.load(app).chainProxies.filter { it.enabled }
        if (wouldFormCycle(existing, front, landing)) {
            showToast(strings.toastChainCycle)
            return
        }
        val rule = ChainProxyRule(
            id = UUID.randomUUID().toString(),
            name = name.trim(),
            frontTag = front,
            landingTag = landing,
            enabled = true
        )
        applySettings(silentWhenConnected = false) { it.copy(chainProxies = it.chainProxies + rule) }
        showToast(strings.toastChainAdded)
    }

    fun toggleChainProxy(id: String, enabled: Boolean) {
        // Enabling a hop can close a loop with another enabled hop (A→B, then B→A).
        if (enabled) {
            val others = AndroidSettingsStore.load(app).chainProxies.filter { it.enabled && it.id != id }
            val target = AndroidSettingsStore.load(app).chainProxies.firstOrNull { it.id == id }
            if (target != null && wouldFormCycle(others, target.frontTag, target.landingTag)) {
                showToast(strings.toastChainCycle)
                return
            }
        }
        updateSettings { s ->
            s.copy(chainProxies = s.chainProxies.map { if (it.id == id) it.copy(enabled = enabled) else it })
        }
    }

    fun deleteChainProxy(id: String) {
        updateSettings { s -> s.copy(chainProxies = s.chainProxies.filterNot { it.id == id }) }
    }

    /** True when adding the hop front→landing closes a loop through the already enabled hops. */
    private fun wouldFormCycle(enabled: List<ChainProxyRule>, front: String, landing: String): Boolean {
        val next = HashMap<String, String>()
        for (c in enabled) next[c.frontTag] = c.landingTag
        var cur: String? = landing
        var steps = 0
        while (cur != null && steps <= next.size + 1) {
            if (cur == front) return true
            cur = next[cur]
            steps++
        }
        return false
    }

    fun loadInstalledApps(force: Boolean = false) {
        if (!force && _ui.value.installedApps.isNotEmpty()) return
        viewModelScope.launch(Dispatchers.IO) {
            val pm = app.packageManager
            val list = pm.getInstalledApplications(0)
                .filter { it.packageName != app.packageName }
                .map { info ->
                    InstalledAppItem(
                        packageName = info.packageName,
                        label = pm.getApplicationLabel(info).toString(),
                        isSystem = (info.flags and ApplicationInfo.FLAG_SYSTEM) != 0
                    )
                }
                .sortedWith(compareBy<InstalledAppItem> { it.isSystem }.thenBy { it.label.lowercase() })
            _ui.value = _ui.value.copy(installedApps = list)
        }
    }

    fun switchKernel(kernel: String) {
        viewModelScope.launch {
            runCatching {
                val updated = JBoxCoreBridge.updatePrefs(app, mapOf("kernel" to kernel))
                _ui.value = _ui.value.copy(prefs = updated)
                when (vpnState.value.status) {
                    VpnStatus.CONNECTED -> {
                        JBoxVpnService.switchKernel(app, kernel)
                        showToast(strings.toastKernelSwitching(kernel))
                    }
                    VpnStatus.PAUSED -> {
                        // Sync the service's resume target without tearing down the parked TUN:
                        // on leaving the trusted Wi-Fi it resumes on the newly selected kernel.
                        JBoxVpnService.switchKernel(app, kernel)
                        showToast(strings.toastKernelSwitchedPaused(kernel))
                    }
                    else -> showToast(strings.toastKernelSwitched(kernel))
                }
            }.onFailure { showToast(strings.toastKernelSwitchFailed(it.message.orEmpty())) }
        }
    }

    fun pairServer(serverLink: String, code: String, onSuccess: () -> Unit = {}) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                JBoxCoreBridge.pair(app, serverLink, code)
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastPaired(prof.name, prof.nodeCount))
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastPairFailed(it.message.orEmpty()))
            }
        }
    }

    fun importBackupRaw(rawJson: String, name: String = "", onSuccess: () -> Unit = {}) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                JBoxCoreBridge.importOfflineBackup(app, rawJson, name)
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImported(prof.name, prof.nodeCount))
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastImportFailed(it.message.orEmpty()))
            }
        }
    }

    fun importBackupUri(uri: Uri, onSuccess: () -> Unit = {}) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                val raw = withContext(Dispatchers.IO) {
                    app.contentResolver.openInputStream(uri)?.bufferedReader()?.use { it.readText() }
                        ?: error(strings.errReadFile)
                }
                JBoxCoreBridge.importOfflineBackup(app, raw, "")
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImported(prof.name, prof.nodeCount))
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastImportFailed(it.message.orEmpty()))
            }
        }
    }

    /** Loopback mixed port of the running kernel, usable as a local proxy for fetches. */
    private fun localProxyUrl(): String {
        val port = JBoxVpnService.activeMixedPort
        return if (port > 0) "http://127.0.0.1:$port" else ""
    }

    /**
     * Imports an airport subscription URL as a standalone profile. While the VPN is running the
     * fetch first goes through the kernel's local mixed port (blocked subs still resolve); on
     * failure it falls back to a direct connection automatically.
     */
    fun importSubscriptionUrl(name: String, url: String, onSuccess: () -> Unit = {}) {
        val u = url.trim()
        if (u.isEmpty()) {
            showToast(strings.toastSubUrlEmpty)
            return
        }
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                val proxy = localProxyUrl()
                if (proxy.isEmpty()) {
                    JBoxCoreBridge.importSubscriptionUrl(app, name, u)
                } else {
                    runCatching {
                        JBoxCoreBridge.importSubscriptionUrl(app, name, u, proxy)
                    }.getOrElse { JBoxCoreBridge.importSubscriptionUrl(app, name, u) }
                }
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImported(prof.name, prof.nodeCount))
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImportFailed(it.message.orEmpty()))
            }
        }
    }

    /** Imports pasted node content (share links / Base64 / Clash YAML) as a standalone profile. */
    fun importRawNodes(name: String, raw: String, onSuccess: () -> Unit = {}) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                JBoxCoreBridge.importRawNodes(app, name, raw)
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImported(prof.name, prof.nodeCount))
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false, pendingPairLink = null)
                showToast(strings.toastImportFailed(it.message.orEmpty()))
            }
        }
    }

    /** Reloads the active profile's subscription list (subscription management card). */
    fun loadSubscriptions() {
        viewModelScope.launch {
            val pid = _ui.value.prefs.activeProfileId
            val list = if (pid.isEmpty()) {
                emptyList()
            } else {
                runCatching { JBoxCoreBridge.listSubscriptions(app, pid) }.getOrDefault(emptyList())
            }
            _ui.value = _ui.value.copy(subscriptions = list)
        }
    }

    /** Enables / disables one subscription, then reloads the list. */
    fun toggleSubscription(subId: String, enabled: Boolean) {
        val pid = _ui.value.prefs.activeProfileId
        if (pid.isEmpty()) return
        viewModelScope.launch {
            runCatching { JBoxCoreBridge.toggleSubscription(app, pid, subId, enabled) }
                .onSuccess { loadSubscriptions() }
                .onFailure { showToast(strings.toastSaveFailed(it.message.orEmpty())) }
        }
    }

    /**
     * Locally refreshes a subscription (`subId` "" = all enabled ones with a URL). While the
     * VPN runs, fetches go through the kernel's local proxy. On success with changed nodes the
     * running kernel is rebuilt + hot-restarted (TUN kept, no disconnect).
     */
    fun refreshLocalSubscriptions(subId: String = "") {
        val pid = _ui.value.prefs.activeProfileId
        if (pid.isEmpty()) return
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                JBoxCoreBridge.refreshLocalSubscriptions(app, pid, subId, localProxyUrl())
            }.onSuccess { rep ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                if (rep.refreshedNodes > 0 && vpnState.value.status == VpnStatus.CONNECTED) {
                    JBoxVpnService.switchKernel(app, _ui.value.prefs.kernel)
                    showToast(strings.toastSubApplied)
                } else {
                    showToast(strings.subRefreshOk(rep.updatedSubs, rep.totalNodes))
                }
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastSubRefreshFailed(it.message.orEmpty()))
            }
        }
    }

    fun syncProfile(profileId: String) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                JBoxCoreBridge.syncProfile(app, profileId)
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastSynced(prof.nodeCount))
            }.onFailure {
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                showToast(strings.toastSyncFailed(it.message.orEmpty()))
            }
        }
    }

    fun selectProfile(profileId: String) {
        viewModelScope.launch {
            runCatching {
                JBoxCoreBridge.selectProfile(app, profileId)
                refreshCoreState()
                if (vpnState.value.status == VpnStatus.CONNECTED) {
                    JBoxVpnService.switchKernel(app, _ui.value.prefs.kernel)
                }
            }.onFailure { showToast(strings.toastSelectProfileFailed(it.message.orEmpty())) }
        }
    }

    fun deleteProfile(profileId: String) {
        viewModelScope.launch {
            runCatching {
                JBoxCoreBridge.deleteProfile(app, profileId)
                refreshCoreState()
                showToast(strings.toastProfileDeleted)
            }.onFailure { showToast(strings.toastDeleteFailed(it.message.orEmpty())) }
        }
    }

    fun saveDnsSettings(directDns: String, proxyDns: String) {
        viewModelScope.launch {
            runCatching {
                val updated = JBoxCoreBridge.updatePrefs(
                    app,
                    mapOf("directDns" to directDns.trim(), "proxyDns" to proxyDns.trim())
                )
                _ui.value = _ui.value.copy(prefs = updated)
                showToast(strings.toastDnsSaved)
            }.onFailure { showToast(strings.toastSaveFailed(it.message.orEmpty())) }
        }
    }

    fun setProbeMethod(method: String) {
        _ui.value = _ui.value.copy(probeMethod = method)
    }

    fun runRouteQuery(domain: String) {
        if (domain.isBlank()) return
        val s = strings
        lastRouteTarget = domain
        val ruleRes = RouteDiagnostics.evaluateRuleRoute(domain, _ui.value.settings, _ui.value.prefs, s)
        _ui.value = _ui.value.copy(
            ruleRoute = ruleRes,
            realRoute = RouteTraceResult(statusBadge = s.badgeProbing, step5Outbound = s.stepProbing)
        )
        viewModelScope.launch {
            val st = vpnState.value
            val realRes = RouteDiagnostics.probeRealRoute(
                rawTarget = domain,
                method = _ui.value.probeMethod,
                mixedPort = st.mixedPort,
                controllerAddr = st.controllerAddr,
                controllerSecret = st.controllerSecret,
                connected = st.status == VpnStatus.CONNECTED,
                strings = s
            )
            _ui.value = _ui.value.copy(realRoute = realRes)
        }
    }

    fun checkForUpdates() {
        viewModelScope.launch {
            showToast(strings.toastCheckingUpdate)
            val info = UpdateChecker.checkLatestAndroidRelease(
                BuildConfig.VERSION_NAME,
                JBoxVpnService.activeMixedPort,
                language = _ui.value.settings.language
            )
            if (info.hasUpdate) {
                _ui.value = _ui.value.copy(availableUpdate = info, updateDownloading = false, updateProgress = 0)
            } else {
                showToast(info.message)
            }
        }
    }

    fun dismissUpdateDialog() {
        if (_ui.value.updateDownloading) return
        _ui.value = _ui.value.copy(availableUpdate = null, updateProgress = 0)
    }

    fun downloadAndInstallUpdate() {
        val info = _ui.value.availableUpdate ?: return
        if (info.apkUrl.isBlank()) {
            showToast(strings.toastNoApk)
            return
        }
        if (_ui.value.updateDownloading) return
        viewModelScope.launch {
            _ui.value = _ui.value.copy(updateDownloading = true, updateProgress = 0)
            runCatching {
                UpdateChecker.downloadApk(app, info.apkUrl, info.apkName, JBoxVpnService.activeMixedPort) { pct ->
                    _ui.value = _ui.value.copy(updateProgress = pct)
                }
            }.onSuccess { apkFile ->
                _ui.value = _ui.value.copy(updateDownloading = false, updateProgress = 100)
                val started = UpdateChecker.installApk(app, apkFile)
                if (started) {
                    _ui.value = _ui.value.copy(availableUpdate = null)
                } else {
                    showToast(strings.toastInstallPerm)
                }
            }.onFailure { err ->
                _ui.value = _ui.value.copy(updateDownloading = false, updateProgress = 0)
                showToast(strings.toastDownloadFailed(err.message?.take(48).orEmpty()))
            }
        }
    }

    fun refreshProxies(
        addr: String = vpnState.value.controllerAddr,
        secret: String = vpnState.value.controllerSecret
    ) {
        if (vpnState.value.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching {
                clashClient(addr, secret).fetchProxyGroups()
            }.onSuccess { groups ->
                _ui.value = _ui.value.copy(groups = groups)
            }
        }
    }

    fun selectProxyNode(groupName: String, nodeName: String) {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching {
                clashClient(st.controllerAddr, st.controllerSecret).selectProxy(groupName, nodeName)
                refreshProxies(st.controllerAddr, st.controllerSecret)
            }.onFailure { showToast(it.message ?: strings.toastNodeSwitchFailed) }
        }
    }

    /** Closes every active connection on the running kernel (DELETE /connections). */
    fun closeAllConnections() {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching { clashClient(st.controllerAddr, st.controllerSecret).closeAllConnections() }
                .onSuccess { showToast(strings.toastConnectionsClosed) }
                .onFailure { showToast(it.message ?: strings.toastConnectionsClosed) }
        }
    }

    fun testGroupDelay(groupName: String) {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            _ui.value = _ui.value.copy(testingGroup = groupName)
            var samples: Map<String, Int> = emptyMap()
            runCatching {
                val client = clashClient(st.controllerAddr, st.controllerSecret)
                val tested = client.testGroupDelay(groupName)
                val fetched = client.fetchProxyGroups()
                val groupNodes = fetched.firstOrNull { it.name == groupName }?.all?.toSet().orEmpty()
                samples = tested.filterKeys { it in groupNodes }
                fetched.map { g ->
                    if (g.name == groupName) {
                        val merged = g.delays.toMutableMap()
                        for (member in g.all) {
                            val d = tested[member]
                            merged[member] = if (d != null && d > 0) d else -1
                        }
                        g.copy(delays = merged)
                    } else {
                        g
                    }
                }
            }.onSuccess { groups ->
                recordDelayHistory(samples)
                _ui.value = _ui.value.copy(
                    groups = groups,
                    testingGroup = null,
                    delayHistory = delayHistory
                )
            }.onFailure {
                _ui.value = _ui.value.copy(testingGroup = null)
                showToast(strings.toastSpeedtestFailed(it.message.orEmpty()))
            }
        }
    }

    fun testSingleNodeDelay(groupName: String, nodeName: String) {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching {
                clashClient(st.controllerAddr, st.controllerSecret).testNodeDelay(nodeName)
            }.onSuccess { delayMs ->
                recordDelayHistory(mapOf(nodeName to delayMs))
                val updated = _ui.value.groups.map { g ->
                    if (g.name == groupName) g.copy(delays = g.delays + (nodeName to delayMs)) else g
                }
                _ui.value = _ui.value.copy(groups = updated, delayHistory = delayHistory)
            }
        }
    }

    fun clearLogs() = KernelProcessManager.clearLogs()

    private fun startPolling(addr: String, secret: String) {
        stopPolling()
        prevUp = 0L
        prevDown = 0L
        val client = clashClient(addr, secret)
        pollJob = viewModelScope.launch {
            while (isActive) {
                runCatching {
                    val (snap, conns) = client.fetchConnections()
                    val upRate = if (prevUp > 0 && snap.totalUp >= prevUp) (snap.totalUp - prevUp) / 2 else 0L
                    val downRate = if (prevDown > 0 && snap.totalDown >= prevDown) (snap.totalDown - prevDown) / 2 else 0L
                    prevUp = snap.totalUp
                    prevDown = snap.totalDown
                    _ui.value = _ui.value.copy(
                        traffic = snap.copy(upBytesPerSec = upRate, downBytesPerSec = downRate),
                        connections = conns
                    )
                }
                delay(2000)
            }
        }
    }

    private fun stopPolling() {
        pollJob?.cancel()
        pollJob = null
    }

    private companion object {
        /** How many speed-test samples to keep per node. */
        const val MAX_HISTORY_PER_NODE = 5
    }
}
