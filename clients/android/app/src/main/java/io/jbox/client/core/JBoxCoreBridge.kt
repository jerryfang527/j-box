package io.jbox.client.core

import android.content.Context
import android.os.Build
import io.jbox.client.BuildConfig
import io.jbox.client.vpn.KernelProcessManager
import jboxmobile.Core
import jboxmobile.Jboxmobile
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import java.io.File

/**
 * Thread-safe singleton bridge over gomobile-compiled jboxmobile.Core.
 * Also extracts bundled offline .srs / .mrs rulesets from APK assets on first launch.
 */
object JBoxCoreBridge {
    @Volatile
    private var core: Core? = null
    private val lock = Any()

    fun ensureInitialized(context: Context): Core {
        core?.let { return it }
        synchronized(lock) {
            core?.let { return it }
            val appCtx = context.applicationContext
            val dataDir = File(appCtx.filesDir, "jbox_data").apply { mkdirs() }
            val rulesetDir = File(appCtx.filesDir, "rulesets").apply { mkdirs() }
            extractRulesetsIfNeeded(appCtx, rulesetDir)
            val created = Jboxmobile.newCore(dataDir.absolutePath, rulesetDir.absolutePath)
            core = created
            return created
        }
    }

    private fun extractRulesetsIfNeeded(context: Context, targetDir: File) {
        val assetFiles = runCatching { context.assets.list("rulesets") }.getOrNull() ?: return
        for (name in assetFiles) {
            val outFile = File(targetDir, name)
            if (outFile.exists() && outFile.length() > 0) continue
            runCatching {
                context.assets.open("rulesets/$name").use { input ->
                    outFile.outputStream().use { output -> input.copyTo(output) }
                }
            }
        }
    }

    suspend fun listProfiles(context: Context): List<ProfileSummary> = withContext(Dispatchers.IO) {
        val raw = ensureInitialized(context).listProfilesJSON()
        parseProfileList(raw)
    }

    suspend fun getPrefs(context: Context): ClientPrefs = withContext(Dispatchers.IO) {
        val raw = ensureInitialized(context).getPrefsJSON()
        parsePrefs(raw)
    }

    suspend fun updatePrefs(context: Context, patch: Map<String, Any?>): ClientPrefs = withContext(Dispatchers.IO) {
        val obj = JSONObject()
        for ((k, v) in patch) {
            when (v) {
                is List<*> -> obj.put(k, JSONArray(v))
                null -> obj.put(k, JSONObject.NULL)
                else -> obj.put(k, v)
            }
        }
        val raw = ensureInitialized(context).updatePrefsJSON(obj.toString())
        parsePrefs(raw)
    }

    suspend fun pair(context: Context, serverLink: String, pairingCode: String): ProfileSummary =
        withContext(Dispatchers.IO) {
            val deviceName = "${Build.MANUFACTURER} ${Build.MODEL}".trim().ifEmpty { "Android" }
            val raw = ensureInitialized(context).pair(
                serverLink.trim(),
                pairingCode.trim(),
                deviceName,
                BuildConfig.VERSION_NAME
            )
            parseProfile(JSONObject(raw))
        }

    suspend fun importOfflineBackup(context: Context, rawJson: String, name: String): ProfileSummary =
        withContext(Dispatchers.IO) {
            val raw = ensureInitialized(context).importOfflineBackup(rawJson, name.trim())
            parseProfile(JSONObject(raw))
        }

    suspend fun syncProfile(context: Context, profileId: String): ProfileSummary =
        withContext(Dispatchers.IO) {
            val raw = ensureInitialized(context).syncProfile(profileId)
            parseProfile(JSONObject(raw))
        }

    /**
     * Imports an airport subscription URL as a standalone profile (no router pairing).
     * `proxyUrl` (e.g. `http://127.0.0.1:<mixedPort>` while the VPN runs) routes the
     * download through the local proxy so blocked subscriptions still fetch; "" = direct.
     */
    suspend fun importSubscriptionUrl(
        context: Context,
        name: String,
        rawUrl: String,
        proxyUrl: String = ""
    ): ProfileSummary = withContext(Dispatchers.IO) {
        val raw = ensureInitialized(context).importSubscriptionURL(name, rawUrl, proxyUrl)
        parseProfile(JSONObject(raw))
    }

    /** Parses pasted node share links / Base64 / Clash YAML into a standalone profile. */
    suspend fun importRawNodes(context: Context, name: String, rawContent: String): ProfileSummary =
        withContext(Dispatchers.IO) {
            val raw = ensureInitialized(context).importRawNodes(name, rawContent)
            parseProfile(JSONObject(raw))
        }

    /** Subscription rows (nodes, quota, expiry) of one profile; "[]" when it has no subs. */
    suspend fun listSubscriptions(context: Context, profileId: String): List<SubscriptionInfo> =
        withContext(Dispatchers.IO) {
            val raw = ensureInitialized(context).listSubscriptionsJSON(profileId)
            val arr = JSONArray(raw)
            (0 until arr.length()).map { i ->
                val o = arr.getJSONObject(i)
                SubscriptionInfo(
                    id = o.optString("id"),
                    name = o.optString("name"),
                    url = o.optString("url"),
                    enabled = o.optBoolean("enabled"),
                    nodeCount = o.optInt("nodeCount", 0),
                    updatedAt = o.optString("updatedAt"),
                    upload = o.optLong("upload", 0L),
                    download = o.optLong("download", 0L),
                    total = o.optLong("total", 0L),
                    expire = o.optLong("expire", 0L)
                )
            }
        }

    /** Enables / disables one subscription (gates client-side refreshes). */
    suspend fun toggleSubscription(
        context: Context,
        profileId: String,
        subId: String,
        enabled: Boolean
    ) = withContext(Dispatchers.IO) {
        ensureInitialized(context).toggleSubscription(profileId, subId, enabled)
    }

    /**
     * Re-pulls the profile's enabled subscriptions on-device and persists nodes/quota/expiry.
     * `subId` "" refreshes everything refreshable; `proxyUrl` routes fetches through the
     * running kernel's local proxy when set.
     */
    suspend fun refreshLocalSubscriptions(
        context: Context,
        profileId: String,
        subId: String = "",
        proxyUrl: String = ""
    ): LocalRefreshResult = withContext(Dispatchers.IO) {
        val raw = ensureInitialized(context).refreshLocalSubscriptions(profileId, subId, proxyUrl)
        val o = JSONObject(raw)
        val errors = LinkedHashMap<String, String>()
        o.optJSONObject("errors")?.let { eo ->
            val keys = eo.keys()
            while (keys.hasNext()) {
                val k = keys.next()
                errors[k] = eo.optString(k)
            }
        }
        LocalRefreshResult(
            updatedSubs = o.optInt("updatedSubs", 0),
            failedSubs = o.optInt("failedSubs", 0),
            totalNodes = o.optInt("totalNodes", 0),
            refreshedNodes = o.optInt("refreshedNodes", 0),
            errors = errors
        )
    }

    /**
     * Unlock snapshot map (node name → badges) of [profileId], or of the active profile when
     * empty. Empty when the profile has none; failures resolve to an empty map (badges are
     * informational and must never block the node list).
     */
    suspend fun loadUnlockSnapshots(context: Context, profileId: String = ""): Map<String, List<NodeUnlockBadge>> =
        withContext(Dispatchers.IO) {
            runCatching {
                val o = JSONObject(ensureInitialized(context).getUnlockSnapshotsJSON(profileId))
                val out = LinkedHashMap<String, List<NodeUnlockBadge>>()
                for (nodeTag in o.keys()) {
                    val arr = o.optJSONArray(nodeTag) ?: continue
                    val badges = (0 until arr.length()).mapNotNull { i ->
                        val b = arr.optJSONObject(i) ?: return@mapNotNull null
                        NodeUnlockBadge(
                            platform = b.optString("platform"),
                            status = b.optString("status"),
                            region = b.optString("region").trim(),
                            checkedAt = b.optString("checkedAt")
                        )
                    }.filter { it.platform.isNotBlank() && it.status.isNotBlank() }
                    if (badges.isNotEmpty()) out[nodeTag] = badges
                }
                out
            }.getOrDefault(emptyMap())
        }

    suspend fun selectProfile(context: Context, profileId: String) = withContext(Dispatchers.IO) {
        ensureInitialized(context).selectProfile(profileId)
    }

    suspend fun deleteProfile(context: Context, profileId: String) = withContext(Dispatchers.IO) {
        ensureInitialized(context).deleteProfile(profileId)
    }

    suspend fun buildRuntimeConfig(
        context: Context,
        kernel: String,
        androidSettings: AndroidSettings = AndroidSettingsStore.load(context)
    ): RuntimeConfigResult =
        withContext(Dispatchers.IO) {
            val workDir = File(context.applicationContext.filesDir, "runtime").apply { mkdirs() }
            val raw = ensureInitialized(context).buildRuntimeConfigWithOptions(
                kernel,
                workDir.absolutePath,
                androidSettings.toKernelOptionsJson()
            )
            val o = JSONObject(raw)
            RuntimeConfigResult(
                configPath = o.getString("configPath"),
                kernel = o.getString("kernel"),
                mixedPort = o.optInt("mixedPort", 7890),
                controllerAddr = o.optString("controllerAddr", "127.0.0.1:19090"),
                controllerSecret = o.optString("controllerSecret", ""),
                profileId = o.optString("profileId", ""),
                profileName = o.optString("profileName", "")
            )
        }

    /**
     * Allocates fresh loopback ports (mixed inbound + controller API) and rewrites the
     * generated config to use them. Must run before every kernel start.
     */
    fun withDynamicPorts(cfg: RuntimeConfigResult, preferredApiPort: Int = 19090): RuntimeConfigResult {
        val preferredApi = RuntimePortPatcher.portOf(cfg.controllerAddr) ?: preferredApiPort
        val (mixed, api) = KernelProcessManager.allocatePortPair(cfg.mixedPort, preferredApi)
        val file = File(cfg.configPath)
        val controllerAddr = RuntimePortPatcher.buildControllerAddr(api)
        RuntimePortPatcher.apply(file, cfg.kernel, mixed, controllerAddr).getOrThrow()
        if (!RuntimePortPatcher.verify(file, cfg.kernel, mixed, controllerAddr)) {
            throw RuntimePortPatcher.PatchException("内核配置端口回读校验失败 (${file.name})")
        }
        return cfg.copy(mixedPort = mixed, controllerAddr = controllerAddr)
    }

    private fun parseProfileList(raw: String): List<ProfileSummary> {
        val arr = JSONArray(raw)
        return (0 until arr.length()).map { parseProfile(arr.getJSONObject(it)) }
    }

    private fun parseProfile(o: JSONObject): ProfileSummary = ProfileSummary(
        id = o.optString("id"),
        name = o.optString("name"),
        serverUrl = o.optString("serverUrl"),
        routerId = o.optString("routerId"),
        routerName = o.optString("routerName"),
        lastSyncAt = o.optString("lastSyncAt"),
        syncError = o.optString("syncError"),
        nodeCount = o.optInt("nodeCount", 0),
        groupCount = o.optInt("groupCount", 0),
        isOffline = o.optBoolean("isOffline", false),
        isActive = o.optBoolean("isActive", false)
    )

    private fun parsePrefs(raw: String): ClientPrefs {
        val o = JSONObject(raw)
        val ssids = mutableListOf<String>()
        o.optJSONArray("pauseWifiSsids")?.let { arr ->
            for (i in 0 until arr.length()) {
                val s = arr.optString(i).trim()
                if (s.isNotEmpty()) ssids.add(s)
            }
        }
        return ClientPrefs(
            activeProfileId = o.optString("activeProfileId", ""),
            kernel = o.optString("kernel", ClientPrefs.KERNEL_SING_BOX),
            mixedPort = o.optInt("mixedPort", 7890),
            controllerAddr = o.optString("controllerAddr", "127.0.0.1:19090"),
            controllerSecret = o.optString("controllerSecret", ""),
            directDns = o.optString("directDns", ""),
            proxyDns = o.optString("proxyDns", ""),
            pauseWifiSsids = ssids
        )
    }
}
