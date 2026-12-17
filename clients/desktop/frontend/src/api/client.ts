/**
 * Typed REST client for the J-Box desktop daemon.
 *
 * Every call goes to a relative `/api/...` path so the same code works
 * against the Vite dev proxy (http://127.0.0.1:17779) and against the
 * Go backend serving the embedded SPA.
 */

import type {
  Connection,
  ConnectionsResponse,
  DelayResult,
  DNSSettings,
  DirectDnsMode,
  Preferences,
  ProxiesResponse,
  ProxyInfo,
  ServerProfile,
  Status,
  TrafficSample,
  UpdateCheckResult,
} from './types'

const BASE = '/api'

/** Error thrown for any non-2xx backend response. */
export class ApiError extends Error {
  readonly status: number

  constructor(message: string, status: number) {
    super(message)
    this.name = 'ApiError'
    this.status = status
  }
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  let res: Response
  try {
    res = await fetch(BASE + path, {
      ...init,
      headers: {
        ...(init?.body ? { 'Content-Type': 'application/json' } : {}),
        ...(init?.headers ?? {}),
      },
    })
  } catch (err) {
    throw new ApiError(
      err instanceof Error ? `网络请求失败: ${err.message}` : '网络请求失败',
      0,
    )
  }

  if (res.status === 204 || res.status === 205) {
    return undefined as T
  }

  const text = await res.text()
  let payload: unknown = undefined
  if (text) {
    try {
      payload = JSON.parse(text)
    } catch {
      payload = undefined
    }
  }

  if (!res.ok) {
    const message =
      (payload && typeof payload === 'object' && 'error' in payload
        ? String((payload as { error: unknown }).error)
        : '') || `请求失败 (HTTP ${res.status})`
    throw new ApiError(message, res.status)
  }

  return payload as T
}

function get<T>(path: string): Promise<T> {
  return request<T>(path)
}

function post<T>(path: string, body?: unknown): Promise<T> {
  return request<T>(path, { method: 'POST', body: body === undefined ? undefined : JSON.stringify(body) })
}

function put<T>(path: string, body?: unknown): Promise<T> {
  return request<T>(path, { method: 'PUT', body: body === undefined ? undefined : JSON.stringify(body) })
}

function del<T>(path: string): Promise<T> {
  return request<T>(path, { method: 'DELETE' })
}

/** Coerce a value into a plain record, tolerating wrapped payloads. */
function asRecord(value: unknown): Record<string, unknown> {
  if (value && typeof value === 'object' && !Array.isArray(value)) {
    return value as Record<string, unknown>
  }
  return {}
}

/** Read the first present key from a record, trying several aliases. */
function pick(source: Record<string, unknown>, keys: string[], fallback: unknown = ''): unknown {
  for (const key of keys) {
    if (source[key] !== undefined && source[key] !== null) return source[key]
  }
  return fallback
}

function asString(value: unknown, fallback = ''): string {
  if (typeof value === 'string') return value
  if (typeof value === 'number' || typeof value === 'boolean') return String(value)
  return fallback
}

function asNumber(value: unknown, fallback = 0): number {
  const n = typeof value === 'string' ? Number(value) : value
  return typeof n === 'number' && Number.isFinite(n) ? n : fallback
}

function asBool(value: unknown, fallback = false): boolean {
  if (typeof value === 'boolean') return value
  if (typeof value === 'string') {
    if (value === 'true' || value === '1') return true
    if (value === 'false' || value === '0') return false
  }
  return fallback
}

function asStringArray(value: unknown): string[] {
  if (Array.isArray(value)) {
    return value.map((v) => asString(v)).filter((v) => v !== '')
  }
  if (typeof value === 'string' && value.trim() !== '') {
    return value
      .split(/[,;\s]+/)
      .map((s) => s.trim())
      .filter(Boolean)
  }
  return []
}

// --- status & connection control ---

/** Normalise a raw status payload into a fully populated Snapshot. */
export function normalizeStatus(raw: unknown): Status {
  const outer = asRecord(raw)
  const s = 'status' in outer && typeof outer.status === 'object' && outer.status !== null
    ? asRecord(outer.status)
    : outer
  const state = asString(pick(s, ['state']), 'disconnected')
  return {
    state: (state === 'connected' || state === 'paused' ? state : 'disconnected') as Status['state'],
    kernel: (asString(pick(s, ['kernel']), 'sing-box') === 'mihomo' ? 'mihomo' : 'sing-box') as Status['kernel'],
    proxyMode: (asString(pick(s, ['proxyMode', 'mode']), 'sysproxy') === 'tun' ? 'tun' : 'sysproxy') as Status['proxyMode'],
    pausedByWifi: asBool(pick(s, ['pausedByWifi'], false)),
    currentSsid: asString(pick(s, ['currentSsid', 'currentSSID'])),
    activeProfileId: asString(pick(s, ['activeProfileId', 'activeProfileID'])),
    activeProfileName: asString(pick(s, ['activeProfileName'])),
    pid: asNumber(pick(s, ['pid']), 0),
    configPath: asString(pick(s, ['configPath'])),
    lastError: asString(pick(s, ['lastError', 'error'])),
    mixedPort: asNumber(pick(s, ['mixedPort', 'port']), 7890),
    controllerAddr: asString(pick(s, ['controllerAddr'])),
    appVersion: asString(pick(outer, ['appVersion']) || pick(s, ['appVersion'])),
  }
}

export function getStatus(): Promise<Status> {
  return get<unknown>('/status').then(normalizeStatus)
}

export function connect(): Promise<Status> {
  return post<unknown>('/connect').then(normalizeStatus)
}

export function disconnect(): Promise<Status> {
  return post<unknown>('/disconnect').then(normalizeStatus)
}

export function switchKernel(kernel: string): Promise<Status> {
  return post<unknown>('/switch-kernel', { kernel }).then(normalizeStatus)
}

export function switchMode(mode: string): Promise<Status> {
  return post<unknown>('/switch-mode', { mode }).then(normalizeStatus)
}

/**
 * Ask the desktop app to shut down completely: the system proxy settings
 * are cleared and the tray icon disappears.
 */
export function quitApp(): Promise<void> {
  return post<unknown>('/quit').then(() => undefined)
}

export function checkUpdate(): Promise<UpdateCheckResult> {
  return get<UpdateCheckResult>('/update/check')
}

export function installUpdate(): Promise<{ ok: boolean; version: string }> {
  return post<{ ok: boolean; version: string }>('/update/install')
}

// --- server profiles ---

function normalizeProfile(raw: unknown): ServerProfile {
  const outer = asRecord(raw)
  const p = 'profile' in outer && typeof outer.profile === 'object' && outer.profile !== null
    ? asRecord(outer.profile)
    : outer
  const serverUrl = asString(pick(p, ['serverUrl', 'serverURL', 'url']))
  return {
    id: asString(pick(p, ['id', 'deviceId', 'deviceID'])),
    name: asString(pick(p, ['name', 'routerName'])),
    serverUrl,
    deviceId: asString(pick(p, ['deviceId', 'deviceID'])),
    deviceName: asString(pick(p, ['deviceName'])),
    routerId: asString(pick(p, ['routerId', 'routerID'])),
    routerName: asString(pick(p, ['routerName'])),
    token: asString(pick(p, ['token'])),
    lastSyncAt: asString(pick(p, ['lastSyncAt', 'lastSyncTime'])),
    syncError: asString(pick(p, ['syncError'])),
    offline: asBool(pick(p, ['offline']), serverUrl === ''),
  }
}

export async function listProfiles(): Promise<ServerProfile[]> {
  const raw = await get<unknown>('/profiles')
  const list = Array.isArray(raw)
    ? raw
    : Array.isArray(asRecord(raw).profiles)
      ? (asRecord(raw).profiles as unknown[])
      : []
  return list.map(normalizeProfile)
}

export function pairProfile(payload: {
  link: string
  pairingCode: string
  deviceName: string
}): Promise<ServerProfile> {
  return post<unknown>('/profiles/pair', payload).then(normalizeProfile)
}

export async function importProfile(
  rawJson: string,
  name?: string,
): Promise<{ profile: ServerProfile; nodeCount: number; groupCount: number }> {
  const query = name && name.trim() ? `?name=${encodeURIComponent(name.trim())}` : ''
  const raw = await request<unknown>(`/profiles/import${query}`, {
    method: 'POST',
    body: rawJson,
  })
  const rec = asRecord(raw)
  return {
    profile: normalizeProfile(rec.profile ?? rec),
    nodeCount: asNumber(rec.nodeCount, 0),
    groupCount: asNumber(rec.groupCount, 0),
  }
}

export async function syncProfile(id: string): Promise<ServerProfile> {
  const raw = await post<unknown>(`/profiles/${encodeURIComponent(id)}/sync`)
  return normalizeProfile(raw)
}

export async function activateProfile(id: string): Promise<Status> {
  const raw = await post<unknown>(`/profiles/${encodeURIComponent(id)}/activate`)
  return normalizeStatus(raw)
}

export function deleteProfile(id: string): Promise<void> {
  return del<void>(`/profiles/${encodeURIComponent(id)}`)
}

// --- preferences ---

/** Normalise a raw preferences payload into a fully populated object. */
export function normalizePrefs(raw: unknown): Preferences {
  const outer = asRecord(raw)
  const p = 'prefs' in outer && typeof outer.prefs === 'object' && outer.prefs !== null
    ? asRecord(outer.prefs)
    : outer
  const kernel = asString(pick(p, ['kernel']), 'sing-box')
  const proxyMode = asString(pick(p, ['proxyMode', 'mode']), 'sysproxy')
  const theme = asString(pick(p, ['theme']), 'system')
  const directDns = asString(pick(p, ['directDnsMode', 'directDNSMode']), 'system')
  return {
    activeProfileId: asString(pick(p, ['activeProfileId', 'activeProfileID'])),
    kernel: kernel === 'mihomo' ? 'mihomo' : 'sing-box',
    proxyMode: proxyMode === 'tun' ? 'tun' : 'sysproxy',
    mixedPort: asNumber(pick(p, ['mixedPort', 'port']), 7890),
    controllerAddr: asString(pick(p, ['controllerAddr']), '127.0.0.1:19090'),
    controllerSecret: asString(pick(p, ['controllerSecret'])),
    autoStart: asBool(pick(p, ['autoStart']), false),
    theme: (theme === 'dark' || theme === 'light' ? theme : 'system') as Preferences['theme'],
    language: asString(pick(p, ['language']), 'zh-CN'),
    pauseWifiSsids: asStringArray(pick(p, ['pauseWifiSsids', 'pauseWiFiSsids'], [])),
    directDnsMode: (directDns === 'router' || directDns === 'custom' ? directDns : 'system') as Preferences['directDnsMode'],
    directDns: asString(pick(p, ['directDns'])) || undefined,
    proxyDns: asString(pick(p, ['proxyDns'])) || undefined,
    fakeIp: p.fakeIp === undefined || p.fakeIp === null ? undefined : asBool(p.fakeIp),
    singBoxPath: asString(pick(p, ['singBoxPath'])),
    mihomoPath: asString(pick(p, ['mihomoPath'])),
  }
}

export async function getPrefs(): Promise<Preferences> {
  const raw = await get<unknown>('/prefs')
  return normalizePrefs(raw)
}

export async function updatePrefs(prefs: Preferences): Promise<Preferences> {
  const raw = await put<unknown>('/prefs', prefs)
  return normalizePrefs(raw)
}

// --- DNS settings ---

/** Normalise a raw /api/dns payload into a fully populated DNSSettings. */
export function normalizeDNS(raw: unknown): DNSSettings {
  const d = asRecord(raw)
  const mode = asString(pick(d, ['directDnsMode']), 'system')
  return {
    enabled: asBool(pick(d, ['enabled']), true),
    directDnsMode: (mode === 'router' || mode === 'custom' ? mode : 'system') as DirectDnsMode,
    directDns: asString(pick(d, ['directDns'])),
    proxyDns: asString(pick(d, ['proxyDns'])),
    defaultNameservers: asStringArray(pick(d, ['defaultNameservers'], [])),
    proxyServerNameservers: asStringArray(pick(d, ['proxyServerNameservers'], [])),
    fakeIp: asBool(pick(d, ['fakeIp']), false),
    routerDirectDns: asString(pick(d, ['routerDirectDns'])),
    routerProxyDns: asString(pick(d, ['routerProxyDns'])),
  }
}

export function getDNS(): Promise<DNSSettings> {
  return get<unknown>('/dns').then(normalizeDNS)
}

export function updateDNS(payload: {
  directDnsMode: DirectDnsMode
  directDns: string
  proxyDns: string
  fakeIp: boolean
}): Promise<DNSSettings> {
  return put<unknown>('/dns', payload).then(normalizeDNS)
}

// --- proxies ---

function normalizeProxyInfo(raw: unknown, fallbackName: string): ProxyInfo {
  const p = asRecord(raw)
  const history = Array.isArray(p.history)
    ? p.history.map((h) => {
        const rec = asRecord(h)
        return { time: asString(rec.time), delay: asNumber(rec.delay, 0) }
      })
    : undefined
  const all = Array.isArray(p.all) ? p.all.map((v) => asString(v)).filter(Boolean) : undefined
  return {
    name: asString(pick(p, ['name']), fallbackName),
    type: asString(pick(p, ['type']), 'Direct'),
    now: asString(pick(p, ['now'])),
    all,
    history,
    alive: asBool(pick(p, ['alive']), true),
    udp: asBool(pick(p, ['udp']), false),
  }
}

export async function getProxies(): Promise<ProxiesResponse> {
  const raw = await get<unknown>('/proxies')
  const rec = asRecord(raw)
  const source = asRecord(
    'proxies' in rec ? rec.proxies : Object.keys(rec).length ? rec : {},
  )
  const proxies: Record<string, ProxyInfo> = {}
  for (const [key, value] of Object.entries(source)) {
    proxies[key] = normalizeProxyInfo(value, key)
  }
  const groupModesRaw = asRecord(rec.groupModes)
  const groupModes: Record<string, string> = {}
  for (const [k, v] of Object.entries(groupModesRaw)) {
    if (typeof v === 'string' && v) groupModes[k] = v
  }
  return { proxies, groupModes }
}

export async function updateGroupMode(
  name: string,
  mode: string,
): Promise<{ ok: boolean; groupModes: Record<string, string> }> {
  const raw = await put<unknown>('/groups/mode', { name, mode })
  const rec = asRecord(raw)
  const gmRaw = asRecord(rec.groupModes)
  const groupModes: Record<string, string> = {}
  for (const [k, v] of Object.entries(gmRaw)) {
    if (typeof v === 'string' && v) groupModes[k] = v
  }
  return { ok: asBool(rec.ok, true), groupModes }
}

export function selectProxy(group: string, name: string): Promise<void> {
  return put<void>('/proxies/select', { group, name })
}

export async function testDelay(name: string, url: string, timeout: number): Promise<DelayResult> {
  const raw = await post<unknown>('/proxies/delay', { name, url, timeout })
  const rec = asRecord(raw)
  return {
    name: asString(pick(rec, ['name']), name),
    delay: asNumber(pick(rec, ['delay']), 0),
  }
}

// --- connections ---

export async function getConnections(): Promise<ConnectionsResponse> {
  const raw = await get<unknown>('/connections')
  const outer = asRecord(raw)
  const rec = 'snapshot' in outer && typeof outer.snapshot === 'object' && outer.snapshot !== null
    ? asRecord(outer.snapshot)
    : outer
  const list = Array.isArray(raw) ? raw : Array.isArray(rec.connections) ? rec.connections : []
  const connections: Connection[] = (list as unknown[]).map((item) => {
    const c = asRecord(item)
    const md = asRecord(c.metadata)
    return {
      id: asString(pick(c, ['id'])),
      metadata: {
        host: asString(pick(md, ['host'])),
        destinationIP: asString(pick(md, ['destinationIP', 'destinationIp', 'destIP'])),
        destinationPort: asString(pick(md, ['destinationPort', 'destinationPort'])),
        sourceIP: asString(pick(md, ['sourceIP', 'sourceIp'])),
        sourcePort: asString(pick(md, ['sourcePort'])),
        network: asString(pick(md, ['network'])),
        type: asString(pick(md, ['type'])),
      },
      upload: asNumber(pick(c, ['upload']), 0),
      download: asNumber(pick(c, ['download']), 0),
      start: asString(pick(c, ['start'])),
      chains: asStringArray(pick(c, ['chains'], [])),
      rule: asString(pick(c, ['rule'])),
      rulePayload: asString(pick(c, ['rulePayload'])),
    }
  })
  return {
    uploadTotal: asNumber(pick(rec, ['uploadTotal']), 0),
    downloadTotal: asNumber(pick(rec, ['downloadTotal']), 0),
    connections,
  }
}

export function closeAllConnections(): Promise<void> {
  return del<void>('/connections')
}

export function closeConnection(id: string): Promise<void> {
  return del<void>(`/connections/${encodeURIComponent(id)}`)
}

// --- traffic & logs ---

export async function getTraffic(): Promise<TrafficSample> {
  const raw = await get<unknown>('/traffic')
  const rec = asRecord(raw)
  return {
    up: asNumber(pick(rec, ['up', 'upload', 'uploadTotal']), 0),
    down: asNumber(pick(rec, ['down', 'download', 'downloadTotal']), 0),
  }
}

export async function getLogs(limit = 300): Promise<string[]> {
  const raw = await get<unknown>(`/logs?limit=${limit}`)
  if (Array.isArray(raw)) return raw.map((v) => asString(v))
  const rec = asRecord(raw)
  const list = pick(rec, ['logs', 'lines', 'entries'], [])
  if (Array.isArray(list)) return list.map((v) => asString(v))
  return []
}
