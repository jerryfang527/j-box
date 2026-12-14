package io.jbox.client

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.content.pm.PackageManager
import android.net.VpnService
import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.compose.setContent
import androidx.activity.result.contract.ActivityResultContracts
import androidx.activity.viewModels
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Home
import androidx.compose.material.icons.filled.Hub
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Terminal
import androidx.compose.material3.Icon
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.core.content.ContextCompat
import io.jbox.client.ui.JBoxViewModel
import io.jbox.client.ui.screens.HomeScreen
import io.jbox.client.ui.screens.LogsScreen
import io.jbox.client.ui.screens.NodesScreen
import io.jbox.client.ui.screens.SettingsScreen
import io.jbox.client.ui.theme.JBoxTheme
import io.jbox.client.vpn.JBoxVpnService
import io.jbox.client.vpn.VpnStatus

class MainActivity : ComponentActivity() {

    private val vm: JBoxViewModel by viewModels()

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        handleDeepLink(intent)

        setContent {
            JBoxTheme {
                JBoxApp(vm = vm, activity = this)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleDeepLink(intent)
    }

    private fun handleDeepLink(intent: Intent?) {
        val data = intent?.data ?: return
        if (data.scheme.equals("jbox", ignoreCase = true)) {
            vm.setPendingPairLink(data.toString())
        }
    }
}

@Composable
private fun JBoxApp(vm: JBoxViewModel, activity: ComponentActivity) {
    val ui by vm.ui.collectAsState()
    val vpn by vm.vpnState.collectAsState()
    val logs by vm.logs.collectAsState()
    val snackbar = remember { SnackbarHostState() }
    var tab by remember { mutableIntStateOf(0) }

    LaunchedEffect(ui.pendingPairLink) {
        if (!ui.pendingPairLink.isNullOrBlank()) {
            tab = 3
        }
    }

    LaunchedEffect(ui.message) {
        val msg = ui.message ?: return@LaunchedEffect
        snackbar.showSnackbar(msg)
        vm.clearMessage()
    }

    val notifPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { _ -> }

    val vpnPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.StartActivityForResult()
    ) { res ->
        if (res.resultCode == Activity.RESULT_OK) {
            JBoxVpnService.start(activity, ui.prefs.kernel)
        }
    }

    val backupPickerLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.OpenDocument()
    ) { uri ->
        if (uri != null) vm.importBackupUri(uri)
    }

    fun requestStartVpn() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            if (ContextCompat.checkSelfPermission(activity, Manifest.permission.POST_NOTIFICATIONS)
                != PackageManager.PERMISSION_GRANTED
            ) {
                notifPermLauncher.launch(Manifest.permission.POST_NOTIFICATIONS)
            }
        }
        val prep = VpnService.prepare(activity)
        if (prep != null) {
            vpnPermLauncher.launch(prep)
        } else {
            JBoxVpnService.start(activity, ui.prefs.kernel)
        }
    }

    val navItems = listOf(
        "首页" to Icons.Default.Home,
        "节点" to Icons.Default.Hub,
        "日志" to Icons.Default.Terminal,
        "设置" to Icons.Default.Settings
    )

    Scaffold(
        snackbarHost = { SnackbarHost(snackbar) },
        bottomBar = {
            NavigationBar {
                navItems.forEachIndexed { idx, (label, icon) ->
                    NavigationBarItem(
                        selected = tab == idx,
                        onClick = { tab = idx },
                        icon = { Icon(icon, contentDescription = label) },
                        label = { Text(label) }
                    )
                }
            }
        }
    ) { padding ->
        Box(modifier = Modifier.padding(padding)) {
            when (tab) {
                0 -> HomeScreen(
                    ui = ui,
                    vpn = vpn,
                    onToggleVpn = {
                        if (vpn.status == VpnStatus.CONNECTED || vpn.status == VpnStatus.CONNECTING) {
                            JBoxVpnService.stop(activity)
                        } else {
                            requestStartVpn()
                        }
                    },
                    onSwitchKernel = vm::switchKernel,
                    onSyncActive = vm::syncProfile,
                    onOpenSettings = { tab = 3 }
                )
                1 -> NodesScreen(
                    ui = ui,
                    vpn = vpn,
                    onRefresh = { vm.refreshProxies() },
                    onSelectNode = vm::selectProxyNode,
                    onTestGroup = vm::testGroupDelay,
                    onTestNode = vm::testSingleNodeDelay
                )
                2 -> LogsScreen(
                    ui = ui,
                    logs = logs,
                    onClearLogs = vm::clearLogs
                )
                3 -> SettingsScreen(
                    ui = ui,
                    onPair = vm::pairServer,
                    onPickOfflineBackup = { backupPickerLauncher.launch(arrayOf("application/json", "*/*")) },
                    onSelectProfile = vm::selectProfile,
                    onSyncProfile = vm::syncProfile,
                    onDeleteProfile = vm::deleteProfile,
                    onSaveAdvanced = vm::saveAdvancedPrefs,
                    onClearPendingLink = { vm.setPendingPairLink(null) }
                )
            }
        }
    }
}
