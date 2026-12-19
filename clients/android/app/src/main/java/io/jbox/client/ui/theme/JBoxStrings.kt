package io.jbox.client.ui.theme

import androidx.compose.runtime.compositionLocalOf

/**
 * All user-facing copy of the Android client in Simplified Chinese, Traditional Chinese and English.
 *
 *  - Every screen reads it through [LocalJBoxStrings]; switching `AndroidSettings.language`
 *    recomposes the whole tree immediately (no Activity restart).
 *  - Non-composable code (ViewModel toasts, route diagnostics, services, notifications) resolves it
 *    with `JBoxStrings.of(language)`, where `language` is the persisted `AndroidSettings.language`.
 *  - Text with placeholders is a function, so a missing or mis-typed argument is a compile error.
 *
 * NOTE: generated from a single tri-lingual table — edit all three languages together.
 */
interface JBoxStrings {
    val actionDirect: String
    val actionReject: String
    val actionProxy: String
    val ok: String
    val cancel: String
    val save: String
    val add: String
    val delete: String
    val done: String
    val close: String
    val sync: String
    val test: String
    val tabHome: String
    val tabProxies: String
    val tabConnections: String
    val tabSettings: String
    val settingsConfigTab: String
    val settingsAppTab: String
    val languageTitle: String
    val themeTitle: String
    val themeSystem: String
    val themeLight: String
    val themeDark: String
    val backgroundTitle: String
    val checkUpdatesTitle: String
    val wifiPauseTitle: String
    val wifiManageTitle: String
    val perAppTitle: String
    val perAppAllow: String
    val perAppDisallow: String
    val selectAppsTitle: String
    val systemSettingsTitle: String
    val addConfigTitle: String
    val toastVpnPermissionDenied: String
    val toastAddConfigFirst: String
    val homeNotReady: String
    val homeConnected: String
    val homeConnecting: String
    val homePaused: String
    val homeTapToConnect: String
    val homeAddConfigHint: String
    fun homeProfileLine(name: String, count: Int, kernel: String): String
    val statActiveConnections: String
    val statUpload: String
    val statDownload: String
    val syncInProgress: String
    val syncLatestConfig: String
    val proxiesTabNodes: String
    val proxiesTabRules: String
    val proxiesTabDns: String
    val proxiesEmptyPaused: String
    val proxiesEmptyConnectFirst: String
    val proxiesEmpty: String
    fun proxiesGroupLine(type: String, now: String): String
    fun proxiesRecent(count: Int): String
    val delayTimeout: String
    val delayTest: String
    val addRuleButton: String
    val myRulesHint: String
    val defaultRulesTitle: String
    val ruleFinalTraffic: String
    val dnsPolicyTitle: String
    val dnsDirectLabel: String
    val dnsDirectDefault: String
    val dnsDirectHint: String
    val dnsProxyLabel: String
    val dnsProxyDefault: String
    val addRuleDialogTitle: String
    val ruleTypeDomainSuffix: String
    val ruleTypeDomain: String
    val ruleTypeKeyword: String
    val ruleTypeIpCidr: String
    val ruleValueLabel: String
    val editDnsDialogTitle: String
    val dnsDirectFieldLabel: String
    val dnsProxyFieldLabel: String
    val connTabRoute: String
    val connTabConnections: String
    val connTabLogs: String
    val cdSearch: String
    val cdClearLogs: String
    val cdToggleDetails: String
    val cdReprobe: String
    val searchHintRoute: String
    val searchHintConnections: String
    val searchHintLogs: String
    val routeTitle: String
    fun routeSubtitle(current: String): String
    val step5Final: String
    val step4Rule: String
    val step3Inbound: String
    val step2Dns: String
    val step1Access: String
    val realTitle: String
    val realSubtitle: String
    val step5Real: String
    val connNotConnected: String
    val connEmpty: String
    fun connNoMatch(filter: String): String
    val logsEmpty: String
    val closeAllConnections: String
    val toastConnectionsClosed: String
    val badgeWait: String
    val outDirect: String
    val outReject: String
    val outProxy: String
    val routeDnsDirectDefault: String
    val routeDnsProxyDefault: String
    val inboundDirectBypass: String
    val inboundTunMixed: String
    fun ruleCustom(type: String, value: String): String
    fun inboundTunKernel(kernel: String): String
    val ruleGoogleCn: String
    val ruleFinal: String
    val badgeProbing: String
    val stepProbing: String
    fun probeFailed(elapsed: Long, message: String): String
    val realRuleHandled: String
    val realRuleNotConnected: String
    fun realChainLocal(port: Int): String
    val realChainDirect: String
    val realRuleKernelMatch: String
    val badgeDone: String
    val badgeFailed: String
    val dnsViaKernel: String
    val dnsSystem: String
    val inboundPhysical: String
    val upToDate: String
    fun upToDateVersion(version: String): String
    fun updateFoundMessage(tag: String, current: String): String
    val updateCheckFailedPrefix: String
    fun updateCheckFailed(message: String): String
    fun toastInitFailed(message: String): String
    val toastSavedReconnect: String
    val toastRuleAdded: String
    fun toastKernelSwitching(kernel: String): String
    fun toastKernelSwitchedPaused(kernel: String): String
    fun toastKernelSwitched(kernel: String): String
    fun toastKernelSwitchFailed(message: String): String
    fun toastPaired(name: String, count: Int): String
    fun toastPairFailed(message: String): String
    fun toastImported(name: String, count: Int): String
    fun toastImportFailed(message: String): String
    val errReadFile: String
    fun toastSynced(count: Int): String
    fun toastSyncFailed(message: String): String
    fun toastSelectProfileFailed(message: String): String
    val toastProfileDeleted: String
    fun toastDeleteFailed(message: String): String
    val toastDnsSaved: String
    fun toastSaveFailed(message: String): String
    val toastCheckingUpdate: String
    val toastNoApk: String
    val toastInstallPerm: String
    fun toastDownloadFailed(message: String): String
    val toastNodeSwitchFailed: String
    fun toastSpeedtestFailed(message: String): String
    val toastLocationNeeded: String
    val toastLocationDenied: String
    val profilesEmpty: String
    val profileUnnamed: String
    fun profileNodeCount(count: Int): String
    val profileOfflineBackup: String
    val profileRouterPair: String
    val cdSync: String
    val cdDelete: String
    val vpnRunning: String
    val vpnAutoPaused: String
    val vpnStopped: String
    fun wifiPauseHint(hint: String): String
    fun wifiNetworkCount(count: Int): String
    val perAppEmptyHint: String
    fun appCount(count: Int): String
    val blockQuicTitle: String
    val blockQuicSubtitle: String
    val directBypassTitle: String
    val directBypassSubtitle: String
    val googleCnTitle: String
    val googleCnSubtitle: String
    val keepAliveTitle: String
    val chainTitle: String
    val chainSubtitle: String
    val chainEmpty: String
    val chainAddButton: String
    val chainNameLabel: String
    val chainFrontLabel: String
    val chainLandingLabel: String
    val chainNodeHint: String
    val chainEnabled: String
    val chainDisabled: String
    val toastChainAdded: String
    val toastChainTagsRequired: String
    val toastChainSameNode: String
    val toastChainCycle: String
    val unlockFilterAll: String
    val unlockFilterEmpty: String
    fun pendingCount(count: Int): String
    val readyState: String
    fun updateFoundShort(tag: String): String
    val speedtestTitle: String
    val speedtestSubtitle: String
    val speedtestUrlLabel: String
    val timeoutMsLabel: String
    val lowMsLabel: String
    val medMsLabel: String
    val speedtestHint: String
    val toastSpeedtestUrlEmpty: String
    val toastThresholdNumeric: String
    val toastMedGtLow: String
    val toastSpeedtestSaved: String
    val saveSpeedtestButton: String
    val autoRefreshTitle: String
    val autoRefreshOff: String
    val autoRefreshEvery6h: String
    val autoRefreshEvery12h: String
    val autoRefreshEvery24h: String
    val autoRefreshEvery3d: String
    val autoRefreshSubtitle: String
    fun autoRefreshLast(time: String, result: String): String
    fun autoRefreshResultOk(count: Int): String
    val autoRefreshResultSkipped: String
    fun autoRefreshResultFailed(message: String): String
    fun toastAutoRefreshOn(label: String): String
    val toastAutoRefreshOff: String
    fun updateDialogTitle(tag: String): String
    fun updateVersionLine(current: String, latest: String): String
    fun updateSizeSuffix(size: String): String
    fun updateDownloadingLine(percent: Int): String
    val updateDownloadNow: String
    val updateDownloadingBtn: String
    val updateOpenBrowser: String
    val updateLater: String
    val addConfigSubtitle: String
    val cdClose: String
    val addConfigPlaceholder: String
    val pairCodeLabel: String
    val addConfigHint: String
    val importing: String
    val importNow: String
    val scanQr: String
    val pasteConfig: String
    val pickFile: String
    val toastScannedNeedCode: String
    val toastScannedConfirm: String
    val qrPrompt: String
    val toastCameraNeeded: String
    val toastClipboardEmpty: String
    val keepAliveSheetTitle: String
    val keepAliveSheetSubtitle: String
    val badgeAllowed: String
    val badgePending: String
    val batteryTitle: String
    val batterySubtitle: String
    val alwaysOnTitle: String
    val alwaysOnSubtitle: String
    val badgeAlwaysOnDone: String
    val badgeAlwaysOnTodo: String
    val notifTitle: String
    val notifSubtitle: String
    val locationTitle: String
    val locationSubtitle: String
    val badgeLocationPending: String
    val goToSettings: String
    val wifiDialogHint: String
    val wifiSsidPlaceholder: String
    val useCurrentWifi: String
    val wifiNoConnected: String
    val wifiNeedLocation: String
    val wifiNone: String
    fun appPickerTitle(count: Int): String
    val appPickerSearch: String
    val installTitle: String
    val installNoConfirmUi: String
    fun installOpenConfirmFailed(message: String): String
    val installSuccessTitle: String
    val installSuccessText: String
    val installFailedTitle: String
    val installAborted: String
    val installBlocked: String
    val installConflict: String
    val installIncompatible: String
    val installInvalid: String
    val installStorage: String
    fun installFailedCode(code: Int): String
    val notifChannelUpdate: String
    val vpnConnecting: String
    fun vpnConnected(profile: String, kernel: String): String
    val errTunLost: String
    val errKernelDied: String
    fun errIpv6Refused(message: String): String
    val errVpnEstablishRefused: String
    val errTunnelStart: String
    fun logTunnelStarted(fd: Int, port: Int): String
    fun errKernelExitDetail(code: Int, detail: String): String
    fun errKernelExit(code: Int): String
    fun vpnStartFailed(typeName: String): String
    fun vpnConnectFailedLog(reason: String): String
    val errParkedTunRefused: String
    fun logPausedOnWifi(ssid: String): String
    fun vpnPausedOnWifi(ssid: String): String
    val logResumed: String
    val notifChannelVpn: String
    val notifTitleRunning: String
    val notifActionDisconnect: String
    val errLockdown: String
    val tilePaused: String
    fun logKernelFileMissing(path: String): String
    fun logKernelStart(kernel: String, command: String): String
    fun logKernelStartFailed(message: String): String
    fun logKernelExited(code: Int): String
    fun logExitCallbackFailed(message: String): String
    fun errKernelExitedAtStart(code: Int): String
    fun logKernelReady(port: Int): String
    fun errKernelListenTimeout(port: Int): String
    val logKernelStopped: String

    /** Human label for one of the supported intervals (see AndroidSettings.AUTO_REFRESH_CHOICES). */
    fun autoRefreshLabel(hours: Int): String = when (hours) {
        6 -> autoRefreshEvery6h
        12 -> autoRefreshEvery12h
        24 -> autoRefreshEvery24h
        72 -> autoRefreshEvery3d
        else -> autoRefreshOff
    }

    /**
     * Renders the bookkeeping code written by the background refresh job:
     * `ok:<nodeCount>` | `skip:<reason>` | `err:<message>`. Empty input yields an empty string.
     */
    fun autoRefreshResultText(result: String): String = when {
        result.startsWith("ok:") ->
            result.removePrefix("ok:").toIntOrNull()?.let { autoRefreshResultOk(it) } ?: autoRefreshResultOk(0)
        result.startsWith("skip:") -> autoRefreshResultSkipped
        result.startsWith("err:") -> autoRefreshResultFailed(result.removePrefix("err:"))
        else -> ""
    }

    // Wave B — airport subscription import & subscription management
    val subTabRouter: String
    val subTabAirport: String
    val subUrlPlaceholder: String
    val rawNodesPlaceholder: String
    val subNameLabel: String
    val subManageTitle: String
    val subManageSubtitle: String
    val subRefreshNow: String
    val subNoSubs: String
    val subNoUrl: String
    val subNoExpire: String
    val toastSubUrlEmpty: String
    val toastSubApplied: String
    fun subExpireDate(date: String): String
    fun subTrafficLine(usedText: String, totalText: String): String
    fun subRefreshOk(updated: Int, nodes: Int): String
    fun toastSubRefreshFailed(message: String): String

    companion object {
        /** `zh-CN` (default) | `zh-TW` | `en` — unknown values fall back to Simplified Chinese. */
        fun of(language: String): JBoxStrings = when (language) {
            "en" -> StringsEn
            "zh-TW" -> StringsZhTw
            else -> StringsZhCn
        }
    }
}

private object StringsZhCn : JBoxStrings {
    override val actionDirect: String = "直连"
    override val actionReject: String = "拦截"
    override val actionProxy: String = "代理"
    override val ok: String = "确定"
    override val cancel: String = "取消"
    override val save: String = "保存"
    override val add: String = "添加"
    override val delete: String = "删除"
    override val done: String = "完成"
    override val close: String = "关闭"
    override val sync: String = "同步"
    override val test: String = "测试"
    override val tabHome: String = "首页"
    override val tabProxies: String = "代理"
    override val tabConnections: String = "连接"
    override val tabSettings: String = "设置"
    override val settingsConfigTab: String = "配置"
    override val settingsAppTab: String = "设置"
    override val languageTitle: String = "语言"
    override val themeTitle: String = "主题"
    override val themeSystem: String = "系统"
    override val themeLight: String = "亮色"
    override val themeDark: String = "深色"
    override val backgroundTitle: String = "开启背景"
    override val checkUpdatesTitle: String = "检查更新"
    override val wifiPauseTitle: String = "连接指定 Wi-Fi 暂停 VPN"
    override val wifiManageTitle: String = "Wi-Fi 管理"
    override val perAppTitle: String = "指定 App 进 / 不进 VPN"
    override val perAppAllow: String = "只让选中的走"
    override val perAppDisallow: String = "选中的不走"
    override val selectAppsTitle: String = "选择 App"
    override val systemSettingsTitle: String = "系统设置"
    override val addConfigTitle: String = "添加配置"
    override val toastVpnPermissionDenied: String = "未授予 VPN 权限"
    override val toastAddConfigFirst: String = "请先在「设置」里添加配置"
    override val homeNotReady: String = "未就绪"
    override val homeConnected: String = "已连接"
    override val homeConnecting: String = "连接中..."
    override val homePaused: String = "已暂停（信任 Wi-Fi）"
    override val homeTapToConnect: String = "点击连接"
    override val homeAddConfigHint: String = "先在「设置」里添加配置"
    override fun homeProfileLine(name: String, count: Int, kernel: String): String = "${name} · ${count} 节点 · ${kernel}"
    override val statActiveConnections: String = "活跃连接"
    override val statUpload: String = "上行"
    override val statDownload: String = "下行"
    override val syncInProgress: String = "同步中..."
    override val syncLatestConfig: String = "同步路由器最新配置"
    override val proxiesTabNodes: String = "分流节点"
    override val proxiesTabRules: String = "规则"
    override val proxiesTabDns: String = "DNS"
    override val proxiesEmptyPaused: String = "已在信任 Wi-Fi 自动暂停（离开后自动恢复）"
    override val proxiesEmptyConnectFirst: String = "还没有节点（请先在首页连接）"
    override val proxiesEmpty: String = "还没有节点"
    override fun proxiesGroupLine(type: String, now: String): String = "${type} · 当前：${now}"
    override fun proxiesRecent(count: Int): String = "近${count}次 "
    override val delayTimeout: String = "超时"
    override val delayTest: String = "测速"
    override val addRuleButton: String = "+ 添加规则"
    override val myRulesHint: String = "我的规则存在这台手机上，优先于默认规则生效。"
    override val defaultRulesTitle: String = "默认规则 · 中国大陆"
    override val ruleFinalTraffic: String = "其余流量"
    override val dnsPolicyTitle: String = "DNS 策略 · 中国大陆"
    override val dnsDirectLabel: String = "直连 DNS"
    override val dnsDirectDefault: String = "系统 DNS (223.5.5.5)"
    override val dnsDirectHint: String = "手机当前直连解析 DNS（点击编辑）"
    override val dnsProxyLabel: String = "代理 DNS"
    override val dnsProxyDefault: String = "TCP 1.1.1.1:53"
    override val addRuleDialogTitle: String = "添加本机规则"
    override val ruleTypeDomainSuffix: String = "域名后缀"
    override val ruleTypeDomain: String = "完整域名"
    override val ruleTypeKeyword: String = "关键词"
    override val ruleTypeIpCidr: String = "IP 段"
    override val ruleValueLabel: String = "匹配值（例如 example.com）"
    override val editDnsDialogTitle: String = "编辑 DNS 策略"
    override val dnsDirectFieldLabel: String = "直连 DNS（留空默认 223.5.5.5）"
    override val dnsProxyFieldLabel: String = "代理 DNS（例如 tcp://1.1.1.1:53）"
    override val connTabRoute: String = "路由"
    override val connTabConnections: String = "连接"
    override val connTabLogs: String = "日志"
    override val cdSearch: String = "搜索"
    override val cdClearLogs: String = "清除日志"
    override val cdToggleDetails: String = "展开或收起详情"
    override val cdReprobe: String = "重新探测"
    override val searchHintRoute: String = "输入域名或 URL，回车测试路由（如 google.com）"
    override val searchHintConnections: String = "按域名、规则或出站过滤连接"
    override val searchHintLogs: String = "过滤内核日志关键字"
    override val routeTitle: String = "规则路由"
    override fun routeSubtitle(current: String): String = "依据当前设置推算（点右上角搜索可输入域名，当前：${current}）"
    override val step5Final: String = "最终出口"
    override val step4Rule: String = "规则匹配"
    override val step3Inbound: String = "业务入口"
    override val step2Dns: String = "DNS 解析"
    override val step1Access: String = "发起访问"
    override val realTitle: String = "真实路由"
    override val realSubtitle: String = "本机发起一次真实访问"
    override val step5Real: String = "最终出口 / 访问结果"
    override val connNotConnected: String = "VPN 未连接，连接后将在此实时显示活跃连接"
    override val connEmpty: String = "当前没有活跃连接"
    override fun connNoMatch(filter: String): String = "没有匹配「${filter}」的连接"
    override val logsEmpty: String = "暂无内核日志"
    override val closeAllConnections: String = "关闭全部"
    override val toastConnectionsClosed: String = "已关闭全部连接"
    override val badgeWait: String = "等待查询..."
    override val outDirect: String = "直连 (DIRECT)"
    override val outReject: String = "拦截 (REJECT)"
    override val outProxy: String = "代理 (PROXY)"
    override val routeDnsDirectDefault: String = "直连 DNS (223.5.5.5)"
    override val routeDnsProxyDefault: String = "代理 DNS (TCP 1.1.1.1:53)"
    override val inboundDirectBypass: String = "直连不进内核"
    override val inboundTunMixed: String = "TUN / 混合入口"
    override fun ruleCustom(type: String, value: String): String = "自定义 ${type}:${value}"
    override fun inboundTunKernel(kernel: String): String = "TUN → ${kernel}"
    override val ruleGoogleCn: String = "Google CN 域名规则"
    override val ruleFinal: String = "final (其余流量)"
    override val badgeProbing: String = "探测中..."
    override val stepProbing: String = "正在发起真实访问..."
    override fun probeFailed(elapsed: Long, message: String): String = "访问失败 (${elapsed} ms): ${message}"
    override val realRuleHandled: String = "由内核处理"
    override val realRuleNotConnected: String = "未连接 VPN（直连本机网络）"
    override fun realChainLocal(port: Int): String = "本地代理 127.0.0.1:${port}"
    override val realChainDirect: String = "本机直连"
    override val realRuleKernelMatch: String = "内核规则匹配"
    override val badgeDone: String = "已完成"
    override val badgeFailed: String = "失败"
    override val dnsViaKernel: String = "经内核解析"
    override val dnsSystem: String = "系统 DNS"
    override val inboundPhysical: String = "物理网卡直连"
    override val upToDate: String = "当前已是最新版本"
    override fun upToDateVersion(version: String): String = "当前已是最新版本 (v${version})"
    override fun updateFoundMessage(tag: String, current: String): String = "发现新版本 ${tag}（当前 v${current}）"
    override val updateCheckFailedPrefix: String = "检查更新失败"
    override fun updateCheckFailed(message: String): String = "检查更新失败: ${message}"
    override fun toastInitFailed(message: String): String = "初始化失败: ${message}"
    override val toastSavedReconnect: String = "设置已保存，重新连接后生效"
    override val toastRuleAdded: String = "已添加规则（重连后生效）"
    override fun toastKernelSwitching(kernel: String): String = "正在切换到 ${kernel} 内核..."
    override fun toastKernelSwitchedPaused(kernel: String): String = "已切换内核为 ${kernel}（离开信任 Wi-Fi 恢复后生效）"
    override fun toastKernelSwitched(kernel: String): String = "已切换内核为 ${kernel}"
    override fun toastKernelSwitchFailed(message: String): String = "切换内核失败: ${message}"
    override fun toastPaired(name: String, count: Int): String = "已配对「${name}」（${count} 个节点）"
    override fun toastPairFailed(message: String): String = "配对失败: ${message}"
    override fun toastImported(name: String, count: Int): String = "已导入「${name}」（${count} 个节点）"
    override fun toastImportFailed(message: String): String = "导入失败: ${message}"
    override val errReadFile: String = "无法读取所选文件"
    override fun toastSynced(count: Int): String = "同步成功：${count} 个节点"
    override fun toastSyncFailed(message: String): String = "同步失败: ${message}"
    override fun toastSelectProfileFailed(message: String): String = "切换配置失败: ${message}"
    override val toastProfileDeleted: String = "已删除配置"
    override fun toastDeleteFailed(message: String): String = "删除失败: ${message}"
    override val toastDnsSaved: String = "DNS 设置已保存（重连后生效）"
    override fun toastSaveFailed(message: String): String = "保存失败: ${message}"
    override val toastCheckingUpdate: String = "正在检查更新..."
    override val toastNoApk: String = "该版本尚未上传 APK，请点击「浏览器打开」查看"
    override val toastInstallPerm: String = "请先开启「允许安装未知应用」，返回后再次点击「立即下载安装」"
    override fun toastDownloadFailed(message: String): String = "下载失败: ${message}（可点「浏览器打开」下载）"
    override val toastNodeSwitchFailed: String = "切换节点失败"
    override fun toastSpeedtestFailed(message: String): String = "测速失败: ${message}"
    override val toastLocationNeeded: String = "需要定位权限才能读取当前 Wi-Fi 名称（Android 系统限制）"
    override val toastLocationDenied: String = "定位权限被拒绝，Wi-Fi SSID 自动暂停将无法读取网络名"
    override val profilesEmpty: String = "还没有配置，点右上角 + 添加"
    override val profileUnnamed: String = "未命名配置"
    override fun profileNodeCount(count: Int): String = "${count} 个节点"
    override val profileOfflineBackup: String = "离线备份"
    override val profileRouterPair: String = "路由器配对"
    override val cdSync: String = "同步"
    override val cdDelete: String = "删除"
    override val vpnRunning: String = "VPN 运行中"
    override val vpnAutoPaused: String = "已在信任 Wi-Fi 自动暂停"
    override val vpnStopped: String = "VPN 未启动"
    override fun wifiPauseHint(hint: String): String = "离开指定 Wi-Fi 后自动恢复连接  ${hint}"
    override fun wifiNetworkCount(count: Int): String = "${count} 个网络"
    override val perAppEmptyHint: String = "没选 App 时，所有 App 都进 VPN"
    override fun appCount(count: Int): String = "${count} 个 App"
    override val blockQuicTitle: String = "关闭 QUIC"
    override val blockQuicSubtitle: String = "HTTP/3 走 UDP 不进过滤，关闭后 App 自动回退 TCP"
    override val directBypassTitle: String = "直连不进内核"
    override val directBypassSubtitle: String = "有些 App 异常（如 QQ 浏览器、夸克等），请保持开启"
    override val googleCnTitle: String = "Google CN 域名重写"
    override val googleCnSubtitle: String = "在中国大陆境内 Google Play 异常时打开"
    override val keepAliveTitle: String = "保活与系统权限"
    override val chainTitle: String = "链式代理（前置 → 落地）"
    override val chainSubtitle: String = "经「前置节点」再连到「落地节点」，出口 IP 为落地节点"
    override val chainEmpty: String = "暂无链式代理，点「添加」创建"
    override val chainAddButton: String = "添加"
    override val chainNameLabel: String = "名称（可选）"
    override val chainFrontLabel: String = "前置节点"
    override val chainLandingLabel: String = "落地节点"
    override val chainNodeHint: String = "输入或从下方选择节点"
    override val chainEnabled: String = "已启用"
    override val chainDisabled: String = "已停用"
    override val toastChainAdded: String = "链式代理已添加"
    override val toastChainTagsRequired: String = "请选择前置节点和落地节点"
    override val toastChainSameNode: String = "前置节点与落地节点不能相同"
    override val toastChainCycle: String = "链式代理存在环路（如 A→B→A）"
    override val unlockFilterAll: String = "全部"
    override val unlockFilterEmpty: String = "当前分组没有解锁该平台的节点"
    override fun pendingCount(count: Int): String = "${count} 项待设置"
    override val readyState: String = "已就绪"
    override fun updateFoundShort(tag: String): String = "发现 ${tag}"
    override val speedtestTitle: String = "测速设置"
    override val speedtestSubtitle: String = "测速 URL、超时与延迟配色阈值（测速后节点会记录最近 5 次结果）"
    override val speedtestUrlLabel: String = "测速 URL"
    override val timeoutMsLabel: String = "超时 ms"
    override val lowMsLabel: String = "低延迟 ms"
    override val medMsLabel: String = "中延迟 ms"
    override val speedtestHint: String = "低于低延迟显示绿色，介于低/中之间显示琥珀色，超过中延迟显示红色"
    override val toastSpeedtestUrlEmpty: String = "测速 URL 不能为空"
    override val toastThresholdNumeric: String = "超时 / 阈值必须是数字"
    override val toastMedGtLow: String = "中延迟阈值必须大于低延迟阈值"
    override val toastSpeedtestSaved: String = "测速设置已保存"
    override val saveSpeedtestButton: String = "保存测速设置"
    override val autoRefreshTitle: String = "后台自动刷新间隔"
    override val autoRefreshOff: String = "关闭"
    override val autoRefreshEvery6h: String = "每 6 小时"
    override val autoRefreshEvery12h: String = "每 12 小时"
    override val autoRefreshEvery24h: String = "每 24 小时"
    override val autoRefreshEvery3d: String = "每 3 天"
    override val autoRefreshSubtitle: String = "到点且联网时，在后台同步当前激活的配置。"
    override fun autoRefreshLast(time: String, result: String): String = "上次自动刷新：${time} · ${result}"
    override fun autoRefreshResultOk(count: Int): String = "成功（${count} 个节点）"
    override val autoRefreshResultSkipped: String = "已跳过（无在线配置）"
    override fun autoRefreshResultFailed(message: String): String = "失败：${message}"
    override fun toastAutoRefreshOn(label: String): String = "已开启后台自动刷新（${label}）"
    override val toastAutoRefreshOff: String = "已关闭后台自动刷新"
    override fun updateDialogTitle(tag: String): String = "发现新版本 ${tag}"
    override fun updateVersionLine(current: String, latest: String): String = "当前版本：v${current}\n最新版本：${latest}"
    override fun updateSizeSuffix(size: String): String = "（${size}）"
    override fun updateDownloadingLine(percent: Int): String = "正在下载安装包... ${percent}%"
    override val updateDownloadNow: String = "立即下载安装"
    override val updateDownloadingBtn: String = "下载中..."
    override val updateOpenBrowser: String = "浏览器打开"
    override val updateLater: String = "稍后"
    override val addConfigSubtitle: String = "节点分流、本地分流都从这里导入"
    override val cdClose: String = "关闭"
    override val addConfigPlaceholder: String = "粘贴路由器配对链接、离线备份 JSON 或分享链接，一行一条"
    override val pairCodeLabel: String = "路由器配对码（若链接中已包含可留空）"
    override val addConfigHint: String = "扫码导入路由器配置时，请连接同一局域网，或确认可通过公网访问路由器面板。"
    override val importing: String = "导入中..."
    override val importNow: String = "立即导入"
    override val scanQr: String = "扫码导入"
    override val pasteConfig: String = "粘贴配置"
    override val pickFile: String = "选择文件"
    override val toastScannedNeedCode: String = "已扫描路由器链接，请输入面板上的 4 位配对码后点击「立即导入」"
    override val toastScannedConfirm: String = "已扫描内容，请确认后点击「立即导入」"
    override val qrPrompt: String = "将路由器 J-Box 二维码对准取景框"
    override val toastCameraNeeded: String = "需要相机权限才能扫码导入"
    override val toastClipboardEmpty: String = "剪贴板为空"
    override val keepAliveSheetTitle: String = "保活与系统权限引导"
    override val keepAliveSheetSubtitle: String = "逐项检查，避免后台被杀或 VPN 被系统拦截"
    override val badgeAllowed: String = "✓ 已允许"
    override val badgePending: String = "ⓘ 待设置"
    override val batteryTitle: String = "忽略电池优化"
    override val batterySubtitle: String = "熄屏后系统不会为了省电冻结 VPN 进程"
    override val alwaysOnTitle: String = "始终开启的 VPN"
    override val alwaysOnSubtitle: String = "跳转后请勿勾选「阻止不使用 VPN 的连接」，否则会触发 lockdown 拦截，VPN 无法建立"
    override val badgeAlwaysOnDone: String = "✓ 已标记完成"
    override val badgeAlwaysOnTodo: String = "ⓘ 设好了，标记完成"
    override val notifTitle: String = "通知权限（Android 13+）"
    override val notifSubtitle: String = "开启后前台 VPN 通知可见，系统不会把 VPN 当后台程序清理"
    override val locationTitle: String = "定位权限（Wi-Fi SSID 自动暂停）"
    override val locationSubtitle: String = "Android 系统要求授予定位权限才允许读取当前 Wi-Fi 名称"
    override val badgeLocationPending: String = "ⓘ 待授权"
    override val goToSettings: String = "去设置"
    override val wifiDialogHint: String = "连入以下 Wi-Fi（如已装 J-Box 路由器的家庭网络）时自动暂停手机 VPN："
    override val wifiSsidPlaceholder: String = "输入 Wi-Fi 名称 (SSID)"
    override val useCurrentWifi: String = "填入当前 Wi-Fi 名称"
    override val wifiNoConnected: String = "未检测到已连接的 Wi-Fi（请确认已开启定位开关）"
    override val wifiNeedLocation: String = "需要定位权限才能读取当前 Wi-Fi 名称"
    override val wifiNone: String = "暂未添加 Wi-Fi"
    override fun appPickerTitle(count: Int): String = "选择 App（已选 ${count} 个）"
    override val appPickerSearch: String = "搜索应用名称或包名"
    override val installTitle: String = "更新安装"
    override val installNoConfirmUi: String = "系统未返回安装确认界面，请重试"
    override fun installOpenConfirmFailed(message: String): String = "无法打开系统安装确认界面：${message}"
    override val installSuccessTitle: String = "更新安装成功"
    override val installSuccessText: String = "J-Box 已更新完成，重新打开应用即可生效"
    override val installFailedTitle: String = "更新安装失败"
    override val installAborted: String = "安装被中止"
    override val installBlocked: String = "安装被系统策略或安全软件拦截"
    override val installConflict: String = "与已安装版本签名或版本号冲突"
    override val installIncompatible: String = "安装包与当前系统不兼容"
    override val installInvalid: String = "安装包无效或已损坏"
    override val installStorage: String = "存储空间不足"
    override fun installFailedCode(code: Int): String = "安装失败 (code=${code})"
    override val notifChannelUpdate: String = "J-Box 更新"
    override val vpnConnecting: String = "正在连接 J-Box..."
    override fun vpnConnected(profile: String, kernel: String): String = "已连接 · ${profile} (${kernel})"
    override val errTunLost: String = "TUN 接口已失效，请重新连接"
    override val errKernelDied: String = "内核进程在启动后立即退出，请查看日志"
    override fun errIpv6Refused(message: String): String = "系统拒绝创建 IPv6 隧道（${message}），请在设置中关闭 IPv6 后重连"
    override val errVpnEstablishRefused: String = "系统拒绝创建 VPN 接口，请重新授予 VPN 权限后重试"
    override val errTunnelStart: String = "TUN 隧道启动失败 (hev-socks5-tunnel)"
    override fun logTunnelStarted(fd: Int, port: Int): String = "TUN 隧道已启动 (fd=${fd} -> 127.0.0.1:${port})"
    override fun errKernelExitDetail(code: Int, detail: String): String = "内核意外退出 (code=${code})：${detail}"
    override fun errKernelExit(code: Int): String = "内核意外退出 (code=${code})，请查看日志"
    override fun vpnStartFailed(typeName: String): String = "启动失败 (${typeName})"
    override fun vpnConnectFailedLog(reason: String): String = "连接失败: ${reason}"
    override val errParkedTunRefused: String = "系统拒绝创建暂停占位 VPN，请手动重新连接"
    override fun logPausedOnWifi(ssid: String): String = "检测到信任 Wi-Fi「${ssid}」，已暂停内核并切换到占位 TUN"
    override fun vpnPausedOnWifi(ssid: String): String = "已在信任 Wi-Fi「${ssid}」暂停，离开后自动恢复"
    override val logResumed: String = "已离开信任 Wi-Fi，自动恢复 VPN 连接"
    override val notifChannelVpn: String = "J-Box VPN 服务"
    override val notifTitleRunning: String = "J-Box 代理运行中"
    override val notifActionDisconnect: String = "断开连接"
    override val errLockdown: String = "系统已开启常开 VPN 锁定模式，请先关闭「阻止不使用 VPN 的连接」后重试"
    override val tilePaused: String = "J-Box (已暂停)"
    override fun logKernelFileMissing(path: String): String = "找不到内核文件: ${path}"
    override fun logKernelStart(kernel: String, command: String): String = "启动内核 (${kernel}): ${command}"
    override fun logKernelStartFailed(message: String): String = "启动内核进程失败: ${message}"
    override fun logKernelExited(code: Int): String = "内核意外退出 (code=${code})"
    override fun logExitCallbackFailed(message: String): String = "内核退出回调执行失败: ${message}"
    override fun errKernelExitedAtStart(code: Int): String = "内核进程启动后立即退出 (code=${code})，请查看日志"
    override fun logKernelReady(port: Int): String = "内核就绪，监听端口 127.0.0.1:${port}"
    override fun errKernelListenTimeout(port: Int): String = "等待内核监听 127.0.0.1:${port} 超时"
    override val logKernelStopped: String = "内核进程已停止"

    // Wave B — airport subscription import & subscription management
    override val subTabRouter: String = "路由器配置"
    override val subTabAirport: String = "机场订阅 / 节点"
    override val subUrlPlaceholder: String = "订阅链接 (http/https)"
    override val rawNodesPlaceholder: String = "节点分享链接、一行一条（ss/vmess/vless/trojan/hysteria2，或 Base64 / Clash YAML）"
    override val subNameLabel: String = "名称（选填）"
    override val subManageTitle: String = "订阅管理"
    override val subManageSubtitle: String = "本机导入的机场订阅：节点、流量与到期，无需路由器"
    override val subRefreshNow: String = "本地刷新"
    override val subNoSubs: String = "暂无订阅 — 点右上角 + 导入"
    override val subNoUrl: String = "手动导入节点（无刷新 URL）"
    override val subNoExpire: String = "无到期信息"
    override val toastSubUrlEmpty: String = "请输入订阅链接"
    override val toastSubApplied: String = "节点已更新并应用（VPN 未中断）"
    override fun subExpireDate(date: String): String = "${date} 到期"
    override fun subTrafficLine(usedText: String, totalText: String): String =
        if (totalText.isEmpty()) "已用 $usedText" else "已用 $usedText / 总量 $totalText"
    override fun subRefreshOk(updated: Int, nodes: Int): String = "已刷新 $updated 个订阅 · $nodes 个节点"
    override fun toastSubRefreshFailed(message: String): String = "本地刷新失败: $message"
}

private object StringsZhTw : JBoxStrings {
    override val actionDirect: String = "直連"
    override val actionReject: String = "攔截"
    override val actionProxy: String = "代理"
    override val ok: String = "確定"
    override val cancel: String = "取消"
    override val save: String = "儲存"
    override val add: String = "新增"
    override val delete: String = "刪除"
    override val done: String = "完成"
    override val close: String = "關閉"
    override val sync: String = "同步"
    override val test: String = "測試"
    override val tabHome: String = "首頁"
    override val tabProxies: String = "代理"
    override val tabConnections: String = "連線"
    override val tabSettings: String = "設定"
    override val settingsConfigTab: String = "設定檔"
    override val settingsAppTab: String = "設定"
    override val languageTitle: String = "語言"
    override val themeTitle: String = "主題"
    override val themeSystem: String = "系統"
    override val themeLight: String = "淺色"
    override val themeDark: String = "深色"
    override val backgroundTitle: String = "開啟背景"
    override val checkUpdatesTitle: String = "檢查更新"
    override val wifiPauseTitle: String = "連線指定 Wi-Fi 暫停 VPN"
    override val wifiManageTitle: String = "Wi-Fi 管理"
    override val perAppTitle: String = "指定 App 進 / 不進 VPN"
    override val perAppAllow: String = "僅讓選中的走"
    override val perAppDisallow: String = "選中的不走"
    override val selectAppsTitle: String = "選擇 App"
    override val systemSettingsTitle: String = "系統設定"
    override val addConfigTitle: String = "新增設定檔"
    override val toastVpnPermissionDenied: String = "未授予 VPN 權限"
    override val toastAddConfigFirst: String = "請先在「設定」裡新增設定檔"
    override val homeNotReady: String = "未就緒"
    override val homeConnected: String = "已連線"
    override val homeConnecting: String = "連線中…"
    override val homePaused: String = "已暫停（信任 Wi-Fi）"
    override val homeTapToConnect: String = "點按連線"
    override val homeAddConfigHint: String = "先在「設定」裡新增設定檔"
    override fun homeProfileLine(name: String, count: Int, kernel: String): String = "${name} · ${count} 個節點 · ${kernel}"
    override val statActiveConnections: String = "作用中連線"
    override val statUpload: String = "上傳"
    override val statDownload: String = "下載"
    override val syncInProgress: String = "同步中…"
    override val syncLatestConfig: String = "同步路由器最新設定檔"
    override val proxiesTabNodes: String = "分流節點"
    override val proxiesTabRules: String = "規則"
    override val proxiesTabDns: String = "DNS"
    override val proxiesEmptyPaused: String = "已在信任 Wi-Fi 自動暫停（離開後自動恢復）"
    override val proxiesEmptyConnectFirst: String = "還沒有節點（請先在首頁連線）"
    override val proxiesEmpty: String = "還沒有節點"
    override fun proxiesGroupLine(type: String, now: String): String = "${type} · 目前：${now}"
    override fun proxiesRecent(count: Int): String = "近${count}次 "
    override val delayTimeout: String = "逾時"
    override val delayTest: String = "測速"
    override val addRuleButton: String = "+ 新增規則"
    override val myRulesHint: String = "我的規則存在這支手機上，優先於預設規則生效。"
    override val defaultRulesTitle: String = "預設規則 · 中國大陸"
    override val ruleFinalTraffic: String = "其餘流量"
    override val dnsPolicyTitle: String = "DNS 策略 · 中國大陸"
    override val dnsDirectLabel: String = "直連 DNS"
    override val dnsDirectDefault: String = "系統 DNS (223.5.5.5)"
    override val dnsDirectHint: String = "手機目前直連解析 DNS（點按編輯）"
    override val dnsProxyLabel: String = "代理 DNS"
    override val dnsProxyDefault: String = "TCP 1.1.1.1:53"
    override val addRuleDialogTitle: String = "新增本機規則"
    override val ruleTypeDomainSuffix: String = "網域後綴"
    override val ruleTypeDomain: String = "完整網域"
    override val ruleTypeKeyword: String = "關鍵字"
    override val ruleTypeIpCidr: String = "IP 網段"
    override val ruleValueLabel: String = "匹配值（例如 example.com）"
    override val editDnsDialogTitle: String = "編輯 DNS 策略"
    override val dnsDirectFieldLabel: String = "直連 DNS（留空預設 223.5.5.5）"
    override val dnsProxyFieldLabel: String = "代理 DNS（例如 tcp://1.1.1.1:53）"
    override val connTabRoute: String = "路由"
    override val connTabConnections: String = "連線"
    override val connTabLogs: String = "日誌"
    override val cdSearch: String = "搜尋"
    override val cdClearLogs: String = "清除日誌"
    override val cdToggleDetails: String = "展開或收合詳情"
    override val cdReprobe: String = "重新探測"
    override val searchHintRoute: String = "輸入網域或 URL，按 Enter 測試路由（如 google.com）"
    override val searchHintConnections: String = "依網域、規則或出站篩選連線"
    override val searchHintLogs: String = "篩選核心日誌關鍵字"
    override val routeTitle: String = "規則路由"
    override fun routeSubtitle(current: String): String = "依目前設定推算（點右上角搜尋可輸入網域，目前：${current}）"
    override val step5Final: String = "最終出口"
    override val step4Rule: String = "規則匹配"
    override val step3Inbound: String = "業務入口"
    override val step2Dns: String = "DNS 解析"
    override val step1Access: String = "發起存取"
    override val realTitle: String = "真實路由"
    override val realSubtitle: String = "由本機發起一次真實存取"
    override val step5Real: String = "最終出口 / 存取結果"
    override val connNotConnected: String = "VPN 未連線，連線後將在此即時顯示作用中連線"
    override val connEmpty: String = "目前沒有作用中連線"
    override fun connNoMatch(filter: String): String = "沒有符合「${filter}」的連線"
    override val logsEmpty: String = "暫無核心日誌"
    override val closeAllConnections: String = "關閉全部"
    override val toastConnectionsClosed: String = "已關閉全部連線"
    override val badgeWait: String = "等待查詢…"
    override val outDirect: String = "直連 (DIRECT)"
    override val outReject: String = "攔截 (REJECT)"
    override val outProxy: String = "代理 (PROXY)"
    override val routeDnsDirectDefault: String = "直連 DNS (223.5.5.5)"
    override val routeDnsProxyDefault: String = "代理 DNS (TCP 1.1.1.1:53)"
    override val inboundDirectBypass: String = "直連不進核心"
    override val inboundTunMixed: String = "TUN / 混合入口"
    override fun ruleCustom(type: String, value: String): String = "自訂 ${type}:${value}"
    override fun inboundTunKernel(kernel: String): String = "TUN → ${kernel}"
    override val ruleGoogleCn: String = "Google CN 網域規則"
    override val ruleFinal: String = "final (其餘流量)"
    override val badgeProbing: String = "探測中…"
    override val stepProbing: String = "正在發起真實存取…"
    override fun probeFailed(elapsed: Long, message: String): String = "存取失敗 (${elapsed} ms): ${message}"
    override val realRuleHandled: String = "由核心處理"
    override val realRuleNotConnected: String = "未連線 VPN（直連本機網路）"
    override fun realChainLocal(port: Int): String = "本機代理 127.0.0.1:${port}"
    override val realChainDirect: String = "本機直連"
    override val realRuleKernelMatch: String = "核心規則匹配"
    override val badgeDone: String = "已完成"
    override val badgeFailed: String = "失敗"
    override val dnsViaKernel: String = "經核心解析"
    override val dnsSystem: String = "系統 DNS"
    override val inboundPhysical: String = "實體網卡直連"
    override val upToDate: String = "目前已是最新版本"
    override fun upToDateVersion(version: String): String = "目前已是最新版本 (v${version})"
    override fun updateFoundMessage(tag: String, current: String): String = "發現新版本 ${tag}（目前 v${current}）"
    override val updateCheckFailedPrefix: String = "檢查更新失敗"
    override fun updateCheckFailed(message: String): String = "檢查更新失敗: ${message}"
    override fun toastInitFailed(message: String): String = "初始化失敗: ${message}"
    override val toastSavedReconnect: String = "設定已儲存，重新連線後生效"
    override val toastRuleAdded: String = "已新增規則（重新連線後生效）"
    override fun toastKernelSwitching(kernel: String): String = "正在切換到 ${kernel} 核心…"
    override fun toastKernelSwitchedPaused(kernel: String): String = "已切換核心為 ${kernel}（離開信任 Wi-Fi 恢復後生效）"
    override fun toastKernelSwitched(kernel: String): String = "已切換核心為 ${kernel}"
    override fun toastKernelSwitchFailed(message: String): String = "切換核心失敗: ${message}"
    override fun toastPaired(name: String, count: Int): String = "已配對「${name}」（${count} 個節點）"
    override fun toastPairFailed(message: String): String = "配對失敗: ${message}"
    override fun toastImported(name: String, count: Int): String = "已匯入「${name}」（${count} 個節點）"
    override fun toastImportFailed(message: String): String = "匯入失敗: ${message}"
    override val errReadFile: String = "無法讀取所選檔案"
    override fun toastSynced(count: Int): String = "同步成功：${count} 個節點"
    override fun toastSyncFailed(message: String): String = "同步失敗: ${message}"
    override fun toastSelectProfileFailed(message: String): String = "切換設定檔失敗: ${message}"
    override val toastProfileDeleted: String = "已刪除設定檔"
    override fun toastDeleteFailed(message: String): String = "刪除失敗: ${message}"
    override val toastDnsSaved: String = "DNS 設定已儲存（重新連線後生效）"
    override fun toastSaveFailed(message: String): String = "儲存失敗: ${message}"
    override val toastCheckingUpdate: String = "正在檢查更新…"
    override val toastNoApk: String = "此版本尚未上傳 APK，請點「瀏覽器開啟」查看"
    override val toastInstallPerm: String = "請先開啟「允許安裝未知應用程式」，返回後再次點「立即下載安裝」"
    override fun toastDownloadFailed(message: String): String = "下載失敗: ${message}（可點「瀏覽器開啟」下載）"
    override val toastNodeSwitchFailed: String = "切換節點失敗"
    override fun toastSpeedtestFailed(message: String): String = "測速失敗: ${message}"
    override val toastLocationNeeded: String = "需要定位權限才能讀取目前 Wi-Fi 名稱（Android 系統限制）"
    override val toastLocationDenied: String = "定位權限遭拒，Wi-Fi SSID 自動暫停將無法讀取網路名稱"
    override val profilesEmpty: String = "還沒有設定檔，點右上角 + 新增"
    override val profileUnnamed: String = "未命名設定檔"
    override fun profileNodeCount(count: Int): String = "${count} 個節點"
    override val profileOfflineBackup: String = "離線備份"
    override val profileRouterPair: String = "路由器配對"
    override val cdSync: String = "同步"
    override val cdDelete: String = "刪除"
    override val vpnRunning: String = "VPN 執行中"
    override val vpnAutoPaused: String = "已在信任 Wi-Fi 自動暫停"
    override val vpnStopped: String = "VPN 未啟動"
    override fun wifiPauseHint(hint: String): String = "離開指定 Wi-Fi 後自動恢復連線  ${hint}"
    override fun wifiNetworkCount(count: Int): String = "${count} 個網路"
    override val perAppEmptyHint: String = "未選 App 時，所有 App 都進 VPN"
    override fun appCount(count: Int): String = "${count} 個 App"
    override val blockQuicTitle: String = "關閉 QUIC"
    override val blockQuicSubtitle: String = "HTTP/3 走 UDP 不進行過濾，關閉後 App 自動改用 TCP"
    override val directBypassTitle: String = "直連不進核心"
    override val directBypassSubtitle: String = "部分 App 會異常（如 QQ 瀏覽器、夸克等），請保持開啟"
    override val googleCnTitle: String = "Google CN 網域重寫"
    override val googleCnSubtitle: String = "在中國大陸境內 Google Play 異常時開啟"
    override val keepAliveTitle: String = "保活與系統權限"
    override val chainTitle: String = "鏈式代理（前置 → 落地）"
    override val chainSubtitle: String = "經「前置節點」再連到「落地節點」，出口 IP 為落地節點"
    override val chainEmpty: String = "暫無鏈式代理，點「新增」建立"
    override val chainAddButton: String = "新增"
    override val chainNameLabel: String = "名稱（可選）"
    override val chainFrontLabel: String = "前置節點"
    override val chainLandingLabel: String = "落地節點"
    override val chainNodeHint: String = "輸入或從下方選擇節點"
    override val chainEnabled: String = "已啟用"
    override val chainDisabled: String = "已停用"
    override val toastChainAdded: String = "鏈式代理已新增"
    override val toastChainTagsRequired: String = "請選擇前置節點和落地節點"
    override val toastChainSameNode: String = "前置節點與落地節點不能相同"
    override val toastChainCycle: String = "鏈式代理存在環路（如 A→B→A）"
    override val unlockFilterAll: String = "全部"
    override val unlockFilterEmpty: String = "目前分組沒有解鎖該平台的節點"
    override fun pendingCount(count: Int): String = "${count} 項待設定"
    override val readyState: String = "已就緒"
    override fun updateFoundShort(tag: String): String = "發現 ${tag}"
    override val speedtestTitle: String = "測速設定"
    override val speedtestSubtitle: String = "測速 URL、逾時與延遲配色門檻（測速後節點會記錄最近 5 次結果）"
    override val speedtestUrlLabel: String = "測速 URL"
    override val timeoutMsLabel: String = "逾時 ms"
    override val lowMsLabel: String = "低延遲 ms"
    override val medMsLabel: String = "中延遲 ms"
    override val speedtestHint: String = "低於低延遲顯示綠色，介於低/中之間顯示琥珀色，超過中延遲顯示紅色"
    override val toastSpeedtestUrlEmpty: String = "測速 URL 不能為空"
    override val toastThresholdNumeric: String = "逾時 / 門檻必須是數字"
    override val toastMedGtLow: String = "中延遲門檻必須大於低延遲門檻"
    override val toastSpeedtestSaved: String = "測速設定已儲存"
    override val saveSpeedtestButton: String = "儲存測速設定"
    override val autoRefreshTitle: String = "背景自動重新整理間隔"
    override val autoRefreshOff: String = "關閉"
    override val autoRefreshEvery6h: String = "每 6 小時"
    override val autoRefreshEvery12h: String = "每 12 小時"
    override val autoRefreshEvery24h: String = "每 24 小時"
    override val autoRefreshEvery3d: String = "每 3 天"
    override val autoRefreshSubtitle: String = "到期且連網時，在背景同步目前啟用的設定檔。"
    override fun autoRefreshLast(time: String, result: String): String = "上次自動重新整理：${time} · ${result}"
    override fun autoRefreshResultOk(count: Int): String = "成功（${count} 個節點）"
    override val autoRefreshResultSkipped: String = "已略過（無線上設定檔）"
    override fun autoRefreshResultFailed(message: String): String = "失敗：${message}"
    override fun toastAutoRefreshOn(label: String): String = "已啟用背景自動重新整理（${label}）"
    override val toastAutoRefreshOff: String = "已關閉背景自動重新整理"
    override fun updateDialogTitle(tag: String): String = "發現新版本 ${tag}"
    override fun updateVersionLine(current: String, latest: String): String = "目前版本：v${current}\n最新版本：${latest}"
    override fun updateSizeSuffix(size: String): String = "（${size}）"
    override fun updateDownloadingLine(percent: Int): String = "正在下載安裝包… ${percent}%"
    override val updateDownloadNow: String = "立即下載安裝"
    override val updateDownloadingBtn: String = "下載中…"
    override val updateOpenBrowser: String = "瀏覽器開啟"
    override val updateLater: String = "稍後"
    override val addConfigSubtitle: String = "節點分流、本機分流都從這裡匯入"
    override val cdClose: String = "關閉"
    override val addConfigPlaceholder: String = "貼上路由器配對連結、離線備份 JSON 或分享連結，一行一條"
    override val pairCodeLabel: String = "路由器配對碼（若連結中已包含可留空）"
    override val addConfigHint: String = "掃碼匯入路由器設定檔時，請連接同一區域網路，或確認可透過公網存取路由器面板。"
    override val importing: String = "匯入中…"
    override val importNow: String = "立即匯入"
    override val scanQr: String = "掃碼匯入"
    override val pasteConfig: String = "貼上設定檔"
    override val pickFile: String = "選擇檔案"
    override val toastScannedNeedCode: String = "已掃描路由器連結，請輸入面板上的 4 位配對碼後點「立即匯入」"
    override val toastScannedConfirm: String = "已掃描內容，請確認後點「立即匯入」"
    override val qrPrompt: String = "將路由器 J-Box 二維碼對準取景框"
    override val toastCameraNeeded: String = "需要相機權限才能掃碼匯入"
    override val toastClipboardEmpty: String = "剪貼簿為空"
    override val keepAliveSheetTitle: String = "保活與系統權限引導"
    override val keepAliveSheetSubtitle: String = "逐項檢查，避免背景被終止或 VPN 被系統攔截"
    override val badgeAllowed: String = "✓ 已允許"
    override val badgePending: String = "ⓘ 待設定"
    override val batteryTitle: String = "忽略電池最佳化"
    override val batterySubtitle: String = "螢幕關閉後系統不會為了省電凍結 VPN 行程"
    override val alwaysOnTitle: String = "一律開啟的 VPN"
    override val alwaysOnSubtitle: String = "跳轉後請勿勾選「封鎖沒有使用 VPN 的連線」，否則會觸發 lockdown 攔截，VPN 無法建立"
    override val badgeAlwaysOnDone: String = "✓ 已標記完成"
    override val badgeAlwaysOnTodo: String = "ⓘ 設好了，標記完成"
    override val notifTitle: String = "通知權限（Android 13+）"
    override val notifSubtitle: String = "開啟後前景 VPN 通知可見，系統不會把 VPN 當背景程式清理"
    override val locationTitle: String = "定位權限（Wi-Fi SSID 自動暫停）"
    override val locationSubtitle: String = "Android 系統要求授予定位權限才允許讀取目前 Wi-Fi 名稱"
    override val badgeLocationPending: String = "ⓘ 待授權"
    override val goToSettings: String = "前往設定"
    override val wifiDialogHint: String = "連入以下 Wi-Fi（如已安裝 J-Box 路由器的家庭網路）時自動暫停手機 VPN："
    override val wifiSsidPlaceholder: String = "輸入 Wi-Fi 名稱 (SSID)"
    override val useCurrentWifi: String = "填入目前 Wi-Fi 名稱"
    override val wifiNoConnected: String = "未偵測到已連線的 Wi-Fi（請確認已開啟定位功能）"
    override val wifiNeedLocation: String = "需要定位權限才能讀取目前 Wi-Fi 名稱"
    override val wifiNone: String = "尚未新增 Wi-Fi"
    override fun appPickerTitle(count: Int): String = "選擇 App（已選 ${count} 個）"
    override val appPickerSearch: String = "搜尋應用程式名稱或套件名稱"
    override val installTitle: String = "更新安裝"
    override val installNoConfirmUi: String = "系統未回傳安裝確認畫面，請重試"
    override fun installOpenConfirmFailed(message: String): String = "無法開啟系統安裝確認畫面：${message}"
    override val installSuccessTitle: String = "更新安裝成功"
    override val installSuccessText: String = "J-Box 已更新完成，重新開啟應用程式即可生效"
    override val installFailedTitle: String = "更新安裝失敗"
    override val installAborted: String = "安裝被中止"
    override val installBlocked: String = "安裝被系統政策或安全軟體攔截"
    override val installConflict: String = "與已安裝版本的簽章或版本號衝突"
    override val installIncompatible: String = "安裝包與目前系統不相容"
    override val installInvalid: String = "安裝包無效或已損毀"
    override val installStorage: String = "儲存空間不足"
    override fun installFailedCode(code: Int): String = "安裝失敗 (code=${code})"
    override val notifChannelUpdate: String = "J-Box 更新"
    override val vpnConnecting: String = "正在連線 J-Box…"
    override fun vpnConnected(profile: String, kernel: String): String = "已連線 · ${profile} (${kernel})"
    override val errTunLost: String = "TUN 介面已失效，請重新連線"
    override val errKernelDied: String = "核心行程在啟動後立即結束，請查看日誌"
    override fun errIpv6Refused(message: String): String = "系統拒絕建立 IPv6 通道（${message}），請在設定中關閉 IPv6 後重新連線"
    override val errVpnEstablishRefused: String = "系統拒絕建立 VPN 介面，請重新授予 VPN 權限後重試"
    override val errTunnelStart: String = "TUN 通道啟動失敗 (hev-socks5-tunnel)"
    override fun logTunnelStarted(fd: Int, port: Int): String = "TUN 通道已啟動 (fd=${fd} -> 127.0.0.1:${port})"
    override fun errKernelExitDetail(code: Int, detail: String): String = "核心意外結束 (code=${code})：${detail}"
    override fun errKernelExit(code: Int): String = "核心意外結束 (code=${code})，請查看日誌"
    override fun vpnStartFailed(typeName: String): String = "啟動失敗 (${typeName})"
    override fun vpnConnectFailedLog(reason: String): String = "連線失敗: ${reason}"
    override val errParkedTunRefused: String = "系統拒絕建立暫停用的 VPN，請手動重新連線"
    override fun logPausedOnWifi(ssid: String): String = "偵測到信任 Wi-Fi「${ssid}」，已暫停核心並切換至占位 TUN"
    override fun vpnPausedOnWifi(ssid: String): String = "已在信任 Wi-Fi「${ssid}」暫停，離開後自動恢復"
    override val logResumed: String = "已離開信任 Wi-Fi，自動恢復 VPN 連線"
    override val notifChannelVpn: String = "J-Box VPN 服務"
    override val notifTitleRunning: String = "J-Box 代理執行中"
    override val notifActionDisconnect: String = "中斷連線"
    override val errLockdown: String = "系統已啟用一律開啟 VPN 的鎖定模式，請先關閉「封鎖沒有使用 VPN 的連線」後重試"
    override val tilePaused: String = "J-Box (已暫停)"
    override fun logKernelFileMissing(path: String): String = "找不到核心檔案: ${path}"
    override fun logKernelStart(kernel: String, command: String): String = "啟動核心 (${kernel}): ${command}"
    override fun logKernelStartFailed(message: String): String = "啟動核心行程失敗: ${message}"
    override fun logKernelExited(code: Int): String = "核心意外結束 (code=${code})"
    override fun logExitCallbackFailed(message: String): String = "核心結束回呼執行失敗: ${message}"
    override fun errKernelExitedAtStart(code: Int): String = "核心行程啟動後立即結束 (code=${code})，請查看日誌"
    override fun logKernelReady(port: Int): String = "核心就緒，監聽連接埠 127.0.0.1:${port}"
    override fun errKernelListenTimeout(port: Int): String = "等待核心監聽 127.0.0.1:${port} 逾時"
    override val logKernelStopped: String = "核心行程已停止"

    // Wave B — airport subscription import & subscription management
    override val subTabRouter: String = "路由器設定"
    override val subTabAirport: String = "機場訂閱 / 節點"
    override val subUrlPlaceholder: String = "訂閱網址 (http/https)"
    override val rawNodesPlaceholder: String = "節點分享連結、一行一條（ss/vmess/vless/trojan/hysteria2，或 Base64 / Clash YAML）"
    override val subNameLabel: String = "名稱（選填）"
    override val subManageTitle: String = "訂閱管理"
    override val subManageSubtitle: String = "本機匯入的機場訂閱：節點、流量與到期，無需路由器"
    override val subRefreshNow: String = "本地刷新"
    override val subNoSubs: String = "尚無訂閱 — 點右上角 + 匯入"
    override val subNoUrl: String = "手動匯入節點（無刷新 URL）"
    override val subNoExpire: String = "無到期資訊"
    override val toastSubUrlEmpty: String = "請輸入訂閱網址"
    override val toastSubApplied: String = "節點已更新並套用（VPN 未中斷）"
    override fun subExpireDate(date: String): String = "於 ${date} 到期"
    override fun subTrafficLine(usedText: String, totalText: String): String =
        if (totalText.isEmpty()) "已用 $usedText" else "已用 $usedText / 總量 $totalText"
    override fun subRefreshOk(updated: Int, nodes: Int): String = "已刷新 $updated 個訂閱 · $nodes 個節點"
    override fun toastSubRefreshFailed(message: String): String = "本地刷新失敗: $message"
}

private object StringsEn : JBoxStrings {
    override val actionDirect: String = "Direct"
    override val actionReject: String = "Reject"
    override val actionProxy: String = "Proxy"
    override val ok: String = "OK"
    override val cancel: String = "Cancel"
    override val save: String = "Save"
    override val add: String = "Add"
    override val delete: String = "Delete"
    override val done: String = "Done"
    override val close: String = "Close"
    override val sync: String = "Sync"
    override val test: String = "Test"
    override val tabHome: String = "Home"
    override val tabProxies: String = "Proxies"
    override val tabConnections: String = "Traffic"
    override val tabSettings: String = "Settings"
    override val settingsConfigTab: String = "Profiles"
    override val settingsAppTab: String = "App"
    override val languageTitle: String = "Language"
    override val themeTitle: String = "Theme"
    override val themeSystem: String = "System"
    override val themeLight: String = "Light"
    override val themeDark: String = "Dark"
    override val backgroundTitle: String = "Background Gradient"
    override val checkUpdatesTitle: String = "Check for Updates"
    override val wifiPauseTitle: String = "Pause VPN on Selected Wi-Fi"
    override val wifiManageTitle: String = "Manage Wi-Fi"
    override val perAppTitle: String = "Per-App VPN"
    override val perAppAllow: String = "Selected Only"
    override val perAppDisallow: String = "Bypass Selected"
    override val selectAppsTitle: String = "Select Apps"
    override val systemSettingsTitle: String = "System Settings"
    override val addConfigTitle: String = "Add Config"
    override val toastVpnPermissionDenied: String = "VPN permission not granted"
    override val toastAddConfigFirst: String = "Add a profile in Settings first"
    override val homeNotReady: String = "Not ready"
    override val homeConnected: String = "Connected"
    override val homeConnecting: String = "Connecting…"
    override val homePaused: String = "Paused (trusted Wi-Fi)"
    override val homeTapToConnect: String = "Tap to connect"
    override val homeAddConfigHint: String = "Add a profile in Settings first"
    override fun homeProfileLine(name: String, count: Int, kernel: String): String = "${name} · ${count} nodes · ${kernel}"
    override val statActiveConnections: String = "Active"
    override val statUpload: String = "Upload"
    override val statDownload: String = "Download"
    override val syncInProgress: String = "Syncing…"
    override val syncLatestConfig: String = "Sync latest config from router"
    override val proxiesTabNodes: String = "Proxies"
    override val proxiesTabRules: String = "Rules"
    override val proxiesTabDns: String = "DNS"
    override val proxiesEmptyPaused: String = "Auto-paused on trusted Wi-Fi (resumes after leaving)"
    override val proxiesEmptyConnectFirst: String = "No nodes yet (connect from Home first)"
    override val proxiesEmpty: String = "No nodes yet"
    override fun proxiesGroupLine(type: String, now: String): String = "${type} · Now: ${now}"
    override fun proxiesRecent(count: Int): String = "Last ${count}: "
    override val delayTimeout: String = "Timeout"
    override val delayTest: String = "Test"
    override val addRuleButton: String = "+ Add Rule"
    override val myRulesHint: String = "My rules are stored on this phone and take priority over the defaults."
    override val defaultRulesTitle: String = "Default rules · Mainland China"
    override val ruleFinalTraffic: String = "Everything else"
    override val dnsPolicyTitle: String = "DNS policy · Mainland China"
    override val dnsDirectLabel: String = "Direct DNS"
    override val dnsDirectDefault: String = "System DNS (223.5.5.5)"
    override val dnsDirectHint: String = "DNS used for direct lookups (tap to edit)"
    override val dnsProxyLabel: String = "Proxy DNS"
    override val dnsProxyDefault: String = "TCP 1.1.1.1:53"
    override val addRuleDialogTitle: String = "Add local rule"
    override val ruleTypeDomainSuffix: String = "Domain suffix"
    override val ruleTypeDomain: String = "Full domain"
    override val ruleTypeKeyword: String = "Keyword"
    override val ruleTypeIpCidr: String = "IP range"
    override val ruleValueLabel: String = "Value to match (e.g. example.com)"
    override val editDnsDialogTitle: String = "Edit DNS policy"
    override val dnsDirectFieldLabel: String = "Direct DNS (blank = 223.5.5.5)"
    override val dnsProxyFieldLabel: String = "Proxy DNS (e.g. tcp://1.1.1.1:53)"
    override val connTabRoute: String = "Route"
    override val connTabConnections: String = "Connections"
    override val connTabLogs: String = "Logs"
    override val cdSearch: String = "Search"
    override val cdClearLogs: String = "Clear logs"
    override val cdToggleDetails: String = "Expand or collapse details"
    override val cdReprobe: String = "Probe again"
    override val searchHintRoute: String = "Enter a domain or URL to test routing (e.g. google.com)"
    override val searchHintConnections: String = "Filter by host, rule or outbound"
    override val searchHintLogs: String = "Filter kernel log keywords"
    override val routeTitle: String = "Rule route"
    override fun routeSubtitle(current: String): String = "Computed from current settings (tap search to enter a domain; now: ${current})"
    override val step5Final: String = "Final outbound"
    override val step4Rule: String = "Rule match"
    override val step3Inbound: String = "Inbound"
    override val step2Dns: String = "DNS resolution"
    override val step1Access: String = "Request"
    override val realTitle: String = "Real route"
    override val realSubtitle: String = "A real request sent from this device"
    override val step5Real: String = "Outbound / result"
    override val connNotConnected: String = "VPN not connected. Active connections appear here once connected."
    override val connEmpty: String = "No active connections"
    override fun connNoMatch(filter: String): String = "No connections match \"${filter}\""
    override val logsEmpty: String = "No kernel logs yet"
    override val closeAllConnections: String = "Close all"
    override val toastConnectionsClosed: String = "All connections closed"
    override val badgeWait: String = "Waiting…"
    override val outDirect: String = "Direct (DIRECT)"
    override val outReject: String = "Reject (REJECT)"
    override val outProxy: String = "Proxy (PROXY)"
    override val routeDnsDirectDefault: String = "Direct DNS (223.5.5.5)"
    override val routeDnsProxyDefault: String = "Proxy DNS (TCP 1.1.1.1:53)"
    override val inboundDirectBypass: String = "Direct, bypassing kernel"
    override val inboundTunMixed: String = "TUN / mixed inbound"
    override fun ruleCustom(type: String, value: String): String = "Custom ${type}:${value}"
    override fun inboundTunKernel(kernel: String): String = "TUN → ${kernel}"
    override val ruleGoogleCn: String = "Google CN domain rule"
    override val ruleFinal: String = "final (everything else)"
    override val badgeProbing: String = "Probing…"
    override val stepProbing: String = "Sending a real request…"
    override fun probeFailed(elapsed: Long, message: String): String = "Request failed (${elapsed} ms): ${message}"
    override val realRuleHandled: String = "Handled by kernel"
    override val realRuleNotConnected: String = "VPN off (direct)"
    override fun realChainLocal(port: Int): String = "Local proxy 127.0.0.1:${port}"
    override val realChainDirect: String = "Direct from device"
    override val realRuleKernelMatch: String = "Kernel rule match"
    override val badgeDone: String = "Done"
    override val badgeFailed: String = "Failed"
    override val dnsViaKernel: String = "Resolved by kernel"
    override val dnsSystem: String = "System DNS"
    override val inboundPhysical: String = "Physical interface"
    override val upToDate: String = "Already up to date"
    override fun upToDateVersion(version: String): String = "Already up to date (v${version})"
    override fun updateFoundMessage(tag: String, current: String): String = "New version ${tag} available (installed v${current})"
    override val updateCheckFailedPrefix: String = "Update check failed"
    override fun updateCheckFailed(message: String): String = "Update check failed: ${message}"
    override fun toastInitFailed(message: String): String = "Init failed: ${message}"
    override val toastSavedReconnect: String = "Saved. Reconnect to apply."
    override val toastRuleAdded: String = "Rule added (reconnect to apply)"
    override fun toastKernelSwitching(kernel: String): String = "Switching to ${kernel}…"
    override fun toastKernelSwitchedPaused(kernel: String): String = "Kernel switched to ${kernel} (applies after resuming)"
    override fun toastKernelSwitched(kernel: String): String = "Kernel switched to ${kernel}"
    override fun toastKernelSwitchFailed(message: String): String = "Kernel switch failed: ${message}"
    override fun toastPaired(name: String, count: Int): String = "Paired \"${name}\" (${count} nodes)"
    override fun toastPairFailed(message: String): String = "Pairing failed: ${message}"
    override fun toastImported(name: String, count: Int): String = "Imported \"${name}\" (${count} nodes)"
    override fun toastImportFailed(message: String): String = "Import failed: ${message}"
    override val errReadFile: String = "Cannot read the selected file"
    override fun toastSynced(count: Int): String = "Synced: ${count} nodes"
    override fun toastSyncFailed(message: String): String = "Sync failed: ${message}"
    override fun toastSelectProfileFailed(message: String): String = "Switch profile failed: ${message}"
    override val toastProfileDeleted: String = "Profile deleted"
    override fun toastDeleteFailed(message: String): String = "Delete failed: ${message}"
    override val toastDnsSaved: String = "DNS saved (reconnect to apply)"
    override fun toastSaveFailed(message: String): String = "Save failed: ${message}"
    override val toastCheckingUpdate: String = "Checking for updates…"
    override val toastNoApk: String = "No APK for this release. Use \"Open in browser\" to see it."
    override val toastInstallPerm: String = "Enable \"Install unknown apps\" first, then tap \"Download & install\" again."
    override fun toastDownloadFailed(message: String): String = "Download failed: ${message} (or use \"Open in browser\")"
    override val toastNodeSwitchFailed: String = "Node switch failed"
    override fun toastSpeedtestFailed(message: String): String = "Speed test failed: ${message}"
    override val toastLocationNeeded: String = "Location permission is required to read the Wi-Fi name (Android restriction)"
    override val toastLocationDenied: String = "Location permission denied; Wi-Fi auto-pause cannot read the network name"
    override val profilesEmpty: String = "No profiles yet. Tap + to add."
    override val profileUnnamed: String = "Untitled profile"
    override fun profileNodeCount(count: Int): String = "${count} nodes"
    override val profileOfflineBackup: String = "Offline backup"
    override val profileRouterPair: String = "Router pairing"
    override val cdSync: String = "Sync"
    override val cdDelete: String = "Delete"
    override val vpnRunning: String = "VPN running"
    override val vpnAutoPaused: String = "Auto-paused on trusted Wi-Fi"
    override val vpnStopped: String = "VPN stopped"
    override fun wifiPauseHint(hint: String): String = "Resumes after leaving the listed Wi-Fi  ${hint}"
    override fun wifiNetworkCount(count: Int): String = "${count} networks"
    override val perAppEmptyHint: String = "With nothing selected, every app uses the VPN"
    override fun appCount(count: Int): String = "${count} apps"
    override val blockQuicTitle: String = "Block QUIC"
    override val blockQuicSubtitle: String = "HTTP/3 uses UDP and skips filtering; apps fall back to TCP"
    override val directBypassTitle: String = "Direct traffic bypasses kernel"
    override val directBypassSubtitle: String = "Fixes breakage in some apps (QQ Browser, Quark, etc.). Keep on."
    override val googleCnTitle: String = "Google CN domain rewrite"
    override val googleCnSubtitle: String = "Enable if Google Play misbehaves in mainland China"
    override val keepAliveTitle: String = "Keep-alive & permissions"
    override val chainTitle: String = "Proxy chain (front → landing)"
    override val chainSubtitle: String = "Connect through the front node, then exit from the landing node"
    override val chainEmpty: String = "No proxy chains yet. Tap Add to create one."
    override val chainAddButton: String = "Add"
    override val chainNameLabel: String = "Name (optional)"
    override val chainFrontLabel: String = "Front node"
    override val chainLandingLabel: String = "Landing node"
    override val chainNodeHint: String = "Type a node name or pick one below"
    override val chainEnabled: String = "Enabled"
    override val chainDisabled: String = "Disabled"
    override val toastChainAdded: String = "Proxy chain added"
    override val toastChainTagsRequired: String = "Choose both a front node and a landing node"
    override val toastChainSameNode: String = "Front node and landing node must differ"
    override val toastChainCycle: String = "Proxy chain forms a loop (e.g. A→B→A)"
    override val unlockFilterAll: String = "All"
    override val unlockFilterEmpty: String = "No node in this group unlocks that platform"
    override fun pendingCount(count: Int): String = "${count} to do"
    override val readyState: String = "Ready"
    override fun updateFoundShort(tag: String): String = "${tag} available"
    override val speedtestTitle: String = "Speed test"
    override val speedtestSubtitle: String = "Test URL, timeout and latency colour thresholds (the last 5 results are kept per node)"
    override val speedtestUrlLabel: String = "Test URL"
    override val timeoutMsLabel: String = "Timeout ms"
    override val lowMsLabel: String = "Low ms"
    override val medMsLabel: String = "Medium ms"
    override val speedtestHint: String = "Green below low, amber between low and medium, red above medium"
    override val toastSpeedtestUrlEmpty: String = "Test URL cannot be empty"
    override val toastThresholdNumeric: String = "Timeout and thresholds must be numbers"
    override val toastMedGtLow: String = "Medium threshold must be greater than the low threshold"
    override val toastSpeedtestSaved: String = "Speed test settings saved"
    override val saveSpeedtestButton: String = "Save speed test settings"
    override val autoRefreshTitle: String = "Background auto-refresh"
    override val autoRefreshOff: String = "Off"
    override val autoRefreshEvery6h: String = "Every 6 hours"
    override val autoRefreshEvery12h: String = "Every 12 hours"
    override val autoRefreshEvery24h: String = "Every 24 hours"
    override val autoRefreshEvery3d: String = "Every 3 days"
    override val autoRefreshSubtitle: String = "When due and online, the active profile is synced in the background."
    override fun autoRefreshLast(time: String, result: String): String = "Last auto-refresh: ${time} · ${result}"
    override fun autoRefreshResultOk(count: Int): String = "OK (${count} nodes)"
    override val autoRefreshResultSkipped: String = "Skipped (no online profile)"
    override fun autoRefreshResultFailed(message: String): String = "Failed: ${message}"
    override fun toastAutoRefreshOn(label: String): String = "Background auto-refresh on (${label})"
    override val toastAutoRefreshOff: String = "Background auto-refresh off"
    override fun updateDialogTitle(tag: String): String = "New version ${tag}"
    override fun updateVersionLine(current: String, latest: String): String = "Installed: v${current}\nLatest: ${latest}"
    override fun updateSizeSuffix(size: String): String = " (${size})"
    override fun updateDownloadingLine(percent: Int): String = "Downloading package… ${percent}%"
    override val updateDownloadNow: String = "Download & install"
    override val updateDownloadingBtn: String = "Downloading…"
    override val updateOpenBrowser: String = "Open in browser"
    override val updateLater: String = "Later"
    override val addConfigSubtitle: String = "Import node profiles and local profiles here"
    override val cdClose: String = "Close"
    override val addConfigPlaceholder: String = "Paste a router pairing link, offline backup JSON or share link, one per line"
    override val pairCodeLabel: String = "Pairing code (optional if already in the link)"
    override val addConfigHint: String = "To import by QR code, be on the same LAN as the router, or make sure its panel is reachable from the Internet."
    override val importing: String = "Importing…"
    override val importNow: String = "Import"
    override val scanQr: String = "Scan QR"
    override val pasteConfig: String = "Paste"
    override val pickFile: String = "Choose file"
    override val toastScannedNeedCode: String = "Router link scanned. Enter the 4-digit code shown on the panel, then tap Import."
    override val toastScannedConfirm: String = "Content scanned. Confirm it, then tap Import."
    override val qrPrompt: String = "Point the camera at the router's J-Box QR code"
    override val toastCameraNeeded: String = "Camera permission is required to scan"
    override val toastClipboardEmpty: String = "Clipboard is empty"
    override val keepAliveSheetTitle: String = "Keep-alive & permission guide"
    override val keepAliveSheetSubtitle: String = "Check each item so the system neither kills the app in the background nor blocks the VPN"
    override val badgeAllowed: String = "✓ Allowed"
    override val badgePending: String = "ⓘ To do"
    override val batteryTitle: String = "Ignore battery optimizations"
    override val batterySubtitle: String = "Prevents the system from freezing the VPN to save power while the screen is off"
    override val alwaysOnTitle: String = "Always-on VPN"
    override val alwaysOnSubtitle: String = "After opening the settings page, do NOT enable \"Block connections without VPN\", or lockdown will stop the VPN from connecting"
    override val badgeAlwaysOnDone: String = "✓ Marked done"
    override val badgeAlwaysOnTodo: String = "ⓘ Done? Tap to mark"
    override val notifTitle: String = "Notification permission (Android 13+)"
    override val notifSubtitle: String = "Shows the foreground VPN notification so the system does not treat the VPN as a background app"
    override val locationTitle: String = "Location permission (Wi-Fi SSID auto-pause)"
    override val locationSubtitle: String = "Android requires location permission before an app may read the current Wi-Fi name"
    override val badgeLocationPending: String = "ⓘ Not granted"
    override val goToSettings: String = "Open settings"
    override val wifiDialogHint: String = "The VPN pauses automatically on these Wi-Fi networks (e.g. a home network with a J-Box router):"
    override val wifiSsidPlaceholder: String = "Wi-Fi name (SSID)"
    override val useCurrentWifi: String = "Use current Wi-Fi"
    override val wifiNoConnected: String = "No connected Wi-Fi found (check that location is turned on)"
    override val wifiNeedLocation: String = "Location permission is required to read the current Wi-Fi name"
    override val wifiNone: String = "No Wi-Fi added yet"
    override fun appPickerTitle(count: Int): String = "Select apps (${count} selected)"
    override val appPickerSearch: String = "Search app name or package"
    override val installTitle: String = "Update install"
    override val installNoConfirmUi: String = "The installer did not return its confirmation screen. Try again."
    override fun installOpenConfirmFailed(message: String): String = "Could not open the installer confirmation screen: ${message}"
    override val installSuccessTitle: String = "Update installed"
    override val installSuccessText: String = "J-Box was updated. Reopen the app to use the new version."
    override val installFailedTitle: String = "Update failed"
    override val installAborted: String = "Install aborted"
    override val installBlocked: String = "Blocked by system policy or security software"
    override val installConflict: String = "Conflicts with the signature or version code of the installed app"
    override val installIncompatible: String = "The package is not compatible with this system"
    override val installInvalid: String = "The package is invalid or corrupted"
    override val installStorage: String = "Not enough storage space"
    override fun installFailedCode(code: Int): String = "Install failed (code=${code})"
    override val notifChannelUpdate: String = "J-Box updates"
    override val vpnConnecting: String = "Connecting J-Box…"
    override fun vpnConnected(profile: String, kernel: String): String = "Connected · ${profile} (${kernel})"
    override val errTunLost: String = "TUN interface lost. Reconnect."
    override val errKernelDied: String = "The kernel exited right after starting. Check the logs."
    override fun errIpv6Refused(message: String): String = "System refused to create the IPv6 tunnel (${message}). Disable IPv6 in Settings and reconnect."
    override val errVpnEstablishRefused: String = "System refused to create the VPN interface. Grant VPN permission and try again."
    override val errTunnelStart: String = "TUN tunnel failed to start (hev-socks5-tunnel)"
    override fun logTunnelStarted(fd: Int, port: Int): String = "TUN tunnel started (fd=${fd} -> 127.0.0.1:${port})"
    override fun errKernelExitDetail(code: Int, detail: String): String = "Kernel exited unexpectedly (code=${code}): ${detail}"
    override fun errKernelExit(code: Int): String = "Kernel exited unexpectedly (code=${code}). Check the logs."
    override fun vpnStartFailed(typeName: String): String = "Start failed (${typeName})"
    override fun vpnConnectFailedLog(reason: String): String = "Connect failed: ${reason}"
    override val errParkedTunRefused: String = "System refused to create the pause placeholder VPN. Reconnect manually."
    override fun logPausedOnWifi(ssid: String): String = "Trusted Wi-Fi \"${ssid}\" detected: kernel paused, switched to the placeholder TUN"
    override fun vpnPausedOnWifi(ssid: String): String = "Paused on trusted Wi-Fi \"${ssid}\"; resumes after leaving"
    override val logResumed: String = "Left the trusted Wi-Fi: VPN resumed automatically"
    override val notifChannelVpn: String = "J-Box VPN service"
    override val notifTitleRunning: String = "J-Box proxy running"
    override val notifActionDisconnect: String = "Disconnect"
    override val errLockdown: String = "Always-on VPN lockdown is enabled. Turn off \"Block connections without VPN\" and try again."
    override val tilePaused: String = "J-Box (paused)"
    override fun logKernelFileMissing(path: String): String = "Kernel binary not found: ${path}"
    override fun logKernelStart(kernel: String, command: String): String = "Starting kernel (${kernel}): ${command}"
    override fun logKernelStartFailed(message: String): String = "Failed to start the kernel process: ${message}"
    override fun logKernelExited(code: Int): String = "Kernel exited unexpectedly (code=${code})"
    override fun logExitCallbackFailed(message: String): String = "Kernel exit callback failed: ${message}"
    override fun errKernelExitedAtStart(code: Int): String = "The kernel exited right after starting (code=${code}). Check the logs."
    override fun logKernelReady(port: Int): String = "Kernel ready, listening on 127.0.0.1:${port}"
    override fun errKernelListenTimeout(port: Int): String = "Timed out waiting for the kernel to listen on 127.0.0.1:${port}"
    override val logKernelStopped: String = "Kernel process stopped"

    // Wave B — airport subscription import & subscription management
    override val subTabRouter: String = "Router config"
    override val subTabAirport: String = "Airport sub / nodes"
    override val subUrlPlaceholder: String = "Subscription URL (http/https)"
    override val rawNodesPlaceholder: String = "Node share links, one per line (ss/vmess/vless/trojan/hysteria2, Base64 or Clash YAML)"
    override val subNameLabel: String = "Name (optional)"
    override val subManageTitle: String = "Subscriptions"
    override val subManageSubtitle: String = "Airport subscriptions imported on this device — nodes, traffic & expiry, no router needed"
    override val subRefreshNow: String = "Local refresh"
    override val subNoSubs: String = "No subscriptions yet — tap + at top right to import"
    override val subNoUrl: String = "Manual nodes (no refresh URL)"
    override val subNoExpire: String = "No expiry info"
    override val toastSubUrlEmpty: String = "Enter a subscription URL"
    override val toastSubApplied: String = "Updated nodes applied (VPN stayed up)"
    override fun subExpireDate(date: String): String = "Expires $date"
    override fun subTrafficLine(usedText: String, totalText: String): String =
        if (totalText.isEmpty()) "Used $usedText" else "Used $usedText / Total $totalText"
    override fun subRefreshOk(updated: Int, nodes: Int): String = "Refreshed $updated sub(s) · $nodes nodes"
    override fun toastSubRefreshFailed(message: String): String = "Local refresh failed: $message"
}

/** Backwards-compatible alias of [JBoxStrings.of]. */
fun jboxStringsFor(language: String): JBoxStrings = JBoxStrings.of(language)

val LocalJBoxStrings = compositionLocalOf<JBoxStrings> { StringsZhCn }
