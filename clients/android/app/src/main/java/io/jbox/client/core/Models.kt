package io.jbox.client.core

import androidx.compose.ui.graphics.Color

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

/** One subscription row of a standalone profile (airport import / pasted nodes). */
data class SubscriptionInfo(
    val id: String,
    val name: String,
    val url: String,
    val enabled: Boolean,
    val nodeCount: Int,
    val updatedAt: String,
    val upload: Long = 0L,
    val download: Long = 0L,
    val total: Long = 0L,
    val expire: Long = 0L
)

/** Outcome of one client-side subscription refresh (mirrors the Go `LocalRefreshReport` JSON). */
data class LocalRefreshResult(
    val updatedSubs: Int = 0,
    val failedSubs: Int = 0,
    val totalNodes: Int = 0,
    val refreshedNodes: Int = 0,
    val errors: Map<String, String> = emptyMap()
)

/** One streaming-unlock result of a node, as synced in the bundle's unlockSnapshots. */
data class NodeUnlockBadge(
    val platform: String,
    val status: String,   // "unlocked" | "restricted" | "blocked"
    val region: String = "",
    val checkedAt: String = ""
)

/** One device-local proxy chain: traffic for [landingTag] first goes through [frontTag]. */
data class ChainProxyRule(
    val id: String,
    val name: String,
    val frontTag: String,
    val landingTag: String,
    val enabled: Boolean
)

/** Unlock platforms shown as filter chips / badges, in display order. */
enum class UnlockPlatform(val id: String, val short: String, val displayName: String, val color: Color) {
    NETFLIX("netflix", "NF", "Netflix", Color(0xFFE50914)),
    CHATGPT("chatgpt", "GPT", "ChatGPT", Color(0xFF10A37F)),
    GEMINI("gemini", "GM", "Gemini", Color(0xFF4285F4)),
    CLAUDE("claude", "CL", "Claude", Color(0xFFD97757)),
    DISNEY("disney", "D+", "Disney+", Color(0xFF0E47BA)),
    YOUTUBE("youtube", "YT", "YouTube", Color(0xFFFF0000)),
    TIKTOK("tiktok", "TT", "TikTok", Color(0xFF00F2EA));

    companion object {
        private val byId = entries.associateBy { it.id }

        fun fromId(id: String): UnlockPlatform? = byId[id.trim().lowercase()]

        /** The best badge for [platform] on a node: unlocked > restricted > none. */
        fun best(badges: List<NodeUnlockBadge>, platform: UnlockPlatform): NodeUnlockBadge? =
            badges.filter { it.platform.equals(platform.id, ignoreCase = true) }
                .minByOrNull { if (it.status == "unlocked") 0 else 1 }
    }
}
