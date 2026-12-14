package io.jbox.client.ui.screens

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.AddLink
import androidx.compose.material.icons.filled.Delete
import androidx.compose.material.icons.filled.Sync
import androidx.compose.material.icons.filled.UploadFile
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.Card
import androidx.compose.material3.CardDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.jbox.client.BuildConfig
import io.jbox.client.ui.MainUiState

@Composable
fun SettingsScreen(
    ui: MainUiState,
    onPair: (serverLink: String, code: String, onDone: () -> Unit) -> Unit,
    onPickOfflineBackup: () -> Unit,
    onSelectProfile: (String) -> Unit,
    onSyncProfile: (String) -> Unit,
    onDeleteProfile: (String) -> Unit,
    onSaveAdvanced: (directDns: String, proxyDns: String, mixedPort: Int) -> Unit,
    onClearPendingLink: () -> Unit
) {
    var showPairDialog by remember { mutableStateOf(false) }
    var serverInput by remember { mutableStateOf("") }
    var codeInput by remember { mutableStateOf("") }

    var directDns by remember(ui.prefs.directDns) { mutableStateOf(ui.prefs.directDns) }
    var proxyDns by remember(ui.prefs.proxyDns) { mutableStateOf(ui.prefs.proxyDns) }
    var mixedPortText by remember(ui.prefs.mixedPort) { mutableStateOf(ui.prefs.mixedPort.toString()) }

    LaunchedEffect(ui.pendingPairLink) {
        if (!ui.pendingPairLink.isNullOrBlank()) {
            serverInput = ui.pendingPairLink
            showPairDialog = true
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(16.dp),
        verticalArrangement = Arrangement.spacedBy(16.dp)
    ) {
        Text("服务器与设置", style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.Bold)

        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.spacedBy(10.dp)
        ) {
            Button(
                onClick = { showPairDialog = true },
                modifier = Modifier.weight(1f),
                enabled = !ui.busy
            ) {
                Icon(Icons.Default.AddLink, contentDescription = null)
                Spacer(Modifier.width(6.dp))
                Text("配对路由器")
            }
            OutlinedButton(
                onClick = onPickOfflineBackup,
                modifier = Modifier.weight(1f),
                enabled = !ui.busy
            ) {
                Icon(Icons.Default.UploadFile, contentDescription = null)
                Spacer(Modifier.width(6.dp))
                Text("离线导入 JSON")
            }
        }

        // Profiles list
        Card(modifier = Modifier.fillMaxWidth()) {
            Column(
                modifier = Modifier.padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Text("已保存的配置档案", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                if (ui.profiles.isEmpty()) {
                    Text(
                        "暂无配置，可点击上方「配对路由器」或「离线导入 JSON」。",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                } else {
                    ui.profiles.forEach { prof ->
                        Card(
                            colors = CardDefaults.cardColors(
                                containerColor = if (prof.isActive) MaterialTheme.colorScheme.primaryContainer
                                else MaterialTheme.colorScheme.surfaceVariant
                            ),
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { onSelectProfile(prof.id) }
                        ) {
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .padding(12.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.SpaceBetween
                            ) {
                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = prof.name + if (prof.isActive) "（当前）" else "",
                                        fontWeight = FontWeight.SemiBold
                                    )
                                    Text(
                                        text = "${prof.nodeCount} 节点 · ${prof.groupCount} 组 · " +
                                            if (prof.isOffline) "离线备份" else prof.serverUrl,
                                        style = MaterialTheme.typography.bodySmall,
                                        color = MaterialTheme.colorScheme.onSurfaceVariant
                                    )
                                }
                                Row {
                                    if (!prof.isOffline) {
                                        IconButton(onClick = { onSyncProfile(prof.id) }, enabled = !ui.busy) {
                                            Icon(Icons.Default.Sync, contentDescription = "同步")
                                        }
                                    }
                                    IconButton(onClick = { onDeleteProfile(prof.id) }, enabled = !ui.busy) {
                                        Icon(Icons.Default.Delete, contentDescription = "删除")
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }

        // Advanced network settings
        Card(modifier = Modifier.fillMaxWidth()) {
            Column(
                modifier = Modifier.padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                Text("网络与 DNS 设置", style = MaterialTheme.typography.titleMedium, fontWeight = FontWeight.SemiBold)
                OutlinedTextField(
                    value = mixedPortText,
                    onValueChange = { mixedPortText = it.filter { ch -> ch.isDigit() } },
                    label = { Text("本地混合端口 (Mixed Port)") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = directDns,
                    onValueChange = { directDns = it },
                    label = { Text("直连 DNS（留空默认 223.5.5.5）") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                OutlinedTextField(
                    value = proxyDns,
                    onValueChange = { proxyDns = it },
                    label = { Text("代理 DNS（留空跟随路由器配置）") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                Button(
                    onClick = {
                        val port = mixedPortText.toIntOrNull()?.coerceIn(1024, 65535) ?: 7890
                        onSaveAdvanced(directDns, proxyDns, port)
                    }
                ) {
                    Text("保存网络设置")
                }
            }
        }

        Text(
            text = "J-Box Android v${BuildConfig.VERSION_NAME} · Sing-Box & Mihomo 双内核",
            style = MaterialTheme.typography.bodySmall,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        Spacer(Modifier.height(16.dp))
    }

    if (showPairDialog) {
        AlertDialog(
            onDismissRequest = {
                showPairDialog = false
                onClearPendingLink()
            },
            title = { Text("配对 J-Box 路由器") },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedTextField(
                        value = serverInput,
                        onValueChange = { serverInput = it },
                        label = { Text("路由器地址或 jbox://pair 链接") },
                        placeholder = { Text("http://172.16.17.247:7777") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    OutlinedTextField(
                        value = codeInput,
                        onValueChange = { codeInput = it },
                        label = { Text("4 位配对码") },
                        placeholder = { Text("例如 4829") },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                }
            },
            confirmButton = {
                Button(
                    enabled = serverInput.isNotBlank() && codeInput.isNotBlank() && !ui.busy,
                    onClick = {
                        onPair(serverInput, codeInput) {
                            showPairDialog = false
                            codeInput = ""
                        }
                    }
                ) {
                    Text(if (ui.busy) "配对中..." else "立即配对并同步")
                }
            },
            dismissButton = {
                TextButton(onClick = {
                    showPairDialog = false
                    onClearPendingLink()
                }) {
                    Text("取消")
                }
            }
        )
    }
}
