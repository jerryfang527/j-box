package io.jbox.client.core

data class ProfileSummary(
    val id: String,
    val name: String,
    val serverUrl: String,
    val routerId: String,
    val routerName: String,
    val lastSyncAt: String,
    val syncError: String,
    val nodeCount: Int,
    val groupCount: Int,
    val isOffline: Boolean,
    val isActive: Boolean
)

data class ClientPrefs(
    val activeProfileId: String = "",
    val kernel: String = KERNEL_SING_BOX,
    val mixedPort: Int = 7890,
    val controllerAddr: String = "127.0.0.1:19090",
    val controllerSecret: String = "",
    val directDns: String = "",
    val proxyDns: String = "",
    val pauseWifiSsids: List<String> = emptyList()
) {
    companion object {
        const val KERNEL_SING_BOX = "sing-box"
        const val KERNEL_MIHOMO = "mihomo"
    }
}

data class RuntimeConfigResult(
    val configPath: String,
    val kernel: String,
    val mixedPort: Int,
    val controllerAddr: String,
    val controllerSecret: String,
    val profileId: String,
    val profileName: String
)

data class ProxyGroupInfo(
    val name: String,
    val type: String,
    val now: String,
    val all: List<String>,
    val delays: Map<String, Int> = emptyMap()
)

data class ActiveConnectionInfo(
    val id: String,
    val host: String,
    val port: String,
    val network: String,
    val rule: String,
    val chain: String,
    val upload: Long,
    val download: Long
)

data class TrafficSnapshot(
    val upBytesPerSec: Long = 0,
    val downBytesPerSec: Long = 0,
    val totalUp: Long = 0,
    val totalDown: Long = 0
)
