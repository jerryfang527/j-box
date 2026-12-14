package io.jbox.client.ui.screens

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.PowerSettingsNew
import androidx.compose.material.icons.filled.Sync
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.SegmentedButton
import androidx.compose.material3.SegmentedButtonDefaults
import androidx.compose.material3.SingleChoiceSegmentedButtonRow
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.jbox.client.core.ClientPrefs
import io.jbox.client.ui.MainUiState
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

@OptIn(ExperimentalMaterial3Api::class)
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

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(20.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(18.dp)
    ) {
        Spacer(Modifier.height(8.dp))

        Text(
            text = "J-Box 代理客户端",
            style = MaterialTheme.typography.headlineSmall,
            fontWeight = FontWeight.Bold
        )

        // Big Connect / Disconnect button
        Button(
            onClick = onToggleVpn,
            enabled = !connecting && activeProfile != null,
            shape = CircleShape,
            modifier = Modifier.size(156.dp),
            colors = ButtonDefaults.buttonColors(
                containerColor = when {
                    connected -> MaterialTheme.colorScheme.primary
                    connecting -> MaterialTheme.colorScheme.secondary
                    else -> MaterialTheme.colorScheme.surfaceVariant
                },
                contentColor = if (connected || connecting) MaterialTheme.colorScheme.onPrimary
                else MaterialTheme.colorScheme.onSurface
            )
        ) {
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                if (connecting) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(36.dp),
                        color = MaterialTheme.colorScheme.onPrimary,
                        strokeWidth = 3.dp
                    )
                } else {
                    Icon(
                        imageVector = Icons.Default.PowerSettingsNew,
                        contentDescription = null,
                        modifier = Modifier.size(44.dp)
                    )
                }
                Spacer(Modifier.height(8.dp))
                Text(
                    text = when {
                        connected -> "已连接"
                        connecting -> "连接中..."
                        else -> "点击连接"
                    },
                    style = MaterialTheme.typography.titleMedium,
                    fontWeight = FontWeight.SemiBold
                )
            }
        }

        if (vpn.lastError.isNotBlank()) {
            Card(
                colors = CardDefaults.cardColors(containerColor = MaterialTheme.colorScheme.errorContainer),
                modifier = Modifier.fillMaxWidth()
            ) {
                Text(
                    text = vpn.lastError,
                    color = MaterialTheme.colorScheme.onErrorContainer,
                    modifier = Modifier.padding(12.dp),
                    style = MaterialTheme.typography.bodyMedium
                )
            }
        }

        // Dual-kernel switcher (Sing-Box / Mihomo)
        Card(modifier = Modifier.fillMaxWidth()) {
            Column(
                modifier = Modifier.padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Text(
                    text = "代理内核（双内核支持）",
                    style = MaterialTheme.typography.labelLarge,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                val kernels = listOf(
                    ClientPrefs.KERNEL_SING_BOX to "Sing-Box",
                    ClientPrefs.KERNEL_MIHOMO to "Mihomo"
                )
                SingleChoiceSegmentedButtonRow(modifier = Modifier.fillMaxWidth()) {
                    kernels.forEachIndexed { idx, (key, label) ->
                        SegmentedButton(
                            shape = SegmentedButtonDefaults.itemShape(index = idx, count = kernels.size),
                            selected = ui.prefs.kernel == key,
                            onClick = { if (ui.prefs.kernel != key) onSwitchKernel(key) },
                            label = { Text(label) }
                        )
                    }
                }
            }
        }

        // Active Profile card
        Card(modifier = Modifier.fillMaxWidth()) {
            Column(
                modifier = Modifier.padding(16.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Text(
                    text = "当前配置档案",
                    style = MaterialTheme.typography.labelLarge,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                if (activeProfile == null) {
                    Text("尚未配对 J-Box 路由器或导入离线备份。")
                    OutlinedButton(onClick = onOpenSettings) {
                        Text("前往设置配对 / 导入")
                    }
                } else {
                    Text(
                        text = activeProfile.name,
                        style = MaterialTheme.typography.titleMedium,
                        fontWeight = FontWeight.SemiBold
                    )
                    Text(
                        text = "${activeProfile.nodeCount} 个节点 · ${activeProfile.groupCount} 个策略组" +
                            if (activeProfile.isOffline) " · 离线备份" else " · ${activeProfile.serverUrl}",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    if (!activeProfile.isOffline) {
                        OutlinedButton(
                            onClick = { onSyncActive(activeProfile.id) },
                            enabled = !ui.busy && !connected
                        ) {
                            Icon(Icons.Default.Sync, contentDescription = null, modifier = Modifier.size(16.dp))
                            Spacer(Modifier.width(6.dp))
                            Text(if (connected) "断开后可同步最新配置" else "同步路由器配置")
                        }
                    }
                }
            }
        }

        // Real-time traffic card
        Card(modifier = Modifier.fillMaxWidth()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(16.dp),
                horizontalArrangement = Arrangement.SpaceEvenly
            ) {
                StatColumn("上传速率", "${formatBytes(ui.traffic.upBytesPerSec)}/s", "累计 ${formatBytes(ui.traffic.totalUp)}")
                StatColumn("下载速率", "${formatBytes(ui.traffic.downBytesPerSec)}/s", "累计 ${formatBytes(ui.traffic.totalDown)}")
                StatColumn("活跃连接", "${ui.connections.size}", "端口 ${ui.prefs.mixedPort}")
            }
        }
    }
}

@Composable
private fun StatColumn(title: String, main: String, sub: String) {
    Column(horizontalAlignment = Alignment.CenterHorizontally) {
        Text(title, style = MaterialTheme.typography.labelSmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        Spacer(Modifier.height(4.dp))
        Text(main, style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.Bold)
        Text(sub, style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
}

fun formatBytes(bytes: Long): String {
    if (bytes < 1024) return "${bytes} B"
    val kb = bytes / 1024.0
    if (kb < 1024) return String.format("%.1f KB", kb)
    val mb = kb / 1024.0
    if (mb < 1024) return String.format("%.1f MB", mb)
    return String.format("%.2f GB", mb / 1024.0)
}
