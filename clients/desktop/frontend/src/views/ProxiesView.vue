<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import * as api from '@/api/client'
import type { ProxyInfo } from '@/api/types'
import { isConnected, pushToast, refreshStatus } from '@/stores/app'
import { delayClass, delayText } from '@/utils/format'

const proxies = ref<Record<string, ProxyInfo>>({})
const loading = ref(false)
const expanded = ref<Set<string>>(new Set())
/** Latest measured delay per proxy name, overriding the history snapshot. */
const delays = ref<Record<string, number>>({})
const testing = ref<Set<string>>(new Set())
const selecting = ref<string>('')

const DEFAULT_TEST_URL = 'http://www.gstatic.com/generate_204'
const TEST_TIMEOUT = 5000

defineEmits<{ navigate: [view: string] }>()

/** Group types that can contain other proxies. */
const GROUP_TYPES = new Set([
  'Selector',
  'URLTest',
  'Fallback',
  'LoadBalance',
  'Relay',
  'Compatible',
])

function isGroup(p: ProxyInfo): boolean {
  if (GROUP_TYPES.has(p.type)) return true
  return Array.isArray(p.all) && p.all.length > 0
}

/** Groups sorted first, then plain proxies, both alphabetically. */
const groups = computed(() => {
  const list = Object.values(proxies.value)
  return list
    .filter(isGroup)
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN'))
})

/** Plain proxy nodes, shown as their own group card. */
const looseNodes = computed(() =>
  Object.values(proxies.value)
    .filter((p) => !isGroup(p))
    .sort((a, b) => a.name.localeCompare(b.name, 'zh-CN')),
)

/** The current delay for a node: a fresh measurement wins over history. */
function delayOf(name: string): number {
  if (name in delays.value) return delays.value[name]
  const node = proxies.value[name]
  const history = node?.history
  if (history && history.length > 0) return history[history.length - 1].delay
  return 0
}

function toggleGroup(name: string): void {
  const next = new Set(expanded.value)
  if (next.has(name)) next.delete(name)
  else next.add(name)
  expanded.value = next
}

/** Test one node's latency. */
async function testNode(name: string): Promise<void> {
  testing.value = new Set(testing.value).add(name)
  try {
    const res = await api.testDelay(name, DEFAULT_TEST_URL, TEST_TIMEOUT)
    delays.value = { ...delays.value, [name]: res.delay }
  } catch (err) {
    delays.value = { ...delays.value, [name]: 0 }
    pushToast(`${name}: ${err instanceof Error ? err.message : '测速失败'}`, 'err')
  } finally {
    const next = new Set(testing.value)
    next.delete(name)
    testing.value = next
  }
}

/** Test every node of a group concurrently. */
async function testGroup(group: string): Promise<void> {
  const members = proxies.value[group]?.all ?? []
  if (members.length === 0) return
  pushToast(`正在测速 ${members.length} 个节点…`, 'info')
  await Promise.all(members.map((m) => testNode(m)))
}

/** Switch the group's selected outbound. */
async function select(group: string, name: string): Promise<void> {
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
    // Auto-expand the first group so the page is never a blank wall.
    if (expanded.value.size === 0) {
      const first = Object.values(res.proxies).find(isGroup)
      if (first) expanded.value = new Set([first.name])
    }
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '获取策略组失败', 'err')
  } finally {
    loading.value = false
  }
}

onMounted(async () => {
  await refreshStatus()
  if (isConnected.value) await load()
})

onBeforeUnmount(() => {
  /* nothing to tear down: no long-lived timers here */
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">代理 · 策略</h1>
      <p class="page-desc">查看策略组、切换出站节点并测试延迟</p>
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

      <div v-else-if="groups.length === 0 && looseNodes.length === 0" class="card">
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
        <div v-for="group in groups" :key="group.name" class="group-card">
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
                当前：{{ group.now || '未选择' }}
              </div>
            </div>
            <span class="badge">{{ group.type }}</span>
            <span class="spacer" />
            <span class="hint">{{ group.all?.length ?? 0 }} 个节点</span>
            <button
              class="btn sm"
              type="button"
              :disabled="(group.all?.length ?? 0) === 0"
              @click.stop="testGroup(group.name)"
            >
              <AppIcon name="bolt" :size="12" />全组测速
            </button>
          </div>

          <div v-if="expanded.has(group.name)" class="node-grid">
            <button
              v-for="nodeName in group.all ?? []"
              :key="nodeName"
              class="node"
              :class="{ on: group.now === nodeName }"
              type="button"
              :disabled="selecting === `${group.name}::${nodeName}`"
              @click="select(group.name, nodeName)"
            >
              <span class="node-name">{{ nodeName }}</span>
              <span
                v-if="testing.has(nodeName)"
                class="delay none"
                style="padding: 0 5px"
                >··</span
              >
              <span v-else class="delay" :class="delayClass(delayOf(nodeName))">
                {{ delayText(delayOf(nodeName)) }}
              </span>
            </button>
          </div>
        </div>

        <!-- Standalone nodes with no containing group -->
        <div v-if="looseNodes.length > 0" class="group-card">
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
            <span class="hint">{{ looseNodes.length }} 个节点</span>
          </div>
          <div v-if="expanded.has('__loose__')" class="node-grid">
            <button
              v-for="node in looseNodes"
              :key="node.name"
              class="node"
              type="button"
              @click="testNode(node.name)"
            >
              <span class="node-name">{{ node.name }}</span>
              <span class="delay" :class="delayClass(delayOf(node.name))">
                {{ delayText(delayOf(node.name)) }}
              </span>
            </button>
          </div>
        </div>
      </div>
    </template>
  </div>
</template>
