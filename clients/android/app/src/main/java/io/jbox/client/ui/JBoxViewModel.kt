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
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.CustomRule
import io.jbox.client.core.JBoxCoreBridge
import io.jbox.client.core.ProfileSummary
import io.jbox.client.core.ProxyGroupInfo
import io.jbox.client.core.RouteDiagnostics
import io.jbox.client.core.RouteTraceResult
import io.jbox.client.core.TrafficSnapshot
import io.jbox.client.core.UpdateChecker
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

data class MainUiState(
    val profiles: List<ProfileSummary> = emptyList(),
    val prefs: ClientPrefs = ClientPrefs(),
    val settings: AndroidSettings = AndroidSettings(),
    val groups: List<ProxyGroupInfo> = emptyList(),
    val connections: List<ActiveConnectionInfo> = emptyList(),
    val traffic: TrafficSnapshot = TrafficSnapshot(),
    val ruleRoute: RouteTraceResult = RouteTraceResult(),
    val realRoute: RouteTraceResult = RouteTraceResult(),
    val probeMethod: String = "GET",
    val installedApps: List<InstalledAppItem> = emptyList(),
    val busy: Boolean = false,
    val testingGroup: String? = null,
    val toastMessage: String? = null,
    val pendingPairLink: String? = null
)

class JBoxViewModel(application: Application) : AndroidViewModel(application) {
    private val app get() = getApplication<Application>()

    private val _ui = MutableStateFlow(MainUiState(settings = AndroidSettingsStore.load(application)))
    val ui: StateFlow<MainUiState> = _ui.asStateFlow()

    val vpnState: StateFlow<VpnRuntimeState> = JBoxVpnService.state
    val logs: StateFlow<List<String>> = KernelProcessManager.logs

    private var pollJob: Job? = null
    private var toastJob: Job? = null
    private var prevUp = 0L
    private var prevDown = 0L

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
                _ui.value = _ui.value.copy(profiles = profiles, prefs = prefs, settings = settings)
            }.onFailure {
                showToast("初始化失败: ${it.message}")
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

    fun setPendingPairLink(link: String?) {
        _ui.value = _ui.value.copy(pendingPairLink = link)
    }

    fun updateSettings(transform: (AndroidSettings) -> AndroidSettings) {
        val next = transform(_ui.value.settings)
        AndroidSettingsStore.save(app, next)
        _ui.value = _ui.value.copy(settings = next)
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
        updateSettings { it.copy(customRules = listOf(rule) + it.customRules) }
        showToast("已添加规则（重连后生效）")
    }

    fun deleteCustomRule(id: String) {
        updateSettings { it.copy(customRules = it.customRules.filterNot { r -> r.id == id }) }
    }

    fun loadInstalledApps() {
        if (_ui.value.installedApps.isNotEmpty()) return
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
                if (vpnState.value.status == VpnStatus.CONNECTED) {
                    JBoxVpnService.switchKernel(app, kernel)
                    showToast("正在切换到 $kernel 内核...")
                } else {
                    showToast("已切换内核为 $kernel")
                }
            }.onFailure { showToast("切换内核失败: ${it.message}") }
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
                showToast("已配对「${prof.name}」（${prof.nodeCount} 个节点）")
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast("配对失败: ${it.message}")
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
                _ui.value = _ui.value.copy(busy = false)
                showToast("已导入「${prof.name}」（${prof.nodeCount} 个节点）")
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast("导入失败: ${it.message}")
            }
        }
    }

    fun importBackupUri(uri: Uri, onSuccess: () -> Unit = {}) {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                val raw = withContext(Dispatchers.IO) {
                    app.contentResolver.openInputStream(uri)?.bufferedReader()?.use { it.readText() }
                        ?: error("无法读取所选文件")
                }
                JBoxCoreBridge.importOfflineBackup(app, raw, "")
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                showToast("已导入「${prof.name}」（${prof.nodeCount} 个节点）")
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                showToast("导入失败: ${it.message}")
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
                showToast("同步成功：${prof.nodeCount} 个节点")
            }.onFailure {
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                showToast("同步失败: ${it.message}")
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
            }.onFailure { showToast("切换配置失败: ${it.message}") }
        }
    }

    fun deleteProfile(profileId: String) {
        viewModelScope.launch {
            runCatching {
                JBoxCoreBridge.deleteProfile(app, profileId)
                refreshCoreState()
                showToast("已删除配置")
            }.onFailure { showToast("删除失败: ${it.message}") }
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
                showToast("DNS 设置已保存（重连后生效）")
            }.onFailure { showToast("保存失败: ${it.message}") }
        }
    }

    fun setProbeMethod(method: String) {
        _ui.value = _ui.value.copy(probeMethod = method)
    }

    fun runRouteQuery(domain: String) {
        if (domain.isBlank()) return
        val ruleRes = RouteDiagnostics.evaluateRuleRoute(domain, _ui.value.settings, _ui.value.prefs)
        _ui.value = _ui.value.copy(
            ruleRoute = ruleRes,
            realRoute = RouteTraceResult(statusBadge = "探测中...", step5Outbound = "正在发起真实访问...")
        )
        viewModelScope.launch {
            val st = vpnState.value
            val realRes = RouteDiagnostics.probeRealRoute(
                rawTarget = domain,
                method = _ui.value.probeMethod,
                mixedPort = st.mixedPort,
                controllerAddr = st.controllerAddr,
                controllerSecret = st.controllerSecret,
                connected = st.status == VpnStatus.CONNECTED
            )
            _ui.value = _ui.value.copy(realRoute = realRes)
        }
    }

    fun checkForUpdates() {
        viewModelScope.launch {
            showToast("正在检查更新...")
            val (_, msg) = UpdateChecker.checkLatestAndroidRelease(BuildConfig.VERSION_NAME)
            showToast(msg)
        }
    }

    fun refreshProxies(
        addr: String = vpnState.value.controllerAddr,
        secret: String = vpnState.value.controllerSecret
    ) {
        if (vpnState.value.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching {
                ClashApiClient(addr, secret).fetchProxyGroups()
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
                ClashApiClient(st.controllerAddr, st.controllerSecret).selectProxy(groupName, nodeName)
                refreshProxies(st.controllerAddr, st.controllerSecret)
            }.onFailure { showToast(it.message ?: "切换节点失败") }
        }
    }

    fun testGroupDelay(groupName: String) {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            _ui.value = _ui.value.copy(testingGroup = groupName)
            runCatching {
                val client = ClashApiClient(st.controllerAddr, st.controllerSecret)
                client.testGroupDelay(groupName)
                client.fetchProxyGroups()
            }.onSuccess { groups ->
                _ui.value = _ui.value.copy(groups = groups, testingGroup = null)
            }.onFailure {
                _ui.value = _ui.value.copy(testingGroup = null)
                showToast("测速失败: ${it.message}")
            }
        }
    }

    fun testSingleNodeDelay(groupName: String, nodeName: String) {
        val st = vpnState.value
        if (st.status != VpnStatus.CONNECTED) return
        viewModelScope.launch {
            runCatching {
                val delayMs = ClashApiClient(st.controllerAddr, st.controllerSecret).testNodeDelay(nodeName)
                val updated = _ui.value.groups.map { g ->
                    if (g.name == groupName) g.copy(delays = g.delays + (nodeName to delayMs)) else g
                }
                _ui.value = _ui.value.copy(groups = updated)
            }
        }
    }

    fun clearLogs() = KernelProcessManager.clearLogs()

    private fun startPolling(addr: String, secret: String) {
        stopPolling()
        prevUp = 0L
        prevDown = 0L
        val client = ClashApiClient(addr, secret)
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
}
