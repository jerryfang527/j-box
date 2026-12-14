package io.jbox.client.core

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONArray
import java.net.InetSocketAddress
import java.net.Proxy
import java.util.concurrent.TimeUnit

data class RouteTraceResult(
    val statusBadge: String = "等待查询...",
    val step1Access: String = "—",
    val step2Dns: String = "—",
    val step3Inbound: String = "—",
    val step4Rule: String = "—",
    val step5Outbound: String = "等待查询..."
)

object RouteDiagnostics {

    fun evaluateRuleRoute(
        rawTarget: String,
        settings: AndroidSettings,
        prefs: ClientPrefs
    ): RouteTraceResult {
        val host = extractHost(rawTarget)
        if (host.isBlank()) return RouteTraceResult()

        // 1. Check user custom rules first
        for (rule in settings.customRules) {
            val matched = when (rule.type) {
                "domain" -> host.equals(rule.value, ignoreCase = true)
                "domainSuffix" -> host.equals(rule.value, ignoreCase = true) ||
                    host.endsWith(".${rule.value}", ignoreCase = true)
                "domainKeyword" -> host.contains(rule.value, ignoreCase = true)
                else -> false
            }
            if (matched) {
                val outLabel = when (rule.action) {
                    "direct" -> "直连 (DIRECT)"
                    "reject" -> "拦截 (REJECT)"
                    else -> "代理 (PROXY)"
                }
                val dnsLabel = if (rule.action == "direct") {
                    prefs.directDns.ifBlank { "直连 DNS (223.5.5.5)" }
                } else {
                    prefs.proxyDns.ifBlank { "代理 DNS (TCP 1.1.1.1:53)" }
                }
                return RouteTraceResult(
                    statusBadge = outLabel,
                    step1Access = host,
                    step2Dns = dnsLabel,
                    step3Inbound = if (rule.action == "direct" && settings.directBypassCore) "直连不进内核" else "TUN / 混合入口",
                    step4Rule = "自定义 ${rule.type}:${rule.value}",
                    step5Outbound = outLabel
                )
            }
        }

        // 2. Check Google CN rewrite
        if (settings.googleCnRewrite && (host.endsWith("googleapis.cn") || host.endsWith("google.cn"))) {
            return RouteTraceResult(
                statusBadge = "代理 (PROXY)",
                step1Access = host,
                step2Dns = prefs.proxyDns.ifBlank { "代理 DNS (TCP 1.1.1.1:53)" },
                step3Inbound = "TUN → ${prefs.kernel}",
                step4Rule = "Google CN 域名规则",
                step5Outbound = "代理 (PROXY)"
            )
        }

        // 3. Heuristic CN suffix match
        val isCn = host.endsWith(".cn") || host.endsWith(".qq.com") || host.endsWith(".baidu.com") ||
            host.endsWith(".taobao.com") || host.endsWith(".jd.com") || host.endsWith(".bilibili.com") ||
            host.endsWith(".163.com") || host.endsWith(".aliyun.com") || host.endsWith(".weixin.qq.com")
        return if (isCn) {
            RouteTraceResult(
                statusBadge = "直连 (DIRECT)",
                step1Access = host,
                step2Dns = prefs.directDns.ifBlank { "直连 DNS (223.5.5.5)" },
                step3Inbound = if (settings.directBypassCore) "直连不进内核" else "TUN → ${prefs.kernel}",
                step4Rule = "geosite:cn / domainSuffix:cn",
                step5Outbound = "直连 (DIRECT)"
            )
        } else {
            RouteTraceResult(
                statusBadge = "代理 (PROXY)",
                step1Access = host,
                step2Dns = prefs.proxyDns.ifBlank { "代理 DNS (TCP 1.1.1.1:53)" },
                step3Inbound = "TUN → ${prefs.kernel}",
                step4Rule = "final (其余流量)",
                step5Outbound = "代理 (PROXY)"
            )
        }
    }

    suspend fun probeRealRoute(
        rawTarget: String,
        method: String,
        mixedPort: Int,
        controllerAddr: String,
        controllerSecret: String,
        connected: Boolean
    ): RouteTraceResult = withContext(Dispatchers.IO) {
        val host = extractHost(rawTarget)
        if (host.isBlank()) return@withContext RouteTraceResult()
        val url = if (rawTarget.startsWith("http://") || rawTarget.startsWith("https://")) {
            rawTarget.trim()
        } else {
            "https://$host"
        }

        val builder = OkHttpClient.Builder()
            .connectTimeout(6, TimeUnit.SECONDS)
            .readTimeout(6, TimeUnit.SECONDS)
            .followRedirects(false)
        if (connected) {
            builder.proxy(Proxy(Proxy.Type.HTTP, InetSocketAddress("127.0.0.1", mixedPort)))
        }
        val client = builder.build()

        val req = Request.Builder()
            .url(url)
            .method(if (method == "HEAD") "HEAD" else "GET", null)
            .header("User-Agent", "J-Box-Android/0.2.0")
            .build()

        val t0 = System.currentTimeMillis()
        val outcome = runCatching {
            client.newCall(req).execute().use { resp ->
                val elapsed = System.currentTimeMillis() - t0
                "HTTP ${resp.code} · ${elapsed} ms"
            }
        }.getOrElse { e ->
            val elapsed = System.currentTimeMillis() - t0
            "访问失败 (${elapsed} ms): ${e.message?.take(60)}"
        }

        var matchedRule = if (connected) "由内核处理" else "未连接 VPN（直连本机网络）"
        var matchedChain = if (connected) "本地代理 127.0.0.1:$mixedPort" else "本机直连"
        if (connected) {
            runCatching {
                val (_, conns) = ClashApiClient(controllerAddr, controllerSecret).fetchConnections()
                val hit = conns.firstOrNull { it.host.equals(host, ignoreCase = true) || it.host.contains(host, true) }
                if (hit != null) {
                    matchedRule = hit.rule.ifBlank { "内核规则匹配" }
                    matchedChain = hit.chain.ifBlank { matchedChain }
                }
            }
        }

        RouteTraceResult(
            statusBadge = if (outcome.startsWith("HTTP")) "已完成" else "失败",
            step1Access = "$method $url",
            step2Dns = if (connected) "经内核解析" else "系统 DNS",
            step3Inbound = if (connected) "127.0.0.1:$mixedPort" else "物理网卡直连",
            step4Rule = matchedRule,
            step5Outbound = "$matchedChain · $outcome"
        )
    }

    private fun extractHost(raw: String): String {
        val s = raw.trim()
            .removePrefix("https://")
            .removePrefix("http://")
            .substringBefore("/")
            .substringBefore(":")
            .trim()
        return s
    }
}

object UpdateChecker {
    suspend fun checkLatestAndroidRelease(currentVersion: String): Pair<Boolean, String> =
        withContext(Dispatchers.IO) {
            val client = OkHttpClient.Builder()
                .connectTimeout(6, TimeUnit.SECONDS)
                .readTimeout(6, TimeUnit.SECONDS)
                .build()
            val req = Request.Builder()
                .url("https://api.github.com/repos/jerryfang527/j-box/releases?per_page=10")
                .header("Accept", "application/vnd.github+json")
                .build()
            runCatching {
                client.newCall(req).execute().use { resp ->
                    if (!resp.isSuccessful) return@withContext false to "检查更新失败 (HTTP ${resp.code})"
                    val arr = JSONArray(resp.body?.string() ?: "[]")
                    for (i in 0 until arr.length()) {
                        val rel = arr.optJSONObject(i) ?: continue
                        val tag = rel.optString("tag_name")
                        if (!tag.startsWith("android-v")) continue
                        val latest = tag.removePrefix("android-v")
                        return@withContext if (latest == currentVersion) {
                            false to "当前是最新版本"
                        } else {
                            true to "发现新版本 $tag（当前 v$currentVersion）"
                        }
                    }
                    false to "当前是最新版本"
                }
            }.getOrElse {
                false to "检查更新失败: ${it.message?.take(40)}"
            }
        }
}
