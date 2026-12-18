package io.jbox.client.core

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.net.Uri
import android.os.Build
import android.provider.Settings
import io.jbox.client.ui.theme.JBoxStrings
import androidx.core.content.FileProvider
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import okhttp3.OkHttpClient
import okhttp3.Request
import org.json.JSONArray
import java.io.File
import java.io.FileOutputStream
import java.net.InetAddress
import java.net.InetSocketAddress
import java.net.Proxy
import java.util.concurrent.TimeUnit

data class RouteTraceResult(
    // Text fields are rendered verbatim; empty badge means "not queried yet" (the screen fills in
    // the localized placeholder so a language switch never shows stale-language defaults).
    val statusBadge: String = "",
    val step1Access: String = "—",
    val step2Dns: String = "—",
    val step3Inbound: String = "—",
    val step4Rule: String = "—",
    val step5Outbound: String = ""
)

object RouteDiagnostics {

    fun evaluateRuleRoute(
        rawTarget: String,
        settings: AndroidSettings,
        prefs: ClientPrefs,
        strings: JBoxStrings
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
                "ipCidr", "ip_cidr" -> ipInCidr(host, rule.value)
                else -> false
            }
            if (matched) {
                val outLabel = when (rule.action) {
                    "direct" -> strings.outDirect
                    "reject" -> strings.outReject
                    else -> strings.outProxy
                }
                val dnsLabel = if (rule.action == "direct") {
                    prefs.directDns.ifBlank { strings.routeDnsDirectDefault }
                } else {
                    prefs.proxyDns.ifBlank { strings.routeDnsProxyDefault }
                }
                return RouteTraceResult(
                    statusBadge = outLabel,
                    step1Access = host,
                    step2Dns = dnsLabel,
                    step3Inbound = if (rule.action == "direct" && settings.directBypassCore) strings.inboundDirectBypass else strings.inboundTunMixed,
                    step4Rule = strings.ruleCustom(rule.type, rule.value),
                    step5Outbound = outLabel
                )
            }
        }

        // 2. Check Google CN rewrite
        if (settings.googleCnRewrite && (host.endsWith("googleapis.cn") || host.endsWith("google.cn"))) {
            return RouteTraceResult(
                statusBadge = strings.outProxy,
                step1Access = host,
                step2Dns = prefs.proxyDns.ifBlank { strings.routeDnsProxyDefault },
                step3Inbound = strings.inboundTunKernel(prefs.kernel),
                step4Rule = strings.ruleGoogleCn,
                step5Outbound = strings.outProxy
            )
        }

        // 3. Heuristic CN suffix match
        val isCn = host.endsWith(".cn") || host.endsWith(".qq.com") || host.endsWith(".baidu.com") ||
            host.endsWith(".taobao.com") || host.endsWith(".jd.com") || host.endsWith(".bilibili.com") ||
            host.endsWith(".163.com") || host.endsWith(".aliyun.com") || host.endsWith(".weixin.qq.com")
        return if (isCn) {
            RouteTraceResult(
                statusBadge = strings.outDirect,
                step1Access = host,
                step2Dns = prefs.directDns.ifBlank { strings.routeDnsDirectDefault },
                step3Inbound = if (settings.directBypassCore) strings.inboundDirectBypass else strings.inboundTunKernel(prefs.kernel),
                step4Rule = "geosite:cn / domainSuffix:cn",
                step5Outbound = strings.outDirect
            )
        } else {
            RouteTraceResult(
                statusBadge = strings.outProxy,
                step1Access = host,
                step2Dns = prefs.proxyDns.ifBlank { strings.routeDnsProxyDefault },
                step3Inbound = strings.inboundTunKernel(prefs.kernel),
                step4Rule = strings.ruleFinal,
                step5Outbound = strings.outProxy
            )
        }
    }

    suspend fun probeRealRoute(
        rawTarget: String,
        method: String,
        mixedPort: Int,
        controllerAddr: String,
        controllerSecret: String,
        connected: Boolean,
        strings: JBoxStrings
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
            strings.probeFailed(elapsed, e.message?.take(60).orEmpty())
        }

        var matchedRule = if (connected) strings.realRuleHandled else strings.realRuleNotConnected
        var matchedChain = if (connected) strings.realChainLocal(mixedPort) else strings.realChainDirect
        if (connected) {
            runCatching {
                val (_, conns) = ClashApiClient(controllerAddr, controllerSecret).fetchConnections()
                val hit = conns.firstOrNull { it.host.equals(host, ignoreCase = true) || it.host.contains(host, true) }
                if (hit != null) {
                    matchedRule = hit.rule.ifBlank { strings.realRuleKernelMatch }
                    matchedChain = hit.chain.ifBlank { matchedChain }
                }
            }
        }

        RouteTraceResult(
            statusBadge = if (outcome.startsWith("HTTP")) strings.badgeDone else strings.badgeFailed,
            step1Access = "$method $url",
            step2Dns = if (connected) strings.dnsViaKernel else strings.dnsSystem,
            step3Inbound = if (connected) "127.0.0.1:$mixedPort" else strings.inboundPhysical,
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

    /**
     * Reports whether [ip] (IPv4 or IPv6) falls within the CIDR range [cidr]
     * (e.g. "192.168.1.0/24" or "2001:db8::/32"). Uses standard [InetAddress]
     * byte-array bit masking; both addresses must share the same address family.
     * Non-IP input (a hostname) never resolves over DNS and simply returns false.
     */
    private fun ipInCidr(ip: String, cidr: String): Boolean {
        val slash = cidr.indexOf('/')
        val baseLiteral = if (slash >= 0) cidr.substring(0, slash).trim() else cidr.trim()
        if (!isIpLiteral(ip) || !isIpLiteral(baseLiteral)) return false
        return runCatching {
            val base = InetAddress.getByName(baseLiteral)
            val prefix = if (slash >= 0) cidr.substring(slash + 1).trim().toInt() else base.address.size * 8
            val target = InetAddress.getByName(ip)
            if (base.address.size != target.address.size) return false
            val baseBytes = base.address
            val targetBytes = target.address
            var i = 0
            var remaining = prefix
            while (remaining >= 8) {
                if (baseBytes[i] != targetBytes[i]) return false
                i++
                remaining -= 8
            }
            if (remaining > 0) {
                val mask = (0xFF shl (8 - remaining)) and 0xFF
                if ((baseBytes[i].toInt() and mask) != (targetBytes[i].toInt() and mask)) return false
            }
            true
        }.getOrDefault(false)
    }

    /** Cheap IP-literal check (no DNS): dotted-quad IPv4 or ':'-containing IPv6. */
    private fun isIpLiteral(s: String): Boolean {
        if (s.isEmpty()) return false
        if (s.none { it == ':' } && s.count { it == '.' } == 3) {
            val parts = s.split(".")
            return parts.size == 4 && parts.all { p ->
                p.isNotEmpty() && p.all(Char::isDigit) && p.toInt() in 0..255
            }
        }
        return s.contains(':') && s.all {
            it.isDigit() || it in 'a'..'f' || it in 'A'..'F' || it == ':' || it == '.'
        }
    }
}

data class UpdateInfo(
    val hasUpdate: Boolean,
    val latestTag: String = "",
    val latestVersion: String = "",
    val message: String = "",
    val releaseUrl: String = "",
    val apkUrl: String = "",
    val apkName: String = "",
    val apkSizeBytes: Long = 0L,
    val releaseNotes: String = ""
)

object UpdateChecker {
    private fun isNewerVersion(latest: String, current: String): Boolean {
        val lParts = latest.split(".").mapNotNull { it.filter(Char::isDigit).toIntOrNull() }
        val cParts = current.split(".").mapNotNull { it.filter(Char::isDigit).toIntOrNull() }
        val maxLen = maxOf(lParts.size, cParts.size)
        for (i in 0 until maxLen) {
            val l = lParts.getOrElse(i) { 0 }
            val c = cParts.getOrElse(i) { 0 }
            if (l != c) return l > c
        }
        return false
    }

    /** proxyPort > 0 → route this app's own traffic through the running kernel's HTTP proxy. */
    private fun buildClient(proxyPort: Int, readTimeoutSec: Long): OkHttpClient {
        val builder = OkHttpClient.Builder()
            .connectTimeout(8, TimeUnit.SECONDS)
            .readTimeout(readTimeoutSec, TimeUnit.SECONDS)
            .followRedirects(true)
            .followSslRedirects(true)
        if (proxyPort > 0) {
            builder.proxy(Proxy(Proxy.Type.HTTP, InetSocketAddress("127.0.0.1", proxyPort)))
        }
        return builder.build()
    }

    /**
     * Check GitHub releases for a newer Android build.
     *
     * While the VPN is running this app is excluded from the TUN (anti-loop rule), so a
     * direct request to GitHub usually fails in mainland China. When [proxyPort] > 0 the
     * request is sent through the kernel's local HTTP proxy, falling back to direct on
     * any failure (and the other way round when only the direct path is available).
     */
    suspend fun checkLatestAndroidRelease(
        currentVersion: String,
        proxyPort: Int = 0,
        language: String = "zh-CN"
    ): UpdateInfo =
        withContext(Dispatchers.IO) {
            val s = JBoxStrings.of(language)
            // Never throws: a failure is reported through UpdateInfo.message, as before.
            val order = if (proxyPort > 0) listOf(proxyPort, 0) else listOf(0)
            var lastMessage = ""
            for (port in order) {
                val info = fetchLatestAndroidRelease(currentVersion, port, language)
                if (!info.message.startsWith(s.updateCheckFailedPrefix)) return@withContext info
                lastMessage = info.message
            }
            UpdateInfo(hasUpdate = false, message = lastMessage)
        }

    /** Never throws; transport/HTTP failures come back as UpdateInfo(hasUpdate=false, message="检查更新失败: …"). */
    private fun fetchLatestAndroidRelease(
        currentVersion: String,
        proxyPort: Int,
        language: String
    ): UpdateInfo {
        // Resolved here so it is also in scope for the getOrElse handler below.
        val s = JBoxStrings.of(language)
        return runCatching {
            val client = buildClient(proxyPort, readTimeoutSec = 10)
            val req = Request.Builder()
                .url("https://api.github.com/repos/jerryfang527/j-box/releases?per_page=10")
                .header("Accept", "application/vnd.github+json")
                .build()
            client.newCall(req).execute().use { resp ->
                if (!resp.isSuccessful) error("HTTP ${resp.code}")
                val arr = JSONArray(resp.body?.string() ?: "[]")
                var fallback = UpdateInfo(hasUpdate = false, message = s.upToDate)
                for (i in 0 until arr.length()) {
                    val rel = arr.optJSONObject(i) ?: continue
                    val tag = rel.optString("tag_name")
                    if (!tag.startsWith("android-v")) continue
                    val latest = tag.removePrefix("android-v")
                    val htmlUrl = rel.optString("html_url")
                    val body = rel.optString("body").trim()
                    var apkUrl = ""
                    var apkName = ""
                    var apkSize = 0L
                    val assets = rel.optJSONArray("assets")
                    if (assets != null) {
                        for (j in 0 until assets.length()) {
                            val asset = assets.optJSONObject(j) ?: continue
                            val name = asset.optString("name")
                            if (name.endsWith(".apk", ignoreCase = true)) {
                                apkUrl = asset.optString("browser_download_url")
                                apkName = name
                                apkSize = asset.optLong("size", 0L)
                                break
                            }
                        }
                    }
                    return if (!isNewerVersion(latest, currentVersion)) {
                        UpdateInfo(
                            hasUpdate = false,
                            latestTag = tag,
                            latestVersion = latest,
                            message = s.upToDateVersion(currentVersion)
                        )
                    } else {
                        UpdateInfo(
                            hasUpdate = true,
                            latestTag = tag,
                            latestVersion = latest,
                            message = s.updateFoundMessage(tag, currentVersion),
                            releaseUrl = htmlUrl,
                            apkUrl = apkUrl,
                            apkName = apkName.ifBlank { "jbox-$tag.apk" },
                            apkSizeBytes = apkSize,
                            releaseNotes = body
                        )
                    }
                }
                fallback
            }
        }.getOrElse {
            UpdateInfo(hasUpdate = false, message = s.updateCheckFailed(it.message?.take(40).orEmpty()))
        }
    }

    suspend fun downloadApk(
        context: Context,
        apkUrl: String,
        fileName: String,
        proxyPort: Int = 0,
        onProgress: (Int) -> Unit
    ): File = withContext(Dispatchers.IO) {
        val dir = File(context.cacheDir, "updates").apply { mkdirs() }
        val outFile = File(dir, fileName.ifBlank { "jbox-update.apk" })
        val download: (Int) -> File = { port ->
            downloadApkWith(buildClient(port, readTimeoutSec = 60), apkUrl, outFile, onProgress)
        }
        runCatching { download(proxyPort) }
            .recoverCatching { proxiedError ->
                if (proxyPort <= 0) throw proxiedError
                // Proxy path broke mid-way: drop the partial file and retry directly.
                runCatching { outFile.delete() }
                download(0)
            }
            .getOrThrow()
    }

    private fun downloadApkWith(
        client: OkHttpClient,
        apkUrl: String,
        outFile: File,
        onProgress: (Int) -> Unit
    ): File {
        val req = Request.Builder().url(apkUrl).build()
        client.newCall(req).execute().use { resp ->
            if (!resp.isSuccessful) error("下载失败 (HTTP ${resp.code})")
            val body = resp.body ?: error("响应内容为空")
            val total = body.contentLength()
            body.byteStream().use { input ->
                FileOutputStream(outFile).use { output ->
                    val buf = ByteArray(16 * 1024)
                    var readTotal = 0L
                    var lastPct = -1
                    while (true) {
                        val n = input.read(buf)
                        if (n <= 0) break
                        output.write(buf, 0, n)
                        readTotal += n
                        if (total > 0) {
                            val pct = ((readTotal * 100) / total).toInt().coerceIn(0, 100)
                            if (pct != lastPct) {
                                lastPct = pct
                                onProgress(pct)
                            }
                        }
                    }
                }
            }
        }
        onProgress(100)
        return outFile
    }

    /**
     * Install the downloaded APK.
     *
     * Preferred: a [PackageInstaller.Session] committed with an explicit PendingIntent to
     * [UpdateInstallReceiver], which gives the user real install receipts (success / concrete
     * failure reason). Any exception on that path (OEM-restricted installer, missing session
     * support, signature of the session API misbehaving) falls back to the legacy
     * FileProvider + ACTION_VIEW hand-off so installation never regresses.
     */
    fun installApk(context: Context, apkFile: File): Boolean {
        if (!context.packageManager.canRequestPackageInstalls()) {
            val intent = Intent(
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                Uri.parse("package:${context.packageName}")
            ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            runCatching { context.startActivity(intent) }
            return false
        }
        if (installViaPackageInstaller(context, apkFile)) return true
        return installViaFileProvider(context, apkFile)
    }

    /**
     * True when the session was created and committed. The actual result arrives later as a
     * broadcast to [UpdateInstallReceiver]; a `false` here means the caller must use the
     * FileProvider fallback.
     */
    private fun installViaPackageInstaller(context: Context, apkFile: File): Boolean = runCatching {
        if (!apkFile.exists() || apkFile.length() <= 0L) error("安装包不存在或为空")
        val installer = context.packageManager.packageInstaller
        val params = PackageInstaller.SessionParams(
            PackageInstaller.SessionParams.MODE_FULL_INSTALL
        ).apply {
            setAppPackageName(context.packageName)
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                setRequireUserAction(PackageInstaller.SessionParams.USER_ACTION_REQUIRED)
            }
        }
        val sessionId = installer.createSession(params)
        installer.openSession(sessionId).use { session ->
            apkFile.inputStream().use { input ->
                session.openWrite(APK_WRITE_NAME, 0L, apkFile.length()).use { out ->
                    input.copyTo(out, 64 * 1024)
                    session.fsync(out)
                }
            }
            val callback = Intent(context, UpdateInstallReceiver::class.java)
                .setAction(UpdateInstallReceiver.ACTION_INSTALL_STATUS)
            // Android 12+ needs a MUTABLE PendingIntent so the system can fill in the result
            // extras; below S the extra is delivered through the legacy path.
            val flags = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_MUTABLE
            } else {
                PendingIntent.FLAG_UPDATE_CURRENT
            }
            val pending = PendingIntent.getBroadcast(context, sessionId, callback, flags)
            session.commit(pending.intentSender)
        }
        true
    }.getOrDefault(false)

    /** Legacy path: hand the APK to the system package installer via FileProvider. */
    private fun installViaFileProvider(context: Context, apkFile: File): Boolean {
        return try {
            val uri = FileProvider.getUriForFile(
                context,
                "${context.packageName}.fileprovider",
                apkFile
            )
            val intent = Intent(Intent.ACTION_VIEW).apply {
                setDataAndType(uri, "application/vnd.android.package-archive")
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
            }
            context.startActivity(intent)
            true
        } catch (t: Throwable) {
            false
        }
    }

    private const val APK_WRITE_NAME = "jbox-update.apk"
}
