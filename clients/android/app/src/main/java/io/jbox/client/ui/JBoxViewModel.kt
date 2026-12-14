package io.jbox.client.ui

import android.app.Application
import android.net.Uri
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import io.jbox.client.core.ActiveConnectionInfo
import io.jbox.client.core.ClashApiClient
import io.jbox.client.core.ClientPrefs
import io.jbox.client.core.JBoxCoreBridge
import io.jbox.client.core.ProfileSummary
import io.jbox.client.core.ProxyGroupInfo
import io.jbox.client.core.TrafficSnapshot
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

data class MainUiState(
    val profiles: List<ProfileSummary> = emptyList(),
    val prefs: ClientPrefs = ClientPrefs(),
    val groups: List<ProxyGroupInfo> = emptyList(),
    val connections: List<ActiveConnectionInfo> = emptyList(),
    val traffic: TrafficSnapshot = TrafficSnapshot(),
    val busy: Boolean = false,
    val testingGroup: String? = null,
    val message: String? = null,
    val pendingPairLink: String? = null
)

class JBoxViewModel(application: Application) : AndroidViewModel(application) {
    private val app get() = getApplication<Application>()

    private val _ui = MutableStateFlow(MainUiState())
    val ui: StateFlow<MainUiState> = _ui.asStateFlow()

    val vpnState: StateFlow<VpnRuntimeState> = JBoxVpnService.state
    val logs: StateFlow<List<String>> = KernelProcessManager.logs

    private var pollJob: Job? = null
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
                _ui.value = _ui.value.copy(profiles = profiles, prefs = prefs)
            }.onFailure {
                setMessage("初始化失败: ${it.message}")
            }
        }
    }

    fun setPendingPairLink(link: String?) {
        _ui.value = _ui.value.copy(pendingPairLink = link)
    }

    fun clearMessage() {
        _ui.value = _ui.value.copy(message = null)
    }

    private fun setMessage(msg: String) {
        _ui.value = _ui.value.copy(message = msg)
    }

    fun switchKernel(kernel: String) {
        viewModelScope.launch {
            runCatching {
                val updated = JBoxCoreBridge.updatePrefs(app, mapOf("kernel" to kernel))
                _ui.value = _ui.value.copy(prefs = updated)
                if (vpnState.value.status == VpnStatus.CONNECTED) {
                    JBoxVpnService.switchKernel(app, kernel)
                    setMessage("正在平滑切换到 $kernel 内核...")
                }
            }.onFailure {
                setMessage("切换内核失败: ${it.message}")
            }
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
                setMessage("已配对并同步「${prof.name}」（${prof.nodeCount} 个节点）")
                onSuccess()
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                setMessage("配对失败: ${it.message}")
            }
        }
    }

    fun importBackupUri(uri: Uri, customName: String = "") {
        viewModelScope.launch {
            _ui.value = _ui.value.copy(busy = true)
            runCatching {
                val raw = withContext(Dispatchers.IO) {
                    app.contentResolver.openInputStream(uri)?.bufferedReader()?.use { it.readText() }
                        ?: error("无法读取所选文件")
                }
                JBoxCoreBridge.importOfflineBackup(app, raw, customName)
            }.onSuccess { prof ->
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                setMessage("已离线导入「${prof.name}」（${prof.nodeCount} 个节点）")
            }.onFailure {
                _ui.value = _ui.value.copy(busy = false)
                setMessage("导入失败: ${it.message}")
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
                setMessage("同步成功：${prof.nodeCount} 个节点，${prof.groupCount} 个策略组")
            }.onFailure {
                refreshCoreState()
                _ui.value = _ui.value.copy(busy = false)
                setMessage("同步失败: ${it.message}")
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
            }.onFailure { setMessage("切换配置失败: ${it.message}") }
        }
    }

    fun deleteProfile(profileId: String) {
        viewModelScope.launch {
            runCatching {
                JBoxCoreBridge.deleteProfile(app, profileId)
                refreshCoreState()
            }.onFailure { setMessage("删除失败: ${it.message}") }
        }
    }

    fun saveAdvancedPrefs(directDns: String, proxyDns: String, mixedPort: Int) {
        viewModelScope.launch {
            runCatching {
                val updated = JBoxCoreBridge.updatePrefs(
                    app,
                    mapOf(
                        "directDns" to directDns.trim(),
                        "proxyDns" to proxyDns.trim(),
                        "mixedPort" to mixedPort
                    )
                )
                _ui.value = _ui.value.copy(prefs = updated)
                setMessage("设置已保存（重连后生效）")
            }.onFailure { setMessage("保存失败: ${it.message}") }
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
            }.onFailure { setMessage(it.message ?: "切换节点失败") }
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
                setMessage("测速失败: ${it.message}")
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
