package io.jbox.client.core

import android.app.job.JobParameters
import android.app.job.JobService
import android.os.Handler
import android.os.Looper

/**
 * Entry point invoked by the system when the periodic subscription refresh job is due.
 * The actual work lives in [SubscriptionRefreshScheduler.runRefresh].
 */
class SubscriptionRefreshJobService : JobService() {

    private val mainHandler = Handler(Looper.getMainLooper())

    /**
     * Called on the main thread. Returns `true` because the blocking sync runs on a worker thread
     * and [jobFinished] is reported afterwards; the system keeps the process alive until then.
     */
    override fun onStartJob(params: JobParameters): Boolean {
        if (params.jobId != SubscriptionRefreshScheduler.JOB_ID) return false
        val app = applicationContext
        Thread({
            SubscriptionRefreshScheduler.runRefresh(app)
            mainHandler.post { jobFinished(params, false) }
        }, "jbox-sub-refresh").start()
        return true
    }

    /** `true` asks the system to retry a job it had to stop (process killed, constraints lost). */
    override fun onStopJob(params: JobParameters): Boolean = true
}
