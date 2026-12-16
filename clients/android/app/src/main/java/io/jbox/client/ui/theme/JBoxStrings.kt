package io.jbox.client.ui.theme

import androidx.compose.runtime.compositionLocalOf

data class JBoxStrings(
    val tabHome: String,
    val tabProxies: String,
    val tabConnections: String,
    val tabSettings: String,
    val settingsConfigTab: String,
    val settingsAppTab: String,
    val languageTitle: String,
    val themeTitle: String,
    val themeSystem: String,
    val themeLight: String,
    val themeDark: String,
    val backgroundTitle: String,
    val checkUpdatesTitle: String,
    val wifiPauseTitle: String,
    val wifiManageTitle: String,
    val perAppTitle: String,
    val perAppAllow: String,
    val perAppDisallow: String,
    val selectAppsTitle: String,
    val systemSettingsTitle: String,
    val addConfigTitle: String
)

private val StringsZhCn = JBoxStrings(
    tabHome = "首页",
    tabProxies = "代理",
    tabConnections = "连接",
    tabSettings = "设置",
    settingsConfigTab = "配置",
    settingsAppTab = "设置",
    languageTitle = "语言",
    themeTitle = "主题",
    themeSystem = "系统",
    themeLight = "亮色",
    themeDark = "深色",
    backgroundTitle = "开启背景",
    checkUpdatesTitle = "检查更新",
    wifiPauseTitle = "连接指定 Wi-Fi 暂停 VPN",
    wifiManageTitle = "Wi-Fi 管理",
    perAppTitle = "指定 App 进 / 不进 VPN",
    perAppAllow = "只让选中的走",
    perAppDisallow = "选中的不走",
    selectAppsTitle = "选择 App",
    systemSettingsTitle = "系统设置",
    addConfigTitle = "添加配置"
)

private val StringsZhTw = JBoxStrings(
    tabHome = "首頁",
    tabProxies = "代理",
    tabConnections = "連線",
    tabSettings = "設定",
    settingsConfigTab = "設定檔",
    settingsAppTab = "設定",
    languageTitle = "語言",
    themeTitle = "主題",
    themeSystem = "系統",
    themeLight = "淺色",
    themeDark = "深色",
    backgroundTitle = "開啟背景",
    checkUpdatesTitle = "檢查更新",
    wifiPauseTitle = "連線指定 Wi-Fi 暫停 VPN",
    wifiManageTitle = "Wi-Fi 管理",
    perAppTitle = "指定 App 進 / 不進 VPN",
    perAppAllow = "僅讓選中的走",
    perAppDisallow = "選中的不走",
    selectAppsTitle = "選擇 App",
    systemSettingsTitle = "系統設定",
    addConfigTitle = "新增設定"
)

private val StringsEn = JBoxStrings(
    tabHome = "Home",
    tabProxies = "Proxies",
    tabConnections = "Traffic",
    tabSettings = "Settings",
    settingsConfigTab = "Profiles",
    settingsAppTab = "App",
    languageTitle = "Language",
    themeTitle = "Theme",
    themeSystem = "System",
    themeLight = "Light",
    themeDark = "Dark",
    backgroundTitle = "Background Gradient",
    checkUpdatesTitle = "Check for Updates",
    wifiPauseTitle = "Pause VPN on Selected Wi-Fi",
    wifiManageTitle = "Manage Wi-Fi",
    perAppTitle = "Per-App VPN",
    perAppAllow = "Selected Only",
    perAppDisallow = "Bypass Selected",
    selectAppsTitle = "Select Apps",
    systemSettingsTitle = "System Settings",
    addConfigTitle = "Add Config"
)

fun jboxStringsFor(language: String): JBoxStrings = when (language) {
    "en" -> StringsEn
    "zh-TW" -> StringsZhTw
    else -> StringsZhCn
}

val LocalJBoxStrings = compositionLocalOf { StringsZhCn }
