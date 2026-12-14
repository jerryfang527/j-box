package io.jbox.client.ui.screens

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.Speed
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.jbox.client.ui.MainUiState
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

@Composable
fun NodesScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    onRefresh: () -> Unit,
    onSelectNode: (group: String, node: String) -> Unit,
    onTestGroup: (group: String) -> Unit,
    onTestNode: (group: String, node: String) -> Unit
) {
    if (vpn.status != VpnStatus.CONNECTED) {
        Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
            Text(
                text = "请先在首页连接代理后再查看与切换节点",
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
        return
    }

    var selectedGroupName by remember(ui.groups) {
        mutableStateOf(ui.groups.firstOrNull()?.name.orEmpty())
    }
    val currentGroup = ui.groups.firstOrNull { it.name == selectedGroupName } ?: ui.groups.firstOrNull()

    Column(modifier = Modifier.fillMaxSize()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text("策略组与节点", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold)
            Row {
                if (currentGroup != null) {
                    IconButton(
                        onClick = { onTestGroup(currentGroup.name) },
                        enabled = ui.testingGroup == null
                    ) {
                        if (ui.testingGroup == currentGroup.name) {
                            CircularProgressIndicator(modifier = Modifier.size(20.dp), strokeWidth = 2.dp)
                        } else {
                            Icon(Icons.Default.Speed, contentDescription = "批量测速")
                        }
                    }
                }
                IconButton(onClick = onRefresh) {
                    Icon(Icons.Default.Refresh, contentDescription = "刷新")
                }
            }
        }

        if (ui.groups.isEmpty()) {
            Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                Text("暂无策略组数据，点击右上角刷新", color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
            return
        }

        LazyRow(
            contentPadding = PaddingValues(horizontal = 16.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp)
        ) {
            items(ui.groups, key = { it.name }) { group ->
                FilterChip(
                    selected = group.name == currentGroup?.name,
                    onClick = { selectedGroupName = group.name },
                    label = { Text("${group.name} (${group.all.size})") }
                )
            }
        }

        if (currentGroup != null) {
            Text(
                text = "类型: ${currentGroup.type} · 当前: ${currentGroup.now}",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp)
            )

            LazyColumn(
                contentPadding = PaddingValues(horizontal = 16.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                items(currentGroup.all, key = { "${currentGroup.name}:$it" }) { node ->
                    val isSelected = node == currentGroup.now
                    val delayMs = currentGroup.delays[node] ?: 0
                    Card(
                        colors = CardDefaults.cardColors(
                            containerColor = if (isSelected) MaterialTheme.colorScheme.primaryContainer
                            else MaterialTheme.colorScheme.surface
                        ),
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { onSelectNode(currentGroup.name, node) }
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 14.dp, vertical = 12.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Row(
                                modifier = Modifier.weight(1f),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(8.dp)
                            ) {
                                if (isSelected) {
                                    Icon(
                                        Icons.Default.CheckCircle,
                                        contentDescription = null,
                                        tint = MaterialTheme.colorScheme.primary,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }
                                Text(
                                    text = node,
                                    style = MaterialTheme.typography.bodyMedium,
                                    fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Normal
                                )
                            }
                            Text(
                                text = when {
                                    delayMs < 0 -> "超时"
                                    delayMs == 0 -> "测速"
                                    else -> "${delayMs} ms"
                                },
                                color = when {
                                    delayMs < 0 -> MaterialTheme.colorScheme.error
                                    delayMs == 0 -> MaterialTheme.colorScheme.onSurfaceVariant
                                    delayMs < 200 -> Color(0xFF10B981)
                                    delayMs < 500 -> Color(0xFFF59E0B)
                                    else -> MaterialTheme.colorScheme.error
                                },
                                style = MaterialTheme.typography.labelMedium,
                                modifier = Modifier
                                    .clickable { onTestNode(currentGroup.name, node) }
                                    .padding(horizontal = 8.dp, vertical = 4.dp)
                            )
                        }
                    }
                }
            }
        }
    }
}
