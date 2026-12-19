<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import * as api from '@/api/client'
import type { NodeUnlockBadge, ProxyInfo, RouteEvalResult } from '@/api/types'
import { isConnected, prefs, pushToast, refreshStatus } from '@/stores/app'
import { delayClass, delayText } from '@/utils/format'
import { t } from '@/i18n'

const proxies = ref<Record<string, ProxyInfo>>({})
const groupModes = ref<Record<string, string>>({})
const switchingMode = ref<string>('')
const loading = ref(false)
const expanded = ref<Set<string>>(new Set())
/** Latest measured delay per proxy name, overriding the history snapshot. */
const delays = ref<Record<string, number>>({})
const testing = ref<Set<string>>(new Set())
const testingGroups = ref<Set<string>>(new Set())
const selecting = ref<string>('')

const DEFAULT_TEST_URL = 'http://www.gstatic.com/generate_204'
const DIRECT_TEST_URL = 'http://connect.rom.miui.com/generate_204'
const TEST_TIMEOUT = 5000
/** Maximum number of simultaneous delay probes per group. */
const TEST_CONCURRENCY = 6

/** In-memory ring buffer of the last 5 delay probes per node. */
const recentDelays = ref<Record<string, number[]>>({})

// --- node unlock badges & platform filter ---

const unlockSnapshots = ref<Record<string, NodeUnlockBadge[]>>({})
/** Active platform filter key ('' = all). */
const activePlatform = ref('')

/** Platform short-code / colour map for the compact unlock badges. */
const PLATFORM_META: Record<string, { label: string; short: string; color: string }> = {
  netflix: { label: 'Netflix', short: 'NF', color: '#e50914' },
  chatgpt: { label: 'ChatGPT', short: 'GPT', color: '#10a37f' },
  gemini: { label: 'Gemini', short: 'GM', color: '#4285f4' },
  claude: { label: 'Claude', short: 'CL', color: '#d97757' },
  disney: { label: 'Disney+', short: 'D+', color: '#113ccf' },
  youtube: { label: 'YouTube', short: 'YT', color: '#ff0000' },
  tiktok: { label: 'TikTok', short: 'TT', color: '#25f4ee' },
}

const unlockPlatforms = computed(() => [
  { key: '', label: t('proxies.unlockFilterAll') },
  { key: 'netflix', label: 'Netflix' },
  { key: 'chatgpt', label: 'ChatGPT' },
  { key: 'gemini', label: 'Gemini' },
  { key: 'claude', label: 'Claude' },
  { key: 'disney', label: 'Disney+' },
  { key: 'youtube', label: 'YouTube' },
  { key: 'tiktok', label: 'TikTok' },
])

function isUnlockedStatus(status: string): boolean {
  return status === 'unlocked' || status === 'yes' || status === 'originals'
}

function statusLabel(status: string): string {
  switch (status) {
    case 'unlocked':
    case 'yes':
    case 'originals':
      return t('proxies.unlockStatus.unlocked')
    case 'restricted':
      return t('proxies.unlockStatus.restricted')
    case 'blocked':
      return t('proxies.unlockStatus.blocked')
    case 'failed':
      return t('proxies.unlockStatus.failed')
    case 'untested':
      return t('proxies.unlockStatus.untested')
    default:
      return status
  }
}

function nodeBadges(name: string): NodeUnlockBadge[] {
  return unlockSnapshots.value[name] ?? []
}

/** Badges worth showing: known platforms that are unlocked or restricted. */
function visibleBadges(name: string): { meta: { label: string; short: string; color: string }; badge: NodeUnlockBadge }[] {
  const out: { meta: { label: string; short: string; color: string }; badge: NodeUnlockBadge }[] = []
  for (const b of nodeBadges(name)) {
    const meta = PLATFORM_META[b.platform]
    if (!meta) continue
    if (isUnlockedStatus(b.status) || b.status === 'restricted') out.push({ meta, badge: b })
  }
  return out
}

function badgeText(meta: { short: string }, badge: NodeUnlockBadge): string {
  return badge.platform === 'netflix' && badge.region ? `${meta.short} ${badge.region}` : meta.short
}

function badgeTitle(meta: { label: string }, badge: NodeUnlockBadge): string {
  const parts = [meta.label, statusLabel(badge.status)]
  if (badge.region) parts.push(badge.region)
  return parts.join(' · ')
}

function badgeStyle(
  meta: { color: string },
  badge: NodeUnlockBadge,
): Record<string, string> {
  return badge.status === 'restricted' ? {} : { color: meta.color, borderColor: meta.color }
}

function nodeUnlockedFor(name: string, platform: string): boolean {
  if (!platform) return true
  return nodeBadges(name).some((b) => b.platform === platform && isUnlockedStatus(b.status))
}

function visibleMembers(group: ProxyInfo): string[] {
  const members = group.all ?? []
  if (!activePlatform.value) return members
  return members.filter((m) => nodeUnlockedFor(m, activePlatform.value))
}

async function loadUnlocks(): Promise<void> {
  try {
    unlockSnapshots.value = await api.getUnlockSnapshots()
  } catch {
    unlockSnapshots.value = {}
  }
}

defineEmits<{ navigate: [view: string] }>()

// --- route diagnosis ---

const diagTarget = ref('')
const diagResult = ref<RouteEvalResult | null>(null)
const diagnosing = ref(false)

function actionLabel(action: RouteEvalResult['action']): string {
  switch (action) {
    case 'proxy':
      return t('diagnose.actionProxy')
    case 'direct':
      return t('diagnose.actionDirect')
    case 'block':
      return t('diagnose.actionBlock')
    default:
      return action || '—'
  }
}

async function runDiagnose(): Promise<void> {
  const target = diagTarget.value.trim()
  if (!target || diagnosing.value) return
  diagnosing.value = true
  diagResult.value = null
  try {
    diagResult.value = await api.diagnoseRoute(target)
  } catch (err) {
    pushToast(err instanceof Error ? err.message : t('diagnose.fail'), 'err')
  } finally {
    diagnosing.value = false
  }
}

/** Group types that can contain other proxies. */
const GROUP_TYPES = new Set([
  'Selector',
  'URLTest',
  'Fallback',
  'LoadBalance',
  'Relay',
  'Compatible',
])

/** Built-in block outbounds that must never be delay-tested. */
const NON_TESTABLE = new Set(['block', 'reject', 'REJECT'])
const DIRECT_NAMES = new Set(['direct', 'DIRECT'])

/** Internal/hidden groups that are not user-facing policy groups. */
function isHiddenGroup(name: string): boolean {
  return (
    name.startsWith('__AI_PROBE_') ||
    // Failover internal lanes (__fo:g-...:lane-...) — implementation detail.
    name.startsWith('__fo:') ||
    name === 'GLOBAL' ||
    name === 'auto'
  )
}

/** Chinese labels for the group mode badges. */
const MODE_LABELS: Record<string, string> = {
  Selector: '手动选择',
  URLTest: '自动优选',
  Fallback: '故障转移',
  LoadBalance: '负载均衡',
}

function modeLabel(type: string): string {
  return MODE_LABELS[type] ?? type
}

/** Only Selector groups support a manual outbound switch. */
function isSelector(group: ProxyInfo): boolean {
  const t = group.type?.toLowerCase()
  return t === 'selector' || t === 'select'
}

function isGroup(p: ProxyInfo): boolean {
  if (GROUP_TYPES.has(p.type)) return true
  return Array.isArray(p.all) && p.all.length > 0
}

/** All visible groups, alphabetically. */
const groups = computed(() => {
  const list = Object.values(proxies.value)
  return list
    .filter(isGroup)
    .filter((p) => !isHiddenGroup(p.name))
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
})

/**
 * A group is a "routing" group when its members are mostly other policy
 * groups or the built-in direct/block outbounds; otherwise it holds real
 * outbound nodes.
 */
function isRoutingGroup(group: ProxyInfo): boolean {
  // Every group listed in groupModes is an outbound node group (e.g.
  // 「飞鸟云美国」「Gemini & Antigravity」), never a target-routing policy.
  if (group.name in groupModes.value) return false
  const members = group.all ?? []
  if (members.length === 0) return false
  let routingMembers = 0
  for (const m of members) {
    if (m === 'direct' || m === 'block' || m === 'reject' || m === 'DIRECT' || m === 'REJECT') {
      routingMembers += 1
      continue
    }
    const target = proxies.value[m]
    if (target && isGroup(target)) routingMembers += 1
  }
  return routingMembers > 0 && routingMembers >= members.length / 2
}

/** Policy groups that only route traffic to other groups. */
const routingGroups = computed(() => groups.value.filter(isRoutingGroup))

/** Policy groups that hold actual outbound nodes. */
const outboundGroups = computed(() => groups.value.filter((g) => !isRoutingGroup(g)))

/**
 * Friendly label for a group member. Failover lanes are internal channels
 * named `__fo:<group>:lane-<n>`; they are rendered as 主用/备用通道 instead of
 * leaking the raw internal name.
 */
function displayMemberName(memberName: string, index: number): string {
  if (!memberName.startsWith('__fo:')) return memberName
  const label = index === 0 ? '主用通道' : '备用通道' + (index > 1 ? ' ' + index : '')
  const channel = proxies.value[memberName]
  if (channel && channel.now && channel.all && channel.all.length > 0) {
    return `${label} · ${channel.all.length}节点（${channel.now}）`
  }
  return label
}

/** Friendly label for a group's active member (may also be a failover lane). */
function displayNow(group: ProxyInfo): string {
  const now = group.now || ''
  if (!now.startsWith('__fo:')) return now || '未选择'
  const idx = (group.all ?? []).indexOf(now)
  return displayMemberName(now, idx < 0 ? 0 : idx)
}

/** Plain proxy nodes that belong to no group. */
const looseNodes = computed(() =>
  Object.values(proxies.value)
    .filter((p) => !isGroup(p))
    .filter((p) => !isHiddenGroup(p.name))
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN')),
)

/** Loose nodes after the unlock-platform filter is applied. */
const filteredLooseNodes = computed(() => {
  if (!activePlatform.value) return looseNodes.value
  return looseNodes.value.filter((n) => nodeUnlockedFor(n.name, activePlatform.value))
})

/** Routing groups with at least one node matching the active unlock filter. */
const visibleRoutingGroups = computed(() => {
  if (!activePlatform.value) return routingGroups.value
  return routingGroups.value.filter((g) => visibleMembers(g).length > 0)
})

/** Outbound node groups with at least one node matching the active filter. */
const visibleOutboundGroups = computed(() => {
  if (!activePlatform.value) return outboundGroups.value
  return outboundGroups.value.filter((g) => visibleMembers(g).length > 0)
})

/** Whether any node remains visible under the active unlock filter. */
const hasVisibleNodes = computed(
  () =>
    visibleRoutingGroups.value.length > 0 ||
    visibleOutboundGroups.value.length > 0 ||
    filteredLooseNodes.value.length > 0,
)

/**
 * The current delay for a node or group: a fresh measurement wins over history,
 * and nested groups recursively inherit the delay of their active `now` target
 * (e.g. Youtube -> 所有 vps -> vps | 香港-02 -> 171ms).
 */
function delayOf(name: string, seen = new Set<string>()): number {
  if (!name || seen.has(name)) return 0
  seen.add(name)
  if (name in delays.value) return delays.value[name]
  const node = proxies.value[name]
  const history = node?.history
  if (history && history.length > 0) {
    const last = history[history.length - 1].delay
    if (last < 0) return -1
    if (last > 0) return last
  }
  if (node && isGroup(node) && node.now && node.now !== name) {
    return delayOf(node.now, seen)
  }
  return 0
}

/** Delay badge class honouring the user's low/medium latency thresholds. */
function latencyClass(delay: number | undefined): string {
  return delayClass(delay, prefs.value.latencyLowMs, prefs.value.latencyMedMs)
}

/** Append a probe result to the node's 5-sample in-memory trend buffer. */
function pushRecent(name: string, delay: number): void {
  const prev = recentDelays.value[name] ?? []
  recentDelays.value = { ...recentDelays.value, [name]: [...prev, delay].slice(-5) }
}

/** Hover text showing the recent delay trend for a node ('' when unknown). */
function trendOf(name: string): string {
  const arr = recentDelays.value[name] ?? []
  if (arr.length === 0) return ''
  return `最近测速：${arr.map((d) => (d < 0 ? '超时' : `${d}ms`)).join(' → ')}`
}

function toggleGroup(name: string): void {
  const next = new Set(expanded.value)
  if (next.has(name)) next.delete(name)
  else next.add(name)
  expanded.value = next
}

/** Test one node's latency. Failures are recorded as -1 (timeout), silently. */
async function testNode(name: string, quiet = true): Promise<number> {
  if (NON_TESTABLE.has(name)) return 0
  testing.value = new Set(testing.value).add(name)
  try {
    const testUrl = DIRECT_NAMES.has(name)
      ? DIRECT_TEST_URL
      : prefs.value.speedtestUrl || DEFAULT_TEST_URL
    const timeout = prefs.value.speedtestTimeoutMs || TEST_TIMEOUT
    const res = await api.testDelay(name, testUrl, timeout)
    const delay = res.delay > 0 ? res.delay : -1
    delays.value = { ...delays.value, [name]: delay }
    pushRecent(name, delay)
    return delay
  } catch {
    delays.value = { ...delays.value, [name]: -1 }
    pushRecent(name, -1)
    if (!quiet) pushToast(`${name}: 测速失败`, 'err')
    return -1
  } finally {
    const next = new Set(testing.value)
    next.delete(name)
    testing.value = next
  }
}

/**
 * Test every node of a group with a bounded concurrency queue so we never
 * fire hundreds of simultaneous requests at the kernel.
 */
async function testGroup(group: string): Promise<void> {
  const members = (proxies.value[group]?.all ?? []).filter((m) => !NON_TESTABLE.has(m))
  if (members.length === 0) {
    pushToast(`「${group}」没有可测速的节点`, 'info')
    return
  }
  if (testingGroups.value.has(group)) return
  testingGroups.value = new Set(testingGroups.value).add(group)

  let cursor = 0
  let ok = 0
  let failed = 0
  const worker = async (): Promise<void> => {
    for (;;) {
      const idx = cursor++
      if (idx >= members.length) return
      const delay = await testNode(members[idx], true)
      if (delay > 0) ok += 1
      else failed += 1
    }
  }
  const workers = Array.from({ length: Math.min(TEST_CONCURRENCY, members.length) }, () =>
    worker(),
  )
  try {
    await Promise.all(workers)
  } finally {
    const next = new Set(testingGroups.value)
    next.delete(group)
    testingGroups.value = next
  }
  pushToast(`「${group}」测速完成：${ok} 可用 / ${failed} 超时`, ok > 0 ? 'ok' : 'err')
}

/** Switch the group's selected outbound. */
async function select(group: string, name: string): Promise<void> {
  const info = proxies.value[group]
  if (info && !isSelector(info)) {
    pushToast(`「${group}」是${modeLabel(info.type)}策略，不支持手动切换节点`, 'info')
    return
  }
  selecting.value = `${group}::${name}`
  try {
    await api.selectProxy(group, name)
    proxies.value = {
      ...proxies.value,
      [group]: { ...proxies.value[group], now: name },
    }
    pushToast(`「${group}」已切换到 ${name}`, 'ok')
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '切换节点失败', 'err')
  } finally {
    selecting.value = ''
  }
}

async function load(): Promise<void> {
  loading.value = true
  try {
    const res = await api.getProxies()
    proxies.value = res.proxies
    if (res.groupModes) groupModes.value = res.groupModes
    // Auto-expand the first group so the page is never a blank wall.
    if (expanded.value.size === 0) {
      const first = Object.values(res.proxies).find(
        (p) => isGroup(p) && !isHiddenGroup(p.name),
      )
      if (first) expanded.value = new Set([first.name])
    }
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '获取策略组失败', 'err')
  } finally {
    loading.value = false
  }
}

const MODE_OPTIONS = [
  { value: 'selector', label: '手动选择' },
  { value: 'urltest', label: '自动优选' },
  { value: 'fallback', label: '故障转移' },
  { value: 'loadbalance', label: '负载均衡' },
]

async function changeGroupMode(groupName: string, evt: Event): Promise<void> {
  const selectEl = evt.target as HTMLSelectElement
  const nextMode = selectEl.value
  const label = MODE_OPTIONS.find((o) => o.value === nextMode)?.label ?? nextMode
  switchingMode.value = groupName
  try {
    const res = await api.updateGroupMode(groupName, nextMode)
    if (res.groupModes) groupModes.value = res.groupModes
    pushToast(`「${groupName}」已切换为${label}并重载生效`, 'ok')
    window.setTimeout(() => {
      void load()
    }, 350)
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '修改策略模式失败', 'err')
  } finally {
    switchingMode.value = ''
  }
}

onMounted(async () => {
  await refreshStatus()
  await loadUnlocks()
  if (isConnected.value) await load()
})

onBeforeUnmount(() => {
  /* nothing to tear down: no long-lived timers here */
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">{{ t('proxies.title') }}</h1>
      <p class="page-desc">{{ t('proxies.desc') }}</p>
    </div>

    <!-- Route diagnostics card (independent of connection state) -->
    <div class="card" style="margin-bottom: 12px">
      <div style="font-size: 13.5px; font-weight: 600; margin-bottom: 8px">{{ t('diagnose.title') }}</div>
      <div class="row" style="gap: 8px">
        <input
          v-model="diagTarget"
          type="text"
          :placeholder="t('diagnose.targetPlaceholder')"
          @keyup.enter="runDiagnose"
        />
        <button class="btn primary" type="button" :disabled="diagnosing" @click="runDiagnose">
          <AppIcon name="refresh" :size="13" :class="{ spin: diagnosing }" />
          {{ diagnosing ? t('diagnose.testing') : t('diagnose.test') }}
        </button>
      </div>

      <div v-if="diagResult" style="margin-top: 10px; display: flex; flex-direction: column; gap: 6px">
        <div class="row" style="gap: 8px">
          <span class="badge" :class="{ ok: diagResult.action === 'proxy', err: diagResult.action === 'block' }">
            {{ t('diagnose.actionLabel') }}: {{ actionLabel(diagResult.action) }}
          </span>
          <span class="hint mono truncate">{{ diagResult.target }}</span>
        </div>
        <div class="hint">
          <strong>{{ t('diagnose.matchedRuleLabel') }}:</strong> {{ diagResult.matchedRule || '—' }}
        </div>
        <div class="hint" style="white-space: pre-wrap">{{ diagResult.detail }}</div>
      </div>
    </div>

    <!-- Not connected: friendly empty state -->
    <div v-if="!isConnected" class="card">
      <div class="empty">
        <div class="empty-icon"><AppIcon name="proxy" :size="26" /></div>
        <div class="empty-title">尚未连接</div>
        <div class="empty-desc">
          策略组与节点列表来自当前运行的内核。请先回到首页连接 J-Box，即可在此选择出站节点、测试延迟并热切换策略。
        </div>
        <button class="btn primary" type="button" @click="$emit('navigate', 'home')">
          <AppIcon name="bolt" :size="14" />前往首页连接
        </button>
      </div>
    </div>

    <template v-else>
      <div v-if="loading && Object.keys(proxies).length === 0" class="banner">
        <AppIcon name="refresh" :size="15" class="spin" />正在加载策略组…
      </div>

      <div
        v-else-if="groups.length === 0 && looseNodes.length === 0"
        class="card"
      >
        <div class="empty">
          <div class="empty-icon"><AppIcon name="alert" :size="24" /></div>
          <div class="empty-title">没有可用的策略组</div>
          <div class="empty-desc">内核未返回任何策略组，请检查订阅配置或稍后重试。</div>
          <button class="btn" type="button" @click="load">
            <AppIcon name="refresh" :size="14" />重新加载
          </button>
        </div>
      </div>

      <div v-else style="display: flex; flex-direction: column; gap: 10px">
        <!-- Unlock platform filter -->
        <div class="unlock-filter">
          <span class="unlock-filter-label">{{ t('proxies.unlockFilter') }}</span>
          <button
            v-for="p in unlockPlatforms"
            :key="p.key"
            class="chip"
            :class="{ on: activePlatform === p.key }"
            type="button"
            @click="activePlatform = p.key"
          >
            {{ p.label }}
          </button>
        </div>

        <div v-if="activePlatform && !hasVisibleNodes" class="card">
          <div class="empty">
            <div class="empty-icon"><AppIcon name="alert" :size="24" /></div>
            <div class="empty-title">{{ t('proxies.noGroups') }}</div>
            <div class="empty-desc">{{ t('proxies.noGroupsDesc') }}</div>
          </div>
        </div>

        <!-- Routing policy groups -->
        <template v-if="visibleRoutingGroups.length > 0">
          <div class="section-title">目标分流策略</div>
          <div
            v-for="group in visibleRoutingGroups"
            :key="group.name"
            class="group-card"
          >
            <div class="group-head" @click="toggleGroup(group.name)">
              <AppIcon
                name="chevron"
                :size="14"
                :style="{
                  transform: expanded.has(group.name) ? 'rotate(90deg)' : 'none',
                  transition: 'transform .18s',
                  color: 'var(--text-faint)',
                }"
              />
              <div style="min-width: 0">
                <div class="group-name truncate">{{ group.name }}</div>
                <div class="group-now truncate">
                  当前：{{ displayNow(group) }}
                </div>
              </div>
              <select
                v-if="group.name in groupModes"
                class="mode-select"
                :value="groupModes[group.name]"
                :disabled="switchingMode === group.name"
                title="切换节点组策略模式"
                @click.stop
                @change="changeGroupMode(group.name, $event)"
              >
                <option v-for="opt in MODE_OPTIONS" :key="opt.value" :value="opt.value">
                  {{ opt.label }}
                </option>
              </select>
              <span v-else class="badge">{{ modeLabel(group.type) }}</span>
              <span class="spacer" />
              <span class="hint">{{ group.all?.length ?? 0 }} 个成员</span>
              <button
                class="btn sm"
                type="button"
                :disabled="
                  (group.all?.length ?? 0) === 0 || testingGroups.has(group.name)
                "
                @click.stop="testGroup(group.name)"
              >
                <AppIcon
                  name="refresh"
                  :size="12"
                  :class="{ spin: testingGroups.has(group.name) }"
                />
                {{ testingGroups.has(group.name) ? '测速中…' : '全组测速' }}
              </button>
            </div>

            <div v-if="expanded.has(group.name)" class="node-grid">
              <div
                v-for="(nodeName, idx) in visibleMembers(group)"
                :key="nodeName"
                class="node"
                :class="{ on: group.now === nodeName, 'no-select': !isSelector(group) }"
                role="button"
                :title="
                  isSelector(group)
                    ? `将「${group.name}」切换到 ${displayMemberName(nodeName, idx)}`
                    : `${modeLabel(group.type)}策略不支持手动切换节点`
                "
                @click="isSelector(group) && select(group.name, nodeName)"
              >
                <span class="node-name">{{ displayMemberName(nodeName, idx) }}</span>
                <span v-if="visibleBadges(nodeName).length > 0" class="unlock-badges">
                  <span
                    v-for="b in visibleBadges(nodeName)"
                    :key="b.badge.platform"
                    class="unlock-badge"
                    :class="{ restricted: b.badge.status === 'restricted' }"
                    :style="badgeStyle(b.meta, b.badge)"
                    :title="badgeTitle(b.meta, b.badge)"
                    >{{ badgeText(b.meta, b.badge) }}</span
                  >
                </span>
                <span
                  v-if="testing.has(nodeName)"
                  class="delay none"
                  style="padding: 0 5px"
                  >··</span
                >
                <button
                  v-else
                  type="button"
                  class="delay-btn delay"
                  :class="latencyClass(delayOf(nodeName))"
                  :title="trendOf(nodeName) || '点击测试该节点延迟'"
                  :disabled="selecting === `${group.name}::${nodeName}`"
                  @click.stop="testNode(nodeName)"
                >
                  {{ delayText(delayOf(nodeName)) }}
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Outbound node groups -->
        <template v-if="visibleOutboundGroups.length > 0">
          <div class="section-title">出站节点组</div>
          <div
            v-for="group in visibleOutboundGroups"
            :key="group.name"
            class="group-card"
          >
            <div class="group-head" @click="toggleGroup(group.name)">
              <AppIcon
                name="chevron"
                :size="14"
                :style="{
                  transform: expanded.has(group.name) ? 'rotate(90deg)' : 'none',
                  transition: 'transform .18s',
                  color: 'var(--text-faint)',
                }"
              />
              <div style="min-width: 0">
                <div class="group-name truncate">{{ group.name }}</div>
                <div class="group-now truncate">
                  当前：{{ displayNow(group) }}
                </div>
              </div>
              <select
                v-if="group.name in groupModes"
                class="mode-select"
                :value="groupModes[group.name]"
                :disabled="switchingMode === group.name"
                title="切换节点组策略模式"
                @click.stop
                @change="changeGroupMode(group.name, $event)"
              >
                <option v-for="opt in MODE_OPTIONS" :key="opt.value" :value="opt.value">
                  {{ opt.label }}
                </option>
              </select>
              <span v-else class="badge">{{ modeLabel(group.type) }}</span>
              <span class="spacer" />
              <span class="hint">{{ group.all?.length ?? 0 }} 个节点</span>
              <button
                class="btn sm"
                type="button"
                :disabled="
                  (group.all?.length ?? 0) === 0 || testingGroups.has(group.name)
                "
                @click.stop="testGroup(group.name)"
              >
                <AppIcon
                  name="refresh"
                  :size="12"
                  :class="{ spin: testingGroups.has(group.name) }"
                />
                {{ testingGroups.has(group.name) ? '测速中…' : '全组测速' }}
              </button>
            </div>

            <div v-if="expanded.has(group.name)" class="node-grid">
              <div
                v-for="(nodeName, idx) in visibleMembers(group)"
                :key="nodeName"
                class="node"
                :class="{ on: group.now === nodeName, 'no-select': !isSelector(group) }"
                role="button"
                :title="
                  isSelector(group)
                    ? `将「${group.name}」切换到 ${displayMemberName(nodeName, idx)}`
                    : `${modeLabel(group.type)}策略不支持手动切换节点`
                "
                @click="isSelector(group) && select(group.name, nodeName)"
              >
                <span class="node-name">{{ displayMemberName(nodeName, idx) }}</span>
                <span v-if="visibleBadges(nodeName).length > 0" class="unlock-badges">
                  <span
                    v-for="b in visibleBadges(nodeName)"
                    :key="b.badge.platform"
                    class="unlock-badge"
                    :class="{ restricted: b.badge.status === 'restricted' }"
                    :style="badgeStyle(b.meta, b.badge)"
                    :title="badgeTitle(b.meta, b.badge)"
                    >{{ badgeText(b.meta, b.badge) }}</span
                  >
                </span>
                <span
                  v-if="testing.has(nodeName)"
                  class="delay none"
                  style="padding: 0 5px"
                  >··</span
                >
                <button
                  v-else
                  type="button"
                  class="delay-btn delay"
                  :class="latencyClass(delayOf(nodeName))"
                  :title="trendOf(nodeName) || '点击测试该节点延迟'"
                  :disabled="selecting === `${group.name}::${nodeName}`"
                  @click.stop="testNode(nodeName)"
                >
                  {{ delayText(delayOf(nodeName)) }}
                </button>
              </div>
            </div>
          </div>
        </template>

        <!-- Standalone nodes with no containing group -->
        <div v-if="filteredLooseNodes.length > 0" class="group-card">
          <div class="group-head" @click="toggleGroup('__loose__')">
            <AppIcon
              name="chevron"
              :size="14"
              :style="{
                transform: expanded.has('__loose__') ? 'rotate(90deg)' : 'none',
                transition: 'transform .18s',
                color: 'var(--text-faint)',
              }"
            />
            <div>
              <div class="group-name">独立节点</div>
              <div class="group-now">不属于任何策略组的直接出站</div>
            </div>
            <span class="spacer" />
            <span class="hint">{{ filteredLooseNodes.length }} 个节点</span>
          </div>
          <div v-if="expanded.has('__loose__')" class="node-grid">
            <div
              v-for="node in filteredLooseNodes"
              :key="node.name"
              class="node no-select"
              role="button"
              title="点击测试该节点延迟"
              @click="testNode(node.name, false)"
            >
              <span class="node-name">{{ node.name }}</span>
              <span v-if="visibleBadges(node.name).length > 0" class="unlock-badges">
                <span
                  v-for="b in visibleBadges(node.name)"
                  :key="b.badge.platform"
                  class="unlock-badge"
                  :class="{ restricted: b.badge.status === 'restricted' }"
                  :style="badgeStyle(b.meta, b.badge)"
                  :title="badgeTitle(b.meta, b.badge)"
                  >{{ badgeText(b.meta, b.badge) }}</span
                >
              </span>
              <span
                v-if="testing.has(node.name)"
                class="delay none"
                style="padding: 0 5px"
                >··</span
              >
              <button
                v-else
                type="button"
                class="delay-btn delay"
                :class="latencyClass(delayOf(node.name))"
                :title="trendOf(node.name) || '点击测试该节点延迟'"
                @click.stop="testNode(node.name)"
              >
                {{ delayText(delayOf(node.name)) }}
              </button>
            </div>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>

<style scoped>
.unlock-filter {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 6px;
}

.unlock-filter-label {
  font-size: 12px;
  font-weight: 600;
  color: var(--text-dim);
  margin-right: 2px;
}

.chip {
  display: inline-flex;
  align-items: center;
  padding: 3px 10px;
  border-radius: 99px;
  border: 1px solid var(--border);
  background: var(--surface);
  color: var(--text-dim);
  font-size: 12px;
  font-weight: 500;
  cursor: pointer;
  transition: all 0.14s var(--ease);
}

.chip:hover {
  border-color: var(--accent-border);
  color: var(--text);
}

.chip.on {
  background: var(--accent);
  border-color: var(--accent);
  color: #fff;
}

.unlock-badges {
  display: inline-flex;
  align-items: center;
  gap: 3px;
  flex-shrink: 0;
}

.unlock-badge {
  display: inline-flex;
  align-items: center;
  padding: 0 4px;
  border-radius: 4px;
  font-size: 9.5px;
  font-weight: 700;
  line-height: 15px;
  letter-spacing: 0.2px;
  border: 1px solid currentColor;
  white-space: nowrap;
}

.unlock-badge.restricted {
  color: var(--warn);
  opacity: 0.85;
}
</style>
