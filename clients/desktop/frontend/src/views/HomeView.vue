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
import { t } from '@/i18n'

const emit = defineEmits<{ navigate: [view: string] }>()

const busy = ref(false)
const elevating = ref(false)
const syncing = ref(false)
const upRate = ref(0)
const downRate = ref(0)
const activeConns = ref<number | null>(null)
const showSkipped = ref(false)

let timer: number | undefined

const modeOptions = computed(() => [
  { value: 'sysproxy', label: t('home.sysproxy') },
  { value: 'tun', label: t('home.tun') },
])

const stateLabel = computed(() => {
  if (isPaused.value) return t('home.statePaused')
  if (isConnected.value) return t('home.stateConnected')
  if (status.value.lastError) return t('home.stateError')
  return t('home.stateDisconnected')
})

/** Nodes dropped by config sanitization during the last build. */
const skippedNodes = computed(() => status.value.skippedNodes ?? [])

const powerHint = computed(() => {
  if (busy.value) return isConnected.value ? t('home.disconnecting') : t('home.connecting')
  if (isPaused.value)
    return t('home.pausedByWifi', { ssid: status.value.currentSsid || t('home.specifiedNetwork') })
  if (isConnected.value) return t('home.tapToDisconnect')
  return t('home.tapToConnect')
})

const routerName = computed(
  () => status.value.activeProfileName || activeProfile.value?.name || t('home.noProfileYet'),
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
    pushToast(isConnected.value ? t('home.connectedToast') : t('home.disconnectedToast'), 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : String(err), 'err')
    await refreshStatus()
  } finally {
    busy.value = false
  }
}

async function onModeChange(value: string): Promise<void> {
  if (value === status.value.proxyMode) return

  if (value === 'tun' && status.value.isElevated === false) {
    const confirmed = window.confirm(t('home.tunNeedAdmin'))
    if (!confirmed) return

    elevating.value = true
    try {
      await api.elevateApp()
      pushToast(t('home.elevatingToast'), 'ok')
    } catch (err) {
      pushToast(err instanceof Error ? err.message : t('home.elevateFailed'), 'err')
    } finally {
      elevating.value = false
    }
    return
  }

  const previous = status.value.proxyMode
  status.value = { ...status.value, proxyMode: value as typeof status.value.proxyMode }
  try {
    status.value = await api.switchMode(value)
    pushToast(
      t('home.modeSwitched', { mode: value === 'tun' ? t('home.tun') : t('home.sysproxy') }),
      'ok',
    )
  } catch (err) {
    status.value = { ...status.value, proxyMode: previous }
    pushToast(err instanceof Error ? err.message : t('home.switchModeFailed'), 'err')
  }
}

async function syncConfig(): Promise<void> {
  if (isConnected.value) {
    pushToast(t('home.disconnectFirstSync'), 'err')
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
    pushToast(t('home.syncDone'), 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('home.syncFailed'), 'err')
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
        <span>{{ t('home.wifiPausedBanner', { ssid: status.currentSsid || t('home.unknownNetwork') }) }}</span>
      </div>

      <!-- Skipped-node warning: amber, expandable reason list -->
      <div
        v-if="skippedNodes.length > 0"
        class="banner warn"
        style="margin-bottom: 10px; flex-direction: column; align-items: stretch; cursor: pointer"
        @click="showSkipped = !showSkipped"
      >
        <div class="row">
          <AppIcon name="alert" :size="15" />
          <span>{{ t('home.skippedNodes', { count: skippedNodes.length }) }}</span>
          <span class="spacer" />
          <AppIcon
            name="chevron"
            :size="14"
            :style="{ transform: showSkipped ? 'rotate(90deg)' : 'none', transition: 'transform .18s' }"
          />
        </div>
        <div v-if="showSkipped" style="margin-top: 6px; display: flex; flex-direction: column; gap: 4px">
          <div v-for="n in skippedNodes" :key="n.tag" class="hint" style="color: inherit; line-height: 1.5">
            <strong>{{ n.tag }}</strong> — {{ n.reason }}<template v-if="n.detail">（{{ n.detail }}）</template>
          </div>
        </div>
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
          <div class="ob-stat-cell-label">{{ t('home.activeConnections') }}</div>
          <div class="ob-stat-cell-val">{{ activeConns === null ? '—' : activeConns }}</div>
        </div>
        <div>
          <div class="ob-stat-cell-label">{{ t('home.up') }}</div>
          <div class="ob-stat-cell-val">{{ isConnected ? formatRate(upRate) : '—' }}</div>
        </div>
        <div>
          <div class="ob-stat-cell-label">{{ t('home.down') }}</div>
          <div class="ob-stat-cell-val">{{ isConnected ? formatRate(downRate) : '—' }}</div>
        </div>
      </div>
    </div>

    <!-- Right column on wide screens: proxy mode + active profile -->
    <div style="display: flex; flex-direction: column; gap: 12px">
      <!-- Proxy mode card -->
      <div class="card">
        <div class="row" style="justify-content: space-between; margin-bottom: 10px">
          <span style="font-size: 13px; font-weight: 600">{{ t('home.proxyMode') }}</span>
          <span class="hint">{{ t('home.port', { port: status.mixedPort || 7890 }) }}</span>
        </div>
        <SegmentedControl
          :model-value="status.proxyMode"
          :options="modeOptions"
          :disabled="elevating"
          @update:model-value="onModeChange"
        />
      </div>

      <!-- Active profile / router card -->
      <div class="card">
        <div class="row" style="justify-content: space-between; margin-bottom: 8px">
          <span style="font-size: 13px; font-weight: 600">{{ t('home.currentProfile') }}</span>
          <span v-if="activeProfile" class="badge" :class="{ ok: !isOfflineProfile }">
            {{ isOfflineProfile ? t('home.offlineImport') : t('home.paired') }}
          </span>
        </div>

        <div style="font-size: 15px; font-weight: 700; margin-bottom: 4px">
          {{ routerName }}
        </div>
        <div class="hint" style="margin-bottom: 12px">
          <template v-if="activeProfile">
            {{ activeProfile.serverUrl || t('home.localOfflineBackup') }}
            <span v-if="lastSyncAt"> · {{ formatRelative(lastSyncAt) }}</span>
          </template>
          <template v-else>
            {{ t('home.goPairHint') }}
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
            {{ isConnected ? t('home.disconnectFirst') : syncing ? t('home.syncing') : t('home.syncConfig') }}
          </button>
          <button
            class="btn"
            :style="activeProfile && !isOfflineProfile ? undefined : { flex: '1' }"
            type="button"
            @click="emit('navigate', 'settings')"
          >
            <AppIcon name="settings" :size="14" />
            {{ activeProfile ? t('home.switchManage') : t('home.addProfile') }}
          </button>
        </div>
      </div>
    </div>
  </div>
</template>
