<script setup lang="ts">
import { onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import * as api from '@/api/client'
import type { Preferences, ServerProfile } from '@/api/types'
import { prefs, profiles, pushToast, refreshPrefs, refreshProfiles, refreshStatus, status } from '@/stores/app'
import { formatRelative, formatTime } from '@/utils/format'

defineEmits<{ navigate: [view: string] }>()

// --- pairing form ---

const pairLink = ref('')
const pairingCode = ref('')
const deviceName = ref('')
const pairing = ref(false)

const deviceNameFallback = '我的电脑'

// --- offline backup import ---

const importName = ref('')
const importing = ref(false)
const dragOver = ref(false)
const fileInputRef = ref<HTMLInputElement | null>(null)

// --- local preference draft ---

/** Working copy of the preferences; saved explicitly via the save button. */
const draft = ref<Preferences>({ ...prefs.value })
const saving = ref(false)

/** Raw textarea content for the Wi-Fi pause list. */
const wifiText = ref(prefs.value.pauseWifiSsids.join('\n'))

const themeOptions = [
  { value: 'system', label: '跟随系统' },
  { value: 'dark', label: '深色' },
  { value: 'light', label: '浅色' },
]

const dnsOptions = [
  { value: 'system', label: '跟随当前网络 (system)' },
  { value: 'router', label: '使用路由器直连 DNS (router)' },
]

/** Sync the draft from the global prefs whenever they are (re)loaded. */
watch(
  prefs,
  (value) => {
    draft.value = { ...value }
    wifiText.value = value.pauseWifiSsids.join('\n')
  },
  { deep: true },
)

/** Parse the Wi-Fi textarea into a list of SSIDs. */
function parseWifiList(text: string): string[] {
  return text
    .split(/[,;\n]/)
    .map((s) => s.trim())
    .filter(Boolean)
}

/** Apply the theme choice locally right away, before the backend confirms. */
function applyTheme(theme: string): void {
  localStorage.setItem('jbox.theme', theme)
  const dark =
    theme === 'dark' ||
    (theme === 'system' && window.matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.dataset.theme = dark ? 'dark' : 'light'
}

/** Pair with a J-Box server and pull down the config bundle. */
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
    await Promise.all([refreshProfiles(), refreshStatus()])
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '配对失败', 'err')
  } finally {
    pairing.value = false
  }
}

/** Open the hidden file chooser for offline backup import. */
function pickBackupFile(): void {
  fileInputRef.value?.click()
}

/** Handle a selected or dropped J-Box backup .json file. */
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

/** Set a profile as the active one. */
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

/** Re-download the bundle for a profile. */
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

/** Remove a paired profile. */
async function remove(profile: ServerProfile): Promise<void> {
  try {
    await api.deleteProfile(profile.id)
    await refreshProfiles()
    pushToast(`已删除「${profile.name}」`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '删除失败', 'err')
  }
}

/** Persist the local preference draft. */
async function savePrefs(): Promise<void> {
  saving.value = true
  try {
    const payload: Preferences = {
      ...draft.value,
      pauseWifiSsids: parseWifiList(wifiText.value),
    }
    const saved = await api.updatePrefs(payload)
    prefs.value = saved
    draft.value = { ...saved }
    wifiText.value = saved.pauseWifiSsids.join('\n')
    applyTheme(saved.theme)
    pushToast('偏好设置已保存', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存失败', 'err')
  } finally {
    saving.value = false
  }
}

/** Update a single preference field and persist immediately. */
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

onMounted(async () => {
  await Promise.all([refreshPrefs(), refreshProfiles(), refreshStatus()])
  draft.value = { ...prefs.value }
  wifiText.value = prefs.value.pauseWifiSsids.join('\n')
  applyTheme(prefs.value.theme)
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">设置</h1>
      <p class="page-desc">服务器配对、配置同步与本机偏好</p>
    </div>

    <!-- ============ pairing ============ -->
    <div class="card" style="margin-bottom: 14px">
      <h3 class="card-title">
        <AppIcon name="plus" :size="13" />添加 / 配对服务器
      </h3>
      <div class="grid cols-2" style="gap: 12px">
        <div class="field" style="grid-column: 1 / -1">
          <label class="label" for="pair-link">配对链接或服务器地址</label>
          <input
            id="pair-link"
            v-model="pairLink"
            type="text"
            placeholder="jbox://pair?host=172.16.17.247&port=7777  或  http://172.16.17.247:7777"
          />
          <span class="hint">粘贴路由器面板提供的配对链接，或直接输入服务器地址。</span>
        </div>
        <div class="field">
          <label class="label" for="pair-code">配对码</label>
          <input
            id="pair-code"
            v-model="pairingCode"
            type="text"
            maxlength="4"
            inputmode="numeric"
            placeholder="4 位数字"
            style="max-width: 140px"
          />
        </div>
        <div class="field">
          <label class="label" for="device-name">本机设备名</label>
          <input
            id="device-name"
            v-model="deviceName"
            type="text"
            placeholder="例如：MacBook Pro"
          />
        </div>
      </div>
      <div class="row" style="margin-top: 12px">
        <button class="btn primary" type="button" :disabled="pairing" @click="doPair">
          <AppIcon name="sync" :size="14" :class="{ spin: pairing }" />
          {{ pairing ? '配对中…' : '立即配对并同步' }}
        </button>
      </div>
    </div>

    <!-- ============ offline backup import ============ -->
    <div
      class="card"
      style="margin-bottom: 14px"
      :style="dragOver ? { borderColor: 'var(--accent)', background: 'var(--accent-soft)' } : undefined"
      @dragover.prevent="dragOver = true"
      @dragleave.prevent="dragOver = false"
      @drop.prevent="onDropBackup"
    >
      <h3 class="card-title">
        <AppIcon name="upload" :size="13" />离线导入配置
      </h3>
      <p class="hint" style="margin: 0 0 12px">
        无法连接局域网时，可直接导入 J-Box 面板「后端设置 → 导出与导入」生成的
        <code>.json</code> 备份文件（导出时请勾选「包含订阅和节点」），或将文件拖到此卡片上。
      </p>
      <div class="row" style="gap: 10px; flex-wrap: wrap; align-items: flex-end">
        <div class="field" style="flex: 1; min-width: 180px">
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
        <button class="btn primary" type="button" :disabled="importing" @click="pickBackupFile">
          <AppIcon name="upload" :size="14" />
          {{ importing ? '导入中…' : '选择 .json 文件导入' }}
        </button>
      </div>
    </div>

    <!-- ============ saved profiles ============ -->
    <div class="card" style="margin-bottom: 14px">
      <h3 class="card-title">
        <AppIcon name="globe" :size="13" />已保存的配置
        <span class="spacer" />
        <span class="hint">{{ profiles.length }} 个</span>
      </h3>

      <div v-if="profiles.length === 0" class="empty" style="padding: 28px 12px">
        <div class="empty-icon"><AppIcon name="alert" :size="22" /></div>
        <div class="empty-title">尚未添加任何配置</div>
        <div class="empty-desc">使用上方表单配对 J-Box 服务器，或直接离线导入备份 .json 文件。</div>
      </div>

      <div
        v-for="profile in profiles"
        :key="profile.id"
        class="profile-item"
        :class="{ current: profile.id === status.activeProfileId }"
      >
        <div class="profile-meta">
          <div class="profile-name">
            {{ profile.name || profile.serverUrl }}
            <span v-if="profile.id === status.activeProfileId" class="badge ok">当前</span>
            <span v-if="profile.offline || !profile.serverUrl" class="badge">离线</span>
            <span
              v-if="profile.syncError"
              class="badge err"
              :title="profile.syncError"
            >
              !
            </span>
          </div>
          <div class="profile-url truncate">
            {{ profile.serverUrl || '本地离线导入（无须连接局域网）' }}
          </div>
          <div class="hint" style="margin-top: 2px">
            {{ profile.serverUrl ? '上次同步' : '配置导出时间' }}：{{ formatTime(profile.lastSyncAt) }} · {{ formatRelative(profile.lastSyncAt) }}
          </div>
          <div v-if="profile.syncError" class="hint" style="color: var(--danger)">
            {{ profile.syncError }}
          </div>
        </div>
        <button
          class="btn sm"
          type="button"
          :disabled="profile.id === status.activeProfileId"
          @click="activate(profile)"
        >
          设为当前
        </button>
        <button
          v-if="profile.serverUrl && !profile.offline"
          class="btn sm"
          type="button"
          @click="sync(profile)"
        >
          <AppIcon name="sync" :size="12" />同步
        </button>
        <button class="btn sm danger" type="button" @click="remove(profile)">
          <AppIcon name="trash" :size="12" />删除
        </button>
      </div>
    </div>

    <!-- ============ local preferences ============ -->
    <div class="card">
      <h3 class="card-title">
        <AppIcon name="settings" :size="13" />本机偏好设置
        <span class="spacer" />
        <button class="btn primary sm" type="button" :disabled="saving" @click="savePrefs">
          {{ saving ? '保存中…' : '保存全部' }}
        </button>
      </h3>

      <!-- Wi-Fi pause list -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">Wi-Fi 自动暂停名单</div>
          <div class="setting-desc">
            连接到名单中的 Wi-Fi 时自动暂停客户端，离开后自动恢复。用逗号或换行分隔。
          </div>
        </div>
        <div class="setting-control wide">
          <textarea
            v-model="wifiText"
            placeholder="例如：HomeWiFi, Office-5G"
            spellcheck="false"
          />
        </div>
      </div>

      <!-- Auto start -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">开机自启</div>
          <div class="setting-desc">登录系统后自动启动 J-Box 客户端。</div>
        </div>
        <div class="setting-control">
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

      <!-- DNS mode -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">直连 DNS 模式</div>
          <div class="setting-desc">
            system 跟随当前网络的 DNS；router 使用路由器下发的直连 DNS，规避污染。
          </div>
        </div>
        <div class="setting-control">
          <select
            :value="draft.directDnsMode"
            @change="patchPref('directDnsMode', ($event.target as HTMLSelectElement).value as Preferences['directDnsMode'])"
          >
            <option v-for="opt in dnsOptions" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
        </div>
      </div>

      <!-- Theme -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">主题</div>
          <div class="setting-desc">切换深色 / 浅色界面，或跟随系统外观。</div>
        </div>
        <div class="setting-control">
          <select
            :value="draft.theme"
            @change="patchPref('theme', ($event.target as HTMLSelectElement).value as Preferences['theme'])"
          >
            <option v-for="opt in themeOptions" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
        </div>
      </div>

      <!-- Mixed port -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">本地混合代理端口</div>
          <div class="setting-desc">内核监听的 HTTP/SOCKS 混合端口。</div>
        </div>
        <div class="setting-control">
          <input
            :value="draft.mixedPort"
            type="number"
            min="1"
            max="65535"
            @change="patchPref('mixedPort', Number(($event.target as HTMLInputElement).value))"
          />
        </div>
      </div>

      <!-- Kernel paths -->
      <div class="setting-row">
        <div class="setting-info">
          <div class="setting-name">内核路径覆盖</div>
          <div class="setting-desc">
            留空则使用内置内核；可指定本机已安装的 Sing-Box / Mihomo 可执行文件。
          </div>
        </div>
        <div class="setting-control wide">
          <div style="display: flex; flex-direction: column; gap: 8px">
            <input
              :value="draft.singBoxPath"
              type="text"
              placeholder="Sing-Box 路径（留空使用内置）"
              @change="patchPref('singBoxPath', ($event.target as HTMLInputElement).value)"
            />
            <input
              :value="draft.mihomoPath"
              type="text"
              placeholder="Mihomo 路径（留空使用内置）"
              @change="patchPref('mihomoPath', ($event.target as HTMLInputElement).value)"
            />
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
