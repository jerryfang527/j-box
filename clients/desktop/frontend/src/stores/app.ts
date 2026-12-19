/**
 * Tiny reactive helpers shared across views. Deliberately dependency-free:
 * a handful of module-level refs act as the app-wide store.
 */

import { computed, ref } from 'vue'
import type { Preferences, ServerProfile, Status } from '@/api/types'
import * as api from '@/api/client'

// --- toast notifications ---

export interface Toast {
  id: number
  text: string
  kind: 'info' | 'ok' | 'err'
}

const toasts = ref<Toast[]>([])
let toastSeq = 0

export function pushToast(text: string, kind: Toast['kind'] = 'info'): void {
  const id = ++toastSeq
  toasts.value = [...toasts.value, { id, text, kind }]
  setTimeout(() => {
    toasts.value = toasts.value.filter((t) => t.id !== id)
  }, 4200)
}

export function useToasts() {
  return toasts
}

// --- global status / prefs / profiles ---

export const status = ref<Status>({
  state: 'disconnected',
  kernel: 'sing-box',
  proxyMode: 'sysproxy',
  pausedByWifi: false,
  currentSsid: '',
  activeProfileId: '',
  activeProfileName: '',
  pid: 0,
  configPath: '',
  lastError: '',
  mixedPort: 7890,
  controllerAddr: '127.0.0.1:19090',
  appVersion: '',
})

export const prefs = ref<Preferences>({
  activeProfileId: '',
  kernel: 'sing-box',
  proxyMode: 'sysproxy',
  mixedPort: 7890,
  controllerAddr: '127.0.0.1:19090',
  controllerSecret: '',
  autoStart: false,
  theme: 'system',
  language: 'zh-CN',
  pauseWifiSsids: [],
  directDnsMode: 'system',
  singBoxPath: '',
  mihomoPath: '',
  ipv6: false,
  allTraffic: false,
  directBypass: false,
  connectOnStartup: false,
  customRules: [],
  speedtestUrl: 'https://www.gstatic.com/generate_204',
  speedtestTimeoutMs: 5000,
  latencyLowMs: 200,
  latencyMedMs: 500,
  updateSource: 'auto',
  autoRefreshHours: 0,
  googleCnRewrite: false,
  appsMode: 'all',
  appsList: [],
  chainProxies: [],
})

export const profiles = ref<ServerProfile[]>([])

export const isConnected = computed(() => status.value.state === 'connected')
export const isPaused = computed(() => status.value.state === 'paused')

export const activeProfile = computed(
  () => profiles.value.find((p) => p.id === status.value.activeProfileId) ?? null,
)

/** Last sync timestamp of the active profile, ISO string or ''. */
export const lastSyncAt = computed(() => activeProfile.value?.lastSyncAt ?? '')

/** Refresh the status snapshot from the backend. */
export async function refreshStatus(): Promise<Status> {
  try {
    const s = await api.getStatus()
    status.value = s
    return s
  } catch (err) {
    // A failed status poll should not spam toasts; surface it in the banner.
    return status.value
  }
}

/** Refresh the preferences from the backend. */
export async function refreshPrefs(): Promise<void> {
  try {
    prefs.value = await api.getPrefs()
  } catch {
    /* keep the last known preferences */
  }
}

/** Refresh the paired-profile list from the backend. */
export async function refreshProfiles(): Promise<void> {
  try {
    profiles.value = await api.listProfiles()
  } catch {
    /* keep the last known list */
  }
}
