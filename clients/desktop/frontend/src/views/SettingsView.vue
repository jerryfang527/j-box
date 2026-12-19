<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import SegmentedControl from '@/components/SegmentedControl.vue'
import * as api from '@/api/client'
import type {
  ChainProxy,
  CustomRule,
  InstalledApp,
  Preferences,
  ReleaseInfo,
  ServerProfile,
  SubscriptionItem,
  UpdateCheckResult,
} from '@/api/types'
import { prefs, profiles, pushToast, refreshPrefs, refreshProfiles, refreshStatus, status } from '@/stores/app'
import { formatBytes, formatRelative, formatTime } from '@/utils/format'
import { t } from '@/i18n'

const emit = defineEmits<{
  navigate: [view: string]
  quit: []
}>()

// --- add profile drawer (pair vs offline import vs subscription import) ---

const showAddPanel = ref(false)
const addTab = ref<'pair' | 'import' | 'import-subscription'>('pair')

const pairLink = ref('')
const pairingCode = ref('')
const deviceName = ref('')
const pairing = ref(false)
const deviceNameFallback = '我的电脑'

const importName = ref('')
const importing = ref(false)
const dragOver = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)

// --- airport subscription import ---

const subName = ref('')
const subUrl = ref('')
const subRaw = ref('')
const importingSub = ref(false)

// --- subscription management ---

const subscriptions = ref<SubscriptionItem[]>([])
const loadingSubs = ref(false)
const refreshingSubId = ref('')
const refreshingAll = ref(false)
const autoRefreshOptions = computed(() => [
  { value: 0, label: t('subscription.autoRefreshOff') },
  { value: 6, label: t('subscription.hours', { n: 6 }) },
  { value: 12, label: t('subscription.hours', { n: 12 }) },
  { value: 24, label: t('subscription.hours', { n: 24 }) },
  { value: 72, label: t('subscription.hours', { n: 72 }) },
])

// --- per-app split routing ---

const installedApps = ref<InstalledApp[]>([])
const loadingApps = ref(false)
const appSearch = ref('')
const manualExe = ref('')
const appsModeOptions = computed<{ value: Preferences['appsMode']; label: string }[]>(() => [
  { value: 'all', label: t('apps.modeAll') },
  { value: 'include', label: t('apps.modeInclude') },
  { value: 'exclude', label: t('apps.modeExclude') },
])
const showAppsPanel = ref(false)

// --- update check & install ---

const checkingUpdate = ref(false)
const installingUpdate = ref(false)
const updateInfo = ref<UpdateCheckResult | null>(null)

const versionDisplay = computed(() =>
  status.value.appVersion ? `v${status.value.appVersion}` : '未知版本',
)

// --- local preferences ---

const draft = ref<Preferences>({ ...prefs.value })
const wifiText = ref(prefs.value.pauseWifiSsids.join('\n'))
const showWifiEditor = ref(false)
const showAdvanced = ref(false)
const savingWifi = ref(false)

const themeOptions = computed(() => [
  { value: 'system', label: t('settings.themeSystem') },
  { value: 'light', label: t('settings.themeLight') },
  { value: 'dark', label: t('settings.themeDark') },
])

// --- custom routing rules editor ---

const ruleType = ref<CustomRule['type']>('domain_suffix')
const ruleValue = ref('')
const ruleAction = ref<CustomRule['action']>('proxy')
const ruleRemark = ref('')
const savingRules = ref(false)

const ruleTypeOptions = computed<{ value: CustomRule['type']; label: string }[]>(() => [
  { value: 'domain_suffix', label: t('settings.ruleTypeDomainSuffix') },
  { value: 'domain', label: t('settings.ruleTypeDomain') },
  { value: 'domain_keyword', label: t('settings.ruleTypeKeyword') },
  { value: 'ip_cidr', label: t('settings.ruleTypeIpCidr') },
])

const ruleActionOptions = computed<{ value: CustomRule['action']; label: string }[]>(() => [
  { value: 'proxy', label: t('settings.actionProxy') },
  { value: 'direct', label: t('settings.actionDirect') },
  { value: 'block', label: t('settings.actionBlock') },
])

// --- speedtest settings ---

const SPEEDTEST_PRESETS = [
  { label: 'Google 204', value: 'https://www.gstatic.com/generate_204' },
  { label: 'Cloudflare', value: 'https://cp.cloudflare.com/generate_204' },
  { label: 'Apple', value: 'https://captive.apple.com/hotspot-detect.html' },
]
const speedtestPreset = ref('')

// --- update source & release history ---

const updateSources = [
  { value: 'auto', label: '自动（GitHub + 镜像）' },
  { value: 'github', label: 'GitHub 直连' },
  { value: 'https://gh-proxy.com/', label: '镜像 gh-proxy.com' },
]
const showReleases = ref(false)
const releases = ref<ReleaseInfo[]>([])
const loadingReleases = ref(false)

watch(
  prefs,
  (value) => {
    draft.value = { ...value }
    wifiText.value = value.pauseWifiSsids.join('\n')
  },
  { deep: true },
)

function parseWifiList(text: string): string[] {
  return text
    .split(/[,;\n]/)
    .map((s) => s.trim())
    .filter(Boolean)
}

function applyTheme(theme: string): void {
  localStorage.setItem('jbox.theme', theme)
  const dark =
    theme === 'dark' ||
    (theme === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
}

async function doPair(): Promise<void> {
  const link = pairLink.value.trim()
  const code = pairingCode.value.trim()
  if (!link) {
    pushToast('请填写配对链接或服务器地址', 'err')
    return
  }
  if (!/^\d{4}$/.test(code)) {
    pushToast('请输入 4 位配对码', 'err')
    return
  }
  pairing.value = true
  try {
    await api.pairProfile({
      link,
      pairingCode: code,
      deviceName: deviceName.value.trim() || deviceNameFallback,
    })
    pushToast('配对成功，配置已同步', 'ok')
    pairLink.value = ''
    pairingCode.value = ''
    showAddPanel.value = false
    await Promise.all([refreshProfiles(), refreshStatus()])
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '配对失败', 'err')
  } finally {
    pairing.value = false
  }
}

function pickBackupFile(): void {
  fileInputRef.value?.click()
}

async function handleBackupFile(file: File | undefined): Promise<void> {
  if (!file) return
  importing.value = true
  try {
    const text = await file.text()
    const customName = importName.value.trim() || file.name
    const res = await api.importProfile(text, customName)
    pushToast(
      `导入成功：${res.profile.name}（${res.nodeCount} 个节点，${res.groupCount} 个策略组）`,
      'ok',
    )
    importName.value = ''
    showAddPanel.value = false
    await Promise.all([refreshProfiles(), refreshStatus()])
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '导入失败', 'err')
  } finally {
    importing.value = false
    if (fileInputRef.value) fileInputRef.value.value = ''
  }
}

function onFileInputChange(event: Event): void {
  const input = event.target as HTMLInputElement
  void handleBackupFile(input.files?.[0])
}

function onDropBackup(event: DragEvent): void {
  dragOver.value = false
  void handleBackupFile(event.dataTransfer?.files?.[0])
}

// --- airport subscription import ---

async function importSubscription(): Promise<void> {
  const url = subUrl.value.trim()
  const raw = subRaw.value.trim()
  if (!url && !raw) {
    pushToast(t('settings.subscriptionImportFailed'), 'err')
    return
  }
  importingSub.value = true
  try {
    const profile = await api.importSubscription({
      name: subName.value.trim() || undefined,
      url: url || undefined,
      raw: raw || undefined,
    })
    pushToast(t('settings.subscriptionImported', { name: profile.name || '订阅' }), 'ok')
    subName.value = ''
    subUrl.value = ''
    subRaw.value = ''
    showAddPanel.value = false
    await Promise.all([refreshProfiles(), refreshStatus(), loadSubscriptions()])
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('settings.subscriptionImportFailed'), 'err')
  } finally {
    importingSub.value = false
  }
}

// --- subscription management ---

const activeProfileIdForSubs = computed(
  () => status.value.activeProfileId || prefs.value.activeProfileId || profiles.value[0]?.id || '',
)

async function loadSubscriptions(): Promise<void> {
  const id = activeProfileIdForSubs.value
  if (!id) {
    subscriptions.value = []
    return
  }
  loadingSubs.value = true
  try {
    subscriptions.value = await api.listSubscriptions(id)
  } catch {
    subscriptions.value = []
  } finally {
    loadingSubs.value = false
  }
}

async function refreshOne(sub: SubscriptionItem): Promise<void> {
  if (refreshingSubId.value || refreshingAll.value) return
  refreshingSubId.value = sub.id
  try {
    const report = await api.refreshSubscriptions(activeProfileIdForSubs.value, sub.id)
    pushToast(t('subscription.refreshedToast', { ok: report.updatedSubs, fail: report.failedSubs }), report.failedSubs === 0 ? 'ok' : 'err')
    await loadSubscriptions()
    await refreshStatus()
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('subscription.refreshFailed'), 'err')
  } finally {
    refreshingSubId.value = ''
  }
}

async function refreshAllSubs(): Promise<void> {
  if (refreshingAll.value || refreshingSubId.value) return
  refreshingAll.value = true
  try {
    const report = await api.refreshSubscriptions(activeProfileIdForSubs.value)
    pushToast(t('subscription.refreshedToast', { ok: report.updatedSubs, fail: report.failedSubs }), report.failedSubs === 0 ? 'ok' : 'err')
    await loadSubscriptions()
    await refreshStatus()
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('subscription.refreshFailed'), 'err')
  } finally {
    refreshingAll.value = false
  }
}

async function toggleSub(sub: SubscriptionItem): Promise<void> {
  try {
    await api.toggleSubscription(activeProfileIdForSubs.value, sub.id, !sub.enabled)
    await loadSubscriptions()
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '切换订阅失败', 'err')
  }
}

// --- per-app split routing ---

const filteredApps = computed(() => {
  const q = appSearch.value.trim().toLowerCase()
  if (!q) return installedApps.value
  return installedApps.value.filter(
    (a) => a.name.toLowerCase().includes(q) || a.processName.toLowerCase().includes(q),
  )
})

function isAppSelected(processName: string): boolean {
  return draft.value.appsList.includes(processName)
}

function toggleApp(processName: string): void {
  const current = new Set(draft.value.appsList)
  if (current.has(processName)) current.delete(processName)
  else current.add(processName)
  void patchPref('appsList', [...current])
}

async function loadApps(): Promise<void> {
  loadingApps.value = true
  try {
    installedApps.value = await api.listInstalledApps()
  } catch {
    installedApps.value = []
  } finally {
    loadingApps.value = false
  }
}

function addManualApp(): void {
  const name = manualExe.value.trim()
  if (!name) return
  const process = name.toLowerCase().endsWith('.exe') ? name : `${name}.exe`
  if (draft.value.appsList.includes(process)) {
    manualExe.value = ''
    return
  }
  void patchPref('appsList', [...draft.value.appsList, process])
  manualExe.value = ''
}

function subTrafficPercent(sub: SubscriptionItem): number {
  if (sub.total <= 0) return 0
  const used = sub.upload + sub.download
  return Math.min(100, Math.round((used / sub.total) * 100))
}

function subExpireLabel(sub: SubscriptionItem): string {
  if (!sub.expire || sub.expire <= 0) return t('subscription.noExpire')
  const d = new Date(sub.expire * 1000)
  if (Number.isNaN(d.getTime())) return t('subscription.noExpire')
  return d.toLocaleDateString()
}

function isSubExpired(sub: SubscriptionItem): boolean {
  return sub.expire > 0 && sub.expire * 1000 < Date.now()
}

async function activate(profile: ServerProfile): Promise<void> {
  try {
    status.value = await api.activateProfile(profile.id)
    await Promise.all([refreshProfiles(), refreshStatus()])
    draft.value = { ...draft.value, activeProfileId: profile.id }
    pushToast(`已切换到「${profile.name}」`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '切换失败', 'err')
  }
}

async function sync(profile: ServerProfile): Promise<void> {
  try {
    await api.syncProfile(profile.id)
    await refreshProfiles()
    pushToast(`「${profile.name}」同步完成`, 'ok')
  } catch (err) {
    await refreshProfiles()
    pushToast(err instanceof Error ? err.message : '同步失败', 'err')
  }
}

async function remove(profile: ServerProfile): Promise<void> {
  if (!window.confirm(`确定删除配置「${profile.name || profile.serverUrl}」吗？此操作不可恢复。`)) return
  try {
    await api.deleteProfile(profile.id)
    await Promise.all([refreshProfiles(), refreshStatus()])
    pushToast(`已删除「${profile.name}」`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '删除失败', 'err')
  }
}

async function saveWifiList(): Promise<void> {
  savingWifi.value = true
  try {
    const saved = await api.updatePrefs({
      pauseWifiSsids: parseWifiList(wifiText.value),
    })
    prefs.value = saved
    draft.value = { ...saved }
    wifiText.value = saved.pauseWifiSsids.join('\n')
    showWifiEditor.value = false
    pushToast('Wi-Fi 暂停名单已保存', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存失败', 'err')
  } finally {
    savingWifi.value = false
  }
}

async function patchPref<K extends keyof Preferences>(key: K, value: Preferences[K]): Promise<void> {
  if (key === 'mixedPort' && status.value.state === 'connected' && value !== prefs.value.mixedPort) {
    pushToast('请先断开连接后再修改本地混合代理端口', 'err')
    return
  }

  const previous = draft.value[key]
  draft.value = { ...draft.value, [key]: value }
  if (key === 'theme') applyTheme(String(value))
  try {
    // Send only the field edited on this page; never echo read-only or stale
    // preferences such as activeProfileId, controllerSecret, kernel or mode.
    const payload = { [key]: value } as Partial<Preferences>
    const saved = await api.updatePrefs(payload)
    prefs.value = saved
    draft.value = { ...saved }
    wifiText.value = saved.pauseWifiSsids.join('\n')
  } catch (err) {
    draft.value = { ...draft.value, [key]: previous }
    if (key === 'theme') applyTheme(String(previous))
    pushToast(err instanceof Error ? err.message : '保存失败', 'err')
  }
}

async function doCheckUpdate(): Promise<void> {
  checkingUpdate.value = true
  try {
    const res = await api.checkUpdate(draft.value.updateSource || undefined)
    updateInfo.value = res
    if (res.hasUpdate) {
      pushToast(`发现新版本 v${res.latestVersion}`, 'ok')
    } else {
      pushToast(`当前已是最新版本 v${res.currentVersion}`, 'ok')
    }
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '检查更新失败', 'err')
  } finally {
    checkingUpdate.value = false
  }
}

async function doInstallUpdate(): Promise<void> {
  if (installingUpdate.value) return
  installingUpdate.value = true
  try {
    const res = await api.installUpdate()
    pushToast(`v${res.version} 安装包已就绪，请在弹出的授权窗口点击「是」完成升级`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '下载升级失败', 'err')
  } finally {
    installingUpdate.value = false
  }
}

// --- custom routing rules ---

async function saveRules(rules: CustomRule[]): Promise<void> {
  savingRules.value = true
  try {
    const saved = await api.updatePrefs({ customRules: rules })
    prefs.value = saved
    draft.value = { ...saved }
    const suffix = status.value.state === 'connected' ? '，需重连后生效' : ''
    pushToast(`分流规则已保存${suffix}`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存规则失败', 'err')
  } finally {
    savingRules.value = false
  }
}

function addRule(): void {
  const value = ruleValue.value.trim()
  if (!value) {
    pushToast('请填写匹配值', 'err')
    return
  }
  const rule: CustomRule = {
    id: `r-${Date.now().toString(36)}`,
    type: ruleType.value,
    value,
    action: ruleAction.value,
    remark: ruleRemark.value.trim() || undefined,
  }
  ruleValue.value = ''
  ruleRemark.value = ''
  void saveRules([...draft.value.customRules, rule])
}

function removeRule(id: string): void {
  void saveRules(draft.value.customRules.filter((r) => r.id !== id))
}

// --- proxy chaining (front hop → landing node) ---

const chainName = ref('')
const chainFront = ref('')
const chainLanding = ref('')
const savingChains = ref(false)
/** Candidate node tags (proxy/group names) surfaced as a datalist when connected. */
const nodeTags = ref<string[]>([])

async function loadNodeTags(): Promise<void> {
  try {
    const res = await api.getProxies()
    nodeTags.value = Object.keys(res.proxies).sort((a, b) => a.localeCompare(b, 'zh-CN'))
  } catch {
    nodeTags.value = []
  }
}

async function saveChains(chains: ChainProxy[]): Promise<void> {
  savingChains.value = true
  try {
    const saved = await api.updatePrefs({ chainProxies: chains })
    prefs.value = saved
    draft.value = { ...saved }
    const suffix = status.value.state === 'connected' ? ` · ${t('settings.chainProxyReconnectHint')}` : ''
    pushToast(`${t('settings.chainProxySaved')}${suffix}`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('settings.chainProxyFailed'), 'err')
  } finally {
    savingChains.value = false
  }
}

function addChain(): void {
  const front = chainFront.value.trim()
  const landing = chainLanding.value.trim()
  if (!front || !landing || front === landing) {
    pushToast(t('settings.chainProxyInvalid'), 'err')
    return
  }
  const chain: ChainProxy = {
    id: `c-${Date.now().toString(36)}`,
    name: chainName.value.trim(),
    frontTag: front,
    landingTag: landing,
    enabled: true,
  }
  chainName.value = ''
  chainFront.value = ''
  chainLanding.value = ''
  void saveChains([...draft.value.chainProxies, chain])
}

function toggleChain(chain: ChainProxy): void {
  void saveChains(
    draft.value.chainProxies.map((c) => (c.id === chain.id ? { ...c, enabled: !c.enabled } : c)),
  )
}

function removeChain(id: string): void {
  void saveChains(draft.value.chainProxies.filter((c) => c.id !== id))
}

// --- Wi-Fi one-tap add ---

function addCurrentWifi(): void {
  const ssid = status.value.currentWifiSsid || status.value.currentSsid
  if (!ssid) {
    pushToast('当前未检测到 Wi-Fi 网络', 'err')
    return
  }
  if (draft.value.pauseWifiSsids.includes(ssid)) {
    pushToast(`「${ssid}」已在暂停名单中`, 'info')
    return
  }
  void patchPref('pauseWifiSsids', [...draft.value.pauseWifiSsids, ssid])
}

// --- speedtest settings ---

function onSpeedtestPreset(event: Event): void {
  const v = (event.target as HTMLSelectElement).value
  speedtestPreset.value = v
  if (v) draft.value = { ...draft.value, speedtestUrl: v }
}

async function saveSpeedtest(): Promise<void> {
  const timeout = draft.value.speedtestTimeoutMs
  const low = draft.value.latencyLowMs
  const med = draft.value.latencyMedMs
  if (timeout < 1) {
    pushToast('测速超时须为正整数（毫秒）', 'err')
    return
  }
  if (med <= low) {
    pushToast('中延迟阈值必须大于低延迟阈值', 'err')
    return
  }
  try {
    const saved = await api.updatePrefs({
      speedtestUrl: draft.value.speedtestUrl.trim() || undefined,
      speedtestTimeoutMs: timeout,
      latencyLowMs: low,
      latencyMedMs: med,
    })
    prefs.value = saved
    draft.value = { ...saved }
    pushToast('测速设置已保存', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存测速设置失败', 'err')
  }
}

// --- update source & release history ---

async function changeUpdateSource(event: Event): Promise<void> {
  const v = (event.target as HTMLSelectElement).value
  await patchPref('updateSource', v)
}

async function loadReleases(): Promise<void> {
  loadingReleases.value = true
  try {
    releases.value = await api.listReleases(draft.value.updateSource || undefined)
  } catch (err) {
    releases.value = []
    pushToast(err instanceof Error ? err.message : '获取历史版本失败', 'err')
  } finally {
    loadingReleases.value = false
  }
}

async function toggleReleases(): Promise<void> {
  showReleases.value = !showReleases.value
  if (showReleases.value && releases.value.length === 0) {
    await loadReleases()
  }
}

onMounted(async () => {
  await Promise.all([refreshPrefs(), refreshProfiles(), refreshStatus()])
  draft.value = { ...prefs.value }
  wifiText.value = prefs.value.pauseWifiSsids.join('\n')
  applyTheme(prefs.value.theme)
  if (profiles.value.length === 0) {
    showAddPanel.value = true
  }
  await loadSubscriptions()
  void loadNodeTags()
})
</script>

<template>
  <div>
    <!-- ============ 1. Profiles card (Open-Box style) ============ -->
    <div
      class="card"
      style="margin-bottom: 12px"
      :style="dragOver ? { borderColor: 'var(--accent)', background: 'var(--accent-soft)' } : undefined"
      @dragover.prevent="dragOver = true"
      @dragleave.prevent="dragOver = false"
      @drop.prevent="onDropBackup"
    >
      <div class="row" style="justify-content: space-between; margin-bottom: 10px">
        <h3 class="card-title" style="margin: 0">配置</h3>
        <button
          class="btn icon ghost"
          type="button"
          :title="showAddPanel ? '收起添加面板' : '添加或导入配置'"
          @click="showAddPanel = !showAddPanel"
        >
          <AppIcon :name="showAddPanel ? 'close' : 'plus'" :size="16" />
        </button>
      </div>

      <!-- Expandable add panel: Pair router OR Offline import .json -->
      <div
        v-if="showAddPanel"
        style="margin-bottom: 12px; padding: 12px; border-radius: var(--radius); background: var(--surface-hover); border: 1px solid var(--border)"
      >
        <SegmentedControl
          v-model="addTab"
          :options="[
            { value: 'pair', label: t('settings.pairRouter') },
            { value: 'import', label: t('settings.offlineImportJson') },
            { value: 'import-subscription', label: t('settings.importSubscriptionTab') },
          ]"
          style="margin-bottom: 12px"
        />

        <template v-if="addTab === 'pair'">
          <div class="field" style="margin-bottom: 8px">
            <label class="label" for="pair-link">配对链接或服务器地址</label>
            <input
              id="pair-link"
              v-model="pairLink"
              type="text"
              placeholder="http://172.16.17.247:7777 或 jbox://pair?..."
            />
          </div>
          <div class="grid cols-2" style="gap: 8px; margin-bottom: 10px">
            <div class="field">
              <label class="label" for="pair-code">4 位配对码</label>
              <input
                id="pair-code"
                v-model="pairingCode"
                type="text"
                maxlength="4"
                inputmode="numeric"
                placeholder="4 位数字"
              />
            </div>
            <div class="field">
              <label class="label" for="device-name">设备名称</label>
              <input
                id="device-name"
                v-model="deviceName"
                type="text"
                placeholder="我的电脑"
              />
            </div>
          </div>
          <button class="btn primary" style="width: 100%" type="button" :disabled="pairing" @click="doPair">
            <AppIcon name="sync" :size="14" :class="{ spin: pairing }" />
            {{ pairing ? '配对中…' : '立即配对并同步' }}
          </button>
        </template>

        <template v-else-if="addTab === 'import'">
          <p class="hint" style="margin: 0 0 10px">
            {{ t('settings.importHint') }}
          </p>
          <div class="field" style="margin-bottom: 10px">
            <label class="label" for="import-name">{{ t('settings.importName') }}</label>
            <input
              id="import-name"
              v-model="importName"
              type="text"
              :placeholder="t('settings.importNamePlaceholder')"
            />
          </div>
          <input
            ref="fileInputRef"
            type="file"
            accept=".json,application/json"
            style="display: none"
            @change="onFileInputChange"
          />
          <button class="btn primary" style="width: 100%" type="button" :disabled="importing" @click="pickBackupFile">
            <AppIcon name="upload" :size="14" />
            {{ importing ? t('settings.importing') : t('settings.chooseImport') }}
          </button>
        </template>

        <template v-else>
          <div class="field" style="margin-bottom: 8px">
            <label class="label" for="sub-name">{{ t('settings.subscriptionName') }}</label>
            <input
              id="sub-name"
              v-model="subName"
              type="text"
              :placeholder="t('settings.subscriptionNamePlaceholder')"
            />
          </div>
          <div class="field" style="margin-bottom: 8px">
            <label class="label" for="sub-url">{{ t('settings.subscriptionUrlLabel') }}</label>
            <input
              id="sub-url"
              v-model="subUrl"
              type="text"
              :placeholder="t('settings.subscriptionUrlPlaceholder')"
            />
          </div>
          <div class="field" style="margin-bottom: 10px">
            <label class="label" for="sub-raw">{{ t('settings.rawNodesLabel') }}</label>
            <textarea
              id="sub-raw"
              v-model="subRaw"
              :placeholder="t('settings.rawNodesPlaceholder')"
              spellcheck="false"
              style="width: 100%; min-height: 96px"
            />
          </div>
          <button class="btn primary" style="width: 100%" type="button" :disabled="importingSub" @click="importSubscription">
            <AppIcon name="upload" :size="14" :class="{ spin: importingSub }" />
            {{ importingSub ? t('settings.importingSubscription') : t('settings.importSubscriptionBtn') }}
          </button>
        </template>
      </div>

      <!-- Saved profile rows -->
      <div v-if="profiles.length === 0" class="hint" style="padding: 8px 0; text-align: center">
        暂无已保存的配置，请点击上方配对或离线导入。
      </div>

      <div
        v-for="profile in profiles"
        :key="profile.id"
        class="profile-item"
        :class="{ current: profile.id === status.activeProfileId }"
        style="cursor: pointer"
        @click="profile.id !== status.activeProfileId && activate(profile)"
      >
        <div class="profile-meta">
          <div class="profile-name">
            {{ profile.name || profile.serverUrl }}
            <span v-if="profile.id === status.activeProfileId" class="badge ok">当前</span>
            <span v-if="profile.offline || !profile.serverUrl" class="badge">离线</span>
            <span v-if="profile.syncError" class="badge err" :title="profile.syncError">!</span>
          </div>
          <div class="hint truncate">
            {{ profile.serverUrl || '本地离线导入' }}
            <span v-if="profile.lastSyncAt"> · {{ formatRelative(profile.lastSyncAt) }}</span>
          </div>
        </div>
        <button
          v-if="profile.serverUrl && !profile.offline"
          class="btn icon ghost"
          type="button"
          title="同步配置"
          @click.stop="sync(profile)"
        >
          <AppIcon name="sync" :size="14" />
        </button>
        <button
          class="btn icon ghost"
          type="button"
          title="删除配置"
          style="color: var(--danger)"
          @click.stop="remove(profile)"
        >
          <AppIcon name="trash" :size="14" />
        </button>
      </div>
    </div>

    <!-- ============ 1.5 Subscription management ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div class="row" style="justify-content: space-between; margin-bottom: 10px">
        <h3 class="card-title" style="margin: 0">{{ t('subscription.title') }}</h3>
        <button
          class="btn sm"
          type="button"
          :disabled="refreshingAll || !activeProfileIdForSubs"
          @click="refreshAllSubs"
        >
          <AppIcon name="refresh" :size="13" :class="{ spin: refreshingAll }" />
          {{ refreshingAll ? t('subscription.refreshing') : t('subscription.refreshAll') }}
        </button>
      </div>

      <div class="row" style="justify-content: space-between; margin-bottom: 10px">
        <span class="hint" style="margin: 0">{{ t('subscription.autoRefreshLabel') }}</span>
        <select
          :value="draft.autoRefreshHours"
          style="width: auto; min-width: 120px"
          @change="patchPref('autoRefreshHours', Number(($event.target as HTMLSelectElement).value))"
        >
          <option v-for="opt in autoRefreshOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
        </select>
      </div>

      <div v-if="loadingSubs" class="hint" style="padding: 8px 0; text-align: center">…</div>
      <div v-else-if="subscriptions.length === 0" class="hint" style="padding: 8px 0; text-align: center">
        {{ t('subscription.empty') }}
      </div>
      <div v-else style="display: flex; flex-direction: column; gap: 8px">
        <div v-for="sub in subscriptions" :key="sub.id" class="profile-item" style="margin-bottom: 0; padding: 10px 12px">
          <div class="profile-meta" style="flex: 1">
            <div class="profile-name">
              {{ sub.name || sub.url }}
              <span v-if="isSubExpired(sub)" class="badge err">{{ t('subscription.expired') }}</span>
            </div>
            <div class="hint truncate" style="margin: 2px 0 6px">{{ sub.url }}</div>
            <div class="row" style="gap: 12px; font-size: 11.5px; color: var(--text-faint)">
              <span>{{ t('subscription.nodes') }}: <strong>{{ sub.nodeCount }}</strong></span>
              <span v-if="sub.total > 0">{{ t('subscription.usedTotal') }}:
                <strong>{{ formatBytes(sub.upload + sub.download) }} / {{ formatBytes(sub.total) }}</strong>
              </span>
              <span>{{ t('subscription.expireDate') }}: <strong>{{ subExpireLabel(sub) }}</strong></span>
            </div>
            <div v-if="sub.total > 0" class="progress" style="margin-top: 6px">
              <div class="progress-bar" :style="{ width: `${subTrafficPercent(sub)}%` }" />
            </div>
          </div>
          <div class="row" style="gap: 6px; align-items: center">
            <button
              class="toggle"
              :class="{ on: sub.enabled }"
              type="button"
              role="switch"
              :aria-checked="sub.enabled"
              :title="t('subscription.enable')"
              @click="toggleSub(sub)"
            />
            <button
              class="btn icon ghost"
              type="button"
              :disabled="refreshingSubId === sub.id || refreshingAll"
              :title="t('subscription.refresh')"
              @click="refreshOne(sub)"
            >
              <AppIcon name="refresh" :size="14" :class="{ spin: refreshingSubId === sub.id }" />
            </button>
          </div>
        </div>
      </div>
    </div>

    <!-- ============ 2. Wi-Fi & DNS & Autostart ============ -->
    <div class="card" style="margin-bottom: 12px">
      <button class="ob-row-link" type="button" @click="showWifiEditor = !showWifiEditor">
        <span>Wi-Fi 自动暂停名单</span>
        <span class="row" style="gap: 4px; color: var(--accent-text); font-size: 12.5px">
          {{ draft.pauseWifiSsids.length }} 个网络
          <AppIcon name="chevron" :size="14" />
        </span>
      </button>

      <div v-if="showWifiEditor" style="padding: 0 0 12px">
        <div class="hint" style="margin-bottom: 6px">
          连接到名单中的 Wi-Fi 时自动暂停代理，离开后自动恢复（逗号或换行分隔）。
        </div>
        <div
          v-if="status.currentWifiSsid || status.currentSsid"
          class="row"
          style="justify-content: space-between; gap: 8px; margin-bottom: 8px"
        >
          <span class="hint" style="margin: 0">
            当前连入：<strong>{{ status.currentWifiSsid || status.currentSsid }}</strong>
          </span>
          <button class="btn sm" type="button" @click="addCurrentWifi">
            <AppIcon name="plus" :size="12" />加入当前 Wi-Fi
          </button>
        </div>
        <textarea
          v-model="wifiText"
          placeholder="例如：HomeWiFi, Office-5G"
          spellcheck="false"
          style="width: 100%; min-height: 68px; margin-bottom: 8px"
        />
        <button class="btn primary sm" type="button" :disabled="savingWifi" @click="saveWifiList">
          {{ savingWifi ? '保存中…' : '保存名单' }}
        </button>
      </div>

      <div style="border-top: 1px solid var(--border)">
        <button class="ob-row-link" type="button" @click="emit('navigate', 'dns')">
          <span>DNS 设置</span>
          <span class="row" style="gap: 4px; color: var(--text-dim); font-size: 12.5px">
            {{ draft.directDnsMode === 'custom' ? '自定义 DNS' : draft.directDnsMode === 'router' ? '路由器直连' : '跟随系统' }}
            <AppIcon name="chevron" :size="14" />
          </span>
        </button>
      </div>

      <div class="row" style="justify-content: space-between; padding-top: 12px; border-top: 1px solid var(--border)">
        <div>
          <div style="font-size: 13.5px; font-weight: 600">开机自启</div>
          <div class="hint">登录 Windows 后自动在托盘启动</div>
        </div>
        <button
          class="toggle"
          :class="{ on: draft.autoStart }"
          type="button"
          role="switch"
          :aria-checked="draft.autoStart"
          @click="patchPref('autoStart', !draft.autoStart)"
        />
      </div>
    </div>

    <!-- ============ 2.5 Core toggles ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 6px">核心开关</div>

      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">IPv6</div>
          <div class="setting-desc">允许代理内核接管并转发 IPv6 流量</div>
        </div>
        <button
          class="toggle"
          :class="{ on: draft.ipv6 }"
          type="button"
          role="switch"
          :aria-checked="draft.ipv6"
          @click="patchPref('ipv6', !draft.ipv6)"
        />
      </div>

      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">全局流量</div>
          <div class="setting-desc">所有流量（含国内）都走代理，忽略内置分流规则</div>
        </div>
        <button
          class="toggle"
          :class="{ on: draft.allTraffic }"
          type="button"
          role="switch"
          :aria-checked="draft.allTraffic"
          @click="patchPref('allTraffic', !draft.allTraffic)"
        />
      </div>

      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">直连绕过</div>
          <div class="setting-desc">强制内网 / 局域网 / 国内流量直连，不走代理</div>
        </div>
        <button
          class="toggle"
          :class="{ on: draft.directBypass }"
          type="button"
          role="switch"
          :aria-checked="draft.directBypass"
          @click="patchPref('directBypass', !draft.directBypass)"
        />
      </div>

      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">启动自动连接</div>
          <div class="setting-desc">桌面端启动后自动连接当前已选激活档案</div>
        </div>
        <button
          class="toggle"
          :class="{ on: draft.connectOnStartup }"
          type="button"
          role="switch"
          :aria-checked="draft.connectOnStartup"
          @click="patchPref('connectOnStartup', !draft.connectOnStartup)"
        />
      </div>
    </div>

    <!-- ============ 2.6 Per-app split + Google CN rewrite ============ -->
    <div class="card" style="margin-bottom: 12px">
      <button class="ob-row-link" type="button" @click="showAppsPanel = !showAppsPanel">
        <span>{{ t('apps.title') }}</span>
        <span class="row" style="gap: 4px; color: var(--accent-text); font-size: 12.5px">
          {{ draft.appsList.length }} · {{ (appsModeOptions.find((o) => o.value === draft.appsMode))?.label ?? draft.appsMode }}
          <AppIcon name="chevron" :size="14" />
        </span>
      </button>

      <div v-if="showAppsPanel" style="padding: 0 0 12px">
        <select
          :value="draft.appsMode"
          style="width: auto; margin-bottom: 10px"
          @change="patchPref('appsMode', ($event.target as HTMLSelectElement).value as Preferences['appsMode'])"
        >
          <option v-for="opt in appsModeOptions" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
        </select>

        <template v-if="draft.appsMode !== 'all'">
          <div class="row" style="gap: 8px; margin-bottom: 8px">
            <div style="position: relative; flex: 1">
              <AppIcon
                name="search"
                :size="14"
                style="position: absolute; left: 10px; top: 50%; transform: translateY(-50%); color: var(--text-faint); pointer-events: none"
              />
              <input
                v-model="appSearch"
                type="text"
                :placeholder="t('apps.searchPlaceholder')"
                style="padding-left: 30px"
              />
            </div>
            <button class="btn sm" type="button" :disabled="loadingApps" @click="loadApps">
              <AppIcon name="refresh" :size="13" :class="{ spin: loadingApps }" />
            </button>
          </div>

          <div class="row" style="gap: 8px; margin-bottom: 8px">
            <input
              v-model="manualExe"
              type="text"
              :placeholder="t('apps.manualAddPlaceholder')"
              @keyup.enter="addManualApp"
            />
            <button class="btn sm" type="button" @click="addManualApp">{{ t('apps.manualAddBtn') }}</button>
          </div>

          <div class="hint" style="margin-bottom: 8px">{{ t('apps.selected', { count: draft.appsList.length }) }}</div>

          <div v-if="installedApps.length === 0" class="hint" style="padding: 6px 0">
            {{ loadingApps ? '…' : t('apps.noneInstalled') }}
          </div>
          <div
            v-else
            style="max-height: 220px; overflow-y: auto; display: flex; flex-direction: column; gap: 4px"
          >
            <label
              v-for="app in filteredApps"
              :key="app.processName"
              class="row"
              style="gap: 8px; cursor: pointer; padding: 4px 0; user-select: none"
            >
              <button
                class="toggle sm"
                :class="{ on: isAppSelected(app.processName) }"
                type="button"
                role="switch"
                :aria-checked="isAppSelected(app.processName)"
                @click.prevent="toggleApp(app.processName)"
              />
              <span style="font-size: 12.5px">{{ app.name }}</span>
              <span class="hint mono" style="margin: 0">{{ app.processName }}</span>
            </label>
          </div>
        </template>
      </div>

      <div style="border-top: 1px solid var(--border); padding-top: 12px">
        <div class="setting-row" style="border-bottom: none">
          <div class="setting-info">
            <div class="setting-name">{{ t('dns.googleCnRewrite') }}</div>
            <div class="setting-desc">{{ t('dns.googleCnRewriteDesc') }}</div>
          </div>
          <button
            class="toggle"
            :class="{ on: draft.googleCnRewrite }"
            type="button"
            role="switch"
            :aria-checked="draft.googleCnRewrite"
            @click="patchPref('googleCnRewrite', !draft.googleCnRewrite)"
          />
        </div>
      </div>
    </div>

    <!-- ============ 2.7 Proxy chaining ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 4px">{{ t('settings.chainProxy') }}</div>
      <div class="hint" style="margin-bottom: 10px">{{ t('settings.chainProxyDesc') }}</div>

      <div class="grid cols-2" style="gap: 8px; margin-bottom: 8px">
        <div class="field">
          <label class="label">{{ t('settings.chainProxyFront') }}</label>
          <input
            v-model="chainFront"
            type="text"
            list="chain-node-tags"
            :placeholder="t('settings.chainProxyFrontPlaceholder')"
            @keyup.enter="addChain"
          />
        </div>
        <div class="field">
          <label class="label">{{ t('settings.chainProxyLanding') }}</label>
          <input
            v-model="chainLanding"
            type="text"
            list="chain-node-tags"
            :placeholder="t('settings.chainProxyLandingPlaceholder')"
            @keyup.enter="addChain"
          />
        </div>
      </div>

      <div class="field" style="margin-bottom: 10px">
        <label class="label">{{ t('settings.chainProxyName') }}</label>
        <input
          v-model="chainName"
          type="text"
          :placeholder="t('settings.chainProxyNamePlaceholder')"
          @keyup.enter="addChain"
        />
      </div>

      <datalist id="chain-node-tags">
        <option v-for="tag in nodeTags" :key="tag" :value="tag" />
      </datalist>

      <button class="btn primary sm" type="button" :disabled="savingChains" @click="addChain">
        <AppIcon name="plus" :size="13" />
        {{ t('settings.chainProxyAdd') }}
      </button>

      <div
        v-if="draft.chainProxies.length > 0"
        style="margin-top: 10px; display: flex; flex-direction: column; gap: 6px"
      >
        <div
          v-for="chain in draft.chainProxies"
          :key="chain.id"
          class="profile-item"
          style="margin-bottom: 0; padding: 8px 12px"
        >
          <div class="profile-meta" style="flex: 1; min-width: 0">
            <div class="profile-name" style="display: flex; align-items: center; gap: 6px; flex-wrap: wrap">
              <span v-if="chain.name" class="truncate">{{ chain.name }}</span>
              <span class="mono" style="font-size: 11px">{{ chain.frontTag }}</span>
              <span style="color: var(--text-faint)">→</span>
              <span class="mono" style="font-size: 11px">{{ chain.landingTag }}</span>
            </div>
          </div>
          <div class="row" style="gap: 6px; align-items: center">
            <button
              class="toggle"
              :class="{ on: chain.enabled }"
              type="button"
              role="switch"
              :aria-checked="chain.enabled"
              :title="t('settings.chainProxyEnabled')"
              @click="toggleChain(chain)"
            />
            <button
              class="btn icon ghost"
              type="button"
              :title="t('settings.chainProxyDelete')"
              style="color: var(--danger)"
              @click="removeChain(chain.id)"
            >
              <AppIcon name="trash" :size="14" />
            </button>
          </div>
        </div>
      </div>
      <div v-else class="hint" style="padding: 8px 0; text-align: center">
        {{ t('settings.chainProxyEmpty') }}
      </div>
    </div>

    <!-- ============ Custom routing rules ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 6px">自定义分流规则</div>
      <div class="hint" style="margin-bottom: 10px">
        规则优先于内置分流，匹配后按指定动作转发。已连接时修改需重连后生效。
      </div>

      <div class="grid cols-2" style="gap: 8px; margin-bottom: 8px">
        <div class="field">
          <label class="label">匹配类型</label>
          <select v-model="ruleType">
            <option v-for="o in ruleTypeOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
          </select>
        </div>
        <div class="field">
          <label class="label">动作</label>
          <select v-model="ruleAction">
            <option v-for="o in ruleActionOptions" :key="o.value" :value="o.value">{{ o.label }}</option>
          </select>
        </div>
      </div>

      <div class="grid cols-2" style="gap: 8px; margin-bottom: 10px">
        <div class="field">
          <label class="label">匹配值</label>
          <input
            v-model="ruleValue"
            type="text"
            placeholder="例如 google.com 或 192.168.0.0/16"
            @keyup.enter="addRule"
          />
        </div>
        <div class="field">
          <label class="label">备注（可选）</label>
          <input v-model="ruleRemark" type="text" placeholder="这条规则的用途" @keyup.enter="addRule" />
        </div>
      </div>

      <button class="btn primary sm" type="button" :disabled="savingRules" @click="addRule">
        <AppIcon name="plus" :size="13" />添加规则
      </button>

      <div
        v-if="draft.customRules.length > 0"
        style="margin-top: 10px; display: flex; flex-direction: column; gap: 6px"
      >
        <div
          v-for="rule in draft.customRules"
          :key="rule.id"
          class="profile-item"
          style="margin-bottom: 0; padding: 8px 12px"
        >
          <div class="profile-meta">
            <div class="profile-name">
              <span class="badge">{{ rule.type }}</span>
              <span>{{ rule.value }}</span>
              <span
                class="badge"
                :class="rule.action === 'proxy' ? 'ok' : rule.action === 'block' ? 'err' : undefined"
              >
                {{ ruleActionOptions.find((o) => o.value === rule.action)?.label ?? rule.action }}
              </span>
            </div>
            <div v-if="rule.remark" class="hint truncate">{{ rule.remark }}</div>
          </div>
          <button
            class="btn icon ghost"
            type="button"
            title="删除规则"
            style="color: var(--danger)"
            @click="removeRule(rule.id)"
          >
            <AppIcon name="trash" :size="14" />
          </button>
        </div>
      </div>
    </div>

    <!-- ============ Speedtest settings ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 10px">测速设置</div>

      <div class="field" style="margin-bottom: 10px">
        <label class="label">测速 URL</label>
        <div class="row" style="gap: 8px">
          <select :value="speedtestPreset" style="flex: 0 0 150px" @change="onSpeedtestPreset">
            <option value="">自定义…</option>
            <option v-for="p in SPEEDTEST_PRESETS" :key="p.value" :value="p.value">{{ p.label }}</option>
          </select>
          <input v-model="draft.speedtestUrl" type="text" placeholder="https://…" />
        </div>
      </div>

      <div class="grid cols-3" style="gap: 8px; margin-bottom: 10px">
        <div class="field">
          <label class="label">超时 (ms)</label>
          <input v-model.number="draft.speedtestTimeoutMs" type="number" min="1" />
        </div>
        <div class="field">
          <label class="label">低延迟阈值 (ms)</label>
          <input v-model.number="draft.latencyLowMs" type="number" min="1" />
        </div>
        <div class="field">
          <label class="label">中延迟阈值 (ms)</label>
          <input v-model.number="draft.latencyMedMs" type="number" min="1" />
        </div>
      </div>

      <button class="btn primary sm" type="button" @click="saveSpeedtest">保存测速设置</button>
    </div>

    <!-- ============ 3. Theme (Open-Box style pill) ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 10px">{{ t('settings.theme') }}</div>
      <SegmentedControl
        :model-value="draft.theme"
        :options="themeOptions"
        @update:model-value="patchPref('theme', $event as Preferences['theme'])"
      />
    </div>

    <!-- ============ 3.5 Language ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 10px">{{ t('settings.language') }}</div>
      <select
        :value="draft.language"
        style="width: auto"
        @change="patchPref('language', ($event.target as HTMLSelectElement).value)"
      >
        <option value="zh-CN">{{ t('settings.languageZhCN') }}</option>
        <option value="zh-TW">{{ t('settings.languageZhTW') }}</option>
        <option value="en">{{ t('settings.languageEn') }}</option>
      </select>
    </div>

    <!-- ============ 4. Version & Online Update ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div class="row" style="justify-content: space-between; align-items: center">
        <div>
          <div style="font-size: 13.5px; font-weight: 600">版本与在线升级</div>
          <div class="hint">当前版本 {{ versionDisplay }}</div>
        </div>
        <button
          class="btn sm"
          type="button"
          :disabled="checkingUpdate || installingUpdate"
          @click="doCheckUpdate"
        >
          <AppIcon name="refresh" :size="13" :class="{ spin: checkingUpdate }" />
          {{ checkingUpdate ? '检查中…' : '检查更新' }}
        </button>
      </div>

      <div class="row" style="justify-content: space-between; margin-top: 10px; gap: 8px; align-items: flex-end">
        <div class="field" style="flex: 1">
          <label class="label">更新源</label>
          <select :value="draft.updateSource" @change="changeUpdateSource">
            <option v-for="s in updateSources" :key="s.value" :value="s.value">{{ s.label }}</option>
          </select>
        </div>
        <button class="btn sm" type="button" @click="toggleReleases">
          <AppIcon
            name="chevron"
            :size="12"
            :style="{ transform: showReleases ? 'rotate(90deg)' : 'none', transition: 'transform .18s' }"
          />
          {{ showReleases ? '收起' : '查看历史版本' }}
        </button>
      </div>

      <div v-if="showReleases" class="ob-update-box">
        <div v-if="loadingReleases" class="hint">正在加载历史版本…</div>
        <div v-else-if="releases.length === 0" class="hint">暂无历史版本记录</div>
        <div
          v-else
          style="display: flex; flex-direction: column; gap: 6px; max-height: 260px; overflow-y: auto"
        >
          <div v-for="rel in releases" :key="rel.tagName" style="border-bottom: 1px solid var(--border); padding-bottom: 6px">
            <div class="row" style="justify-content: space-between">
              <strong>v{{ rel.version }}</strong>
              <span class="hint">{{ rel.publishedAt ? formatTime(rel.publishedAt) : '' }}</span>
            </div>
            <div v-if="rel.notes" class="hint" style="white-space: pre-wrap; margin-top: 2px">{{ rel.notes }}</div>
          </div>
        </div>
      </div>

      <div v-if="updateInfo" class="ob-update-box">
        <div class="row" style="justify-content: space-between">
          <strong v-if="updateInfo.hasUpdate" style="color: var(--accent-text)">
            发现新版本 v{{ updateInfo.latestVersion }}
          </strong>
          <strong v-else>已是最新版本 (v{{ updateInfo.currentVersion }})</strong>
          <span v-if="updateInfo.publishedAt" class="hint">{{ formatTime(updateInfo.publishedAt) }}</span>
        </div>
        <div v-if="updateInfo.notes" class="ob-update-notes">{{ updateInfo.notes }}</div>
        <button
          v-if="updateInfo.hasUpdate"
          class="btn primary"
          style="width: 100%; margin-top: 6px"
          type="button"
          :disabled="installingUpdate"
          @click="doInstallUpdate"
        >
          <AppIcon name="download" :size="14" />
          {{ installingUpdate ? '正在下载并校验安装包…' : `一键升级到 v${updateInfo.latestVersion}` }}
        </button>
      </div>
    </div>

    <!-- ============ 5. Advanced & Quit ============ -->
    <div class="card">
      <button class="ob-row-link" type="button" @click="showAdvanced = !showAdvanced">
        <span>{{ t('settings.advanced') }}</span>
        <AppIcon name="chevron" :size="14" />
      </button>

      <div v-if="showAdvanced" style="padding: 4px 0 12px; display: flex; flex-direction: column; gap: 10px">
        <div class="field">
          <label class="label">本地混合代理端口</label>
          <input
            :value="draft.mixedPort"
            type="number"
            min="1"
            max="65535"
            @change="patchPref('mixedPort', Number(($event.target as HTMLInputElement).value))"
          />
        </div>
        <div class="field">
          <label class="label">Sing-Box 内核路径（留空使用内置）</label>
          <input
            :value="draft.singBoxPath"
            type="text"
            placeholder="留空使用内置内核"
            @change="patchPref('singBoxPath', ($event.target as HTMLInputElement).value)"
          />
        </div>
        <div class="field">
          <label class="label">Mihomo 内核路径（留空使用内置）</label>
          <input
            :value="draft.mihomoPath"
            type="text"
            placeholder="留空使用内置内核"
            @change="patchPref('mihomoPath', ($event.target as HTMLInputElement).value)"
          />
        </div>
      </div>

      <div style="border-top: 1px solid var(--border); padding-top: 10px">
        <button class="btn danger" style="width: 100%" type="button" @click="emit('quit')">
          <AppIcon name="power" :size="14" />
          {{ t('settings.hideToTrayQuit') }}
        </button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.progress {
  height: 6px;
  border-radius: 99px;
  background: var(--surface-hover);
  overflow: hidden;
}

.progress-bar {
  height: 100%;
  border-radius: 99px;
  background: var(--accent);
  transition: width 0.2s;
}

.toggle.sm {
  width: 30px;
  height: 16px;
}

.toggle.sm::after {
  width: 12px;
  height: 12px;
  top: 1px;
  left: 1px;
}

.toggle.sm.on::after {
  left: 13px;
}

.mono {
  font-family: var(--mono, ui-monospace, monospace);
}
</style>
