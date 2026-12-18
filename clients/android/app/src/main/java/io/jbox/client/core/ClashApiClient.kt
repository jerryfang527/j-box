package io.jbox.client.core

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import org.json.JSONObject
import java.net.URLEncoder
import java.util.concurrent.TimeUnit

/**
 * Lightweight Clash REST API client shared by both Sing-Box and Mihomo kernels.
 */
class ClashApiClient(
    private val controllerAddr: String,
    private val secret: String,
    /** Default speed-test target; overridable per call. */
    private val testUrl: String = AndroidSettings.DEFAULT_SPEEDTEST_URL,
    /** Default speed-test timeout (ms); overridable per call. */
    private val testTimeoutMs: Int = AndroidSettings.DEFAULT_SPEEDTEST_TIMEOUT_MS
) {
    private val http = OkHttpClient.Builder()
        .connectTimeout(3, TimeUnit.SECONDS)
        // A delay test may legitimately take up to testTimeoutMs; keep the socket read
        // timeout above it so we never cut the API call short before the kernel answers.
        .readTimeout((testTimeoutMs / 1000L + 6L).coerceAtLeast(10L), TimeUnit.SECONDS)
        .build()

    private val baseUrl: String
        get() = if (controllerAddr.startsWith("http")) controllerAddr.trimEnd('/')
        else "http://${controllerAddr.trimEnd('/')}"

    private fun reqBuilder(path: String): Request.Builder {
        val b = Request.Builder().url("$baseUrl$path")
        if (secret.isNotBlank()) {
            b.header("Authorization", "Bearer $secret")
        }
        return b
    }

    suspend fun fetchProxyGroups(): List<ProxyGroupInfo> = withContext(Dispatchers.IO) {
        val req = reqBuilder("/proxies").get().build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) error("Clash API /proxies HTTP ${resp.code}")
            val body = resp.body?.string() ?: "{}"
            val proxies = JSONObject(body).optJSONObject("proxies") ?: return@withContext emptyList()

            val nodeDelays = mutableMapOf<String, Int>()
            val keys = proxies.keys()
            val allEntries = mutableMapOf<String, JSONObject>()
            while (keys.hasNext()) {
                val name = keys.next()
                val obj = proxies.optJSONObject(name) ?: continue
                allEntries[name] = obj
                val hist = obj.optJSONArray("history")
                if (hist != null && hist.length() > 0) {
                    val last = hist.optJSONObject(hist.length() - 1)
                    val delay = last?.optInt("delay", 0) ?: 0
                    if (delay > 0) nodeDelays[name] = delay
                }
            }

            val groupTypes = setOf("Selector", "URLTest", "Fallback", "LoadBalance", "Relay")
            val groups = mutableListOf<ProxyGroupInfo>()
            for ((name, obj) in allEntries) {
                val type = obj.optString("type")
                if (type !in groupTypes) continue
                if (name == "GLOBAL" || name.startsWith("__AI_PROBE_")) continue
                val allArr = obj.optJSONArray("all") ?: continue
                val members = (0 until allArr.length()).map { allArr.optString(it) }.filter { it.isNotEmpty() }
                val groupDelays = members.associateWith { nodeDelays[it] ?: 0 }
                groups.add(
                    ProxyGroupInfo(
                        name = name,
                        type = type,
                        now = obj.optString("now"),
                        all = members,
                        delays = groupDelays
                    )
                )
            }
            groups.sortedBy { it.name }
        }
    }

    suspend fun selectProxy(groupName: String, nodeName: String) = withContext(Dispatchers.IO) {
        val encGroup = URLEncoder.encode(groupName, "UTF-8").replace("+", "%20")
        val payload = JSONObject().put("name", nodeName).toString()
            .toRequestBody("application/json; charset=utf-8".toMediaType())
        val req = reqBuilder("/proxies/$encGroup").put(payload).build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) error("切换节点失败 (HTTP ${resp.code})")
        }
    }

    /** Closes every active connection on the kernel (DELETE /connections). */
    suspend fun closeAllConnections() = withContext(Dispatchers.IO) {
        val req = reqBuilder("/connections").delete().build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) error("Clash API DELETE /connections HTTP ${resp.code}")
        }
    }

    suspend fun testNodeDelay(
        nodeName: String,
        testUrl: String = this.testUrl,
        timeoutMs: Int = this.testTimeoutMs
    ): Int = withContext(Dispatchers.IO) {
        val encNode = URLEncoder.encode(nodeName, "UTF-8").replace("+", "%20")
        val encUrl = URLEncoder.encode(testUrl, "UTF-8")
        val req = reqBuilder("/proxies/$encNode/delay?url=$encUrl&timeout=$timeoutMs").get().build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) return@withContext -1
            val body = resp.body?.string() ?: "{}"
            JSONObject(body).optInt("delay", -1)
        }
    }

    suspend fun testGroupDelay(
        groupName: String,
        testUrl: String = this.testUrl,
        timeoutMs: Int = this.testTimeoutMs
    ): Map<String, Int> = withContext(Dispatchers.IO) {
        val encGroup = URLEncoder.encode(groupName, "UTF-8").replace("+", "%20")
        val encUrl = URLEncoder.encode(testUrl, "UTF-8")
        val req = reqBuilder("/group/$encGroup/delay?url=$encUrl&timeout=$timeoutMs").get().build()
        http.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) return@withContext emptyMap()
            val body = resp.body?.string() ?: "{}"
            val obj = JSONObject(body)
            val result = mutableMapOf<String, Int>()
            val keys = obj.keys()
            while (keys.hasNext()) {
                val k = keys.next()
                result[k] = obj.optInt(k, -1)
            }
            result
        }
    }

    suspend fun fetchConnections(): Pair<TrafficSnapshot, List<ActiveConnectionInfo>> =
        withContext(Dispatchers.IO) {
            val req = reqBuilder("/connections").get().build()
            http.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) return@withContext TrafficSnapshot() to emptyList()
                val body = resp.body?.string() ?: "{}"
                val root = JSONObject(body)
                val totalUp = root.optLong("uploadTotal", 0L)
                val totalDown = root.optLong("downloadTotal", 0L)
                val arr = root.optJSONArray("connections")
                val list = mutableListOf<ActiveConnectionInfo>()
                if (arr != null) {
                    val cap = minOf(arr.length(), 100)
                    for (i in 0 until cap) {
                        val c = arr.optJSONObject(i) ?: continue
                        val meta = c.optJSONObject("metadata")
                        val host = meta?.optString("host").orEmpty().ifEmpty {
                            meta?.optString("destinationIP").orEmpty()
                        }
                        val port = meta?.optString("destinationPort").orEmpty()
                        val chains = c.optJSONArray("chains")
                        val chainStr = if (chains != null && chains.length() > 0) {
                            (0 until chains.length()).joinToString(" → ") { chains.optString(it) }
                        } else ""
                        list.add(
                            ActiveConnectionInfo(
                                id = c.optString("id"),
                                host = host,
                                port = port,
                                network = meta?.optString("network").orEmpty(),
                                rule = c.optString("rule"),
                                chain = chainStr,
                                upload = c.optLong("upload", 0L),
                                download = c.optLong("download", 0L)
                            )
                        )
                    }
                }
                TrafficSnapshot(totalUp = totalUp, totalDown = totalDown) to list
            }
        }
}
