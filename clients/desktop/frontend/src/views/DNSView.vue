<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import AppIcon from '@/components/AppIcon.vue'
import { getDNS, updateDNS } from '@/api/client'
import type { DNSSettings, DirectDnsMode } from '@/api/types'
import { isConnected, pushToast, refreshStatus, status } from '@/stores/app'
import { t } from '@/i18n'

const loading = ref(false)
const saving = ref(false)
const saved = ref<DNSSettings | null>(null)

const MODE_OPTIONS = computed<{ value: DirectDnsMode; label: string }[]>(() => [
  { value: 'system', label: t('dns.modeSystem') },
  { value: 'router', label: t('dns.modeRouter') },
  { value: 'custom', label: t('dns.modeCustom') },
])

const form = reactive({
  directDnsMode: 'system' as DirectDnsMode,
  directDns: '',
  proxyDns: '',
  fakeIp: false,
})

const kernelLabel = computed(() => (status.value.kernel === 'mihomo' ? 'Mihomo' : 'Sing-Box'))

const effectiveDirectDns = computed(() => {
  const s = saved.value
  if (!s) return '—'
  if (s.directDnsMode === 'custom') return s.directDns || '未配置'
  if (s.directDnsMode === 'system') return 'system'
  return s.routerDirectDns || '未配置'
})

const effectiveProxyDns = computed(
  () => saved.value?.proxyDns || saved.value?.routerProxyDns || '未配置',
)

const proxyServerDns = computed(() =>
  saved.value?.proxyServerNameservers.length
    ? saved.value.proxyServerNameservers.join(' / ')
    : '—',
)

const defaultDns = computed(() =>
  saved.value?.defaultNameservers.length ? saved.value.defaultNameservers.join(' / ') : '—',
)

async function load(): Promise<void> {
  loading.value = true
  try {
    const s = await getDNS()
    saved.value = s
    form.directDnsMode = (
      s.directDnsMode === 'router' || s.directDnsMode === 'custom' ? s.directDnsMode : 'system'
    ) as DirectDnsMode
    form.directDns = s.directDns
    form.proxyDns = s.proxyDns
    form.fakeIp = s.fakeIp
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '读取 DNS 设置失败', 'err')
  } finally {
    loading.value = false
  }
}

async function save(): Promise<void> {
  if (form.directDnsMode === 'custom' && !form.directDns.trim()) {
    pushToast('自定义直连 DNS 不能为空', 'err')
    return
  }
  saving.value = true
  try {
    const s = await updateDNS({
      directDnsMode: form.directDnsMode,
      directDns: form.directDnsMode === 'custom' ? form.directDns.trim() : '', 
      proxyDns: form.proxyDns.trim(),
      fakeIp: form.fakeIp,
    })
    saved.value = s
    form.directDns = s.directDns
    pushToast(
      isConnected.value ? 'DNS 设置已保存并热重载内核生效' : 'DNS 设置已保存，连接后生效',
      'ok',
    )
  } catch (err) {
    pushToast(err instanceof Error ? err.message : '保存 DNS 设置失败', 'err')
  } finally {
    saving.value = false
  }
}

onMounted(async () => {
  await refreshStatus()
  await load()
})
</script>

<template>
  <div>
    <div class="page-head">
      <h1 class="page-title">{{ t('dns.title') }}</h1>
      <p class="page-desc">{{ t('dns.desc') }}</p>
    </div>

    <!-- Status card -->
    <div class="card">
      <div v-if="loading" class="banner">
        <AppIcon name="refresh" :size="15" class="spin" />{{ t('dns.loading') }}
      </div>
      <template v-else-if="saved">
        <div class="dns-status-grid">
          <div class="dns-stat">
            <div class="dns-stat-label">{{ t('dns.engineStatus') }}</div>
            <div class="dns-stat-value">
              <span class="badge">{{ saved.enabled ? t('dns.enabled') : t('dns.disabled') }}</span>
              <span class="hint">{{ kernelLabel }}</span>
            </div>
          </div>
          <div class="dns-stat">
            <div class="dns-stat-label">FakeIP</div>
            <div class="dns-stat-value">
              <span class="badge" :class="{ ok: saved.fakeIp }">
                {{ saved.fakeIp ? t('dns.fakeIpOn') : t('dns.fakeIpOff') }}
              </span>
            </div>
          </div>
          <div class="dns-stat">
            <div class="dns-stat-label">{{ t('dns.effectiveDirect') }}</div>
            <div class="dns-stat-value truncate">{{ effectiveDirectDns }}</div>
            <div class="hint">{{ t('dns.bootstrap') }}{{ defaultDns }}</div>
          </div>
          <div class="dns-stat">
            <div class="dns-stat-label">{{ t('dns.effectiveProxy') }}</div>
            <div class="dns-stat-value truncate">{{ effectiveProxyDns }}</div>
          </div>
          <div class="dns-stat">
            <div class="dns-stat-label">{{ t('dns.nodeResolve') }}</div>
            <div class="dns-stat-value truncate">{{ proxyServerDns }}</div>
          </div>
          <div v-if="saved.routerDirectDns || saved.routerProxyDns" class="dns-stat">
            <div class="dns-stat-label">{{ t('dns.routerConfig') }}</div>
            <div class="hint truncate">{{ t('dns.direct') }} {{ saved.routerDirectDns || t('dns.unconfigured') }} · {{ t('dns.proxy') }} {{ saved.routerProxyDns || t('dns.unconfigured') }}</div>
          </div>
        </div>
      </template>
      <div v-else class="empty">
        <div class="empty-icon"><AppIcon name="globe" :size="24" /></div>
        <div class="empty-desc">{{ t('dns.readFailed') }}</div>
        <button class="btn" type="button" @click="load">
          <AppIcon name="refresh" :size="14" />{{ t('dns.retry') }}
        </button>
      </div>
    </div>

    <!-- Config card -->
    <div class="card">
      <div class="card-title">{{ t('dns.overrideConfig') }}</div>
      <p class="hint" style="margin-bottom: 12px">
        {{ t('dns.overrideHint') }}
      </p>

      <div class="dns-form">
        <label class="field">
          <span>{{ t('dns.directMode') }}</span>
          <select v-model="form.directDnsMode" class="dns-select">
            <option v-for="opt in MODE_OPTIONS" :key="opt.value" :value="opt.value">
              {{ opt.label }}
            </option>
          </select>
        </label>

        <label v-if="form.directDnsMode === 'custom'" class="field">
          <span>{{ t('dns.customDirect') }}</span>
          <input
            v-model="form.directDns"
            type="text"
            placeholder="223.5.5.5 或 https://dns.alidns.com/dns-query"
          />
        </label>

        <label class="field">
          <span>{{ t('dns.proxyDns') }}</span>
          <input
            v-model="form.proxyDns"
            type="text"
            :placeholder="saved?.routerProxyDns || 'https://dns.google/dns-query'"
          />
          <span class="hint">{{ t('dns.proxyDnsHint') }}{{ saved?.routerProxyDns ? `（${saved.routerProxyDns}）` : '' }}</span>
        </label>

        <label class="dns-switch-row">
          <span class="dns-switch" :class="{ on: form.fakeIp }" @click.prevent="form.fakeIp = !form.fakeIp">
            <span class="dns-switch-knob" />
          </span>
          <span>
            <span>{{ t('dns.enableFakeIp') }}</span>
            <span class="hint" style="display: block">{{ t('dns.fakeIpDesc') }}</span>
          </span>
        </label>

        <div>
          <button class="btn primary" type="button" :disabled="saving" @click="save">
            <AppIcon name="check" :size="14" />
            {{ saving ? t('dns.saving') : t('dns.save') }}
          </button>
          <span v-if="isConnected" class="hint" style="margin-left: 10px">{{ t('dns.connectedHint') }}</span>
        </div>
      </div>
    </div>
  </div>
</template>

<style scoped>
.dns-status-grid {
  display: grid;
  grid-template-columns: repeat(auto-fill, minmax(220px, 1fr));
  gap: 14px;
}

.dns-stat-label {
  font-size: 11.5px;
  color: var(--text-faint);
  margin-bottom: 5px;
}

.dns-stat-value {
  font-size: 13px;
  font-weight: 600;
  font-family: var(--mono, ui-monospace, monospace);
  word-break: break-all;
}

.dns-stat .hint {
  margin-top: 4px;
  word-break: break-all;
}

.badge.ok {
  background: var(--accent-soft);
  color: var(--accent-text);
}

.dns-form {
  display: flex;
  flex-direction: column;
  gap: 14px;
  max-width: 520px;
}

.dns-select {
  width: auto;
}

.dns-switch-row {
  display: flex;
  align-items: flex-start;
  gap: 10px;
  cursor: pointer;
  font-size: 12.5px;
}

.dns-switch {
  flex: 0 0 auto;
  width: 34px;
  height: 19px;
  margin-top: 1px;
  border-radius: 99px;
  background: var(--surface-hover);
  border: 1px solid var(--border);
  position: relative;
  transition: background 0.16s, border-color 0.16s;
}

.dns-switch.on {
  background: var(--accent);
  border-color: var(--accent);
}

.dns-switch-knob {
  position: absolute;
  top: 1px;
  left: 1px;
  width: 15px;
  height: 15px;
  border-radius: 50%;
  background: var(--surface-solid);
  transition: transform 0.16s;
}

.dns-switch.on .dns-switch-knob {
  transform: translateX(15px);
}
</style>
