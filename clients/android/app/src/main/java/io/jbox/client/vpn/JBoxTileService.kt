package io.jbox.client.vpn

import android.net.VpnService
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService

/**
 * Quick Settings Tile for one-tap VPN toggle from Android notification shade.
 */
class JBoxTileService : TileService() {

    override fun onStartListening() {
        super.onStartListening()
        refreshTile()
    }

    override fun onClick() {
        super.onClick()
        val status = JBoxVpnService.state.value.status
        if (status == VpnStatus.CONNECTED || status == VpnStatus.CONNECTING) {
            JBoxVpnService.stop(this)
        } else {
            val prep = VpnService.prepare(this)
            if (prep == null) {
                JBoxVpnService.start(this)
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
            else -> Tile.STATE_INACTIVE
        }
        tile.label = if (s.status == VpnStatus.CONNECTED) "J-Box (${s.kernel})" else "J-Box"
        tile.updateTile()
    }
}
