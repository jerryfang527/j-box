<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import * as api from '@/api/client'
import type { Connection } from '@/api/types'
import { isConnected, pushToast, refreshStatus } from '@/stores/app'
import { formatBytes } from '@/utils/format'
import { t } from '@/i18n'

type Tab = 'connections' | 'logs'

defineEmits<{ navigate: [view: string] }>()

const tab = ref<Tab>('connections')
const connections = ref<Connection[]>([])
const uploadTotal = ref(0)
const downloadTotal = ref(0)
const filter = ref('')
const loading = ref(false)

const logs = ref<string[]>([])
const logFilter = ref('')
const autoRefresh = ref(true)

type LogLevel = 'all' | 'info' | 'warn' | 'error'
const logLevel = ref<LogLevel>('all')

/** Best-effort level tag for a kernel log line (error > warn > info). */
function levelOf(line: string): 'info' | 'warn' | 'error' {
  const l = line.toLowerCase()
  if (/\b(?:error|fatal|panic)\b/.test(l) || l.includes('level=error')) return 'error'
  if (/\bwarn(?:ing)?\b/.test(l) || l.includes('level=warn')) return 'warn'
  return 'info'
}

let timer: number | undefined

/** Filtered connections matching the search box. */
const visibleConnections = computed(() => {
  const q = filter.value.trim().toLowerCase()
  if (!q) return connections.value
  return connections.value.filter((c) => {
    const haystack = [
      c.metadata.host ?? '',
      c.metadata.destinationIP ?? '',
      c.metadata.destinationPort ?? '',
      c.rule,
      c.rulePayload,
      ...c.chains,
    ]
      .join(' ')
      .toLowerCase()
    return haystack.includes(q)
  })
})

/** Filtered log lines. */
const visibleLogs = computed(() => {
  const q = logFilter.value.trim().toLowerCase()
  return logs.value.filter((line) => {
    if (logLevel.value !== 'all' && levelOf(line) !== logLevel.value) return false
    if (!q) return true
    return line.toLowerCase().includes(q)
  })
})

/** Download the current log buffer as a plain-text file. */
function exportLogs(): void {
  const blob = new Blob([logs.value.join('\n')], { type: 'text/plain;charset=utf-8' })
  const url = URL.createObjectURL(blob)
  const a = document.createElement('a')
  a.href = url
  a.download = 'jbox-kernel-logs.txt'
  document.body.appendChild(a)
  a.click()
  document.body.removeChild(a)
  URL.revokeObjectURL(url)
}

async function loadConnections(): Promise<void> {
  try {
    const res = await api.getConnections()
    connections.value = res.connections
    uploadTotal.value = res.uploadTotal
    downloadTotal.value = res.downloadTotal
  } catch {
    /* core may be down: keep the last snapshot */
  }
}

async function loadLogs(): Promise<void> {
  try {
    logs.value = await api.getLogs(300)
  } catch {
    /* keep the last log buffer */
  }
}

async function tick(): Promise<void> {
  if (tab.value === 'connections') {
    await loadConnections()
  } else if (autoRefresh.value) {
    await loadLogs()
  }
}

async function closeOne(id: string): Promise<void> {
  try {
    await api.closeConnection(id)
    await loadConnections()
    pushToast(t('connections.closeToast'), 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('connections.closeFailed'), 'err')
  }
}

async function closeAll(): Promise<void> {
  try {
    await api.closeAllConnections()
    await loadConnections()
    pushToast(t('connections.closeAllToast'), 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('connections.closeAllFailed'), 'err')
  }
}

/** Split a Clash start timestamp into a readable local time. */
function startTime(value: string): string {
  if (!value) return '—'
  const d = new Date(value)
  if (Number.isNaN(d.getTime())) return value
  return d.toLocaleTimeString('zh-CN', { hour12: false })
}

onMounted(async () => {
  await refreshStatus()
  if (!isConnected.value) {
    tab.value = 'logs'
  } else {
    await loadConnections()
  }
  await loadLogs()
  timer = window.setInterval(tick, 2000)
})

onBeforeUnmount(() => {
  if (timer !== undefined) window.clearInterval(timer)
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">{{ t('connections.title') }}</h1>
      <p class="page-desc">{{ t('connections.desc') }}</p>
    </div>

    <div class="tabs">
      <button type="button" :class="{ on: tab === 'connections' }" @click="tab = 'connections'">
        {{ t('connections.activeConnections') }}
        <span v-if="connections.length" class="nav-badge" style="margin-left: 6px">
          {{ connections.length }}
        </span>
      </button>
      <button type="button" :class="{ on: tab === 'logs' }" @click="tab = 'logs'">{{ t('connections.kernelLogs') }}</button>
    </div>

    <!-- ============ connections tab ============ -->
    <template v-if="tab === 'connections'">
      <div v-if="!isConnected" class="card">
        <div class="empty">
          <div class="empty-icon"><AppIcon name="connection" :size="26" /></div>
          <div class="empty-title">{{ t('connections.notConnected') }}</div>
          <div class="empty-desc">{{ t('connections.notConnectedDesc') }}</div>
          <button class="btn primary" type="button" @click="$emit('navigate', 'home')">
            <AppIcon name="bolt" :size="14" />{{ t('connections.goHomeConnect') }}
          </button>
        </div>
      </div>

      <template v-else>
        <div class="card" style="margin-bottom: 12px">
          <div class="row wrap" style="gap: 12px">
            <div style="position: relative; flex: 1; min-width: 220px">
              <AppIcon
                name="search"
                :size="14"
                style="
                  position: absolute;
                  left: 10px;
                  top: 50%;
                  transform: translateY(-50%);
                  color: var(--text-faint);
                  pointer-events: none;
                "
              />
              <input
                v-model="filter"
                type="text"
                :placeholder="t('connections.filterPlaceholder')"
                style="padding-left: 30px"
              />
            </div>
            <div class="stat" style="min-width: 118px">
              <div class="stat-label">{{ t('connections.totalUpload') }}</div>
              <div class="stat-value sm mono">{{ formatBytes(uploadTotal) }}</div>
            </div>
            <div class="stat" style="min-width: 118px">
              <div class="stat-label">{{ t('connections.totalDownload') }}</div>
              <div class="stat-value sm mono">{{ formatBytes(downloadTotal) }}</div>
            </div>
            <button class="btn danger" type="button" @click="closeAll">
              <AppIcon name="close" :size="13" />{{ t('connections.closeAll') }}
            </button>
          </div>
        </div>

        <div class="card" style="padding: 0; overflow: hidden">
          <div v-if="loading && connections.length === 0" class="empty">
            <AppIcon name="refresh" :size="22" class="spin" />
            <span>{{ t('connections.loading') }}</span>
          </div>
          <div v-else-if="visibleConnections.length === 0" class="empty">
            <div class="empty-icon"><AppIcon name="globe" :size="24" /></div>
            <div class="empty-title">
              {{ connections.length === 0 ? t('connections.noActive') : t('connections.noMatch') }}
            </div>
            <div class="empty-desc">
              {{
                connections.length === 0
                  ? t('connections.noActiveDesc')
                  : t('connections.noMatchDesc')
              }}
            </div>
          </div>
          <table v-else class="conn-table">
            <thead>
              <tr>
                <th>{{ t('connections.thTarget') }}</th>
                <th>{{ t('connections.thRule') }}</th>
                <th>{{ t('connections.thChain') }}</th>
                <th style="text-align: right">{{ t('connections.thTraffic') }}</th>
                <th>{{ t('connections.thStart') }}</th>
                <th />
              </tr>
            </thead>
            <tbody>
              <tr v-for="conn in visibleConnections" :key="conn.id">
                <td>
                  <div class="conn-host" :title="conn.metadata.host || conn.metadata.destinationIP">
                    {{ conn.metadata.host || conn.metadata.destinationIP || '—' }}
                  </div>
                  <div class="conn-chain mono">
                    {{ conn.metadata.destinationIP
                    }}{{
                      conn.metadata.destinationPort
                        ? `:${conn.metadata.destinationPort}`
                        : ''
                    }}
                  </div>
                </td>
                <td>
                  <span class="badge">{{ conn.rule || '—' }}</span>
                  <div v-if="conn.rulePayload" class="conn-chain truncate">
                    {{ conn.rulePayload }}
                  </div>
                </td>
                <td>
                  <div class="conn-chain truncate" style="max-width: 190px">
                    {{ conn.chains.join(' → ') || '—' }}
                  </div>
                </td>
                <td class="num mono" style="text-align: right">
                  ↓ {{ formatBytes(conn.download) }}
                  <div class="conn-chain">↑ {{ formatBytes(conn.upload) }}</div>
                </td>
                <td class="conn-chain mono">{{ startTime(conn.start) }}</td>
                <td style="text-align: right">
                  <button class="btn sm ghost" type="button" @click="closeOne(conn.id)">
                    <AppIcon name="close" :size="12" />{{ t('connections.close') }}
                  </button>
                </td>
              </tr>
            </tbody>
          </table>
        </div>
      </template>
    </template>

    <!-- ============ logs tab ============ -->
    <template v-else>
      <div class="card" style="margin-bottom: 12px">
        <div class="row wrap" style="gap: 12px">
          <div style="position: relative; flex: 1; min-width: 220px">
            <AppIcon
              name="search"
              :size="14"
              style="
                position: absolute;
                left: 10px;
                top: 50%;
                transform: translateY(-50%);
                color: var(--text-faint);
                pointer-events: none;
              "
            />
            <input
              v-model="logFilter"
              type="text"
              :placeholder="t('connections.logFilterPlaceholder')"
              style="padding-left: 30px"
            />
          </div>
          <select v-model="logLevel" style="width: auto; min-width: 96px" :title="t('connections.logLevelTitle')">
            <option value="all">{{ t('connections.allLevels') }}</option>
            <option value="info">Info</option>
            <option value="warn">Warn</option>
            <option value="error">Error</option>
          </select>
          <button class="btn" type="button" @click="exportLogs">
            <AppIcon name="download" :size="13" />{{ t('connections.exportLogs') }}
          </button>
          <label class="row" style="gap: 8px; cursor: pointer; user-select: none">
            <button
              class="toggle"
              :class="{ on: autoRefresh }"
              type="button"
              role="switch"
              :aria-checked="autoRefresh"
              @click="autoRefresh = !autoRefresh"
            />
            <span class="label" style="margin: 0">{{ t('connections.autoRefresh') }}</span>
          </label>
          <button class="btn" type="button" @click="loadLogs">
            <AppIcon name="refresh" :size="13" />{{ t('connections.refresh') }}
          </button>
        </div>
      </div>

      <div class="log-view">
        <div v-if="visibleLogs.length === 0" style="color: var(--text-faint)">
          {{ logs.length === 0 ? t('connections.noLogs') : t('connections.noLogMatch') }}
        </div>
        <div v-for="(line, i) in visibleLogs" :key="i" class="log-line">{{ line }}</div>
      </div>
    </template>
  </div>
</template>
