package io.jbox.client.ui.screens

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.jbox.client.core.ClientPrefs
import io.jbox.client.ui.MainUiState
import io.jbox.client.ui.theme.JBoxPalette
import io.jbox.client.ui.theme.LocalJBoxStrings
import io.jbox.client.ui.theme.PillSegmentedControl
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

@Composable
fun HomeScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    onToggleVpn: () -> Unit,
    onSwitchKernel: (String) -> Unit,
    onSyncActive: (String) -> Unit,
    onOpenSettings: () -> Unit
) {
    val activeProfile = ui.profiles.firstOrNull { it.isActive } ?: ui.profiles.firstOrNull()
    val connected = vpn.status == VpnStatus.CONNECTED
    val connecting = vpn.status == VpnStatus.CONNECTING
    val paused = vpn.status == VpnStatus.PAUSED
    val strings = LocalJBoxStrings.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(bottom = 110.dp),
        horizontalAlignment = Alignment.CenterHorizontally
    ) {
        // Top header bar
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.65f))
                .statusBarsPadding()
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Box(
                    modifier = Modifier
                        .size(28.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .background(JBoxPalette.Emerald.copy(alpha = 0.2f))
                        .border(1.5.dp, JBoxPalette.Emerald, RoundedCornerShape(8.dp)),
                    contentAlignment = Alignment.Center
                ) {
                    Text("J", color = JBoxPalette.Emerald, fontWeight = FontWeight.Bold, fontSize = 15.sp)
                }
                Spacer(Modifier.width(8.dp))
                Text(
                    text = "J-Box",
                    fontSize = 19.sp,
                    fontWeight = FontWeight.Bold,
                    color = MaterialTheme.colorScheme.onBackground,
                    maxLines = 1
                )
            }

            // Dual-kernel switcher pill (Sing-Box / Mihomo)
            PillSegmentedControl(
                items = listOf("Sing-Box", "Mihomo"),
                selectedIndex = if (ui.prefs.kernel == ClientPrefs.KERNEL_MIHOMO) 1 else 0,
                onSelect = { idx ->
                    val target = if (idx == 1) ClientPrefs.KERNEL_MIHOMO else ClientPrefs.KERNEL_SING_BOX
                    if (ui.prefs.kernel != target) onSwitchKernel(target)
                },
                compact = true
            )
        }

        Spacer(Modifier.height(34.dp))

        // Large circular power button (matching screenshot)
        val ringColor = when {
            connected -> JBoxPalette.Emerald
            connecting -> JBoxPalette.AccentBlue
            paused -> JBoxPalette.WarningOrange
            else -> MaterialTheme.colorScheme.outline
        }
        val innerFill = when {
            connected -> JBoxPalette.Emerald.copy(alpha = 0.16f)
            connecting -> JBoxPalette.AccentBlue.copy(alpha = 0.14f)
            paused -> JBoxPalette.WarningOrange.copy(alpha = 0.14f)
            else -> MaterialTheme.colorScheme.surface.copy(alpha = 0.45f)
        }

        Box(
            modifier = Modifier
                .size(164.dp)
                .clip(CircleShape)
                .background(innerFill)
                .border(3.dp, ringColor, CircleShape)
                .clickable(enabled = !connecting) {
                    if (activeProfile == null) onOpenSettings() else onToggleVpn()
                },
            contentAlignment = Alignment.Center
        ) {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                if (connecting) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(30.dp),
                        color = JBoxPalette.AccentBlue,
                        strokeWidth = 2.5.dp
                    )
                } else {
                    val powerColor = when {
                        connected -> JBoxPalette.Emerald
                        paused -> JBoxPalette.WarningOrange
                        else -> MaterialTheme.colorScheme.onSurfaceVariant
                    }
                    Canvas(modifier = Modifier.size(30.dp)) {
                        val strokePx = 2.8.dp.toPx()
                        val pad = strokePx / 2f + 2.dp.toPx()
                        val arcSize = Size(size.width - pad * 2, size.height - pad * 2)
                        drawArc(
                            color = powerColor,
                            startAngle = -55f,
                            sweepAngle = 290f,
                            useCenter = false,
                            topLeft = Offset(pad, pad),
                            size = arcSize,
                            style = Stroke(width = strokePx, cap = StrokeCap.Round)
                        )
                        drawLine(
                            color = powerColor,
                            start = Offset(size.width / 2f, 2.dp.toPx()),
                            end = Offset(size.width / 2f, size.height * 0.48f),
                            strokeWidth = strokePx,
                            cap = StrokeCap.Round
                        )
                    }
                }
                Spacer(Modifier.height(6.dp))
                Text(
                    text = when {
                        activeProfile == null -> strings.homeNotReady
                        connected -> strings.homeConnected
                        connecting -> strings.homeConnecting
                        vpn.status == VpnStatus.PAUSED -> strings.homePaused
                        else -> strings.homeTapToConnect
                    },
                    fontSize = 20.sp,
                    fontWeight = FontWeight.Medium,
                    color = when {
                        connected -> JBoxPalette.Emerald
                        paused -> JBoxPalette.WarningOrange
                        else -> MaterialTheme.colorScheme.onSurfaceVariant
                    }
                )
            }
        }

        Spacer(Modifier.height(18.dp))

        // Subtitle below button
        if (activeProfile == null) {
            Text(
                text = strings.homeAddConfigHint,
                fontSize = 15.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.clickable { onOpenSettings() }
            )
        } else {
            Text(
                text = strings.homeProfileLine(activeProfile.name, activeProfile.nodeCount, ui.prefs.kernel),
                fontSize = 14.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }

        if (vpn.lastError.isNotBlank()) {
            Spacer(Modifier.height(12.dp))
            Surface(
                shape = RoundedCornerShape(14.dp),
                color = JBoxPalette.ErrorRed.copy(alpha = 0.16f),
                border = BorderStroke(1.dp, JBoxPalette.ErrorRed.copy(alpha = 0.5f)),
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 20.dp)
            ) {
                Text(
                    text = vpn.lastError,
                    color = JBoxPalette.ErrorRed,
                    fontSize = 13.sp,
                    modifier = Modifier.padding(12.dp)
                )
            }
        }

        Spacer(Modifier.height(24.dp))

        // Rounded 3-column stats pill (活跃连接 | 上行 | 下行)
        Surface(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 18.dp),
            shape = RoundedCornerShape(26.dp),
            color = MaterialTheme.colorScheme.surface.copy(alpha = 0.85f),
            border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.5f))
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 18.dp, horizontal = 12.dp),
                horizontalArrangement = Arrangement.SpaceEvenly
            ) {
                HomeStatItem(
                    label = strings.statActiveConnections,
                    value = if (connected) "${ui.connections.size}" else "—"
                )
                HomeStatItem(
                    label = strings.statUpload,
                    value = if (connected) "${formatBytes(ui.traffic.upBytesPerSec)}/s" else "—"
                )
                HomeStatItem(
                    label = strings.statDownload,
                    value = if (connected) "${formatBytes(ui.traffic.downBytesPerSec)}/s" else "—"
                )
            }
        }

        if (activeProfile != null && !activeProfile.isOffline && !connected) {
            Spacer(Modifier.height(16.dp))
            Surface(
                shape = CircleShape,
                color = MaterialTheme.colorScheme.primary.copy(alpha = 0.35f),
                border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
                modifier = Modifier.clickable(enabled = !ui.busy) { onSyncActive(activeProfile.id) }
            ) {
                Text(
                    text = if (ui.busy) strings.syncInProgress else strings.syncLatestConfig,
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onBackground,
                    modifier = Modifier.padding(horizontal = 18.dp, vertical = 9.dp)
                )
            }
        }
    }
}

@Composable
private fun HomeStatItem(label: String, value: String) {
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        Text(
            text = label,
            fontSize = 14.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        Spacer(Modifier.height(8.dp))
        Text(
            text = value,
            fontSize = 16.sp,
            fontWeight = FontWeight.SemiBold,
            color = MaterialTheme.colorScheme.onSurface
        )
    }
}

fun formatBytes(bytes: Long): String {
    if (bytes < 1024) return "$bytes B"
    val kb = bytes / 1024.0
    if (kb < 1024) return String.format("%.1f KB", kb)
    val mb = kb / 1024.0
    if (mb < 1024) return String.format("%.1f MB", mb)
    return String.format("%.2f GB", mb / 1024.0)
}
