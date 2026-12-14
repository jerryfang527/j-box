<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import SegmentedControl from '@/components/SegmentedControl.vue'
import * as api from '@/api/client'
import {
  activeProfile,
  isConnected,
  isPaused,
  lastSyncAt,
  prefs,
  profiles,
  pushToast,
  refreshProfiles,
  refreshStatus,
  status,
} from '@/stores/app'
import { formatRate, formatRelative, formatTime } from '@/utils/format'

const busy = ref(false)
const syncing = ref(false)
const upRate = ref(0)
const downRate = ref(0)

let timer: number | undefined
let lastSample: { up: number; down: number; at: number } | null = null

const kernelOptions = [
  { value: 'sing-box', label: 'Sing-Box' },
  { value: 'mihomo', label: 'Mihomo' },
]

const modeOptions = [
  { value: 'sysproxy', label: '系统代理' },
  { value: 'tun', label: 'TUN 透明代理' },
]

/** Human label for the current kernel. */
const kernelLabel = computed(() =>
  status.value.kernel === 'mihomo' ? 'Mihomo' : 'Sing-Box',
)

const modeLabel = computed(() =>
  status.value.proxyMode === 'tun' ? 'TUN 透明代理' : '系统代理',
)

const stateLabel = computed(() => {
  if (isPaused.value) return '已暂停'
  if (isConnected.value) return '已连接'
  if (status.value.lastError) return '异常'
  return '未连接'
})

const stateDotClass = computed(() => {
  if (isPaused.value) return 'dot warn'
  if (isConnected.value) return 'dot on pulse'
  if (status.value.lastError) return 'dot err'
  return 'dot'
})

const routerName = computed(
  () => status.value.activeProfileName || activeProfile.value?.name || '未配对的路由器',
)

const activeProfileId = computed(
  () => status.value.activeProfileId || prefs.value.activeProfileId,
)

/** Poll the traffic endpoint once per second and derive a rate. */
async function pollTraffic(): Promise<void> {
  try {
    const sample = await api.getTraffic()
    const now = Date.now()
    if (lastSample && now > lastSample.at) {
      const seconds = (now - lastSample.at) / 1000
      upRate.value = Math.max(0, (sample.up - lastSample.up) / seconds)
      downRate.value = Math.max(0, (sample.down - lastSample.down) / seconds)
    }
    lastSample = { up: sample.up, down: sample.down, at: now }
  } catch {
    // The core may be restarting; drop the sample so the next one re-bases.
    lastSample = null
  }
}

async function tick(): Promise<void> {
  await refreshStatus()
  if (isConnected.value) {
    await pollTraffic()
  } else {
    upRate.value = 0
    downRate.value = 0
    lastSample = null
  }
}

async function toggleConnection(): Promise<void> {
  busy.value = true
  try {
    const s = isConnected.value ? await api.disconnect() : await api.connect()
    status.value = s
    pushToast(isConnected.value ? '已连接' : '已断开', 'ok')
  } catch (err) {
    const message = err instanceof Error ? err.message : String(err)
    pushToast(message, 'err')
    await refreshStatus()
  } finally {
    busy.value = false
  }
}

async function onKernelChange(value: string): Promise<void> {
  const previous = status.value.kernel
  status.value = { ...status.value, kernel: value as typeof status.value.kernel }
  try {
    const s = await api.switchKernel(value)
    status.value = s
    pushToast(`内核已切换为 ${value === 'mihomo' ? 'Mihomo' : 'Sing-Box'}`, 'ok')
  } catch (err) {
    status.value = { ...status.value, kernel: previous }
    pushToast(err instanceof Error ? err.message : '切换内核失败', 'err')
  }
}

async function onModeChange(value: string): Promise<void> {
  const previous = status.value.proxyMode
  status.value = { ...status.value, proxyMode: value as typeof status.value.proxyMode }
  try {
    const s = await api.switchMode(value)
    status.value = s
    pushToast(`代理模式已切换为 ${value === 'tun' ? 'TUN 透明代理' : '系统代理'}`, 'ok')
  } catch (err) {
    status.value = { ...status.value, proxyMode: previous }
    pushToast(err instanceof Error ? err.message : '切换代理模式失败', 'err')
  }
}

/**
 * Sync the active profile. The backend rejects a sync while connected, so
 * the button is disabled with an explicit hint in that case.
 */
async function syncConfig(): Promise<void> {
  if (isConnected.value) {
    pushToast('请先断开连接再同步', 'err')
    return
  }
  if (!activeProfileId.value) {
    pushToast('尚未配对任何路由器，请先在设置中添加', 'err')
    return
  }
  syncing.value = true
  try {
    await api.syncProfile(activeProfileId.value)
    await refreshProfiles()
    pushToast('配置同步完成', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '同步失败', 'err')
  } finally {
    syncing.value = false
  }
}

onMounted(async () => {
  await Promise.all([refreshStatus(), refreshProfiles()])
  await tick()
  timer = window.setInterval(tick, 1000)
})

onBeforeUnmount(() => {
  if (timer !== undefined) window.clearInterval(timer)
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">首页</h1>
      <p class="page-desc">J-Box 客户端总览 · 路由 {{ routerName }}</p>
    </div>

    <!-- Wi-Fi auto-pause notice -->
    <div v-if="status.pausedByWifi" class="banner warn">
      <AppIcon name="wifi" :size="16" />
      <span>
        检测到当前 Wi-Fi「{{ status.currentSsid || '未知网络' }}」在自动暂停名单中，客户端已暂停。
      </span>
    </div>

    <div v-if="status.lastError" class="banner err">
      <AppIcon name="alert" :size="16" />
      <span>{{ status.lastError }}</span>
    </div>

    <div class="hero">
      <!-- Power card -->
      <div class="power-card">
        <div class="row" style="gap: 8px">
          <span :class="stateDotClass" />
          <span class="power-state-title">{{ stateLabel }}</span>
        </div>

        <button
          class="power-btn"
          :class="{ on: isConnected }"
          :disabled="busy"
          type="button"
          @click="toggleConnection"
        >
          <AppIcon :name="isConnected ? 'power' : 'bolt'" :size="34" />
          <span>{{ isConnected ? '断开' : '连接' }}</span>
        </button>

        <div class="power-state">
          <div class="power-state-title">{{ routerName }}</div>
          <div class="power-state-sub">
            {{ isPaused ? '已被 Wi-Fi 策略暂停' : `内核 ${kernelLabel} · ${modeLabel}` }}
          </div>
        </div>

        <button
          class="btn"
          style="width: 100%"
          type="button"
          :disabled="isConnected || syncing"
          :title="isConnected ? '请先断开连接再同步' : '从路由器拉取最新配置'"
          @click="syncConfig"
        >
          <AppIcon name="sync" :size="14" :class="{ spin: syncing }" />
          {{ isConnected ? '请先断开连接再同步' : syncing ? '同步中…' : '一键同步配置' }}
        </button>
      </div>

      <!-- Right column -->
      <div style="display: flex; flex-direction: column; gap: 14px">
        <div class="grid cols-2">
          <!-- Live rates -->
          <div class="card">
            <h3 class="card-title">
              <AppIcon name="bolt" :size="13" />实时速率
            </h3>
            <div class="grid cols-2" style="gap: 10px">
              <div class="stat">
                <div class="stat-label">上传</div>
                <div class="stat-value sm">{{ formatRate(upRate) }}</div>
              </div>
              <div class="stat">
                <div class="stat-label">下载</div>
                <div class="stat-value sm">{{ formatRate(downRate) }}</div>
              </div>
            </div>
          </div>

          <!-- Runtime info -->
          <div class="card">
            <h3 class="card-title">
              <AppIcon name="terminal" :size="13" />运行状态
            </h3>
            <div class="grid cols-2" style="gap: 10px">
              <div class="stat">
                <div class="stat-label">本地端口</div>
                <div class="stat-value sm mono">{{ status.mixedPort }}</div>
              </div>
              <div class="stat">
                <div class="stat-label">内核 PID</div>
                <div class="stat-value sm mono">{{ status.pid || '—' }}</div>
              </div>
            </div>
          </div>
        </div>

        <!-- Switches -->
        <div class="card">
          <h3 class="card-title">
            <AppIcon name="settings" :size="13" />内核与模式
          </h3>
          <div style="display: flex; flex-direction: column; gap: 12px">
            <div class="row wrap">
              <span class="label" style="width: 76px">代理内核</span>
              <SegmentedControl
                :model-value="status.kernel"
                :options="kernelOptions"
                @update:model-value="onKernelChange"
              />
              <span class="spacer" />
              <span class="hint mono">{{ kernelLabel }}</span>
            </div>
            <div class="row wrap">
              <span class="label" style="width: 76px">代理模式</span>
              <SegmentedControl
                :model-value="status.proxyMode"
                :options="modeOptions"
                @update:model-value="onModeChange"
              />
              <span class="spacer" />
              <span class="hint mono">{{ modeLabel }}</span>
            </div>
          </div>
        </div>

        <!-- Profile summary -->
        <div class="card">
          <h3 class="card-title">
            <AppIcon name="globe" :size="13" />当前路由
            <span class="spacer" />
            <span class="hint">共 {{ profiles.length }} 个已配对</span>
          </h3>
          <div class="row" style="gap: 18px; flex-wrap: wrap">
            <div>
              <div class="stat-label">路由器</div>
              <div class="stat-value sm">{{ routerName }}</div>
            </div>
            <div>
              <div class="stat-label">上次同步</div>
              <div class="stat-value sm">
                {{ formatRelative(lastSyncAt) }}
                <span class="hint mono" style="margin-left: 6px">
                  {{ formatTime(lastSyncAt) }}
                </span>
              </div>
            </div>
            <div v-if="activeProfile">
              <div class="stat-label">服务器地址</div>
              <div class="stat-value sm mono">{{ activeProfile.serverUrl }}</div>
            </div>
          </div>
        </div>
      </div>
    </div>
  </div>
</template>
