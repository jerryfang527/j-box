package io.jbox.client.ui.screens

import androidx.compose.foundation.BorderStroke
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
import androidx.compose.foundation.lazy.LazyRow
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.jbox.client.core.AndroidSettings
import io.jbox.client.core.UnlockPlatform
import io.jbox.client.ui.MainUiState
import io.jbox.client.ui.theme.GlassCard
import io.jbox.client.ui.theme.JBoxPalette
import io.jbox.client.ui.theme.LocalJBoxStrings
import io.jbox.client.ui.theme.PillSegmentedControl
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

/** 按已解锁平台筛选节点的横滑 Chip。 */
@Composable
private fun UnlockFilterChip(label: String, active: Boolean, onClick: () -> Unit) {
    Surface(
        shape = CircleShape,
        color = if (active) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surface,
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
        modifier = Modifier.clickable(onClick = onClick)
    ) {
        Text(
            text = label,
            fontSize = 12.sp,
            fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
            color = if (active) Color.White else MaterialTheme.colorScheme.onSurface,
            modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp)
        )
    }
}

@Composable
fun ProxiesScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    onRefresh: () -> Unit,
    onSelectNode: (group: String, node: String) -> Unit,
    onTestGroup: (group: String) -> Unit,
    onTestNode: (group: String, node: String) -> Unit,
    onAddRule: (type: String, value: String, action: String) -> Unit,
    onDeleteRule: (id: String) -> Unit,
    onSaveDns: (directDns: String, proxyDns: String) -> Unit
) {
    var subTab by rememberSaveable { mutableIntStateOf(0) } // 0=分流节点, 1=规则, 2=DNS
    var selectedGroupName by rememberSaveable { mutableStateOf("") }
    // "" = 全部; otherwise an UnlockPlatform id. Survives recomposition, not process death.
    var unlockFilter by rememberSaveable { mutableStateOf("") }
    val strings = LocalJBoxStrings.current
    val currentGroup = ui.groups.firstOrNull { it.name == selectedGroupName } ?: ui.groups.firstOrNull()

    var showAddRuleDialog by remember { mutableStateOf(false) }
    var showDnsDialog by remember { mutableStateOf(false) }

    Column(modifier = Modifier.fillMaxSize()) {
        // Top bar: 3-tab pill + lightning delay test button
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(MaterialTheme.colorScheme.surfaceVariant.copy(alpha = 0.65f))
                .statusBarsPadding()
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            PillSegmentedControl(
                items = listOf(strings.proxiesTabNodes, strings.proxiesTabRules, strings.proxiesTabDns),
                selectedIndex = subTab,
                onSelect = { subTab = it },
                compact = true
            )

            if (subTab == 0) {
                Box(
                    modifier = Modifier
                        .size(40.dp)
                        .clip(CircleShape)
                        .background(MaterialTheme.colorScheme.surface)
                        .border(1.dp, MaterialTheme.colorScheme.outline, CircleShape)
                        .clickable(enabled = vpn.status == VpnStatus.CONNECTED && ui.testingGroup == null) {
                            if (currentGroup != null) onTestGroup(currentGroup.name) else onRefresh()
                        },
                    contentAlignment = Alignment.Center
                ) {
                    if (ui.testingGroup != null) {
                        CircularProgressIndicator(modifier = Modifier.size(18.dp), strokeWidth = 2.dp)
                    } else {
                        Text("⚡", fontSize = 18.sp)
                    }
                }
            }
        }

        when (subTab) {
            0 -> {
                // 分流节点
                if (vpn.status != VpnStatus.CONNECTED || ui.groups.isEmpty()) {
                    Box(
                        modifier = Modifier
                            .fillMaxSize()
                            .padding(20.dp),
                        contentAlignment = Alignment.TopStart
                    ) {
                        Text(
                            text = when {
                                vpn.status == VpnStatus.PAUSED -> strings.proxiesEmptyPaused
                                vpn.status != VpnStatus.CONNECTED -> strings.proxiesEmptyConnectFirst
                                else -> strings.proxiesEmpty
                            },
                            fontSize = 18.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                } else {
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 16.dp, vertical = 10.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        items(ui.groups, key = { it.name }) { g ->
                            val active = g.name == currentGroup?.name
                            Surface(
                                shape = CircleShape,
                                color = if (active) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surface,
                                border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
                                modifier = Modifier.clickable { selectedGroupName = g.name }
                            ) {
                                Text(
                                    text = "${g.name} (${g.all.size})",
                                    fontSize = 13.sp,
                                    color = if (active) Color.White else MaterialTheme.colorScheme.onSurface,
                                    modifier = Modifier.padding(horizontal = 14.dp, vertical = 7.dp)
                                )
                            }
                        }
                    }

                    // 解锁平台筛选横滑 Chips
                    LazyRow(
                        contentPadding = PaddingValues(horizontal = 16.dp),
                        horizontalArrangement = Arrangement.spacedBy(8.dp)
                    ) {
                        item(key = "unlock:all") {
                            UnlockFilterChip(
                                label = strings.unlockFilterAll,
                                active = unlockFilter == "",
                                onClick = { unlockFilter = "" }
                            )
                        }
                        items(UnlockPlatform.entries, key = { "unlock:" + it.id }) { platform ->
                            UnlockFilterChip(
                                label = platform.displayName,
                                active = unlockFilter == platform.id,
                                onClick = { unlockFilter = if (unlockFilter == platform.id) "" else platform.id }
                            )
                        }
                    }

                    if (currentGroup != null) {
                        Text(
                            text = strings.proxiesGroupLine(currentGroup.type, currentGroup.now),
                            fontSize = 13.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(horizontal = 18.dp, vertical = 4.dp)
                        )
                        // Filter keeps the list order; nodes without a badge for the platform drop out.
                        val visibleNodes = currentGroup.all.filter { node ->
                            unlockFilter == "" ||
                                UnlockPlatform.best(ui.unlockSnapshots[node].orEmpty(), UnlockPlatform.fromId(unlockFilter) ?: return@filter true) != null
                        }
                        if (visibleNodes.isEmpty()) {
                            Text(
                                text = strings.unlockFilterEmpty,
                                fontSize = 13.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.padding(horizontal = 18.dp, vertical = 8.dp)
                            )
                        }
                        LazyColumn(
                            contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 6.dp, bottom = 110.dp),
                            verticalArrangement = Arrangement.spacedBy(8.dp)
                        ) {
                            items(visibleNodes, key = { "${currentGroup.name}:$it" }) { node ->
                                val unlockBadges = ui.unlockSnapshots[node].orEmpty()
                                val isSelected = node == currentGroup.now
                                val delayMs = currentGroup.delays[node] ?: 0
                                val hist = ui.delayHistory[node].orEmpty()
                                Surface(
                                    shape = RoundedCornerShape(16.dp),
                                    color = if (isSelected) MaterialTheme.colorScheme.primary.copy(alpha = 0.45f)
                                    else MaterialTheme.colorScheme.surface.copy(alpha = 0.85f),
                                    border = BorderStroke(
                                        1.dp,
                                        if (isSelected) JBoxPalette.Emerald else MaterialTheme.colorScheme.outline.copy(alpha = 0.5f)
                                    ),
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .clickable { onSelectNode(currentGroup.name, node) }
                                ) {
                                    Row(
                                        modifier = Modifier
                                            .fillMaxWidth()
                                            .padding(horizontal = 14.dp, vertical = 13.dp),
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.SpaceBetween
                                    ) {
                                        Column(modifier = Modifier.weight(1f)) {
                                            Text(
                                                text = (if (isSelected) "● " else "") + node,
                                                fontSize = 14.sp,
                                                fontWeight = if (isSelected) FontWeight.SemiBold else FontWeight.Normal,
                                                color = MaterialTheme.colorScheme.onSurface,
                                                maxLines = 1,
                                                overflow = TextOverflow.Ellipsis
                                            )
                                            if (unlockBadges.isNotEmpty()) {
                                                Spacer(Modifier.height(4.dp))
                                                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                                    for (platform in UnlockPlatform.entries) {
                                                        val badge = UnlockPlatform.best(unlockBadges, platform) ?: continue
                                                        val unlocked = badge.status == "unlocked"
                                                        Surface(
                                                            shape = RoundedCornerShape(5.dp),
                                                            color = platform.color.copy(alpha = if (unlocked) 0.22f else 0.10f),
                                                            border = BorderStroke(
                                                                1.dp,
                                                                platform.color.copy(alpha = if (unlocked) 0.9f else 0.45f)
                                                            )
                                                        ) {
                                                            Text(
                                                                // e.g. "NF US" (unlocked with region), "GPT" , "D+~" (restricted)
                                                                text = platform.short +
                                                                    (if (unlocked) badge.region.take(2).uppercase() else "~"),
                                                                fontSize = 10.sp,
                                                                fontWeight = FontWeight.SemiBold,
                                                                color = if (unlocked) platform.color else platform.color.copy(alpha = 0.7f),
                                                                lineHeight = 12.sp,
                                                                modifier = Modifier.padding(horizontal = 5.dp, vertical = 1.dp)
                                                            )
                                                        }
                                                    }
                                                }
                                            }
                                            if (hist.isNotEmpty()) {
                                                Spacer(Modifier.height(2.dp))
                                                Text(
                                                    text = strings.proxiesRecent(hist.size) +
                                                        hist.joinToString(" → ") { "${it.delayMs}ms" },
                                                    fontSize = 11.sp,
                                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                                    maxLines = 1,
                                                    overflow = TextOverflow.Ellipsis
                                                )
                                            }
                                        }
                                        Text(
                                            text = when {
                                                delayMs < 0 -> strings.delayTimeout
                                                delayMs == 0 -> strings.delayTest
                                                else -> "${delayMs} ms"
                                            },
                                            fontSize = 13.sp,
                                            color = when {
                                                delayMs < 0 -> JBoxPalette.ErrorRed
                                                delayMs == 0 -> MaterialTheme.colorScheme.onSurfaceVariant
                                                delayMs < ui.settings.latencyLowMs -> JBoxPalette.Emerald
                                                delayMs < ui.settings.latencyMedMs -> JBoxPalette.WarningOrange
                                                else -> JBoxPalette.ErrorRed
                                            },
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

            1 -> {
                // 规则
                val allRules = ui.settings.customRules + AndroidSettings.defaultChinaRules
                LazyColumn(
                    contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 110.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    item {
                        Surface(
                            shape = CircleShape,
                            color = MaterialTheme.colorScheme.primary.copy(alpha = 0.55f),
                            border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { showAddRuleDialog = true }
                        ) {
                            Box(
                                modifier = Modifier.padding(vertical = 13.dp),
                                contentAlignment = Alignment.Center
                            ) {
                                Text(strings.addRuleButton, fontSize = 16.sp, fontWeight = FontWeight.SemiBold, color = Color.White)
                            }
                        }
                    }
                    item {
                        Text(
                            text = strings.myRulesHint,
                            fontSize = 13.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                    item {
                        Text(
                            text = strings.defaultRulesTitle,
                            fontSize = 15.sp,
                            fontWeight = FontWeight.Medium,
                            color = MaterialTheme.colorScheme.onBackground
                        )
                    }
                    item {
                        GlassCard {
                            allRules.forEachIndexed { idx, rule ->
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(vertical = 10.dp),
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.SpaceBetween
                                ) {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        modifier = Modifier.weight(1f)
                                    ) {
                                        Surface(
                                            shape = CircleShape,
                                            color = MaterialTheme.colorScheme.surfaceVariant
                                        ) {
                                            Text(
                                                text = if (rule.type == "domainSuffix") "domainSuf" else rule.type,
                                                fontSize = 12.sp,
                                                color = JBoxPalette.AccentBlue,
                                                modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp)
                                            )
                                        }
                                        Spacer(Modifier.width(10.dp))
                                        Text(
                                            text = if (rule.isDefault && rule.type == "final") strings.ruleFinalTraffic else rule.value,
                                            fontSize = 15.sp,
                                            color = MaterialTheme.colorScheme.onSurface,
                                            maxLines = 1,
                                            overflow = TextOverflow.Ellipsis
                                        )
                                    }
                                    Row(verticalAlignment = Alignment.CenterVertically) {
                                        Text(
                                            text = when (rule.action) {
                                                "direct" -> strings.actionDirect
                                                "reject" -> strings.actionReject
                                                else -> strings.actionProxy
                                            },
                                            fontSize = 14.sp,
                                            fontWeight = FontWeight.Medium,
                                            color = when (rule.action) {
                                                "direct" -> JBoxPalette.Emerald
                                                "reject" -> JBoxPalette.ErrorRed
                                                else -> JBoxPalette.AccentBlue
                                            }
                                        )
                                        if (!rule.isDefault) {
                                            Spacer(Modifier.width(10.dp))
                                            Text(
                                                text = "✕",
                                                fontSize = 14.sp,
                                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                                modifier = Modifier.clickable { onDeleteRule(rule.id) }
                                            )
                                        }
                                    }
                                }
                                if (idx < allRules.lastIndex) {
                                    HorizontalDivider(color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f))
                                }
                            }
                        }
                    }
                }
            }

            2 -> {
                // DNS
                Column(
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(16.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp)
                ) {
                    Text(
                        text = strings.dnsPolicyTitle,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onBackground
                    )
                    GlassCard(modifier = Modifier.clickable { showDnsDialog = true }) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 8.dp),
                            verticalAlignment = Alignment.Top
                        ) {
                            Text(
                                text = strings.dnsDirectLabel,
                                fontSize = 15.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.width(86.dp)
                            )
                            Column {
                                Text(
                                    text = ui.prefs.directDns.ifBlank { strings.dnsDirectDefault },
                                    fontSize = 16.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = MaterialTheme.colorScheme.onSurface
                                )
                                Spacer(Modifier.height(4.dp))
                                Text(
                                    text = strings.dnsDirectHint,
                                    fontSize = 13.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                        }
                        HorizontalDivider(
                            modifier = Modifier.padding(vertical = 10.dp),
                            color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f)
                        )
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = strings.dnsProxyLabel,
                                fontSize = 15.sp,
                                color = MaterialTheme.colorScheme.onSurfaceVariant,
                                modifier = Modifier.width(86.dp)
                            )
                            Text(
                                text = ui.prefs.proxyDns.ifBlank { strings.dnsProxyDefault },
                                fontSize = 16.sp,
                                fontWeight = FontWeight.Medium,
                                color = MaterialTheme.colorScheme.onSurface
                            )
                        }
                    }
                }
            }
        }
    }

    if (showAddRuleDialog) {
        var typeIdx by remember { mutableIntStateOf(0) }
        val types = listOf(
            "domainSuffix" to strings.ruleTypeDomainSuffix,
            "domain" to strings.ruleTypeDomain,
            "domainKeyword" to strings.ruleTypeKeyword,
            "ipCidr" to strings.ruleTypeIpCidr
        )
        var actionIdx by remember { mutableIntStateOf(0) }
        val actions = listOf(
            "proxy" to strings.actionProxy,
            "direct" to strings.actionDirect,
            "reject" to strings.actionReject
        )
        var value by remember { mutableStateOf("") }

        AlertDialog(
            onDismissRequest = { showAddRuleDialog = false },
            title = { Text(strings.addRuleDialogTitle) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    PillSegmentedControl(
                        items = types.map { it.second },
                        selectedIndex = typeIdx,
                        onSelect = { typeIdx = it }
                    )
                    OutlinedTextField(
                        value = value,
                        onValueChange = { value = it },
                        label = { Text(strings.ruleValueLabel) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    PillSegmentedControl(
                        items = actions.map { it.second },
                        selectedIndex = actionIdx,
                        onSelect = { actionIdx = it }
                    )
                }
            },
            confirmButton = {
                Button(
                    enabled = value.isNotBlank(),
                    onClick = {
                        onAddRule(types[typeIdx].first, value, actions[actionIdx].first)
                        showAddRuleDialog = false
                    }
                ) { Text(strings.add) }
            },
            dismissButton = {
                TextButton(onClick = { showAddRuleDialog = false }) { Text(strings.cancel) }
            }
        )
    }

    if (showDnsDialog) {
        var dDns by remember { mutableStateOf(ui.prefs.directDns) }
        var pDns by remember { mutableStateOf(ui.prefs.proxyDns) }
        AlertDialog(
            onDismissRequest = { showDnsDialog = false },
            title = { Text(strings.editDnsDialogTitle) },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    OutlinedTextField(
                        value = dDns,
                        onValueChange = { dDns = it },
                        label = { Text(strings.dnsDirectFieldLabel) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                    OutlinedTextField(
                        value = pDns,
                        onValueChange = { pDns = it },
                        label = { Text(strings.dnsProxyFieldLabel) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )
                }
            },
            confirmButton = {
                Button(onClick = {
                    onSaveDns(dDns, pDns)
                    showDnsDialog = false
                }) { Text(strings.save) }
            },
            dismissButton = {
                TextButton(onClick = { showDnsDialog = false }) { Text(strings.cancel) }
            }
        )
    }
}
