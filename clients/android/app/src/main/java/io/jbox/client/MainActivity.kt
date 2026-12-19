package io.jbox.client

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutVertically
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.rounded.Home
import androidx.compose.material.icons.rounded.Settings
import androidx.compose.material.icons.rounded.Share
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.Path
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import io.jbox.client.core.SubscriptionRefreshScheduler
import io.jbox.client.ui.JBoxViewModel
import io.jbox.client.ui.screens.ConnectionsScreen
import io.jbox.client.ui.screens.HomeScreen
import io.jbox.client.ui.screens.ProxiesScreen
import io.jbox.client.ui.screens.SettingsScreen
import io.jbox.client.ui.theme.JBoxTheme
import io.jbox.client.ui.theme.LocalJBoxStrings
import io.jbox.client.ui.theme.TopCapsuleToast
import io.jbox.client.ui.theme.jboxBackgroundBrush
import io.jbox.client.ui.theme.JBoxStrings
import io.jbox.client.vpn.JBoxVpnService
import io.jbox.client.vpn.VpnStatus

class MainActivity : ComponentActivity() {
    private val vm: JBoxViewModel by viewModels()

    private val vpnPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { result ->
        if (result.resultCode == RESULT_OK) {
            JBoxVpnService.start(this, vm.ui.value.prefs.kernel)
        } else {
            vm.showToast(JBoxStrings.of(vm.ui.value.settings.language).toastVpnPermissionDenied)
        }
    }

    private val notificationPermissionLauncher = registerForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { /* optional */ }

    /** Guards against re-prompting on every onResume within one Activity session. */
    private var notificationAsked = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        handleDeepLink(intent)
        requestNotificationPermissionIfNeeded()
        SubscriptionRefreshScheduler.sync(this)

        setContent {
            val ui by vm.ui.collectAsState()
            val vpn by vm.vpnState.collectAsState()
            val logs by vm.logs.collectAsState()
            var selectedTab by rememberSaveable { mutableIntStateOf(0) } // 0: 首页, 1: 代理, 2: 连接, 3: 设置

            // If a deep link arrives, jump straight to 设置 -> 配置
            if (!ui.pendingPairLink.isNullOrBlank() && selectedTab != 3) {
                selectedTab = 3
            }

            JBoxTheme(themeMode = ui.settings.themeMode) {
                CompositionLocalProvider(
                    LocalJBoxStrings provides JBoxStrings.of(ui.settings.language)
                ) {
                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(jboxBackgroundBrush(ui.settings.backgroundEnabled))
                ) {
                    when (selectedTab) {
                        0 -> HomeScreen(
                            ui = ui,
                            vpn = vpn,
                            onToggleVpn = { toggleVpn() },
                            onSwitchKernel = { vm.switchKernel(it) },
                            onSyncActive = { id -> vm.syncProfile(id) },
                            onOpenSettings = { selectedTab = 3 }
                        )

                        1 -> ProxiesScreen(
                            ui = ui,
                            vpn = vpn,
                            onRefresh = { vm.refreshProxies() },
                            onSelectNode = { g, n -> vm.selectProxyNode(g, n) },
                            onTestGroup = { g -> vm.testGroupDelay(g) },
                            onTestNode = { g, n -> vm.testSingleNodeDelay(g, n) },
                            onAddRule = { t, v, a -> vm.addCustomRule(t, v, a) },
                            onDeleteRule = { id -> vm.deleteCustomRule(id) },
                            onSaveDns = { d, p -> vm.saveDnsSettings(d, p) }
                        )

                        2 -> ConnectionsScreen(
                            ui = ui,
                            vpn = vpn,
                            logs = logs,
                            onRunRouteQuery = { q -> vm.runRouteQuery(q) },
                            onToggleProbeMethod = { m -> vm.setProbeMethod(m) },
                            onClearLogs = { vm.clearLogs() },
                            onCloseAll = { vm.closeAllConnections() }
                        )

                        else -> SettingsScreen(
                            ui = ui,
                            vpn = vpn,
                            onPairServer = { link, code, cb -> vm.pairServer(link, code, cb) },
                            onImportRaw = { raw, cb -> vm.importBackupRaw(raw, "", cb) },
                            onImportSubscription = { name, url, cb -> vm.importSubscriptionUrl(name, url, cb) },
                            onImportNodes = { name, raw, cb -> vm.importRawNodes(name, raw, cb) },
                            onToggleSubscription = { id, on -> vm.toggleSubscription(id, on) },
                            onRefreshLocalSub = { subId -> vm.refreshLocalSubscriptions(subId) },
                            onImportUri = { uri, cb -> vm.importBackupUri(uri, cb) },
                            onSelectProfile = { id -> vm.selectProfile(id) },
                            onSyncProfile = { id -> vm.syncProfile(id) },
                            onDeleteProfile = { id -> vm.deleteProfile(id) },
                            onUpdateSettings = { tf -> vm.updateSettings(tf) },
                            onAddChainProxy = { n, f, l -> vm.addChainProxy(n, f, l) },
                            onToggleChainProxy = { id, on -> vm.toggleChainProxy(id, on) },
                            onDeleteChainProxy = { id -> vm.deleteChainProxy(id) },
                            onLoadInstalledApps = { vm.loadInstalledApps(force = true) },
                            onClearPendingPairLink = { vm.setPendingPairLink(null) },
                            onCheckUpdates = { vm.checkForUpdates() },
                            onDownloadUpdate = { vm.downloadAndInstallUpdate() },
                            onDismissUpdate = { vm.dismissUpdateDialog() },
                            onShowToast = { msg -> vm.showToast(msg) }
                        )
                    }

                    // Floating Capsule Bottom Navigation Bar
                    FloatingCapsuleBottomBar(
                        selectedTab = selectedTab,
                        onSelectTab = { selectedTab = it },
                        modifier = Modifier
                            .align(Alignment.BottomCenter)
                            .navigationBarsPadding()
                            .padding(horizontal = 16.dp, vertical = 12.dp)
                    )

                    // Top Floating Capsule Toast (e.g. "当前是最新版本")
                    AnimatedVisibility(
                        visible = ui.toastMessage != null,
                        enter = fadeIn() + slideInVertically { -it / 2 },
                        exit = fadeOut() + slideOutVertically { -it / 2 },
                        modifier = Modifier
                            .align(Alignment.TopCenter)
                            .statusBarsPadding()
                            .padding(top = 12.dp)
                    ) {
                        ui.toastMessage?.let { msg ->
                            TopCapsuleToast(text = msg)
                        }
                    }
                }
                }
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleDeepLink(intent)
    }

    override fun onResume() {
        super.onResume()
        // Returning from the system settings pages: re-check the notification permission so the
        // keep-alive guidance card reflects the real state without a restart.
        requestNotificationPermissionIfNeeded()
        // Also picks up bookkeeping written by the background subscription refresh job.
        vm.refreshSettings()
    }

    /** Android 13+: ask once per Activity session if POST_NOTIFICATIONS is still missing. */
    private fun requestNotificationPermissionIfNeeded() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) return
        if (ContextCompat.checkSelfPermission(this, Manifest.permission.POST_NOTIFICATIONS) ==
            PackageManager.PERMISSION_GRANTED
        ) {
            return
        }
        if (notificationAsked) return
        notificationAsked = true
        notificationPermissionLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
    }

    private fun handleDeepLink(intent: Intent?) {
        val data = intent?.data ?: return
        if (data.scheme.equals("jbox", ignoreCase = true)) {
            vm.setPendingPairLink(data.toString())
        }
    }

    private fun toggleVpn() {
        val status = vm.vpnState.value.status
        if (status == VpnStatus.CONNECTED || status == VpnStatus.CONNECTING || status == VpnStatus.PAUSED) {
            JBoxVpnService.stop(this)
            return
        }
        if (vm.ui.value.profiles.isEmpty()) {
            vm.showToast(JBoxStrings.of(vm.ui.value.settings.language).toastAddConfigFirst)
            return
        }
        val prepareIntent = VpnService.prepare(this)
        if (prepareIntent != null) {
            vpnPermissionLauncher.launch(prepareIntent)
        } else {
            JBoxVpnService.start(this, vm.ui.value.prefs.kernel)
        }
    }
}

@Composable
private fun FloatingCapsuleBottomBar(
    selectedTab: Int,
    onSelectTab: (Int) -> Unit,
    modifier: Modifier = Modifier
) {
    val strings = LocalJBoxStrings.current
    val tabs = listOf(strings.tabHome, strings.tabProxies, strings.tabConnections, strings.tabSettings)
    Surface(
        modifier = modifier.fillMaxWidth(),
        shape = RoundedCornerShape(34.dp),
        color = MaterialTheme.colorScheme.surface.copy(alpha = 0.92f),
        border = BorderStroke(1.dp, MaterialTheme.colorScheme.outline.copy(alpha = 0.55f)),
        shadowElevation = 12.dp
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 6.dp, vertical = 5.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            tabs.forEachIndexed { idx, label ->
                val selected = idx == selectedTab
                val contentColor = if (selected) Color.White else MaterialTheme.colorScheme.onSurfaceVariant
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .clip(CircleShape)
                        .background(if (selected) MaterialTheme.colorScheme.primary else Color.Transparent)
                        .clickable(
                            interactionSource = remember { MutableInteractionSource() },
                            indication = null
                        ) { onSelectTab(idx) }
                        .padding(vertical = 8.dp),
                    contentAlignment = Alignment.Center
                ) {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center
                    ) {
                        when (idx) {
                            0 -> Icon(
                                imageVector = Icons.Rounded.Home,
                                contentDescription = label,
                                tint = contentColor,
                                modifier = Modifier.size(20.dp)
                            )

                            1 -> Icon(
                                imageVector = Icons.Rounded.Share,
                                contentDescription = label,
                                tint = contentColor,
                                modifier = Modifier.size(20.dp)
                            )

                            2 -> PulseWaveIcon(
                                tint = contentColor,
                                modifier = Modifier.size(20.dp)
                            )

                            else -> Icon(
                                imageVector = Icons.Rounded.Settings,
                                contentDescription = label,
                                tint = contentColor,
                                modifier = Modifier.size(20.dp)
                            )
                        }
                        Spacer(modifier = Modifier.height(2.dp))
                        Text(
                            text = label,
                            fontSize = 11.sp,
                            fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                            color = contentColor
                        )
                    }
                }
            }
        }
    }
}

@Composable
private fun PulseWaveIcon(tint: Color, modifier: Modifier = Modifier) {
    Canvas(modifier = modifier) {
        val w = size.width
        val h = size.height
        val path = Path().apply {
            moveTo(w * 0.08f, h * 0.55f)
            lineTo(w * 0.28f, h * 0.55f)
            lineTo(w * 0.42f, h * 0.18f)
            lineTo(w * 0.58f, h * 0.84f)
            lineTo(w * 0.72f, h * 0.50f)
            lineTo(w * 0.92f, h * 0.50f)
        }
        drawPath(
            path = path,
            color = tint,
            style = Stroke(width = 4f, cap = StrokeCap.Round, join = StrokeJoin.Round)
        )
    }
}
