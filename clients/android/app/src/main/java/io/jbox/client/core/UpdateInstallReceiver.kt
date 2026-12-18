package io.jbox.client.core

import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.os.Build
import androidx.core.app.NotificationCompat
import io.jbox.client.MainActivity
import io.jbox.client.R
import io.jbox.client.ui.theme.JBoxStrings

/**
 * Receives the PackageInstaller session status for in-app APK updates.
 *
 * Wired by [UpdateChecker] through an explicit PendingIntent broadcast when the app installs a
 * downloaded APK via a PackageInstaller session:
 *
 *  - `STATUS_PENDING_USER_ACTION` → hand the installer's confirmation Intent to the user;
 *  - `STATUS_SUCCESS`             → post an "installed" receipt;
 *  - `STATUS_FAILURE*`            → post the concrete failure reason (blocked / invalid / …).
 *
 * Declared with `android:exported="false"` in the manifest: only the system installer answers
 * our own explicit PendingIntent, no third-party app can spoof an install result.
 */
class UpdateInstallReceiver : BroadcastReceiver() {

    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != ACTION_INSTALL_STATUS) return
        val strings = JBoxStrings.of(AndroidSettingsStore.load(context).language)
        val status = intent.getIntExtra(
            PackageInstaller.EXTRA_STATUS,
            PackageInstaller.STATUS_FAILURE
        )
        when (status) {
            PackageInstaller.STATUS_PENDING_USER_ACTION -> {
                val confirm = confirmIntent(intent)
                if (confirm == null) {
                    notify(context, strings.installTitle, strings.installNoConfirmUi)
                    return
                }
                runCatching {
                    context.startActivity(confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
                }.onFailure {
                    notify(context, strings.installTitle, strings.installOpenConfirmFailed(it.message.orEmpty()))
                }
            }

            PackageInstaller.STATUS_SUCCESS ->
                notify(context, strings.installSuccessTitle, strings.installSuccessText)

            else -> {
                val extra = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE).orEmpty()
                notify(context, strings.installFailedTitle, failureText(status, extra, strings))
            }
        }
    }

    /** The installer hands back the confirmation activity as EXTRA_INTENT. */
    private fun confirmIntent(intent: Intent): Intent? =
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
        } else {
            @Suppress("DEPRECATION")
            intent.getParcelableExtra(Intent.EXTRA_INTENT)
        }

    private fun failureText(status: Int, extra: String, strings: JBoxStrings): String {
        val base = when (status) {
            PackageInstaller.STATUS_FAILURE_ABORTED -> strings.installAborted
            PackageInstaller.STATUS_FAILURE_BLOCKED -> strings.installBlocked
            PackageInstaller.STATUS_FAILURE_CONFLICT -> strings.installConflict
            PackageInstaller.STATUS_FAILURE_INCOMPATIBLE -> strings.installIncompatible
            PackageInstaller.STATUS_FAILURE_INVALID -> strings.installInvalid
            PackageInstaller.STATUS_FAILURE_STORAGE -> strings.installStorage
            else -> strings.installFailedCode(status)
        }
        return if (extra.isBlank()) base else "$base：${extra.take(120)}"
    }

    private fun notify(context: Context, title: String, text: String) {
        val strings = JBoxStrings.of(AndroidSettingsStore.load(context).language)
        runCatching {
            val nm = context.getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                nm.createNotificationChannel(
                    NotificationChannel(
                        CHANNEL_ID,
                        strings.notifChannelUpdate,
                        NotificationManager.IMPORTANCE_DEFAULT
                    )
                )
            }
            val open = PendingIntent.getActivity(
                context,
                0,
                Intent(context, MainActivity::class.java),
                PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
            )
            val notification = NotificationCompat.Builder(context, CHANNEL_ID)
                .setSmallIcon(R.drawable.ic_jbox_tile)
                .setContentTitle(title)
                .setContentText(text)
                .setStyle(NotificationCompat.BigTextStyle().bigText(text))
                .setAutoCancel(true)
                .setContentIntent(open)
                .build()
            nm.notify(NOTIF_ID, notification)
        }
    }

    companion object {
        const val ACTION_INSTALL_STATUS = "io.jbox.client.action.INSTALL_STATUS"
        private const val CHANNEL_ID = "jbox_update_channel"
        private const val NOTIF_ID = 1002
    }
}
