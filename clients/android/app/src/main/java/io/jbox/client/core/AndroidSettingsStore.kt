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
    val blockQuic: Boolean = true,
    val directBypassCore: Boolean = true,
    val googleCnRewrite: Boolean = true,
    val alwaysOnVpnDone: Boolean = false,
    val language: String = "zh-CN", // "en" | "zh-TW" | "zh-CN"
    val themeMode: String = "system", // "system" | "light" | "dark"
    val backgroundEnabled: Boolean = true,
    val customRules: List<CustomRule> = emptyList()
) {
    fun toKernelOptionsJson(): String {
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
            .toString()
    }

    companion object {
        const val PER_APP_ALLOW = "allow"
        const val PER_APP_DISALLOW = "disallow"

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
        return runCatching { fromJson(raw) }.getOrDefault(AndroidSettings())
    }

    fun save(context: Context, settings: AndroidSettings) {
        context.applicationContext
            .getSharedPreferences(PREF_NAME, Context.MODE_PRIVATE)
            .edit()
            .putString(KEY_JSON, toJson(settings))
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
            .put("blockQuic", s.blockQuic)
            .put("directBypassCore", s.directBypassCore)
            .put("googleCnRewrite", s.googleCnRewrite)
            .put("alwaysOnVpnDone", s.alwaysOnVpnDone)
            .put("language", s.language)
            .put("themeMode", s.themeMode)
            .put("backgroundEnabled", s.backgroundEnabled)
            .put("customRules", rulesArr)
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
        return AndroidSettings(
            wifiPauseEnabled = o.optBoolean("wifiPauseEnabled", false),
            pauseWifiSsids = ssids,
            perAppMode = o.optString("perAppMode", AndroidSettings.PER_APP_ALLOW),
            selectedApps = apps,
            ipv6Enabled = o.optBoolean("ipv6Enabled", false),
            blockQuic = o.optBoolean("blockQuic", true),
            directBypassCore = o.optBoolean("directBypassCore", true),
            googleCnRewrite = o.optBoolean("googleCnRewrite", true),
            alwaysOnVpnDone = o.optBoolean("alwaysOnVpnDone", false),
            language = o.optString("language", "zh-CN"),
            themeMode = o.optString("themeMode", "system"),
            backgroundEnabled = o.optBoolean("backgroundEnabled", true),
            customRules = rules
        )
    }
}
