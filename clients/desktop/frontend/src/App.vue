<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import HomeView from '@/views/HomeView.vue'
import ProxiesView from '@/views/ProxiesView.vue'
import ConnectionsView from '@/views/ConnectionsView.vue'
import DNSView from '@/views/DNSView.vue'
import SettingsView from '@/views/SettingsView.vue'
import { isConnected, isPaused, prefs, pushToast, refreshPrefs, refreshStatus, status, useToasts } from '@/stores/app'
import { getPrefs, quitApp, updatePrefs } from '@/api/client'
import type { Preferences } from '@/api/types'

type ViewId = 'home' | 'proxies' | 'connections' | 'dns' | 'settings'

const views: { id: ViewId; label: string; icon: string }[] = [
  { id: 'home', label: '首页', icon: 'home' },
  { id: 'proxies', label: '代理 · 策略', icon: 'proxy' },
  { id: 'connections', label: '连接 · 路由', icon: 'connection' },
  { id: 'dns', label: 'DNS', icon: 'globe' },
  { id: 'settings', label: '设置', icon: 'settings' },
]

const current = ref<ViewId>('home')
const toasts = useToasts()

const kernelLabel = computed(() => (status.value.kernel === 'mihomo' ? 'Mihomo' : 'Sing-Box'))

const stateLabel = computed(() => {
  if (isPaused.value) return '已暂停'
  if (isConnected.value) return '运行中'
  return '未连接'
})

const stateDotClass = computed(() => {
  if (isPaused.value) return 'dot warn'
  if (isConnected.value) return 'dot on pulse'
  return 'dot'
})

function go(view: ViewId): void {
  current.value = view
}

function onNavigate(view: string): void {
  if (views.some((v) => v.id === view)) go(view as ViewId)
}

/** Cycle the theme: system -> dark -> light -> system. */
async function cycleTheme(): Promise<void> {
  const order: Preferences['theme'][] = ['system', 'dark', 'light']
  const stored = (localStorage.getItem('jbox.theme') || 'system') as Preferences['theme']
  const next = order[(order.indexOf(stored) + 1) % order.length]

  localStorage.setItem('jbox.theme', next)
  document.documentElement.dataset.theme =
    next === 'system'
      ? window.matchMedia('(prefers-color-scheme: dark)').matches
        ? 'dark'
        : 'light'
      : next

  pushToast(`主题：${next === 'system' ? '跟随系统' : next === 'dark' ? '深色' : '浅色'}`, 'info')

  // Persist the choice so it survives a restart.
  try {
    const current = await getPrefs()
    const saved = await updatePrefs({ ...current, theme: next })
    prefs.value = saved
  } catch {
    // The local choice still applies for this session.
  }
}

let statusTimer: number | undefined

// --- quit / minimise-to-tray ---

const showQuitModal = ref(false)
const quitting = ref(false)

function openQuitModal(): void {
  showQuitModal.value = true
}

function closeQuitModal(): void {
  if (quitting.value) return
  showQuitModal.value = false
}

/**
 * Minimise to the notification area: closing the Edge --app window leaves
 * the daemon running in the tray, so the proxy keeps working.
 */
function minimiseToTray(): void {
  showQuitModal.value = false
  window.close()
}

/** Full shutdown: the backend clears the system proxy and exits. */
async function quitAndClear(): Promise<void> {
  if (quitting.value) return
  quitting.value = true
  try {
    await quitApp()
  } catch {
    // The app may already be gone; closing the window is still correct.
  }
  showQuitModal.value = false
  window.close()
}

onMounted(async () => {
  await Promise.all([refreshStatus(), refreshPrefs()])
  statusTimer = window.setInterval(refreshStatus, 5000)
})

onBeforeUnmount(() => {
  if (statusTimer !== undefined) window.clearInterval(statusTimer)
})
</script>

<template>
  <div class="app-shell">
    <!-- ============ sidebar ============ -->
    <aside class="sidebar">
      <div class="brand">
        <div class="brand-mark">J</div>
        <div>
          <div class="brand-name">J-Box</div>
          <div class="brand-sub">Desktop Client</div>
        </div>
      </div>

      <nav class="nav">
        <button
          v-for="view in views"
          :key="view.id"
          class="nav-item"
          :class="{ active: current === view.id }"
          type="button"
          @click="go(view.id)"
        >
          <AppIcon :name="view.icon" :size="17" />
          <span>{{ view.label }}</span>
        </button>
      </nav>

      <div class="sidebar-foot">
        <div class="kernel-pill">
          <AppIcon name="terminal" :size="13" />
          <span>内核</span>
          <b class="spacer">{{ kernelLabel }}</b>
        </div>
        <div class="status-pill">
          <span :class="stateDotClass" />
          <span class="spacer">{{ stateLabel }}</span>
          <button
            class="btn icon ghost"
            type="button"
            title="切换主题"
            style="width: 22px; height: 22px; padding: 0"
            @click="cycleTheme"
          >
            <AppIcon name="globe" :size="13" />
          </button>
        </div>
        <button class="btn quit-btn" type="button" @click="openQuitModal">
          <AppIcon name="power" :size="13" />
          <span>隐藏 / 退出</span>
        </button>
      </div>
    </aside>

    <!-- ============ content ============ -->
    <main class="main">
      <HomeView v-if="current === 'home'" @navigate="onNavigate" />
      <ProxiesView v-else-if="current === 'proxies'" @navigate="onNavigate" />
      <ConnectionsView v-else-if="current === 'connections'" @navigate="onNavigate" />
      <DNSView v-else-if="current === 'dns'" @navigate="onNavigate" />
      <SettingsView v-else @navigate="onNavigate" />
    </main>

    <!-- ============ quit confirmation modal ============ -->
    <Teleport to="body">
      <div v-if="showQuitModal" class="modal-mask" @click.self="closeQuitModal">
        <div class="modal-card" role="dialog" aria-modal="true">
          <div class="modal-icon">
            <AppIcon name="power" :size="20" />
          </div>
          <h3 class="modal-title">退出 J-Box</h3>
          <p class="modal-desc">
            选择最小化到右下角系统托盘（后台继续代理，任务栏不留窗口），或彻底退出并清除全部系统代理设置。
          </p>
          <div class="modal-actions">
            <button
              class="btn primary modal-btn"
              type="button"
              :disabled="quitting"
              @click="minimiseToTray"
            >
              最小化到系统托盘
            </button>
            <button
              class="btn danger modal-btn"
              type="button"
              :disabled="quitting"
              @click="quitAndClear"
            >
              彻底退出并清除代理
            </button>
            <button
              class="btn ghost modal-btn"
              type="button"
              :disabled="quitting"
              @click="closeQuitModal"
            >
              取消
            </button>
          </div>
        </div>
      </div>
    </Teleport>

    <!-- ============ toasts ============ -->
    <div class="toast-wrap">
      <div
        v-for="toast in toasts"
        :key="toast.id"
        class="toast"
        :class="{ err: toast.kind === 'err', ok: toast.kind === 'ok' }"
      >
        {{ toast.text }}
      </div>
    </div>
  </div>
</template>
