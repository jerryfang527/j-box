<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import * as api from '@/api/client'
import type { Connection } from '@/api/types'
import { isConnected, pushToast, refreshStatus } from '@/stores/app'
import { formatBytes } from '@/utils/format'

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
  if (!q) return logs.value
  return logs.value.filter((line) => line.toLowerCase().includes(q))
})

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
    pushToast('连接已关闭', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '关闭连接失败', 'err')
  }
}

async function closeAll(): Promise<void> {
  try {
    await api.closeAllConnections()
    await loadConnections()
    pushToast('已断开全部连接', 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '断开全部连接失败', 'err')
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
      <h1 class="page-title">连接 · 路由</h1>
      <p class="page-desc">查看活跃连接与内核日志</p>
    </div>

    <div class="tabs">
      <button type="button" :class="{ on: tab === 'connections' }" @click="tab = 'connections'">
        活跃连接
        <span v-if="connections.length" class="nav-badge" style="margin-left: 6px">
          {{ connections.length }}
        </span>
      </button>
      <button type="button" :class="{ on: tab === 'logs' }" @click="tab = 'logs'">内核日志</button>
    </div>

    <!-- ============ connections tab ============ -->
    <template v-if="tab === 'connections'">
      <div v-if="!isConnected" class="card">
        <div class="empty">
          <div class="empty-icon"><AppIcon name="connection" :size="26" /></div>
          <div class="empty-title">尚未连接</div>
          <div class="empty-desc">连接 J-Box 后，内核的活跃连接会实时显示在这里。</div>
          <button class="btn primary" type="button" @click="$emit('navigate', 'home')">
            <AppIcon name="bolt" :size="14" />前往首页连接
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
                placeholder="过滤域名 / IP / 规则 / 策略链…"
                style="padding-left: 30px"
              />
            </div>
            <div class="stat" style="min-width: 118px">
              <div class="stat-label">总上传</div>
              <div class="stat-value sm mono">{{ formatBytes(uploadTotal) }}</div>
            </div>
            <div class="stat" style="min-width: 118px">
              <div class="stat-label">总下载</div>
              <div class="stat-value sm mono">{{ formatBytes(downloadTotal) }}</div>
            </div>
            <button class="btn danger" type="button" @click="closeAll">
              <AppIcon name="close" :size="13" />全部断开
            </button>
          </div>
        </div>

        <div class="card" style="padding: 0; overflow: hidden">
          <div v-if="loading && connections.length === 0" class="empty">
            <AppIcon name="refresh" :size="22" class="spin" />
            <span>正在加载连接…</span>
          </div>
          <div v-else-if="visibleConnections.length === 0" class="empty">
            <div class="empty-icon"><AppIcon name="globe" :size="24" /></div>
            <div class="empty-title">
              {{ connections.length === 0 ? '暂无活跃连接' : '没有匹配的连接' }}
            </div>
            <div class="empty-desc">
              {{
                connections.length === 0
                  ? '客户端连接后，浏览网页产生的连接会实时出现在这里。'
                  : '换个关键词试试，或清空过滤条件。'
              }}
            </div>
          </div>
          <table v-else class="conn-table">
            <thead>
              <tr>
                <th>目标</th>
                <th>命中规则</th>
                <th>策略链</th>
                <th style="text-align: right">流量</th>
                <th>开始</th>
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
                    <AppIcon name="close" :size="12" />关闭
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
              placeholder="过滤日志…"
              style="padding-left: 30px"
            />
          </div>
          <label class="row" style="gap: 8px; cursor: pointer; user-select: none">
            <button
              class="toggle"
              :class="{ on: autoRefresh }"
              type="button"
              role="switch"
              :aria-checked="autoRefresh"
              @click="autoRefresh = !autoRefresh"
            />
            <span class="label" style="margin: 0">自动刷新</span>
          </label>
          <button class="btn" type="button" @click="loadLogs">
            <AppIcon name="refresh" :size="13" />刷新
          </button>
        </div>
      </div>

      <div class="log-view">
        <div v-if="visibleLogs.length === 0" style="color: var(--text-faint)">
          {{ logs.length === 0 ? '暂无内核日志。' : '没有匹配的日志行。' }}
        </div>
        <div v-for="(line, i) in visibleLogs" :key="i" class="log-line">{{ line }}</div>
      </div>
    </template>
  </div>
</template>
