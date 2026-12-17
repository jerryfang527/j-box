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
  pushToast,
  refreshProfiles,
  refreshStatus,
  status,
} from '@/stores/app'
import { formatRate, formatRelative } from '@/utils/format'

const emit = defineEmits<{ navigate: [view: string] }>()

const busy = ref(false)
const syncing = ref(false)
const upRate = ref(0)
const downRate = ref(0)
const activeConns = ref<number | null>(null)

let timer: number | undefined

const modeOptions = [
  { value: 'sysproxy', label: '系统代理' },
  { value: 'tun', label: 'TUN 透明代理' },
]

const stateLabel = computed(() => {
  if (isPaused.value) return '已暂停'
  if (isConnected.value) return '已连接'
  if (status.value.lastError) return '异常'
  return '未连接'
})

const powerHint = computed(() => {
  if (busy.value) return isConnected.value ? '正在断开…' : '正在连接…'
  if (isPaused.value) return `已被 Wi-Fi「${status.value.currentSsid || '指定网络'}」暂停`
  if (isConnected.value) return '轻点断开'
  return '轻点连接'
})

const routerName = computed(
  () => status.value.activeProfileName || activeProfile.value?.name || '尚未添加配置',
)

const activeProfileId = computed(
  () => status.value.activeProfileId || prefs.value.activeProfileId,
)

const isOfflineProfile = computed(
  () => Boolean(activeProfile.value && (!activeProfile.value.serverUrl || activeProfile.value.offline)),
)

async function pollLive(): Promise<void> {
  try {
    const [sample, conns] = await Promise.all([
      api.getTraffic(),
      api.getConnections().catch(() => null),
    ])
    upRate.value = Math.max(0, sample.up)
    downRate.value = Math.max(0, sample.down)
    if (conns) {
      activeConns.value = conns.connections.length
    }
  } catch {
    upRate.value = 0
    downRate.value = 0
  }
}

async function tick(): Promise<void> {
  await refreshStatus()
  if (isConnected.value) {
    await pollLive()
  } else {
    upRate.value = 0
    downRate.value = 0
    activeConns.value = null
  }
}

async function toggleConnection(): Promise<void> {
  busy.value = true
  try {
    const s = isConnected.value ? await api.disconnect() : await api.connect()
    status.value = s
    pushToast(isConnected.value ? '已连接' : '已断开', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : String(err), 'err')
    await refreshStatus()
  } finally {
    busy.value = false
  }
}

async function onModeChange(value: string): Promise<void> {
  const previous = status.value.proxyMode
  status.value = { ...status.value, proxyMode: value as typeof status.value.proxyMode }
  try {
    status.value = await api.switchMode(value)
    pushToast(`代理模式已切换为 ${value === 'tun' ? 'TUN 透明代理' : '系统代理'}`, 'ok')
  } catch (err) {
    status.value = { ...status.value, proxyMode: previous }
    pushToast(err instanceof Error ? err.message : '切换代理模式失败', 'err')
  }
}

async function syncConfig(): Promise<void> {
  if (isConnected.value) {
    pushToast('请先断开连接再同步', 'err')
    return
  }
  if (!activeProfileId.value) {
    emit('navigate', 'settings')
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
  <div class="ob-home-grid">
    <!-- Left column on wide screens: banners + power circle + stats bar -->
    <div>
      <!-- Wi-Fi auto-pause or error banners -->
      <div v-if="status.pausedByWifi" class="banner warn" style="margin-bottom: 10px">
        <AppIcon name="wifi" :size="15" />
        <span>当前 Wi-Fi「{{ status.currentSsid || '未知网络' }}」在暂停名单中，代理已暂停。</span>
      </div>

      <div v-if="status.lastError" class="banner err" style="margin-bottom: 10px">
        <AppIcon name="alert" :size="15" />
        <span>{{ status.lastError }}</span>
      </div>

      <!-- Centered Open-Box style power circle -->
      <section class="ob-power-section">
        <button
          class="ob-power-circle"
          :class="{ on: isConnected }"
          :disabled="busy"
          type="button"
          @click="toggleConnection"
        >
          <AppIcon name="power" :size="32" />
          <span>{{ stateLabel }}</span>
        </button>
        <div class="ob-power-hint">{{ powerHint }}</div>
      </section>

      <!-- 3-column stats bar: Active Connections | Up | Down -->
      <div class="ob-stats-bar">
        <div>
          <div class="ob-stat-cell-label">活跃连接</div>
          <div class="ob-stat-cell-val">{{ activeConns === null ? '—' : activeConns }}</div>
        </div>
        <div>
          <div class="ob-stat-cell-label">上行</div>
          <div class="ob-stat-cell-val">{{ isConnected ? formatRate(upRate) : '—' }}</div>
        </div>
        <div>
          <div class="ob-stat-cell-label">下行</div>
          <div class="ob-stat-cell-val">{{ isConnected ? formatRate(downRate) : '—' }}</div>
        </div>
      </div>
    </div>

    <!-- Right column on wide screens: proxy mode + active profile -->
    <div style="display: flex; flex-direction: column; gap: 12px">
      <!-- Proxy mode card -->
      <div class="card">
        <div class="row" style="justify-content: space-between; margin-bottom: 10px">
          <span style="font-size: 13px; font-weight: 600">代理模式</span>
          <span class="hint">端口 {{ status.mixedPort || 7890 }}</span>
        </div>
        <SegmentedControl
          :model-value="status.proxyMode"
          :options="modeOptions"
          @update:model-value="onModeChange"
        />
      </div>

      <!-- Active profile / router card -->
      <div class="card">
        <div class="row" style="justify-content: space-between; margin-bottom: 8px">
          <span style="font-size: 13px; font-weight: 600">当前配置</span>
          <span v-if="activeProfile" class="badge" :class="{ ok: !isOfflineProfile }">
            {{ isOfflineProfile ? '离线导入' : '已配对' }}
          </span>
        </div>

        <div style="font-size: 15px; font-weight: 700; margin-bottom: 4px">
          {{ routerName }}
        </div>
        <div class="hint" style="margin-bottom: 12px">
          <template v-if="activeProfile">
            {{ activeProfile.serverUrl || '本地离线备份（无需连接局域网）' }}
            <span v-if="lastSyncAt"> · {{ formatRelative(lastSyncAt) }}</span>
          </template>
          <template v-else>
            前往「设置」配对 J-Box 路由器，或直接导入离线 .json 备份文件。
          </template>
        </div>

        <div class="row" style="gap: 8px">
          <button
            v-if="activeProfile && !isOfflineProfile"
            class="btn"
            style="flex: 1"
            type="button"
            :disabled="isConnected || syncing"
            @click="syncConfig"
          >
            <AppIcon name="sync" :size="14" :class="{ spin: syncing }" />
            {{ isConnected ? '请先断开再同步' : syncing ? '同步中…' : '同步配置' }}
          </button>
          <button
            class="btn"
            :style="activeProfile && !isOfflineProfile ? undefined : { flex: '1' }"
            type="button"
            @click="emit('navigate', 'settings')"
          >
            <AppIcon name="settings" :size="14" />
            {{ activeProfile ? '切换 / 管理' : '去添加配置' }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
