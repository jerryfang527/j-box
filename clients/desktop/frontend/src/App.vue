<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import HomeView from '@/views/HomeView.vue'
import ProxiesView from '@/views/ProxiesView.vue'
import ConnectionsView from '@/views/ConnectionsView.vue'
import DNSView from '@/views/DNSView.vue'
import SettingsView from '@/views/SettingsView.vue'
import { prefs, pushToast, refreshPrefs, refreshStatus, status, useToasts } from '@/stores/app'
import { quitApp, switchKernel } from '@/api/client'
import { setLocale, t } from '@/i18n'

type ViewId = 'home' | 'proxies' | 'connections' | 'dns' | 'settings'

const bottomTabs = computed<{ id: Exclude<ViewId, 'dns'>; label: string; icon: string }[]>(() => [
  { id: 'home', label: t('nav.home'), icon: 'home' },
  { id: 'proxies', label: t('nav.proxies'), icon: 'proxy' },
  { id: 'connections', label: t('nav.connections'), icon: 'activity' },
  { id: 'settings', label: t('nav.settings'), icon: 'settings' },
])

watch(
  () => prefs.value.language,
  (lang) => setLocale(lang),
  { immediate: true },
)

const current = ref<ViewId>('home')
const toasts = useToasts()
const switchingKernel = ref(false)

const versionTag = computed(() =>
  status.value.appVersion ? `v${status.value.appVersion}` : '',
)

const pageTitle = computed(() => {
  switch (current.value) {
    case 'proxies':
      return t('nav.proxies')
    case 'connections':
      return t('nav.connections')
    case 'dns':
      return t('nav.dns')
    case 'settings':
      return t('nav.settings')
    default:
      return 'J-Box'
  }
})

function go(view: ViewId): void {
  current.value = view
}

function onNavigate(view: string): void {
  if (view === 'home' || view === 'proxies' || view === 'connections' || view === 'dns' || view === 'settings') {
    go(view)
  }
}

async function onQuickKernel(kernel: 'sing-box' | 'mihomo'): Promise<void> {
  if (switchingKernel.value || status.value.kernel === kernel) return
  const prev = status.value.kernel
  status.value = { ...status.value, kernel }
  switchingKernel.value = true
  try {
    status.value = await switchKernel(kernel)
    pushToast(t('app.kernelSwitched', { name: kernel === 'mihomo' ? 'Mihomo' : 'Sing-Box' }), 'ok')
  } catch (err) {
    status.value = { ...status.value, kernel: prev }
    pushToast(err instanceof Error ? err.message : t('app.kernelSwitchFailed'), 'err')
  } finally {
    switchingKernel.value = false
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

function minimiseToTray(): void {
  showQuitModal.value = false
  window.close()
}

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
    <!-- ============ Open-Box style top bar ============ -->
    <header class="ob-topbar">
      <div class="ob-topbar-left">
        <template v-if="current === 'home'">
          <div class="brand-mark">J</div>
          <span class="ob-topbar-title">J-Box</span>
        </template>
        <template v-else-if="current === 'dns'">
          <button
            class="ob-topbar-btn"
            type="button"
            :title="t('nav.backToSettings')"
            @click="go('settings')"
          >
            <AppIcon name="arrowLeft" :size="15" />
          </button>
          <span class="ob-topbar-title">{{ pageTitle }}</span>
        </template>
        <template v-else>
          <span class="ob-topbar-title">{{ pageTitle }}</span>
        </template>
      </div>

      <div class="ob-topbar-right">
        <div v-if="current === 'home'" class="ob-kernel-switch" role="group" :aria-label="t('nav.kernelSwitch')">
          <button
            type="button"
            :class="{ active: status.kernel !== 'mihomo' }"
            :disabled="switchingKernel"
            @click="onQuickKernel('sing-box')"
          >
            Sing-Box
          </button>
          <button
            type="button"
            :class="{ active: status.kernel === 'mihomo' }"
            :disabled="switchingKernel"
            @click="onQuickKernel('mihomo')"
          >
            Mihomo
          </button>
        </div>
        <span v-else-if="versionTag" class="ob-topbar-version">{{ versionTag }}</span>

        <button
          class="ob-topbar-btn"
          type="button"
          :title="t('nav.hideQuit')"
          @click="openQuitModal"
        >
          <AppIcon name="power" :size="14" />
        </button>
      </div>
    </header>

    <!-- ============ main content ============ -->
    <main class="main">
      <HomeView v-if="current === 'home'" @navigate="onNavigate" />
      <div v-else-if="current === 'proxies'" class="ob-page-wide">
        <ProxiesView @navigate="onNavigate" />
      </div>
      <div v-else-if="current === 'connections'" class="ob-page-wide">
        <ConnectionsView @navigate="onNavigate" />
      </div>
      <div v-else-if="current === 'dns'" class="ob-page-readable">
        <DNSView @navigate="onNavigate" />
      </div>
      <div v-else class="ob-page-readable">
        <SettingsView @navigate="onNavigate" @quit="openQuitModal" />
      </div>
    </main>

    <!-- ============ floating bottom pill navigation ============ -->
    <div class="ob-bottom-nav-wrap">
      <nav class="ob-bottom-nav" :aria-label="t('nav.mainNav')">
        <button
          v-for="tab in bottomTabs"
          :key="tab.id"
          class="ob-nav-tab"
          :class="{ active: current === tab.id || (tab.id === 'settings' && current === 'dns') }"
          type="button"
          @click="go(tab.id)"
        >
          <AppIcon :name="tab.icon" :size="18" />
          <span>{{ tab.label }}</span>
        </button>
      </nav>
    </div>

    <!-- ============ quit confirmation modal ============ -->
    <Teleport to="body">
      <div v-if="showQuitModal" class="modal-mask" @click.self="closeQuitModal">
        <div class="modal-card" role="dialog" aria-modal="true">
          <div class="modal-icon">
            <AppIcon name="power" :size="20" />
          </div>
          <h3 class="modal-title">{{ t('app.quitTitle') }}</h3>
          <p class="modal-desc">
            {{ t('app.quitDesc') }}
          </p>
          <div class="modal-actions">
            <button
              class="btn primary modal-btn"
              type="button"
              :disabled="quitting"
              @click="minimiseToTray"
            >
              {{ t('app.minimizeToTray') }}
            </button>
            <button
              class="btn danger modal-btn"
              type="button"
              :disabled="quitting"
              @click="quitAndClear"
            >
              {{ t('app.quitAndClear') }}
            </button>
            <button
              class="btn ghost modal-btn"
              type="button"
              :disabled="quitting"
              @click="closeQuitModal"
            >
              {{ t('app.cancel') }}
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
