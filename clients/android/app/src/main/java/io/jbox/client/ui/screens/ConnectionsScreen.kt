package io.jbox.client.ui.screens

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Delete
import androidx.compose.material.icons.rounded.KeyboardArrowDown
import androidx.compose.material.icons.rounded.KeyboardArrowUp
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material.icons.rounded.Search
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.jbox.client.core.ActiveConnectionInfo
import io.jbox.client.core.RouteTraceResult
import io.jbox.client.ui.MainUiState
import io.jbox.client.ui.theme.GlassCard
import io.jbox.client.ui.theme.JBoxPalette
import io.jbox.client.ui.theme.LocalJBoxStrings
import io.jbox.client.ui.theme.PillSegmentedControl
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

@Composable
fun ConnectionsScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    logs: List<String>,
    onRunRouteQuery: (String) -> Unit,
    onToggleProbeMethod: (String) -> Unit,
    onClearLogs: () -> Unit,
    onCloseAll: () -> Unit
) {
    var subTab by remember { mutableIntStateOf(0) } // 0: 路由, 1: 连接, 2: 日志
    var showSearchBar by remember { mutableStateOf(false) }
    var searchQuery by remember { mutableStateOf("") }
    var routeQuery by remember { mutableStateOf("www.google.com") }
    var expandDetails by remember { mutableStateOf(true) }
    val strings = LocalJBoxStrings.current

    Column(
        modifier = Modifier
            .fillMaxSize()
            .statusBarsPadding()
    ) {
        // Top header matching screenshot: [ 路由 | 连接 | 日志 ]  (v)  (Q)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            PillSegmentedControl(
                items = listOf(strings.connTabRoute, strings.connTabConnections, strings.connTabLogs),
                selectedIndex = subTab,
                onSelect = { subTab = it },
                compact = true
            )

            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                // Expand/collapse or clear action button
                Box(
                    modifier = Modifier
                        .size(40.dp)
                        .clip(CircleShape)
                        .background(MaterialTheme.colorScheme.surfaceVariant)
                        .border(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.5f), CircleShape)
                        .clickable {
                            if (subTab == 2) onClearLogs() else expandDetails = !expandDetails
                        },
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        imageVector = when {
                            subTab == 2 -> Icons.Rounded.Delete
                            expandDetails -> Icons.Rounded.KeyboardArrowDown
                            else -> Icons.Rounded.KeyboardArrowUp
                        },
                        contentDescription = strings.cdToggleDetails,
                        tint = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(20.dp)
                    )
                }

                // Search button
                Box(
                    modifier = Modifier
                        .size(40.dp)
                        .clip(CircleShape)
                        .background(
                            if (showSearchBar) MaterialTheme.colorScheme.primary
                            else MaterialTheme.colorScheme.surfaceVariant
                        )
                        .border(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.5f), CircleShape)
                        .clickable { showSearchBar = !showSearchBar },
                    contentAlignment = Alignment.Center
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Search,
                        contentDescription = strings.cdSearch,
                        tint = if (showSearchBar) Color.White else MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.size(20.dp)
                    )
                }
            }
        }

        if (showSearchBar) {
            val activeText = if (subTab == 0) routeQuery else searchQuery
            OutlinedTextField(
                value = activeText,
                onValueChange = { v ->
                    if (subTab == 0) routeQuery = v else searchQuery = v
                },
                placeholder = {
                    Text(
                        text = when (subTab) {
                            0 -> strings.searchHintRoute
                            1 -> strings.searchHintConnections
                            else -> strings.searchHintLogs
                        },
                        fontSize = 13.sp
                    )
                },
                singleLine = true,
                shape = RoundedCornerShape(16.dp),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(
                    onSearch = {
                        if (subTab == 0 && routeQuery.isNotBlank()) {
                            onRunRouteQuery(routeQuery)
                        }
                    }
                ),
                trailingIcon = {
                    if (subTab == 0) {
                        Text(
                            text = strings.test,
                            color = JBoxPalette.AccentBlue,
                            fontSize = 13.sp,
                            fontWeight = FontWeight.SemiBold,
                            modifier = Modifier
                                .clickable {
                                    if (routeQuery.isNotBlank()) onRunRouteQuery(routeQuery)
                                }
                                .padding(horizontal = 12.dp, vertical = 6.dp)
                        )
                    }
                },
                colors = OutlinedTextFieldDefaults.colors(
                    focusedBorderColor = MaterialTheme.colorScheme.primary,
                    unfocusedBorderColor = MaterialTheme.colorScheme.outline.copy(alpha = 0.5f),
                    focusedContainerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.6f),
                    unfocusedContainerColor = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.6f)
                ),
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 16.dp, vertical = 4.dp)
            )
            Spacer(modifier = Modifier.height(6.dp))
        }

        when (subTab) {
            0 -> RouteDiagnosticsTab(
                ruleRoute = ui.ruleRoute,
                realRoute = ui.realRoute,
                probeMethod = ui.probeMethod,
                expandDetails = expandDetails,
                currentTarget = routeQuery,
                onQueryTrigger = {
                    if (routeQuery.isBlank()) {
                        showSearchBar = true
                    } else {
                        onRunRouteQuery(routeQuery)
                    }
                },
                onToggleMethod = {
                    val next = if (ui.probeMethod == "GET") "HEAD" else "GET"
                    onToggleProbeMethod(next)
                },
                onOpenSearch = { showSearchBar = true }
            )

            1 -> ActiveConnectionsTab(
                connections = ui.connections,
                connected = vpn.status == VpnStatus.CONNECTED,
                filter = searchQuery,
                onCloseAll = onCloseAll
            )

            else -> KernelLogsTab(
                logs = logs,
                filter = searchQuery
            )
        }
    }
}

@Composable
private fun RouteDiagnosticsTab(
    ruleRoute: RouteTraceResult,
    realRoute: RouteTraceResult,
    probeMethod: String,
    expandDetails: Boolean,
    currentTarget: String,
    onQueryTrigger: () -> Unit,
    onToggleMethod: () -> Unit,
    onOpenSearch: () -> Unit
) {
    val strings = LocalJBoxStrings.current
    LazyColumn(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp)
    ) {
        // Card 1: 规则路由
        item {
            GlassCard {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onOpenSearch() },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Text(
                            text = "⑂",
                            fontSize = 18.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        Text(
                            text = strings.routeTitle,
                            fontSize = 18.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = MaterialTheme.colorScheme.onSurface
                        )
                        StatusPillBadge(text = ruleRoute.statusBadge.ifBlank { strings.badgeWait })
                    }
                }
                Spacer(modifier = Modifier.height(4.dp))
                Text(
                    text = strings.routeSubtitle(currentTarget),
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                if (expandDetails) {
                    Spacer(modifier = Modifier.height(16.dp))
                    RouteTimelineSteps(
                        steps = listOf(
                            5 to (strings.step5Final to ruleRoute.step5Outbound),
                            4 to (strings.step4Rule to ruleRoute.step4Rule),
                            3 to (strings.step3Inbound to ruleRoute.step3Inbound),
                            2 to (strings.step2Dns to ruleRoute.step2Dns),
                            1 to (strings.step1Access to ruleRoute.step1Access)
                        )
                    )
                }
            }
        }

        // Card 2: 真实路由
        item {
            GlassCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Text(
                            text = "⚡",
                            fontSize = 16.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        Text(
                            text = strings.realTitle,
                            fontSize = 18.sp,
                            fontWeight = FontWeight.SemiBold,
                            color = MaterialTheme.colorScheme.onSurface
                        )
                        StatusPillBadge(text = realRoute.statusBadge.ifBlank { strings.badgeWait })
                    }

                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        Surface(
                            shape = CircleShape,
                            color = MaterialTheme.colorScheme.surfaceVariant,
                            border = androidx.compose.foundation.BorderStroke(
                                1.dp,
                                MaterialTheme.colorScheme.outline.copy(alpha = 0.5f)
                            ),
                            modifier = Modifier.clickable { onToggleMethod() }
                        ) {
                            Text(
                                text = "$probeMethod ⌄",
                                fontSize = 12.sp,
                                color = MaterialTheme.colorScheme.onSurface,
                                modifier = Modifier.padding(horizontal = 10.dp, vertical = 5.dp)
                            )
                        }
                        Icon(
                            imageVector = Icons.Rounded.Refresh,
                            contentDescription = strings.cdReprobe,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier
                                .size(22.dp)
                                .clickable { onQueryTrigger() }
                        )
                    }
                }
                Spacer(modifier = Modifier.height(4.dp))
                Text(
                    text = strings.realSubtitle,
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                if (expandDetails) {
                    Spacer(modifier = Modifier.height(16.dp))
                    RouteTimelineSteps(
                        steps = listOf(
                            5 to (strings.step5Real to realRoute.step5Outbound),
                            4 to (strings.step4Rule to realRoute.step4Rule),
                            3 to (strings.step3Inbound to realRoute.step3Inbound),
                            2 to (strings.step2Dns to realRoute.step2Dns),
                            1 to (strings.step1Access to realRoute.step1Access)
                        )
                    )
                }
            }
        }
    }
}

@Composable
private fun StatusPillBadge(text: String) {
    val strings = LocalJBoxStrings.current
    val accent = when {
        text.contains(strings.actionDirect) || text.contains(strings.badgeDone) -> JBoxPalette.Emerald
        text.contains(strings.actionProxy) -> JBoxPalette.AccentBlue
        text.contains(strings.actionReject) || text.contains(strings.badgeFailed) -> JBoxPalette.ErrorRed
        else -> MaterialTheme.colorScheme.onSurfaceVariant
    }
    Surface(
        shape = CircleShape,
        color = MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.85f)
    ) {
        Text(
            text = text,
            fontSize = 12.sp,
            color = accent,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(horizontal = 10.dp, vertical = 3.dp)
        )
    }
}

@Composable
private fun RouteTimelineSteps(steps: List<Pair<Int, Pair<String, String>>>) {
    val lineColor = MaterialTheme.colorScheme.outline.copy(alpha = 0.65f)
    Column(verticalArrangement = Arrangement.spacedBy(0.dp)) {
        steps.forEachIndexed { idx, (num, titleAndValue) ->
            val isLast = idx == steps.lastIndex
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.Top
            ) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    modifier = Modifier.width(30.dp)
                ) {
                    Box(
                        modifier = Modifier
                            .size(22.dp)
                            .border(1.2.dp, lineColor, CircleShape),
                        contentAlignment = Alignment.Center
                    ) {
                        Text(
                            text = num.toString(),
                            fontSize = 11.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    if (!isLast) {
                        Canvas(
                            modifier = Modifier
                                .width(2.dp)
                                .height(34.dp)
                        ) {
                            drawLine(
                                color = lineColor,
                                start = Offset(size.width / 2f, 2f),
                                end = Offset(size.width / 2f, size.height - 2f),
                                strokeWidth = 2f,
                                pathEffect = PathEffect.dashPathEffect(floatArrayOf(6f, 6f), 0f)
                            )
                        }
                    }
                }
                Spacer(modifier = Modifier.width(10.dp))
                Column(modifier = Modifier.padding(bottom = if (isLast) 0.dp else 14.dp)) {
                    Text(
                        text = titleAndValue.first,
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    Spacer(modifier = Modifier.height(2.dp))
                    Text(
                        text = titleAndValue.second,
                        fontSize = 15.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                }
            }
        }
    }
}

@Composable
private fun ActiveConnectionsTab(
    connections: List<ActiveConnectionInfo>,
    connected: Boolean,
    filter: String,
    onCloseAll: () -> Unit
) {
    val strings = LocalJBoxStrings.current
    val filtered = remember(connections, filter) {
        if (filter.isBlank()) connections
        else connections.filter {
            it.host.contains(filter, ignoreCase = true) ||
                it.rule.contains(filter, ignoreCase = true) ||
                it.chain.contains(filter, ignoreCase = true)
        }
    }

    if (!connected) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 20.dp, vertical = 24.dp),
            contentAlignment = Alignment.TopStart
        ) {
            Text(
                text = strings.connNotConnected,
                fontSize = 15.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
        return
    }

    if (filtered.isEmpty()) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 20.dp, vertical = 24.dp),
            contentAlignment = Alignment.TopStart
        ) {
            Text(
                text = if (filter.isBlank()) strings.connEmpty else strings.connNoMatch(filter),
                fontSize = 15.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
        return
    }

    LazyColumn(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp)
    ) {
        item {
            Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
                TextButton(onClick = onCloseAll) {
                    Text(text = strings.closeAllConnections, fontSize = 13.sp)
                }
            }
        }
        item {
            GlassCard {
                filtered.forEachIndexed { idx, conn ->
                    if (idx > 0) {
                        HorizontalDivider(
                            color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                            modifier = Modifier.padding(vertical = 10.dp)
                        )
                    }
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = if (conn.port.isNotBlank()) "${conn.host}:${conn.port}" else conn.host,
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Medium,
                                color = MaterialTheme.colorScheme.onSurface,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                            Spacer(modifier = Modifier.height(2.dp))
                            Text(
                                text = "${conn.network.uppercase()} · ${conn.rule.ifBlank { "default" }}",
                                fontSize = 12.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis
                            )
                        }
                        Spacer(modifier = Modifier.width(8.dp))
                        Column(horizontalAlignment = Alignment.End) {
                            Text(
                                text = conn.chain.ifBlank { "DIRECT" },
                                fontSize = 12.sp,
                                fontWeight = FontWeight.SemiBold,
                                color = if (conn.chain.contains("DIRECT", true)) JBoxPalette.Emerald else JBoxPalette.AccentBlue,
                                maxLines = 1
                            )
                            Text(
                                text = "↑${formatBytesShort(conn.upload)} ↓${formatBytesShort(conn.download)}",
                                fontSize = 11.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun KernelLogsTab(
    logs: List<String>,
    filter: String
) {
    val strings = LocalJBoxStrings.current
    val filtered = remember(logs, filter) {
        val src = if (filter.isBlank()) logs else logs.filter { it.contains(filter, ignoreCase = true) }
        src.asReversed()
    }

    if (filtered.isEmpty()) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .padding(horizontal = 20.dp, vertical = 24.dp),
            contentAlignment = Alignment.TopStart
        ) {
            Text(
                text = strings.logsEmpty,
                fontSize = 15.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
        return
    }

    LazyColumn(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        items(filtered) { line ->
            Surface(
                shape = RoundedCornerShape(12.dp),
                color = MaterialTheme.colorScheme.surface.copy(alpha = 0.78f),
                modifier = Modifier.fillMaxWidth()
            ) {
                Text(
                    text = line,
                    fontSize = 11.sp,
                    fontFamily = FontFamily.Monospace,
                    color = when {
                        line.contains("error", true) || line.contains("fatal", true) -> JBoxPalette.ErrorRed
                        line.contains("warn", true) -> JBoxPalette.WarningOrange
                        else -> MaterialTheme.colorScheme.onSurface
                    },
                    modifier = Modifier.padding(horizontal = 12.dp, vertical = 8.dp)
                )
            }
        }
    }
}

private fun formatBytesShort(bytes: Long): String = when {
    bytes >= 1024L * 1024L * 1024L -> String.format("%.1fG", bytes / 1073741824.0)
    bytes >= 1024L * 1024L -> String.format("%.1fM", bytes / 1048576.0)
    bytes >= 1024L -> String.format("%.1fK", bytes / 1024.0)
    else -> "${bytes}B"
}
