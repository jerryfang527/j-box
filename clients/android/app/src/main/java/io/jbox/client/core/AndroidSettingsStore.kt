package io.jbox.client.core

import android.content.Context
import org.json.JSONArray
import org.json.JSONObject

data class CustomRule(
    val id: String,
    val type: String,   // "domainSuffix" | "domain" | "domainKeyword" | "ipCidr" | "geosite" | "geoip" | "final"
    val value: String,
    val action: String, // "proxy" | "direct" | "reject"
    val isDefault: Boolean = false
)

data class AndroidSettings(
    val wifiPauseEnabled: Boolean = false,
    val pauseWifiSsids: List<String> = emptyList(),
    val perAppMode: String = PER_APP_ALLOW, // "allow" | "disallow"
    val selectedApps: Set<String> = emptySet(),
    val ipv6Enabled: Boolean = false,
    // Speed-test configuration (used by ClashApiClient + latency badge colours).
    val speedtestUrl: String = DEFAULT_SPEEDTEST_URL,
    val speedtestTimeoutMs: Int = DEFAULT_SPEEDTEST_TIMEOUT_MS,
    val latencyLowMs: Int = DEFAULT_LATENCY_LOW_MS,
    val latencyMedMs: Int = DEFAULT_LATENCY_MED_MS,
    val blockQuic: Boolean = true,
    val directBypassCore: Boolean = true,
    val googleCnRewrite: Boolean = true,
    val alwaysOnVpnDone: Boolean = false,
    val language: String = "zh-CN", // "en" | "zh-TW" | "zh-CN"
    val themeMode: String = "system", // "system" | "light" | "dark"
    val backgroundEnabled: Boolean = true,
    val customRules: List<CustomRule> = emptyList(),
    /** Background subscription refresh interval in hours; 0 = off. Must be one of [AUTO_REFRESH_CHOICES]. */
    val autoRefreshHours: Int = 0,
    /** Epoch millis of the last background refresh run (written by SubscriptionRefreshScheduler). */
    val lastAutoRefreshAt: Long = 0L,
    /** `ok:<nodeCount>` | `skip:<reason>` | `err:<message>` from the last background refresh run. */
    val lastAutoRefreshResult: String = "",
    /** Device-local proxy chains (front → landing), passed to the core at every config build. */
    val chainProxies: List<ChainProxyRule> = emptyList()
) {
    fun toKernelOptionsJson(): String {
        // Only structurally usable hops are sent; the core rejects the rest instead of
        // dropping them silently, so a bad rule surfaces as a build error rather than a silent no-op.
        val chains = JSONArray()
        for (c in chainProxies) {
            chains.put(
                JSONObject()
                    .put("id", c.id)
                    .put("name", c.name)
                    .put("frontTag", c.frontTag.trim())
                    .put("landingTag", c.landingTag.trim())
                    .put("enabled", c.enabled)
            )
        }
        val arr = JSONArray()
        for (r in customRules) {
            if (r.isDefault) continue
            arr.put(
                JSONObject()
                    .put("type", r.type)
                    .put("value", r.value)
                    .put("action", r.action)
            )
        }
        return JSONObject()
            .put("blockQuic", blockQuic)
            .put("googleCnRewrite", googleCnRewrite)
            .put("customRules", arr)
            .put("chainProxies", chains)
            .toString()
    }

    companion object {
        const val PER_APP_ALLOW = "allow"
        const val PER_APP_DISALLOW = "disallow"

        const val DEFAULT_SPEEDTEST_URL = "https://www.gstatic.com/generate_204"
        const val DEFAULT_SPEEDTEST_TIMEOUT_MS = 5000
        const val DEFAULT_LATENCY_LOW_MS = 200
        const val DEFAULT_LATENCY_MED_MS = 500

        /** Off / 6 h / 12 h / 24 h / 72 h. */
        val AUTO_REFRESH_CHOICES: List<Int> = listOf(0, 6, 12, 24, 72)

        /** Keep persisted values inside a sane range so a bad edit can never brick speed tests. */
        fun sanitizeSpeedtest(s: AndroidSettings): AndroidSettings {
            val low = s.latencyLowMs.coerceIn(50, 5000)
            val med = s.latencyMedMs.coerceIn(low + 50, 10000)
            return s.copy(
                speedtestUrl = s.speedtestUrl.trim().ifBlank { DEFAULT_SPEEDTEST_URL },
                speedtestTimeoutMs = s.speedtestTimeoutMs.coerceIn(1000, 30000),
                latencyLowMs = low,
                latencyMedMs = med
            )
        }

        val defaultChinaRules: List<CustomRule> = listOf(
            CustomRule("def-1", "domainSuffix", "googleapis.cn", "proxy", true),
            CustomRule("def-2", "domainSuffix", "google.cn", "proxy", true),
            CustomRule("def-3", "geosite", "cn", "direct", true),
            CustomRule("def-4", "geoip", "cn", "direct", true),
            CustomRule("def-5", "domainSuffix", "cn", "direct", true),
            CustomRule("def-6", "domainSuffix", "hk", "direct", true),
            CustomRule("def-7", "final", "其余流量", "proxy", true)
        )
    }
}

object AndroidSettingsStore {
    private const val PREF_NAME = "jbox_android_settings"
    private const val KEY_JSON = "settings_json"

    fun load(context: Context): AndroidSettings {
        val raw = context.applicationContext
            .getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE)
            .getString(KEY_JSON, null) ?: return AndroidSettings()
        return runCatching { AndroidSettings.sanitizeSpeedtest(fromJson(raw)) }
            .getOrDefault(AndroidSettings())
    }

    fun save(context: Context, settings: AndroidSettings) {
        context.applicationContext
            .getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_JSON, toJson(AndroidSettings.sanitizeSpeedtest(settings)))
            .apply()
    }

    private fun toJson(s: AndroidSettings): String {
        val rulesArr = JSONArray()
        for (r in s.customRules) {
            rulesArr.put(
                JSONObject()
                    .put("id", r.id)
                    .put("type", r.type)
                    .put("value", r.value)
                    .put("action", r.action)
            )
        }
        return JSONObject()
            .put("wifiPauseEnabled", s.wifiPauseEnabled)
            .put("pauseWifiSsids", JSONArray(s.pauseWifiSsids))
            .put("perAppMode", s.perAppMode)
            .put("selectedApps", JSONArray(s.selectedApps.toList()))
            .put("ipv6Enabled", s.ipv6Enabled)
            .put("speedtestUrl", s.speedtestUrl)
            .put("speedtestTimeoutMs", s.speedtestTimeoutMs)
            .put("latencyLowMs", s.latencyLowMs)
            .put("latencyMedMs", s.latencyMedMs)
            .put("blockQuic", s.blockQuic)
            .put("directBypassCore", s.directBypassCore)
            .put("googleCnRewrite", s.googleCnRewrite)
            .put("alwaysOnVpnDone", s.alwaysOnVpnDone)
            .put("language", s.language)
            .put("themeMode", s.themeMode)
            .put("backgroundEnabled", s.backgroundEnabled)
            .put("customRules", rulesArr)
            .put("autoRefreshHours", s.autoRefreshHours)
            .put("lastAutoRefreshAt", s.lastAutoRefreshAt)
            .put("lastAutoRefreshResult", s.lastAutoRefreshResult)
            .put("chainProxies", JSONArray().also { arr ->
                for (c in s.chainProxies) {
                    arr.put(
                        JSONObject()
                            .put("id", c.id)
                            .put("name", c.name)
                            .put("frontTag", c.frontTag)
                            .put("landingTag", c.landingTag)
                            .put("enabled", c.enabled)
                    )
                }
            })
            .toString()
    }

    private fun fromJson(raw: String): AndroidSettings {
        val o = JSONObject(raw)
        val ssids = mutableListOf<String>()
        o.optJSONArray("pauseWifiSsids")?.let { arr ->
            for (i in 0 until arr.length()) {
                val v = arr.optString(i).trim()
                if (v.isNotEmpty()) ssids.add(v)
            }
        }
        val apps = mutableSetOf<String>()
        o.optJSONArray("selectedApps")?.let { arr ->
            for (i in 0 until arr.length()) {
                val v = arr.optString(i).trim()
                if (v.isNotEmpty()) apps.add(v)
            }
        }
        val rules = mutableListOf<CustomRule>()
        o.optJSONArray("customRules")?.let { arr ->
            for (i in 0 until arr.length()) {
                val r = arr.optJSONObject(i) ?: continue
                rules.add(
                    CustomRule(
                        id = r.optString("id"),
                        type = r.optString("type"),
                        value = r.optString("value"),
                        action = r.optString("action")
                    )
                )
            }
        }
        val chains = mutableListOf<ChainProxyRule>()
        o.optJSONArray("chainProxies")?.let { arr ->
            for (i in 0 until arr.length()) {
                val c = arr.optJSONObject(i) ?: continue
                chains.add(
                    ChainProxyRule(
                        id = c.optString("id").ifBlank { java.util.UUID.randomUUID().toString() },
                        name = c.optString("name"),
                        frontTag = c.optString("frontTag"),
                        landingTag = c.optString("landingTag"),
                        enabled = c.optBoolean("enabled", true)
                    )
                )
            }
        }
        return AndroidSettings(
            wifiPauseEnabled = o.optBoolean("wifiPauseEnabled", false),
            pauseWifiSsids = ssids,
            perAppMode = o.optString("perAppMode", AndroidSettings.PER_APP_ALLOW),
            selectedApps = apps,
            ipv6Enabled = o.optBoolean("ipv6Enabled", false),
            speedtestUrl = o.optString(
                "speedtestUrl",
                AndroidSettings.DEFAULT_SPEEDTEST_URL
            ).ifBlank { AndroidSettings.DEFAULT_SPEEDTEST_URL },
            speedtestTimeoutMs = o.optInt(
                "speedtestTimeoutMs",
                AndroidSettings.DEFAULT_SPEEDTEST_TIMEOUT_MS
            ),
            latencyLowMs = o.optInt("latencyLowMs", AndroidSettings.DEFAULT_LATENCY_LOW_MS),
            latencyMedMs = o.optInt("latencyMedMs", AndroidSettings.DEFAULT_LATENCY_MED_MS),
            blockQuic = o.optBoolean("blockQuic", true),
            directBypassCore = o.optBoolean("directBypassCore", true),
            googleCnRewrite = o.optBoolean("googleCnRewrite", true),
            alwaysOnVpnDone = o.optBoolean("alwaysOnVpnDone", false),
            language = o.optString("language", "zh-CN"),
            themeMode = o.optString("themeMode", "system"),
            backgroundEnabled = o.optBoolean("backgroundEnabled", true),
            customRules = rules,
            autoRefreshHours = o.optInt("autoRefreshHours", 0)
                .takeIf { it in AndroidSettings.AUTO_REFRESH_CHOICES } ?: 0,
            lastAutoRefreshAt = o.optLong("lastAutoRefreshAt", 0L),
            lastAutoRefreshResult = o.optString("lastAutoRefreshResult", ""),
            chainProxies = chains
        )
    }
}
