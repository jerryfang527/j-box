<script setup lang="ts">
import { computed, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import SegmentedControl from '@/components/SegmentedControl.vue'
import * as api from '@/api/client'
import type { Preferences, ServerProfile, UpdateCheckResult } from '@/api/types'
import { prefs, profiles, pushToast, refreshPrefs, refreshProfiles, refreshStatus, status } from '@/stores/app'
import { formatRelative, formatTime } from '@/utils/format'

const emit = defineEmits<{
  navigate: [view: string]
  quit: []
}>()

// --- add profile drawer (pair vs offline import) ---

const showAddPanel = ref(false)
const addTab = ref<'pair' | 'import'>('pair')

const pairLink = ref('')
const pairingCode = ref('')
const deviceName = ref('')
const pairing = ref(false)
const deviceNameFallback = '我的电脑'

const importName = ref('')
const importing = ref(false)
const dragOver = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)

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

const themeOptions = [
  { value: 'system', label: '系统' },
  { value: 'light', label: '亮色' },
  { value: 'dark', label: '深色' },
]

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

async function activate(profile: ServerProfile): Promise<void> {
  try {
    const s = await api.activateProfile(profile.id)
    status.value = s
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
  try {
    await api.deleteProfile(profile.id)
    await refreshProfiles()
    pushToast(`已删除「${profile.name}」`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '删除失败', 'err')
  }
}

async function saveWifiList(): Promise<void> {
  savingWifi.value = true
  try {
    const saved = await api.updatePrefs({
      ...draft.value,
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
  draft.value = { ...draft.value, [key]: value }
  if (key === 'theme') applyTheme(String(value))
  try {
    const saved = await api.updatePrefs(draft.value)
    prefs.value = saved
    draft.value = { ...saved }
    wifiText.value = saved.pauseWifiSsids.join('\n')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存失败', 'err')
  }
}

async function doCheckUpdate(): Promise<void> {
  checkingUpdate.value = true
  try {
    const res = await api.checkUpdate()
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

onMounted(async () => {
  await Promise.all([refreshPrefs(), refreshProfiles(), refreshStatus()])
  draft.value = { ...prefs.value }
  wifiText.value = prefs.value.pauseWifiSsids.join('\n')
  applyTheme(prefs.value.theme)
  if (profiles.value.length === 0) {
    showAddPanel.value = true
  }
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
            { value: 'pair', label: '配对路由器' },
            { value: 'import', label: '离线导入 .json' },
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

        <template v-else>
          <p class="hint" style="margin: 0 0 10px">
            导入 J-Box 面板「后端设置 → 导出与导入」生成的 <code>.json</code> 备份文件（需勾选「包含订阅和节点」），也可直接拖到此卡片上。
          </p>
          <div class="field" style="margin-bottom: 10px">
            <label class="label" for="import-name">配置名称（可选）</label>
            <input
              id="import-name"
              v-model="importName"
              type="text"
              placeholder="留空则使用文件名"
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
            {{ importing ? '导入中…' : '选择 .json 文件导入' }}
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
            {{ draft.directDnsMode === 'router' ? '路由器直连' : '跟随系统' }}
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

    <!-- ============ 3. Theme (Open-Box style pill) ============ -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 10px">主题</div>
      <SegmentedControl
        :model-value="draft.theme"
        :options="themeOptions"
        @update:model-value="patchPref('theme', $event as Preferences['theme'])"
      />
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
        <span>高级设置（端口 / 内核路径）</span>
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
          隐藏到托盘 / 退出 J-Box
        </button>
      </div>
    </div>
  </div>
</template>
