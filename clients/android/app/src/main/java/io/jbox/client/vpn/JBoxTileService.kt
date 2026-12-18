package io.jbox.client.vpn

import android.app.PendingIntent
import android.content.Intent
import android.net.VpnService
import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import io.jbox.client.core.AndroidSettingsStore
import io.jbox.client.ui.theme.JBoxStrings
import io.jbox.client.MainActivity

/**
 * Quick Settings Tile for one-tap VPN toggle from Android notification shade.
 */
class JBoxTileService : TileService() {

    override fun onStartListening() {
        super.onStartListening()
        refreshTile()
    }

    @Suppress("DEPRECATION")
    override fun onClick() {
        super.onClick()
        val status = JBoxVpnService.state.value.status
        if (status == VpnStatus.CONNECTED || status == VpnStatus.CONNECTING || status == VpnStatus.PAUSED) {
            JBoxVpnService.stop(this)
        } else {
            val prep = VpnService.prepare(this)
            if (prep == null) {
                JBoxVpnService.start(this)
            } else {
                val launch = Intent(this, MainActivity::class.java).apply {
                    addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
                    val pi = PendingIntent.getActivity(
                        this, 0, launch,
                        PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
                    )
                    startActivityAndCollapse(pi)
                } else {
                    startActivityAndCollapse(launch)
                }
            }
        }
        refreshTile()
    }

    private fun refreshTile() {
        val tile = qsTile ?: return
        val s = JBoxVpnService.state.value
        tile.state = when (s.status) {
            VpnStatus.CONNECTED -> Tile.STATE_ACTIVE
            VpnStatus.CONNECTING -> Tile.STATE_ACTIVE
            VpnStatus.PAUSED -> Tile.STATE_ACTIVE
            else -> Tile.STATE_INACTIVE
        }
        tile.label = when (s.status) {
            VpnStatus.CONNECTED -> "J-Box (${s.kernel})"
            VpnStatus.PAUSED -> JBoxStrings.of(AndroidSettingsStore.load(this).language).tilePaused
            else -> "J-Box"
        }
        tile.updateTile()
    }
}
