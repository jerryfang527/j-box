package io.jbox.client.core

import android.app.job.JobInfo
import android.app.job.JobScheduler
import android.content.ComponentName
import android.content.Context
import android.content.SharedPreferences
import io.jbox.client.vpn.JBoxVpnService
import io.jbox.client.vpn.VpnStatus
import kotlinx.coroutines.runBlocking

/**
 * Background subscription refresh, the Android counterpart of Open-Box `SubscriptionRefreshWorker`.
 *
 * Scheduling uses the platform [JobScheduler] (no third-party dependency): one persisted periodic
 * job that only runs while a network is available, so it survives a reboot and respects Doze.
 * `androidx.work` is deliberately not used — it is not in the offline Gradle cache.
 *
 * Lifecycle:
 *  - [sync] runs at every `MainActivity` start and re-enrols the job if the OS dropped it
 *    (force-stop, backup restore).
 *  - [apply] is called whenever `AndroidSettings.autoRefreshHours` changes: 0 cancels, anything
 *    else (re)schedules.
 *  - [SubscriptionRefreshJobService] executes [runRefresh] off the main thread when the job fires.
 */
object SubscriptionRefreshScheduler {

    /** Stable id so re-applying an interval always targets the same job. */
    const val JOB_ID = 4_711_001

    private const val MARKER_PREFS = "jbox_auto_refresh_job"
    private const val KEY_HOURS = "scheduled_hours"

    /**
     * Runs one refresh for the active profile and records the outcome in
     * `AndroidSettings.lastAutoRefreshAt` / `lastAutoRefreshResult`.
     *
     * Router profiles prefer [JBoxCoreBridge.syncProfile] (fresh config from the router); when
     * that fails (router unreachable) the profile's subscriptions are refreshed on-device
     * instead. Standalone airport / offline profiles skip the router step entirely. While the
     * VPN runs, local fetches go through the kernel's loopback proxy so blocked subscriptions
     * remain reachable.
     *
     * @return `ok:<nodeCount>` | `skip:no_profile` | `skip:offline` | `err:<message>`. Never throws.
     */
    fun runRefresh(context: Context): String {
        val app = context.applicationContext
        val result = try {
            val prefs = runBlocking { JBoxCoreBridge.getPrefs(app) }
            val profiles = runBlocking { JBoxCoreBridge.listProfiles(app) }
            val target = profiles.firstOrNull { it.id == prefs.activeProfileId }
            when {
                target == null -> "skip:no_profile"
                target.isOffline -> refreshLocal(app, target.id)
                else -> {
                    val synced = runCatching { runBlocking { JBoxCoreBridge.syncProfile(app, target.id) } }
                    if (synced.isSuccess) {
                        "ok:" + synced.getOrThrow().nodeCount
                    } else {
                        refreshLocal(app, target.id) // router unreachable: refresh locally
                    }
                }
            }
        } catch (e: Throwable) {
            "err:" + (e.message?.take(120) ?: e.javaClass.simpleName)
        }
        recordResult(app, result)
        return result
    }

    /**
     * Client-side refresh of [profileId]'s subscriptions (no router involved).
     * @return `ok:<totalNodes>` | `skip:offline` | `err:<message>`
     */
    private fun refreshLocal(app: Context, profileId: String): String {
        val proxy = localProxyUrl()
        return runCatching {
            runBlocking { JBoxCoreBridge.refreshLocalSubscriptions(app, profileId, "", proxy) }
        }.fold(
            onSuccess = { rep ->
                when {
                    rep.updatedSubs == 0 && rep.failedSubs == 0 -> "skip:offline"
                    rep.failedSubs > 0 && rep.updatedSubs == 0 ->
                        "err:" + (rep.errors.values.firstOrNull()?.take(120) ?: "refresh failed")
                    else -> "ok:" + rep.totalNodes
                }
            },
            onFailure = { e ->
                // Go sentinel for "no subscription with a URL" (pasted nodes only).
                if (e.message?.contains("no enabled subscription") == true) "skip:offline"
                else "err:" + (e.message?.take(120) ?: e.javaClass.simpleName)
            }
        )
    }

    /** Loopback proxy of the running kernel; empty while the VPN is not connected. */
    private fun localProxyUrl(): String {
        return if (JBoxVpnService.state.value.status == VpnStatus.CONNECTED &&
            JBoxVpnService.activeMixedPort > 0
        ) "http://127.0.0.1:${JBoxVpnService.activeMixedPort}" else ""
    }

    /** Merges the bookkeeping into whatever is on disk right now (the UI may have saved meanwhile). */
    private fun recordResult(app: Context, result: String) {
        runCatching {
            AndroidSettingsStore.save(
                app,
                AndroidSettingsStore.load(app).copy(
                    lastAutoRefreshAt = System.currentTimeMillis(),
                    lastAutoRefreshResult = result
                )
            )
        }
    }

    /** Reconciles the scheduled job with [hours]: 0 cancels, otherwise ensures a periodic job exists. */
    fun apply(context: Context, hours: Int) {
        val app = context.applicationContext
        val scheduler = app.getSystemService(Context.JOB_SCHEDULER_SERVICE) as? JobScheduler ?: return
        if (hours <= 0 || hours !in AndroidSettings.AUTO_REFRESH_CHOICES) {
            scheduler.cancel(JOB_ID)
            marker(app).edit().remove(KEY_HOURS).apply()
            return
        }
        // Idempotent: do not reset the period clock on every app start when nothing changed.
        val scheduled = marker(app).getInt(KEY_HOURS, -1)
        if (scheduled == hours && scheduler.getPendingJob(JOB_ID) != null) return

        val info = JobInfo.Builder(
            JOB_ID,
            ComponentName(app, SubscriptionRefreshJobService::class.java)
        )
            .setPeriodic(hours * 3_600_000L)
            // "When due and online": the system waits for any usable network (Wi-Fi or mobile).
            .setRequiredNetworkType(JobInfo.NETWORK_TYPE_ANY)
            // Persisted so the job is re-registered after a reboot (needs RECEIVE_BOOT_COMPLETED).
            .setPersisted(true)
            .build()
        if (scheduler.schedule(info) == JobScheduler.RESULT_SUCCESS) {
            marker(app).edit().putInt(KEY_HOURS, hours).apply()
        } else {
            marker(app).edit().remove(KEY_HOURS).apply()
        }
    }

    /** Call at app start: makes the scheduled job match the persisted `autoRefreshHours` again. */
    fun sync(context: Context) {
        apply(context, AndroidSettingsStore.load(context).autoRefreshHours)
    }

    private fun marker(app: Context): SharedPreferences =
        app.getSharedPreferences(MARKER_PREFS, Context.MODE_PRIVATE)
}
