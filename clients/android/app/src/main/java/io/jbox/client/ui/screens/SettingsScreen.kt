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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.foundation.layout.widthIn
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
import androidx.compose.material3.RadioButton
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
import io.jbox.client.ui.theme.JBoxStrings
import io.jbox.client.ui.theme.PillSegmentedControl
import io.jbox.client.vpn.VpnRuntimeState
import io.jbox.client.vpn.VpnStatus
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun SettingsScreen(
    ui: MainUiState,
    vpn: VpnRuntimeState,
    onPairServer: (String, String, () -> Unit) -> Unit,
    onImportRaw: (String, () -> Unit) -> Unit,
    onImportSubscription: (String, String, () -> Unit) -> Unit,
    onImportNodes: (String, String, () -> Unit) -> Unit,
    onToggleSubscription: (String, Boolean) -> Unit,
    onRefreshLocalSub: (String) -> Unit,
    onImportUri: (Uri, () -> Unit) -> Unit,
    onSelectProfile: (String) -> Unit,
    onSyncProfile: (String) -> Unit,
    onDeleteProfile: (String) -> Unit,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onAddChainProxy: (String, String, String) -> Unit,
    onToggleChainProxy: (String, Boolean) -> Unit,
    onDeleteChainProxy: (String) -> Unit,
    onLoadInstalledApps: () -> Unit,
    onClearPendingPairLink: () -> Unit,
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
            onShowToast(strings.toastLocationNeeded)
        }
    }

    // Keep-alive guide: ask for the permission in place, falling back to the app settings page.
    val keepAliveLocationLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (!granted) {
            onShowToast(strings.toastLocationDenied)
            openAppDetailSettings(context)
        }
    }

    val notificationPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (!granted) openNotificationSettings(context)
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
    val locationGranted = remember(showSystemSettingsSheet, resumeTick) {
        ContextCompat.checkSelfPermission(
            context, Manifest.permission.ACCESS_FINE_LOCATION
        ) == PackageManager.PERMISSION_GRANTED
    }
    val pendingSystemCount = remember(notificationsAllowed, batteryUnrestricted, locationGranted, ui.settings.wifiPauseEnabled) {
        var n = 0
        if (!notificationsAllowed) n++
        if (!batteryUnrestricted) n++
        // Location is only mandatory when the Wi-Fi auto-pause feature is on.
        if (ui.settings.wifiPauseEnabled && !locationGranted) n++
        n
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
                onToggleSubscription = onToggleSubscription,
                onRefreshLocalSub = onRefreshLocalSub,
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
                onAddChainProxy = onAddChainProxy,
                onToggleChainProxy = onToggleChainProxy,
                onDeleteChainProxy = onDeleteChainProxy,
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
                onCheckUpdates = onCheckUpdates,
                onShowToast = onShowToast
            )
        }
    }

    // Modal 1: 添加配置
    if (showAddConfigSheet) {
        AddConfigBottomSheet(
            initialText = ui.pendingPairLink.orEmpty(),
            busy = ui.busy,
            onDismiss = {
                showAddConfigSheet = false
                onClearPendingPairLink()
            },
            onPair = { link, code -> onPairServer(link, code) { showAddConfigSheet = false } },
            onImportRaw = { raw -> onImportRaw(raw) { showAddConfigSheet = false } },
            onImportSubscription = { name, url -> onImportSubscription(name, url) { showAddConfigSheet = false } },
            onImportNodes = { name, raw -> onImportNodes(name, raw) { showAddConfigSheet = false } },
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
                    text = strings.updateDialogTitle(upd.latestTag),
                    fontWeight = FontWeight.Bold
                )
            },
            text = {
                Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                    Text(
                        text = buildString {
                            append(strings.updateVersionLine(BuildConfig.VERSION_NAME, upd.latestTag))
                            if (sizeMb.isNotEmpty()) append(strings.updateSizeSuffix(sizeMb))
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
                                text = strings.updateDownloadingLine(ui.updateProgress),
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
                    Text(if (ui.updateDownloading) strings.updateDownloadingBtn else strings.updateDownloadNow)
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
                            Text(strings.updateOpenBrowser)
                        }
                    }
                    TextButton(
                        onClick = onDismissUpdate,
                        enabled = !ui.updateDownloading
                    ) {
                        Text(strings.updateLater)
                    }
                }
            }
        )
    }

    // Modal 2: 保活与系统权限引导
    if (showSystemSettingsSheet) {
        SystemSettingsBottomSheet(
            notificationsAllowed = notificationsAllowed,
            batteryUnrestricted = batteryUnrestricted,
            locationGranted = locationGranted,
            alwaysOnDone = ui.settings.alwaysOnVpnDone,
            onDismiss = { showSystemSettingsSheet = false },
            onOpenNotificationSettings = {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !notificationsAllowed) {
                    notificationPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
                } else {
                    openNotificationSettings(context)
                }
            },
            onOpenBatterySettings = { openBatteryOptimizationSettings(context) },
            onOpenVpnSettings = { openVpnSettings(context) },
            onRequestLocationPermission = {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                    keepAliveLocationLauncher.launch(Manifest.permission.ACCESS_FINE_LOCATION)
                } else {
                    openAppDetailSettings(context)
                }
            },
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
    onToggleSubscription: (String, Boolean) -> Unit,
    onRefreshLocalSub: (String) -> Unit,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onAddChainProxy: (String, String, String) -> Unit,
    onToggleChainProxy: (String, Boolean) -> Unit,
    onDeleteChainProxy: (String) -> Unit,
    onOpenWifiManager: () -> Unit,
    onOpenAppPicker: () -> Unit,
    onOpenSystemSettings: () -> Unit
) {
    val strings = LocalJBoxStrings.current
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
                        text = strings.settingsConfigTab,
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
                            contentDescription = strings.addConfigTitle,
                            tint = JBoxPalette.AccentBlue
                        )
                    }
                }

                if (ui.profiles.isEmpty()) {
                    Spacer(modifier = Modifier.height(6.dp))
                    Text(
                        text = strings.profilesEmpty,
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
                                    text = prof.name.ifBlank { strings.profileUnnamed },
                                    fontSize = 15.sp,
                                    fontWeight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                                    color = MaterialTheme.colorScheme.onSurface,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                Text(
                                    text = strings.profileNodeCount(prof.nodeCount) + " · " +
                                        if (prof.isOffline) strings.profileOfflineBackup else strings.profileRouterPair,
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
                                        contentDescription = strings.cdSync,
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
                                    contentDescription = strings.cdDelete,
                                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                                    modifier = Modifier.size(18.dp)
                                )
                            }
                        }
                    }
                }
            }
        }

        // Card 1.5: 订阅管理（机场订阅 / 本机节点）
        item {
            SubscriptionManageCard(
                ui = ui,
                onToggle = onToggleSubscription,
                onRefresh = onRefreshLocalSub
            )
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
                        text = strings.wifiPauseTitle,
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
                val vpnHint = when (vpn.status) {
                    VpnStatus.CONNECTED -> strings.vpnRunning
                    VpnStatus.PAUSED -> strings.vpnAutoPaused
                    else -> strings.vpnStopped
                }
                Text(
                    text = strings.wifiPauseHint(vpnHint),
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
                        text = strings.wifiManageTitle,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = strings.wifiNetworkCount(ui.settings.pauseWifiSsids.size),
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
                    text = strings.perAppTitle,
                    fontSize = 17.sp,
                    fontWeight = FontWeight.SemiBold,
                    color = MaterialTheme.colorScheme.onSurface
                )
                Spacer(modifier = Modifier.height(12.dp))
                PillSegmentedControl(
                    items = listOf(strings.perAppAllow, strings.perAppDisallow),
                    selectedIndex = if (ui.settings.perAppMode == AndroidSettings.PER_APP_ALLOW) 0 else 1,
                    onSelect = { idx ->
                        val mode = if (idx == 0) AndroidSettings.PER_APP_ALLOW else AndroidSettings.PER_APP_DISALLOW
                        onUpdateSettings { it.copy(perAppMode = mode) }
                    },
                    modifier = Modifier.fillMaxWidth()
                )
                Spacer(modifier = Modifier.height(10.dp))
                Text(
                    text = strings.perAppEmptyHint,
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
                        text = strings.selectAppsTitle,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.Medium,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = strings.appCount(ui.settings.selectedApps.size),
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
                    title = strings.blockQuicTitle,
                    subtitle = strings.blockQuicSubtitle,
                    checked = ui.settings.blockQuic,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(blockQuic = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                SwitchRowWithSubtitle(
                    title = strings.directBypassTitle,
                    subtitle = strings.directBypassSubtitle,
                    checked = ui.settings.directBypassCore,
                    onCheckedChange = { v -> onUpdateSettings { it.copy(directBypassCore = v) } }
                )
                HorizontalDivider(
                    color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                    modifier = Modifier.padding(vertical = 10.dp)
                )
                SwitchRowWithSubtitle(
                    title = strings.googleCnTitle,
                    subtitle = strings.googleCnSubtitle,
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
                        text = strings.keepAliveTitle,
                        fontSize = 16.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = if (pendingSystemCount > 0) strings.pendingCount(pendingSystemCount) else strings.readyState,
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

        // Card 5: 链式代理（前置 → 落地）
        item {
            var showChainDialog by remember { mutableStateOf(false) }
            val allNodes = remember(ui.groups) { ui.groups.flatMap { it.all }.distinct().sorted() }
            GlassCard {
                Column(modifier = Modifier.fillMaxWidth()) {
                    Text(
                        text = strings.chainTitle,
                        fontSize = 17.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Spacer(Modifier.height(2.dp))
                    Text(
                        text = strings.chainSubtitle,
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                    Spacer(Modifier.height(10.dp))
                    if (ui.settings.chainProxies.isEmpty()) {
                        Text(
                            text = strings.chainEmpty,
                            fontSize = 14.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(vertical = 6.dp)
                        )
                    }
                    ui.settings.chainProxies.forEachIndexed { idx, chain ->
                        if (idx > 0) {
                            HorizontalDivider(
                                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                                modifier = Modifier.padding(vertical = 8.dp)
                            )
                        }
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Column(modifier = Modifier.weight(1f)) {
                                Text(
                                    text = chain.name.ifBlank { chain.frontTag + " → " + chain.landingTag },
                                    fontSize = 15.sp,
                                    fontWeight = FontWeight.Medium,
                                    color = MaterialTheme.colorScheme.onSurface,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                                Text(
                                    text = chain.frontTag + " → " + chain.landingTag,
                                    fontSize = 12.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis
                                )
                            }
                            Spacer(Modifier.width(8.dp))
                            Text(
                                text = if (chain.enabled) strings.chainEnabled else strings.chainDisabled,
                                fontSize = 12.sp,
                                color = if (chain.enabled) JBoxPalette.Emerald else MaterialTheme.colorScheme.onSurfaceVariant
                            )
                            Spacer(Modifier.width(8.dp))
                            EmeraldSwitch(
                                checked = chain.enabled,
                                onCheckedChange = { on -> onToggleChainProxy(chain.id, on) }
                            )
                            IconButton(onClick = { onDeleteChainProxy(chain.id) }) {
                                Icon(
                                    imageVector = Icons.Rounded.Delete,
                                    contentDescription = strings.delete,
                                    tint = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                        }
                    }
                    Spacer(Modifier.height(6.dp))
                    Button(onClick = { showChainDialog = true }) {
                        Icon(imageVector = Icons.Rounded.Add, contentDescription = null, modifier = Modifier.size(18.dp))
                        Spacer(Modifier.width(6.dp))
                        Text(strings.chainAddButton)
                    }
                }
            }
            if (showChainDialog) {
                ChainProxyDialog(
                    strings = strings,
                    candidates = allNodes,
                    onDismiss = { showChainDialog = false },
                    onConfirm = { name, front, landing ->
                        onAddChainProxy(name, front, landing)
                        showChainDialog = false
                    }
                )
            }
        }
    }
}

/** Add-chain dialog: optional name + front / landing node names, with suggestions from the live node list. */
@Composable
private fun ChainProxyDialog(
    strings: JBoxStrings,
    candidates: List<String>,
    onDismiss: () -> Unit,
    onConfirm: (name: String, front: String, landing: String) -> Unit
) {
    var name by remember { mutableStateOf("") }
    var front by remember { mutableStateOf("") }
    var landing by remember { mutableStateOf("") }

    @Composable
    fun NodeField(label: String, value: String, onChange: (String) -> Unit, exclude: String) {
        // Node names are free text; suggestions only narrow the typing (max 2 rows of 3).
        val matches = candidates
            .filter { it != exclude && (value.isBlank() || it.contains(value, ignoreCase = true)) }
            .take(6)
        Column(modifier = Modifier.padding(bottom = 16.dp)) {
            OutlinedTextField(
                value = value,
                onValueChange = onChange,
                label = { Text(label) },
                singleLine = true,
                modifier = Modifier.fillMaxWidth()
            )
            if (matches.isNotEmpty()) {
                Text(
                    text = strings.chainNodeHint,
                    fontSize = 12.sp,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(top = 6.dp)
                )
                for (row in matches.chunked(3)) {
                    Row(
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        modifier = Modifier.padding(top = 4.dp)
                    ) {
                        for (node in row) {
                            Surface(
                                shape = CircleShape,
                                color = MaterialTheme.colorScheme.surfaceVariant,
                                modifier = Modifier.clickable { onChange(node) }
                            ) {
                                Text(
                                    text = node,
                                    fontSize = 12.sp,
                                    color = JBoxPalette.AccentBlue,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier
                                        .widthIn(max = 100.dp)
                                        .padding(horizontal = 10.dp, vertical = 5.dp)
                                )
                            }
                        }
                    }
                }
            }
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(strings.chainTitle) },
        text = {
            Column(
                modifier = Modifier.verticalScroll(rememberScrollState()),
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                OutlinedTextField(
                    value = name,
                    onValueChange = { name = it },
                    label = { Text(strings.chainNameLabel) },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth()
                )
                NodeField(strings.chainFrontLabel, front, { front = it }, landing)
                NodeField(strings.chainLandingLabel, landing, { landing = it }, front)
            }
        },
        confirmButton = {
            Button(
                enabled = front.isNotBlank() && landing.isNotBlank(),
                onClick = { onConfirm(name, front.trim(), landing.trim()) }
            ) { Text(strings.add) }
        },
        dismissButton = { TextButton(onClick = onDismiss) { Text(strings.cancel) } }
    )
}

@Composable
private fun AppSettingsTabContent(
    ui: MainUiState,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onCheckUpdates: () -> Unit,
    onShowToast: (String) -> Unit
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
                                text = strings.updateFoundShort(upd.latestTag),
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

        item {
            AutoRefreshCard(
                hours = ui.settings.autoRefreshHours,
                lastAt = ui.settings.lastAutoRefreshAt,
                lastResult = ui.settings.lastAutoRefreshResult,
                onPick = { h -> onUpdateSettings { it.copy(autoRefreshHours = h) } }
            )
        }

        item {
            SpeedtestSettingsCard(
                settings = ui.settings,
                onUpdateSettings = onUpdateSettings,
                onShowToast = onShowToast
            )
        }
    }
}

@Composable
private fun AutoRefreshCard(
    hours: Int,
    lastAt: Long,
    lastResult: String,
    onPick: (Int) -> Unit
) {
    val strings = LocalJBoxStrings.current
    var showDialog by remember { mutableStateOf(false) }

    GlassCard {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable { showDialog = true }
                .padding(vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = strings.autoRefreshTitle,
                fontSize = 17.sp,
                fontWeight = FontWeight.Medium,
                color = MaterialTheme.colorScheme.onSurface
            )
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    text = strings.autoRefreshLabel(hours),
                    fontSize = 14.sp,
                    color = if (hours > 0) JBoxPalette.Emerald else MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.padding(end = 4.dp)
                )
                Icon(
                    imageVector = Icons.AutoMirrored.Rounded.KeyboardArrowRight,
                    contentDescription = null,
                    tint = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.size(20.dp)
                )
            }
        }
        Spacer(modifier = Modifier.height(2.dp))
        Text(
            text = strings.autoRefreshSubtitle,
            fontSize = 13.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        if (lastAt > 0L) {
            // Last run written by SubscriptionRefreshScheduler (system time zone).
            val time = remember(lastAt) {
                SimpleDateFormat("MM-dd HH:mm", Locale.getDefault()).format(Date(lastAt))
            }
            Spacer(modifier = Modifier.height(4.dp))
            Text(
                text = strings.autoRefreshLast(time, strings.autoRefreshResultText(lastResult)),
                fontSize = 12.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        }
    }

    if (showDialog) {
        AlertDialog(
            onDismissRequest = { showDialog = false },
            title = { Text(strings.autoRefreshTitle) },
            text = {
                Column {
                    AndroidSettings.AUTO_REFRESH_CHOICES.forEach { h ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable {
                                    onPick(h)
                                    showDialog = false
                                },
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            RadioButton(
                                selected = h == hours,
                                onClick = {
                                    onPick(h)
                                    showDialog = false
                                }
                            )
                            Text(text = strings.autoRefreshLabel(h), fontSize = 15.sp)
                        }
                    }
                }
            },
            confirmButton = {
                TextButton(onClick = { showDialog = false }) { Text(strings.cancel) }
            }
        )
    }
}

@Composable
private fun SpeedtestSettingsCard(
    settings: AndroidSettings,
    onUpdateSettings: ((AndroidSettings) -> AndroidSettings) -> Unit,
    onShowToast: (String) -> Unit
) {
    val strings = LocalJBoxStrings.current
    val presets = listOf(
        "Google 204" to "https://www.gstatic.com/generate_204",
        "Cloudflare" to "https://cp.cloudflare.com/generate_204",
        "Apple" to "https://captive.apple.com/hotspot-detect.html"
    )
    var url by remember(settings.speedtestUrl) { mutableStateOf(settings.speedtestUrl) }
    var timeoutText by remember(settings.speedtestTimeoutMs) {
        mutableStateOf(settings.speedtestTimeoutMs.toString())
    }
    var lowText by remember(settings.latencyLowMs) { mutableStateOf(settings.latencyLowMs.toString()) }
    var medText by remember(settings.latencyMedMs) { mutableStateOf(settings.latencyMedMs.toString()) }

    GlassCard {
        Text(
            text = strings.speedtestTitle,
            fontSize = 17.sp,
            fontWeight = FontWeight.SemiBold,
            color = MaterialTheme.colorScheme.onSurface
        )
        Spacer(modifier = Modifier.height(2.dp))
        Text(
            text = strings.speedtestSubtitle,
            fontSize = 13.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        Spacer(modifier = Modifier.height(10.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            presets.forEach { (label, presetUrl) ->
                val active = url.trim() == presetUrl
                Surface(
                    shape = CircleShape,
                    color = if (active) MaterialTheme.colorScheme.primary else MaterialTheme.colorScheme.surface,
                    border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline),
                    modifier = Modifier.clickable { url = presetUrl }
                ) {
                    Text(
                        text = label,
                        fontSize = 12.sp,
                        color = if (active) Color.White else MaterialTheme.colorScheme.onSurface,
                        modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp)
                    )
                }
            }
        }
        Spacer(modifier = Modifier.height(10.dp))
        OutlinedTextField(
            value = url,
            onValueChange = { url = it },
            label = { Text(strings.speedtestUrlLabel) },
            singleLine = true,
            shape = RoundedCornerShape(14.dp),
            modifier = Modifier.fillMaxWidth()
        )
        Spacer(modifier = Modifier.height(8.dp))
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            OutlinedTextField(
                value = timeoutText,
                onValueChange = { timeoutText = it.filter(Char::isDigit).take(5) },
                label = { Text(strings.timeoutMsLabel) },
                singleLine = true,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.weight(1f)
            )
            OutlinedTextField(
                value = lowText,
                onValueChange = { lowText = it.filter(Char::isDigit).take(5) },
                label = { Text(strings.lowMsLabel) },
                singleLine = true,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.weight(1f)
            )
            OutlinedTextField(
                value = medText,
                onValueChange = { medText = it.filter(Char::isDigit).take(5) },
                label = { Text(strings.medMsLabel) },
                singleLine = true,
                shape = RoundedCornerShape(14.dp),
                modifier = Modifier.weight(1f)
            )
        }
        Spacer(modifier = Modifier.height(8.dp))
        Text(
            text = strings.speedtestHint,
            fontSize = 12.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )
        Spacer(modifier = Modifier.height(10.dp))
        Button(
            onClick = save@{
                val timeout = timeoutText.trim().toIntOrNull()
                val low = lowText.trim().toIntOrNull()
                val med = medText.trim().toIntOrNull()
                if (url.isBlank()) {
                    onShowToast(strings.toastSpeedtestUrlEmpty)
                    return@save
                }
                if (timeout == null || low == null || med == null) {
                    onShowToast(strings.toastThresholdNumeric)
                    return@save
                }
                if (med <= low) {
                    onShowToast(strings.toastMedGtLow)
                    return@save
                }
                onUpdateSettings {
                    it.copy(
                        speedtestUrl = url.trim(),
                        speedtestTimeoutMs = timeout,
                        latencyLowMs = low,
                        latencyMedMs = med
                    )
                }
                onShowToast(strings.toastSpeedtestSaved)
            },
            shape = CircleShape,
            colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
            modifier = Modifier.fillMaxWidth(),
            contentPadding = PaddingValues(vertical = 12.dp)
        ) {
            Text(
                text = strings.saveSpeedtestButton,
                fontSize = 15.sp,
                fontWeight = FontWeight.SemiBold,
                color = Color.White
            )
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
    onImportSubscription: (String, String) -> Unit,
    onImportNodes: (String, String) -> Unit,
    onPickFile: () -> Unit,
    onShowToast: (String) -> Unit
) {
    val strings = LocalJBoxStrings.current
    val context = LocalContext.current
    val clipboard = LocalClipboardManager.current
    var input by remember(initialText) { mutableStateOf(initialText) }
    var pairCode by remember(initialText) { mutableStateOf(extractEmbeddedPairCode(initialText)) }
    var subMode by remember { mutableStateOf(false) } // false: 路由器配置, true: 机场订阅 / 节点
    var subName by remember { mutableStateOf("") }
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
                onShowToast(strings.toastScannedNeedCode)
            }
        } else if (contents.startsWith("{")) {
            onImportRaw(contents)
        } else {
            onShowToast(strings.toastScannedConfirm)
        }
    }

    fun startQrScan() {
        val options = ScanOptions().apply {
            setDesiredBarcodeFormats(ScanOptions.QR_CODE)
            setPrompt(strings.qrPrompt)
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
            onShowToast(strings.toastCameraNeeded)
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
                        text = strings.addConfigTitle,
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Spacer(modifier = Modifier.height(2.dp))
                    Text(
                        text = strings.addConfigSubtitle,
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                IconButton(onClick = onDismiss) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = strings.cdClose,
                        tint = MaterialTheme.colorScheme.onSurface
                    )
                }
            }

            Spacer(modifier = Modifier.height(14.dp))

            PillSegmentedControl(
                items = listOf(strings.subTabRouter, strings.subTabAirport),
                selectedIndex = if (subMode) 1 else 0,
                onSelect = { idx -> subMode = (idx == 1) },
                modifier = Modifier.fillMaxWidth()
            )

            Spacer(modifier = Modifier.height(14.dp))

            OutlinedTextField(
                value = input,
                onValueChange = { input = it },
                placeholder = {
                    Text(
                        text = if (subMode) strings.subUrlPlaceholder else strings.addConfigPlaceholder,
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

            if (subMode) {
                Spacer(modifier = Modifier.height(10.dp))
                OutlinedTextField(
                    value = subName,
                    onValueChange = { subName = it },
                    label = { Text(strings.subNameLabel) },
                    singleLine = true,
                    shape = RoundedCornerShape(16.dp),
                    modifier = Modifier.fillMaxWidth()
                )
            }

            if (looksLikePairUrl && !subMode) {
                Spacer(modifier = Modifier.height(10.dp))
                OutlinedTextField(
                    value = pairCode,
                    onValueChange = { pairCode = it.take(8) },
                    label = { Text(strings.pairCodeLabel) },
                    singleLine = true,
                    shape = RoundedCornerShape(16.dp),
                    modifier = Modifier.fillMaxWidth()
                )
            }

            Spacer(modifier = Modifier.height(12.dp))
            Text(
                text = if (subMode) strings.rawNodesPlaceholder else strings.addConfigHint,
                fontSize = 13.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )

            Spacer(modifier = Modifier.height(16.dp))

            if (trimmed.isNotEmpty()) {
                Button(
                    onClick = {
                        if (subMode) {
                            val name = subName.trim()
                            when {
                                trimmed.isEmpty() -> onShowToast(strings.toastSubUrlEmpty)
                                trimmed.startsWith("http://", ignoreCase = true) ||
                                    trimmed.startsWith("https://", ignoreCase = true) ->
                                    onImportSubscription(name, trimmed)
                                else -> onImportNodes(name, trimmed)
                            }
                        } else if (looksLikePairUrl) {
                            onPair(trimmed, pairCode.trim())
                        } else {
                            onImportRaw(trimmed)
                        }
                    },
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.fillMaxWidth(),
                    contentPadding = PaddingValues(vertical = 13.dp)
                ) {
                    Text(
                        text = if (busy) strings.importing else strings.importNow,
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
                if (!subMode) {
                Button(
                    onClick = { onTapScanQr() },
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(vertical = 12.dp)
                ) {
                    Text(
                        text = strings.scanQr,
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }
                }

                Button(
                    onClick = {
                        val clip = clipboard.getText()?.text?.trim().orEmpty()
                        if (clip.isEmpty()) {
                            onShowToast(strings.toastClipboardEmpty)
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
                        text = strings.pasteConfig,
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }

                if (!subMode) {
                Button(
                    onClick = onPickFile,
                    enabled = !busy,
                    shape = CircleShape,
                    colors = ButtonDefaults.buttonColors(containerColor = MaterialTheme.colorScheme.primary),
                    modifier = Modifier.weight(1f),
                    contentPadding = PaddingValues(vertical = 12.dp)
                ) {
                    Text(
                        text = strings.pickFile,
                        fontSize = 14.sp,
                        fontWeight = FontWeight.SemiBold,
                        color = Color.White,
                        maxLines = 1
                    )
                }
                }
            }

            Spacer(modifier = Modifier.height(24.dp))
        }
    }
}

@Composable
private fun SubscriptionManageCard(
    ui: MainUiState,
    onToggle: (String, Boolean) -> Unit,
    onRefresh: (String) -> Unit
) {
    val strings = LocalJBoxStrings.current
    val subs = ui.subscriptions

    GlassCard {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = strings.subManageTitle,
                fontSize = 17.sp,
                fontWeight = FontWeight.SemiBold,
                color = MaterialTheme.colorScheme.onSurface,
                modifier = Modifier.weight(1f)
            )
            if (subs.isNotEmpty()) {
                IconButton(
                    onClick = { onRefresh("") },
                    modifier = Modifier.size(32.dp)
                ) {
                    Icon(
                        imageVector = Icons.Rounded.Refresh,
                        contentDescription = strings.subRefreshNow,
                        tint = JBoxPalette.AccentBlue,
                        modifier = Modifier.size(18.dp)
                    )
                }
            }
        }
        Spacer(modifier = Modifier.height(2.dp))
        Text(
            text = strings.subManageSubtitle,
            fontSize = 13.sp,
            color = MaterialTheme.colorScheme.onSurfaceVariant
        )

        if (subs.isEmpty()) {
            Spacer(modifier = Modifier.height(8.dp))
            Text(
                text = strings.subNoSubs,
                fontSize = 13.sp,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
        } else {
            subs.forEachIndexed { idx, sub ->
                if (idx > 0) {
                    HorizontalDivider(
                        color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                        modifier = Modifier.padding(vertical = 8.dp)
                    )
                }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(vertical = 4.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Column(modifier = Modifier.weight(1f)) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            Text(
                                text = sub.name.ifBlank { strings.profileUnnamed },
                                fontSize = 15.sp,
                                fontWeight = FontWeight.Medium,
                                color = MaterialTheme.colorScheme.onSurface,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false)
                            )
                            Text(
                                text = strings.profileNodeCount(sub.nodeCount),
                                fontSize = 12.sp,
                                color = JBoxPalette.Emerald
                            )
                            if (sub.url.isEmpty()) {
                                Text(
                                    text = strings.subNoUrl,
                                    fontSize = 11.sp,
                                    color = MaterialTheme.colorScheme.onSurfaceVariant
                                )
                            }
                        }
                        Spacer(modifier = Modifier.height(2.dp))
                        Text(
                            text = strings.subTrafficLine(
                                formatJboxBytes(sub.download + sub.upload),
                                if (sub.total > 0L) formatJboxBytes(sub.total) else ""
                            ),
                            fontSize = 12.sp,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                        Text(
                            text = if (sub.expire > 0L) {
                                strings.subExpireDate(
                                    SimpleDateFormat("yyyy-MM-dd", Locale.getDefault())
                                        .format(Date(sub.expire * 1000L))
                                )
                            } else {
                                strings.subNoExpire
                            },
                            fontSize = 12.sp,
                            color = if (sub.expire > 0L && sub.expire * 1000L < System.currentTimeMillis()) {
                                JBoxPalette.WarningOrange
                            } else {
                                MaterialTheme.colorScheme.onSurfaceVariant
                            }
                        )
                    }
                    if (sub.url.isNotEmpty()) {
                        IconButton(
                            onClick = { onRefresh(sub.id) },
                            modifier = Modifier.size(32.dp)
                        ) {
                            Icon(
                                imageVector = Icons.Rounded.Refresh,
                                contentDescription = strings.subRefreshNow,
                                tint = JBoxPalette.AccentBlue,
                                modifier = Modifier.size(18.dp)
                            )
                        }
                    }
                    EmeraldSwitch(
                        checked = sub.enabled,
                        onCheckedChange = { onToggle(sub.id, it) }
                    )
                }
            }
        }
    }
}

/** "1.2 GB" style byte formatting for the subscription quota lines. */
private fun formatJboxBytes(v: Long): String {
    var value = v.toDouble()
    var unit = "B"
    for (u in listOf("KB", "MB", "GB", "TB")) {
        if (value < 1024.0) break
        value /= 1024.0
        unit = u
    }
    return if (unit == "B") "$v B" else String.format(Locale.getDefault(), "%.1f %s", value, unit)
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun SystemSettingsBottomSheet(
    notificationsAllowed: Boolean,
    batteryUnrestricted: Boolean,
    locationGranted: Boolean,
    alwaysOnDone: Boolean,
    onDismiss: () -> Unit,
    onOpenNotificationSettings: () -> Unit,
    onOpenBatterySettings: () -> Unit,
    onOpenVpnSettings: () -> Unit,
    onRequestLocationPermission: () -> Unit,
    onToggleAlwaysOnDone: () -> Unit
) {
    val strings = LocalJBoxStrings.current
    ModalBottomSheet(
        onDismissRequest = onDismiss,
        sheetState = rememberModalBottomSheetState(skipPartiallyExpanded = true),
        containerColor = MaterialTheme.colorScheme.background,
        shape = RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp)
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 4.dp)
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween
            ) {
                Column(modifier = Modifier.weight(1f)) {
                    Text(
                        text = strings.keepAliveSheetTitle,
                        fontSize = 20.sp,
                        fontWeight = FontWeight.Bold,
                        color = MaterialTheme.colorScheme.onSurface
                    )
                    Spacer(modifier = Modifier.height(2.dp))
                    Text(
                        text = strings.keepAliveSheetSubtitle,
                        fontSize = 13.sp,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
                IconButton(onClick = onDismiss) {
                    Icon(
                        imageVector = Icons.Rounded.Close,
                        contentDescription = strings.cdClose,
                        tint = MaterialTheme.colorScheme.onSurface
                    )
                }
            }

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 12.dp)
            )

            SystemSettingItemRow(
                title = strings.batteryTitle,
                subtitle = strings.batterySubtitle,
                badgeText = if (batteryUnrestricted) strings.badgeAllowed else strings.badgePending,
                badgeDone = batteryUnrestricted,
                onBadgeClick = null,
                onActionClick = onOpenBatterySettings
            )

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 14.dp)
            )

            SystemSettingItemRow(
                title = strings.alwaysOnTitle,
                subtitle = strings.alwaysOnSubtitle,
                badgeText = if (alwaysOnDone) strings.badgeAlwaysOnDone else strings.badgeAlwaysOnTodo,
                badgeDone = alwaysOnDone,
                onBadgeClick = onToggleAlwaysOnDone,
                onActionClick = onOpenVpnSettings
            )

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 14.dp)
            )

            SystemSettingItemRow(
                title = strings.notifTitle,
                subtitle = strings.notifSubtitle,
                badgeText = if (notificationsAllowed) strings.badgeAllowed else strings.badgePending,
                badgeDone = notificationsAllowed,
                onBadgeClick = null,
                onActionClick = onOpenNotificationSettings
            )

            HorizontalDivider(
                color = MaterialTheme.colorScheme.outline.copy(alpha = 0.35f),
                modifier = Modifier.padding(vertical = 14.dp)
            )

            SystemSettingItemRow(
                title = strings.locationTitle,
                subtitle = strings.locationSubtitle,
                badgeText = if (locationGranted) strings.badgeAllowed else strings.badgeLocationPending,
                badgeDone = locationGranted,
                onBadgeClick = null,
                onActionClick = onRequestLocationPermission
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
    val strings = LocalJBoxStrings.current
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
                text = strings.goToSettings,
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
    val strings = LocalJBoxStrings.current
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
                currentSsidHint = strings.wifiNoConnected
            }
        } else {
            currentSsidHint = strings.wifiNeedLocation
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(strings.wifiManageTitle) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                Text(
                    text = strings.wifiDialogHint,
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
                        placeholder = { Text(strings.wifiSsidPlaceholder) },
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
                    ) { Text(strings.add) }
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
                                currentSsidHint = strings.wifiNoConnected
                            }
                        } else {
                            locLauncher.launch(Manifest.permission.ACCESS_FINE_LOCATION)
                        }
                    },
                    contentPadding = PaddingValues(horizontal = 4.dp, vertical = 0.dp)
                ) {
                    Text(strings.useCurrentWifi, fontSize = 13.sp)
                }
                if (currentSsidHint != null) {
                    Text(
                        text = currentSsidHint!!,
                        fontSize = 12.sp,
                        color = JBoxPalette.WarningOrange
                    )
                }
                if (ssids.isEmpty()) {
                    Text(strings.wifiNone, fontSize = 13.sp, color = MaterialTheme.colorScheme.onSurfaceVariant)
                } else {
                    ssids.forEach { ssid ->
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.SpaceBetween
                        ) {
                            Text(text = ssid, fontSize = 14.sp)
                            IconButton(onClick = { onRemoveSsid(ssid) }, modifier = Modifier.size(28.dp)) {
                                Icon(Icons.Rounded.Delete, contentDescription = strings.cdDelete, modifier = Modifier.size(16.dp))
                            }
                        }
                    }
                }
            }
        },
        confirmButton = {
            TextButton(onClick = onDismiss) { Text(strings.done) }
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
    val strings = LocalJBoxStrings.current
    var query by remember { mutableStateOf("") }
    val filtered = remember(apps, query) {
        if (query.isBlank()) apps
        else apps.filter {
            it.label.contains(query, ignoreCase = true) || it.packageName.contains(query, ignoreCase = true)
        }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(strings.appPickerTitle(selected.size)) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                OutlinedTextField(
                    value = query,
                    onValueChange = { query = it },
                    placeholder = { Text(strings.appPickerSearch) },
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
            TextButton(onClick = onDismiss) { Text(strings.ok) }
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
    runCatching { context.startActivity(intent) }.onFailure { openAppDetailSettings(context) }
}

/** Fallback page: the app's own detail screen in system settings (permissions live there). */
private fun openAppDetailSettings(context: Context) {
    runCatching {
        context.startActivity(
            Intent(
                Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                Uri.parse("package:${context.packageName}")
            ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
        )
    }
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
