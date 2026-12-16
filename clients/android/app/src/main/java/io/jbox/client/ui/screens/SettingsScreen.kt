package io.jbox.client.ui.screens

import android.Manifest
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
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
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.rounded.KeyboardArrowRight
import androidx.compose.material.icons.rounded.Add
import androidx.compose.material.icons.rounded.Check
import androidx.compose.material.icons.rounded.Close
import androidx.compose.material.icons.rounded.Delete
import androidx.compose.material.icons.rounded.Refresh
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Checkbox
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.LinearProgressIndicator
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.rememberModalBottomSheetState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalClipboardManager
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import com.journeyapps.barcodescanner.ScanContract
import com.journeyapps.barcodescanner.ScanOptions
import io.jbox.client.BuildConfig
import io.jbox.client.core.AndroidSettings
import io.jbox.client.ui.InstalledAppItem
import io.jbox.client.ui.MainUiState
import io.jbox.client.ui.theme.EmeraldSwitch
import io.jbox.client.ui.theme.GlassCard
import io.jbox.client.ui.theme.JBoxPalette
import io.jbox.client.ui.theme.LocalJBoxStrings
import io.jbox.client.ui.theme.PillSegmentedControl
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    onPairServer: (String, String, () -> Unit) -> Unit,
    onImportRaw: (String, () -> Unit) -> Unit,
    onImportUri: (Uri, () -> Unit) -> Unit,
    onSelectProfile: (String) -> Unit,
    onSyncProfile: (String) -> Unit,
    onDeleteProfile: (String) -> Unit,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onLoadInstalledApps: () -> Unit,
    onCheckUpdates: () -> Unit,
    onDownloadUpdate: () -> Unit,
    onDismissUpdate: () -> Unit,
    onShowToast: (String) -> Unit
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val strings = LocalJBoxStrings.current
    var subTab by remember { mutableIntStateOf(0) } // 0: 配置, 1: 设置
    var showAddConfigSheet by remember { mutableStateOf(false) }
    var showSystemSettingsSheet by remember { mutableStateOf(false) }
    var showWifiDialog by remember { mutableStateOf(false) }
    var showAppPickerDialog by remember { mutableStateOf(false) }
    var resumeTick by remember { mutableIntStateOf(0) }

    DisposableEffect(lifecycleOwner) {
        val obs = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME) {
                resumeTick++
            }
        }
        lifecycleOwner.lifecycle.addObserver(obs)
        onDispose { lifecycleOwner.lifecycle.removeObserver(obs) }
    }

    val locationPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) {
            onUpdateSettings { it.copy(wifiPauseEnabled = true) }
        } else {
            onShowToast("需要定位权限才能读取当前 Wi-Fi 名称（Android 系统限制）")
        }
    }

    // If a jbox://pair deep link arrived, open Add Config sheet automatically
    LaunchedEffect(ui.pendingPairLink) {
        if (!ui.pendingPairLink.isNullOrBlank()) {
            subTab = 0
            showAddConfigSheet = true
        }
    }

    val notificationsAllowed = remember(showSystemSettingsSheet, resumeTick) {
        NotificationManagerCompat.from(context).areNotificationsEnabled()
    }
    val batteryUnrestricted = remember(showSystemSettingsSheet, resumeTick) {
        isIgnoringBatteryOptimizations(context)
    }
    val pendingSystemCount = remember(notificationsAllowed, batteryUnrestricted) {
        (if (notificationsAllowed) 0 else 1) + (if (batteryUnrestricted) 0 else 1)
    }

    val filePicker = rememberLauncherForActivityResult(
        contract = ActivityResultContracts.OpenDocument()
    ) { uri ->
        if (uri != null) {
            onImportUri(uri) { showAddConfigSheet = false }
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .statusBarsPadding()
    ) {
        // Top Bar: [ 配置 | 设置 ]          v0.2.0
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 16.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            PillSegmentedControl(
                items = listOf(strings.settingsConfigTab, strings.settingsAppTab),
                selectedIndex = subTab,
                onSelect = { subTab = it },
                compact = true
            )
            Text(
                text = "v${BuildConfig.VERSION_NAME}",
                fontSize = 14.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }

        if (subTab == 0) {
            ConfigTabContent(
                ui = ui,
                vpn = vpn,
                pendingSystemCount = pendingSystemCount,
                onOpenAddConfig = { showAddConfigSheet = true },
                onSelectProfile = onSelectProfile,
                onSyncProfile = onSyncProfile,
                onDeleteProfile = onDeleteProfile,
                onUpdateSettings = { tf ->
                    val next = tf(ui.settings)
                    if (!ui.settings.wifiPauseEnabled && next.wifiPauseEnabled) {
                        val hasLoc = ContextCompat.checkSelfPermission(
                            context, Manifest.permission.ACCESS_FINE_LOCATION
                        ) == PackageManager.PERMISSION_GRANTED
                        if (!hasLoc) {
                            locationPermLauncher.launch(Manifest.permission.ACCESS_FINE_LOCATION)
                            return@ConfigTabContent
                        }
                    }
                    onUpdateSettings(tf)
                },
                onOpenWifiManager = { showWifiDialog = true },
                onOpenAppPicker = {
                    onLoadInstalledApps()
                    showAppPickerDialog = true
                },
                onOpenSystemSettings = { showSystemSettingsSheet = true }
            )
        } else {
            AppSettingsTabContent(
                ui = ui,
                onUpdateSettings = onUpdateSettings,
                onCheckUpdates = onCheckUpdates
            )
        }
    }

    // Modal 1: 添加配置
    if (showAddConfigSheet) {
        AddConfigBottomSheet(
            initialText = ui.pendingPairLink.orEmpty(),
            busy = ui.busy,
            onDismiss = { showAddConfigSheet = false },
            onPair = { link, code -> onPairServer(link, code) { showAddConfigSheet = false } },
            onImportRaw = { raw -> onImportRaw(raw) { showAddConfigSheet = false } },
            onPickFile = { filePicker.launch(arrayOf("application/json", "text/*", "*/*")) },
            onShowToast = onShowToast
        )
    }

    // Modal 1.5: 发现新版本更新弹窗
    ui.availableUpdate?.let { upd ->
        val sizeMb = if (upd.apkSizeBytes > 0L) {
            String.format("%.1f MB", upd.apkSizeBytes / (1024.0 * 1024.0))
        } else ""
        AlertDialog(
            onDismissRequest = { if (!ui.updateDownloading) onDismissUpdate() },
            title = {
                Text(
                    text = "发现新版本 ${upd.latestTag}",
                    fontWeight = FontWeight.Bold
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        text = buildString {
                            append("当前版本：v${BuildConfig.VERSION_NAME}\n")
                            append("最新版本：${upd.latestTag}")
                            if (sizeMb.isNotEmpty()) append("（$sizeMb）")
                        },
                        fontSize = 14.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    if (upd.releaseNotes.isNotBlank()) {
                        Text(
                            text = upd.releaseNotes.take(400),
                            fontSize = 13.sp,
                            color = MaterialTheme.colorScheme.onSurface
                        )
                    }
                    if (ui.updateDownloading) {
                        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
                            LinearProgressIndicator(
                                progress = { ui.updateProgress / 100f },
                                modifier = Modifier.fillMaxWidth()
                            )
                            Text(
                                text = "正在下载安装包... ${ui.updateProgress}%",
                                fontSize = 12.sp,
                                color = MaterialTheme.colorScheme.primary
                            )
                        }
                    }
                }
            },
            confirmButton = {
                Button(
                    onClick = onDownloadUpdate,
                    enabled = !ui.updateDownloading
                ) {
                    Text(if (ui.updateDownloading) "下载中..." else "立即下载安装")
                }
            },
            dismissButton = {
                Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    val openUrl = upd.apkUrl.ifBlank { upd.releaseUrl }
                    if (openUrl.isNotBlank()) {
                        TextButton(
                            onClick = {
                                runCatching {
                                    context.startActivity(
                                        Intent(Intent.ACTION_VIEW, Uri.parse(openUrl))
                                            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
                                    )
                                }
                            },
                            enabled = !ui.updateDownloading
                        ) {
                            Text("浏览器打开")
                        }
                    }
                    TextButton(
                        onClick = onDismissUpdate,
                        enabled = !ui.updateDownloading
                    ) {
                        Text("稍后")
                    }
                }
            }
        )
    }

    // Modal 2: 系统设置
    if (showSystemSettingsSheet) {
        SystemSettingsBottomSheet(
            notificationsAllowed = notificationsAllowed,
            batteryUnrestricted = batteryUnrestricted,
            alwaysOnDone = ui.settings.alwaysOnVpnDone,
            onDismiss = { showSystemSettingsSheet = false },
            onOpenNotificationSettings = { openNotificationSettings(context) },
            onOpenBatterySettings = { openBatteryOptimizationSettings(context) },
            onOpenVpnSettings = { openVpnSettings(context) },
            onToggleAlwaysOnDone = {
                onUpdateSettings { it.copy(alwaysOnVpnDone = !it.alwaysOnVpnDone) }
            }
        )
    }

    // Dialog 3: Wi-Fi 管理
    if (showWifiDialog) {
        WifiSsidManagerDialog(
            ssids = ui.settings.pauseWifiSsids,
            onDismiss = { showWifiDialog = false },
            onAddSsid = { ssid ->
                val clean = ssid.trim()
                if (clean.isNotEmpty() && !ui.settings.pauseWifiSsids.contains(clean)) {
                    onUpdateSettings { it.copy(pauseWifiSsids = it.pauseWifiSsids + clean) }
                }
            },
            onRemoveSsid = { ssid ->
                onUpdateSettings { it.copy(pauseWifiSsids = it.pauseWifiSsids.filterNot { s -> s == ssid }) }
            }
        )
    }

    // Dialog 4: 选择 App
    if (showAppPickerDialog) {
        AppPickerDialog(
            apps = ui.installedApps,
            selected = ui.settings.selectedApps,
            onDismiss = { showAppPickerDialog = false },
            onToggleApp = { pkg ->
                onUpdateSettings { s ->
                    val next = if (pkg in s.selectedApps) s.selectedApps - pkg else s.selectedApps + pkg
                    s.copy(selectedApps = next)
                }
            }
        )
    }
}

@Composable
private fun ConfigTabContent(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    pendingSystemCount: Int,
    onOpenAddConfig: () -> Unit,
    onSelectProfile: (String) -> Unit,
    onSyncProfile: (String) -> Unit,
    onDeleteProfile: (String) -> Unit,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onOpenWifiManager: () -> Unit,
    onOpenAppPicker: () -> Unit,
    onOpenSystemSettings: () -> Unit
) {
    LazyColumn(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp)
    ) {
        // Card 1: 配置
        item {
            GlassCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = "配置",
                        fontSize = 18.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    IconButton(
                        onClick = onOpenAddConfig,
                        modifier = Modifier.size(32.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Rounded.Add,
                            contentDescription = "添加配置",
                            tint = JBoxPalette.AccentBlue
                        )
                    }
                }

                if (ui.profiles.isEmpty()) {
                    Spacer(modifier = Modifier.height(6.dp))
                    Text(
                        text = "还没有配置，点右上角 + 添加",
                        fontSize = 14.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant,
                        modifier = Modifier.clickable { onOpenAddConfig() }
                    )
                } else {
                    Spacer(modifier = Modifier.height(8.dp))
                    ui.profiles.forEachIndexed { idx, prof ->
                        if (idx > 0) {
                            HorizontalDivider(
                                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                                modifier = Modifier.padding(vertical = 8.dp)
                            )
                        }
                        val active = prof.id == ui.prefs.activeProfileId
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { onSelectProfile(prof.id) },
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Box(
                                modifier = Modifier
                                    .size(10.dp)
                                    .clip(CircleShape)
                                    .background(if (active) JBoxPalette.Emerald else Color.Transparent)
                            )
                            Spacer(modifier = Modifier.width(10.dp))
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = prof.name.ifBlank { "未命名配置" },
                                    fontSize = 15.sp,
                                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                    color = MaterialTheme.colorScheme.onSurface,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                Text(
                                    text = "${prof.nodeCount} 个节点 · ${if (prof.isOffline) "离线备份" else "路由器配对"}",
                                    fontSize = 12.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                            if (!prof.isOffline) {
                                IconButton(
                                    onClick = { onSyncProfile(prof.id) },
                                    modifier = Modifier.size(32.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Rounded.Refresh,
                                        contentDescription = "同步",
                                        tint = JBoxPalette.AccentBlue,
                                        modifier = Modifier.size(18.dp)
                                    )
                                }
                            }
                            IconButton(
                                onClick = { onDeleteProfile(prof.id) },
                                modifier = Modifier.size(32.dp)
                            ) {
                                Icon(
                                    imageVector = Icons.Rounded.Delete,
                                    contentDescription = "删除",
                                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                                    modifier = Modifier.size(18.dp)
                                )
                            }
                        }
                    }
                }
            }
        }

        // Card 2: 连接指定 Wi-Fi 暂停 VPN
        item {
            GlassCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = "连接指定 Wi-Fi 暂停 VPN",
                        fontSize = 17.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.weight(1f)
                    )
                    EmeraldSwitch(
                        checked = ui.settings.wifiPauseEnabled,
                        onCheckedChange = { checked ->
                            onUpdateSettings { it.copy(wifiPauseEnabled = checked) }
                        }
                    )
                }
                Spacer(modifier = Modifier.height(4.dp))
                val vpnHint = if (vpn.status == VpnStatus.CONNECTED) "VPN 运行中" else "VPN 未启动"
                Text(
                    text = "离开指定 Wi-Fi 后自动恢复连接  $vpnHint",
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 12.dp)
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onOpenWifiManager() },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = "Wi-Fi 管理",
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = "${ui.settings.pauseWifiSsids.size} 个网络",
                            fontSize = 15.sp,
                            color = JBoxPalette.Emerald
                        )
                        Icon(
                            imageVector = Icons.AutoMirrored.Rounded.KeyboardArrowRight,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                }
            }
        }

        // Card 3: 指定 App 进 / 不进 VPN
        item {
            GlassCard {
                Text(
                    text = "指定 App 进 / 不进 VPN",
                    fontSize = 17.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.onSurface
                )
                Spacer(modifier = Modifier.height(12.dp))
                PillSegmentedControl(
                    items = listOf("只让选中的走", "选中的不走"),
                    selectedIndex = if (ui.settings.perAppMode == AndroidSettings.PER_APP_ALLOW) 0 else 1,
                    onSelect = { idx ->
                        val mode = if (idx == 0) AndroidSettings.PER_APP_ALLOW else AndroidSettings.PER_APP_DISALLOW
                        onUpdateSettings { it.copy(perAppMode = mode) }
                    },
                    modifier = Modifier.fillMaxWidth()
                )
                Spacer(modifier = Modifier.height(10.dp))
                Text(
                    text = "没选 App 时，所有 App 都进 VPN",
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 12.dp)
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onOpenAppPicker() },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = "选择 App",
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = "${ui.settings.selectedApps.size} 个 App",
                            fontSize = 15.sp,
                            color = JBoxPalette.Emerald
                        )
                        Icon(
                            imageVector = Icons.AutoMirrored.Rounded.KeyboardArrowRight,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                }
            }
        }

        // Card 4: IPv6 / 关闭 QUIC / 直连不进内核 / Google CN 域名重写 / 系统设置
        item {
            GlassCard {
                SwitchRowWithSubtitle(
                    title = "IPv6",
                    subtitle = null,
                    checked = ui.settings.ipv6Enabled,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(ipv6Enabled = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                SwitchRowWithSubtitle(
                    title = "关闭 QUIC",
                    subtitle = "HTTP/3 走 UDP 不进过滤，关闭后 App 自动回退 TCP",
                    checked = ui.settings.blockQuic,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(blockQuic = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                SwitchRowWithSubtitle(
                    title = "直连不进内核",
                    subtitle = "有些 App 异常（如 QQ 浏览器、夸克等），请保持开启",
                    checked = ui.settings.directBypassCore,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(directBypassCore = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                SwitchRowWithSubtitle(
                    title = "Google CN 域名重写",
                    subtitle = "在中国大陆境内 Google Play 异常时打开",
                    checked = ui.settings.googleCnRewrite,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(googleCnRewrite = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onOpenSystemSettings() }
                        .padding(vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = "系统设置",
                        fontSize = 16.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = if (pendingSystemCount > 0) "$pendingSystemCount 项待设置" else "已就绪",
                            fontSize = 15.sp,
                            color = if (pendingSystemCount > 0) JBoxPalette.WarningOrange else JBoxPalette.Emerald
                        )
                        Icon(
                            imageVector = Icons.AutoMirrored.Rounded.KeyboardArrowRight,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun AppSettingsTabContent(
    ui: MainUiState,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onCheckUpdates: () -> Unit
) {
    val strings = LocalJBoxStrings.current
    LazyColumn(
        contentPadding = PaddingValues(start = 16.dp, end = 16.dp, top = 4.dp, bottom = 112.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp)
    ) {
        item {
            GlassCard {
                Text(
                    text = strings.languageTitle,
                    fontSize = 17.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.onSurface
                )
                Spacer(modifier = Modifier.height(10.dp))
                val langIndex = when (ui.settings.language) {
                    "en" -> 0
                    "zh-TW" -> 1
                    else -> 2
                }
                PillSegmentedControl(
                    items = listOf("English", "繁體", "简体"),
                    selectedIndex = langIndex,
                    onSelect = { idx ->
                        val lang = when (idx) {
                            0 -> "en"
                            1 -> "zh-TW"
                            else -> "zh-CN"
                        }
                        onUpdateSettings { it.copy(language = lang) }
                    },
                    modifier = Modifier.fillMaxWidth()
                )

                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 14.dp)
                )

                Text(
                    text = strings.themeTitle,
                    fontSize = 17.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.onSurface
                )
                Spacer(modifier = Modifier.height(10.dp))
                val themeIndex = when (ui.settings.themeMode) {
                    "light" -> 1
                    "dark" -> 2
                    else -> 0
                }
                PillSegmentedControl(
                    items = listOf(strings.themeSystem, strings.themeLight, strings.themeDark),
                    selectedIndex = themeIndex,
                    onSelect = { idx ->
                        val mode = when (idx) {
                            1 -> "light"
                            2 -> "dark"
                            else -> "system"
                        }
                        onUpdateSettings { it.copy(themeMode = mode) }
                    },
                    modifier = Modifier.fillMaxWidth()
                )
            }
        }

        item {
            GlassCard {
                SwitchRowWithSubtitle(
                    title = strings.backgroundTitle,
                    subtitle = null,
                    checked = ui.settings.backgroundEnabled,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(backgroundEnabled = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 12.dp)
                )
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onCheckUpdates() }
                        .padding(vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween
                ) {
                    Text(
                        text = strings.checkUpdatesTitle,
                        fontSize = 17.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        ui.availableUpdate?.let { upd ->
                            Text(
                                text = "发现 ${upd.latestTag}",
                                fontSize = 13.sp,
                                color = JBoxPalette.Emerald,
                                modifier = Modifier.padding(end = 4.dp)
                            )
                        }
                        Icon(
                            imageVector = Icons.AutoMirrored.Rounded.KeyboardArrowRight,
                            contentDescription = null,
                            tint = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun SwitchRowWithSubtitle(
    title: String,
    subtitle: String?,
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit
) {
    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = title,
                fontSize = 17.sp,
                fontWeight = FontWeight.SemiBold,
                color = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.weight(1f)
            )
            EmeraldSwitch(checked = checked, onCheckedChange = onCheckedChange)
        }
        if (!subtitle.isNullOrBlank()) {
            Spacer(modifier = Modifier.height(2.dp))
            Text(
                text = subtitle,
                fontSize = 13.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis
            )
        }
    }
}

private fun extractEmbeddedPairCode(raw: String): String {
    val s = raw.trim()
    if (!s.startsWith("jbox://", ignoreCase = true) &&
        !s.startsWith("http://", ignoreCase = true) &&
        !s.startsWith("https://", ignoreCase = true)
    ) return ""
    return runCatching {
        val uri = Uri.parse(s)
        for (key in listOf("code", "pairCode", "pairingCode", "p")) {
            val v = uri.getQueryParameter(key)?.trim().orEmpty()
            if (v.isNotEmpty() &&
                !v.equals("undefined", ignoreCase = true) &&
                !v.equals("null", ignoreCase = true) &&
                !v.equals("none", ignoreCase = true)
            ) {
                return@runCatching v
            }
        }
        ""
    }.getOrDefault("")
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun AddConfigBottomSheet(
    initialText: String,
    busy: Boolean,
    onDismiss: () -> Unit,
    onPair: (String, String) -> Unit,
    onImportRaw: (String) -> Unit,
    onPickFile: () -> Unit,
    onShowToast: (String) -> Unit
) {
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    var input by remember(initialText) { mutableStateOf(initialText) }
    var pairCode by remember(initialText) { mutableStateOf(extractEmbeddedPairCode(initialText)) }
    val trimmed = input.trim()
    val looksLikePairUrl = trimmed.startsWith("jbox://", ignoreCase = true) ||
        trimmed.startsWith("http://", ignoreCase = true) ||
        trimmed.startsWith("https://", ignoreCase = true)

    val qrScanLauncher = rememberLauncherForActivityResult(ScanContract()) { result ->
        val contents = result.contents?.trim().orEmpty()
        if (contents.isEmpty()) return@rememberLauncherForActivityResult
        input = contents
        val isUrl = contents.startsWith("jbox://", ignoreCase = true) ||
            contents.startsWith("http://", ignoreCase = true) ||
            contents.startsWith("https://", ignoreCase = true)
        if (isUrl) {
            val embedded = extractEmbeddedPairCode(contents)
            if (embedded.isNotEmpty()) {
                pairCode = embedded
                onPair(contents, embedded)
            } else {
                onShowToast("已扫描路由器链接，请输入面板上的 4 位配对码后点击「立即导入」")
            }
        } else if (contents.startsWith("{")) {
            onImportRaw(contents)
        } else {
            onShowToast("已扫描内容，请确认后点击「立即导入」")
        }
    }

    fun startQrScan() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt("将路由器 J-Box 二维码对准取景框")
            setBeepEnabled(false)
            setOrientationLocked(true)
        }
        qrScanLauncher.launch(options)
    }

    val cameraPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) {
            startQrScan()
        } else {
            onShowToast("需要相机权限才能扫码导入")
        }
    }

    fun onTapScanQr() {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
            PackageManager.PERMISSION_GRANTED
        ) {
            startQrScan()
        } else {
            cameraPermLauncher.launch(Manifest.permission.CAMERA)
        }
    }

    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = MaterialTheme.colorScheme.background,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp, vertical = 4.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = "添加配置",
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Spacer(modifier = Modifier.height(2.dp))
                    Text(
                        text = "节点分流、本地分流都从这里导入",
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                IconButton(onClick = onDismiss) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = "关闭",
                        tint = MaterialTheme.colorScheme.onSurface
                    )
                }
            }

            Spacer(modifier = Modifier.height(14.dp))

            OutlinedTextField(
                value = input,
                onValueChange = { input = it },
                placeholder = {
                    Text(
                        text = "粘贴路由器配对链接、离线备份 JSON 或分享链接，一行一条",
                        fontSize = 14.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                },
                minLines = 5,
                maxLines = 7,
                shape = RoundedCornerShape(20.dp),
                colors = OutlinedTextFieldDefaults.colors(
                    focusedContainerColor = MaterialTheme.colorScheme.surface,
                    unfocusedContainerColor = MaterialTheme.colorScheme.surface,
                    focusedBorderColor = MaterialTheme.colorScheme.primary,
                    unfocusedBorderColor = MaterialTheme.colorScheme.outline.copy(alpha = 0.5f)
                ),
                modifier = Modifier.fillMaxWidth()
            )

            if (looksLikePairUrl) {
                Spacer(modifier = Modifier.height(10.dp))
                OutlinedTextField(
                    value = pairCode,
                    onValueChange = { pairCode = it.take(8) },
                    label = { Text("路由器配对码（若链接中已包含可留空）") },
                    singleLine = true,
                    shape = RoundedCornerShape(16.dp),
                    modifier = Modifier.fillMaxWidth()
                )
            }

            Spacer(modifier = Modifier.height(12.dp))
            Text(
                text = "扫码导入路由器配置时，请连接同一局域网，或确认可通过公网访问路由器面板。",
                fontSize = 13.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )

            Spacer(modifier = Modifier.height(16.dp))

            if (trimmed.isNotEmpty()) {
                Button(
                    onClick = {
                        if (looksLikePairUrl) onPair(trimmed, pairCode.trim())
                        else onImportRaw(trimmed)
                    },
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.fillMaxWidth(),
                    contentPadding = PaddingValues(vertical = 13.dp)
                ) {
                    Text(
                        text = if (busy) "导入中..." else "立即导入",
                        fontSize = 15.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }
                Spacer(modifier = Modifier.height(10.dp))
            }

            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Button(
                    onClick = { onTapScanQr() },
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(vertical = 12.dp)
                ) {
                    Text(
                        text = "扫码导入",
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }

                Button(
                    onClick = {
                        val clip = clipboard.getText()?.text?.trim().orEmpty()
                        if (clip.isEmpty()) {
                            onShowToast("剪贴板为空")
                        } else {
                            input = clip
                            val embedded = extractEmbeddedPairCode(clip)
                            if (embedded.isNotEmpty()) {
                                pairCode = embedded
                            }
                            if (clip.startsWith("{")) {
                                onImportRaw(clip)
                            }
                        }
                    },
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(vertical = 12.dp)
                ) {
                    Text(
                        text = "粘贴配置",
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }

                Button(
                    onClick = onPickFile,
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(vertical = 12.dp)
                ) {
                    Text(
                        text = "选择文件",
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }
            }

            Spacer(modifier = Modifier.height(24.dp))
        }
    }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SystemSettingsBottomSheet(
    notificationsAllowed: Boolean,
    batteryUnrestricted: Boolean,
    alwaysOnDone: Boolean,
    onDismiss: () -> Unit,
    onOpenNotificationSettings: () -> Unit,
    onOpenBatterySettings: () -> Unit,
    onOpenVpnSettings: () -> Unit,
    onToggleAlwaysOnDone: () -> Unit
) {
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = MaterialTheme.colorScheme.background,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 20.dp, vertical = 4.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = "系统设置",
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Spacer(modifier = Modifier.height(2.dp))
                    Text(
                        text = "以下设置由系统掌管，只有你能改",
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                IconButton(onClick = onDismiss) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = "关闭",
                        tint = MaterialTheme.colorScheme.onSurface
                    )
                }
            }

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 12.dp)
            )

            SystemSettingItemRow(
                title = "允许通知",
                subtitle = "关了系统会把 VPN 当后台程序清理",
                badgeText = if (notificationsAllowed) "✓ 已允许" else "ⓘ 待设置",
                badgeDone = notificationsAllowed,
                onBadgeClick = null,
                onActionClick = onOpenNotificationSettings
            )

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 14.dp)
            )

            SystemSettingItemRow(
                title = "不受电池优化限制",
                subtitle = "熄屏后不会为了省电冻结 VPN",
                badgeText = if (batteryUnrestricted) "✓ 已允许" else "ⓘ 待设置",
                badgeDone = batteryUnrestricted,
                onBadgeClick = null,
                onActionClick = onOpenBatterySettings
            )

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 14.dp)
            )

            SystemSettingItemRow(
                title = "系统「始终开启的 VPN」",
                subtitle = "不是必须，后台老断线时再开",
                badgeText = if (alwaysOnDone) "✓ 已标记完成" else "ⓘ 设好了，标记完成",
                badgeDone = alwaysOnDone,
                onBadgeClick = onToggleAlwaysOnDone,
                onActionClick = onOpenVpnSettings
            )

            Spacer(modifier = Modifier.height(28.dp))
        }
    }
}

@Composable
private fun SystemSettingItemRow(
    title: String,
    subtitle: String,
    badgeText: String,
    badgeDone: Boolean,
    onBadgeClick: (() -> Unit)?,
    onActionClick: () -> Unit
) {
    Column(modifier = Modifier.fillMaxWidth()) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = title,
                fontSize = 18.sp,
                fontWeight = FontWeight.SemiBold,
                color = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.weight(1f)
            )
            Surface(
                shape = CircleShape,
                color = MaterialTheme.colorScheme.surfaceVariant,
                modifier = if (onBadgeClick != null) Modifier.clickable { onBadgeClick() } else Modifier
            ) {
                Text(
                    text = badgeText,
                    fontSize = 12.sp,
                    color = if (badgeDone) JBoxPalette.Emerald else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp)
                )
            }
        }
        Spacer(modifier = Modifier.height(6.dp))
        Text(
            text = subtitle,
            fontSize = 13.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        Spacer(modifier = Modifier.height(10.dp))
        Button(
            onClick = onActionClick,
            shape = CircleShape,
            colors = ButtonDefaults.buttonColors(containerColor = Color(0xFF334E73)),
            modifier = Modifier.fillMaxWidth(),
            contentPadding = PaddingValues(vertical = 12.dp)
        ) {
            Text(
                text = "去设置",
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                color = Color.White
            )
        }
    }
}

@Composable
private fun WifiSsidManagerDialog(
    ssids: List<String>,
    onDismiss: () -> Unit,
    onAddSsid: (String) -> Unit,
    onRemoveSsid: (String) -> Unit
) {
    val context = LocalContext.current
    var input by remember { mutableStateOf("") }
    var currentSsidHint by remember { mutableStateOf<String?>(null) }

    @Suppress("DEPRECATION")
    fun readCurrentWifiSsid(): String? {
        val wm = context.applicationContext.getSystemService(Context.WIFI_SERVICE) as? WifiManager ?: return null
        val raw = wm.connectionInfo?.ssid?.trim()?.removePrefix("\"")?.removeSuffix("\"") ?: return null
        return if (raw.isBlank() || raw == "<unknown ssid>") null else raw
    }

    val locLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) {
            val ssid = readCurrentWifiSsid()
            if (ssid != null) {
                input = ssid
                currentSsidHint = null
            } else {
                currentSsidHint = "未检测到已连接的 Wi-Fi（请确认已开启定位开关）"
            }
        } else {
            currentSsidHint = "需要定位权限才能读取当前 Wi-Fi 名称"
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("Wi-Fi 管理") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(
                    text = "连入以下 Wi-Fi（如已装 J-Box 路由器的家庭网络）时自动暂停手机 VPN：",
                    fontSize = 13.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp)
                ) {
                    OutlinedTextField(
                        value = input,
                        onValueChange = { input = it },
                        placeholder = { Text("输入 Wi-Fi 名称 (SSID)") },
                        singleLine = true,
                        modifier = Modifier.weight(1f)
                    )
                    TextButton(
                        onClick = {
                            if (input.isNotBlank()) {
                                onAddSsid(input)
                                input = ""
                            }
                        }
                    ) { Text("添加") }
                }
                TextButton(
                    onClick = {
                        val hasLoc = ContextCompat.checkSelfPermission(
                            context, Manifest.permission.ACCESS_FINE_LOCATION
                        ) == PackageManager.PERMISSION_GRANTED
                        if (hasLoc) {
                            val ssid = readCurrentWifiSsid()
                            if (ssid != null) {
                                input = ssid
                                currentSsidHint = null
                            } else {
                                currentSsidHint = "未检测到已连接的 Wi-Fi（请确认已开启定位开关）"
                            }
                        } else {
                            locLauncher.launch(Manifest.permission.ACCESS_FINE_LOCATION)
                        }
                    },
                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp)
                ) {
                    Text("填入当前 Wi-Fi 名称", fontSize = 13.sp)
                }
                if (currentSsidHint != null) {
                    Text(
                        text = currentSsidHint!!,
                        fontSize = 12.sp,
                        color = JBoxPalette.WarningOrange
                    )
                }
                if (ssids.isEmpty()) {
                    Text("暂未添加 Wi-Fi", fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                } else {
                    ssids.forEach { ssid ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Text(text = ssid, fontSize = 14.sp)
                            IconButton(onClick = { onRemoveSsid(ssid) }, modifier = Modifier.size(28.dp)) {
                                Icon(Icons.Rounded.Delete, contentDescription = "删除", modifier = Modifier.size(16.dp))
                            }
                        }
                    }
                }
            }
        },
        confirmButton = {
            TextButton(onClick = onDismiss) { Text("完成") }
        }
    )
}

@Composable
private fun AppPickerDialog(
    apps: List<InstalledAppItem>,
    selected: Set<String>,
    onDismiss: () -> Unit,
    onToggleApp: (String) -> Unit
) {
    var query by remember { mutableStateOf("") }
    val filtered = remember(apps, query) {
        if (query.isBlank()) apps
        else apps.filter {
            it.label.contains(query, ignoreCase = true) || it.packageName.contains(query, ignoreCase = true)
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text("选择 App（已选 ${selected.size} 个）") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(
                    value = query,
                    onValueChange = { query = it },
                    placeholder = { Text("搜索应用名称或包名") },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                LazyColumn(modifier = Modifier.heightIn(max = 360.dp)) {
                    items(filtered, key = { it.packageName }) { item ->
                        val checked = item.packageName in selected
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { onToggleApp(item.packageName) }
                                .padding(vertical = 4.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Checkbox(checked = checked, onCheckedChange = { onToggleApp(item.packageName) })
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = item.label,
                                    fontSize = 14.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                Text(
                                    text = item.packageName,
                                    fontSize = 11.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                        }
                    }
                }
            }
        },
        confirmButton = {
            TextButton(onClick = onDismiss) { Text("确定") }
        }
    )
}

private fun isIgnoringBatteryOptimizations(context: Context): Boolean {
    val pm = context.getSystemService(Context.POWER_SERVICE) as? PowerManager ?: return true
    return pm.isIgnoringBatteryOptimizations(context.packageName)
}

private fun openNotificationSettings(context: Context) {
    val intent = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS).apply {
        putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }
    runCatching { context.startActivity(intent) }
}

private fun openBatteryOptimizationSettings(context: Context) {
    val intent = Intent(Settings.ACTION_REQUEST_IGNORE_BATTERY_OPTIMIZATIONS).apply {
        data = Uri.parse("package:${context.packageName}")
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }
    runCatching { context.startActivity(intent) }.onFailure {
        runCatching {
            context.startActivity(
                Intent(Settings.ACTION_IGNORE_BATTERY_OPTIMIZATION_SETTINGS).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            )
        }
    }
}

private fun openVpnSettings(context: Context) {
    val intent = Intent(Settings.ACTION_VPN_SETTINGS).apply {
        addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    }
    runCatching { context.startActivity(intent) }
}
