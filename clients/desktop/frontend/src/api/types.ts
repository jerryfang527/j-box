/**
 * Shared API types for the J-Box desktop client.
 *
 * These mirror the JSON payloads produced by the Go backend
 * (clients/daemon/controller.Snapshot, clients/core/store.Preferences,
 * clients/core/store.ServerProfile) and the Clash-compatible REST API.
 */

export type Kernel = 'sing-box' | 'mihomo'
export type ProxyMode = 'sysproxy' | 'tun'
export type ThemeMode = 'system' | 'dark' | 'light'
export type DirectDnsMode = 'system' | 'router' | 'custom'
export type ClientState = 'disconnected' | 'connected' | 'paused'

/** Snapshot returned by GET /api/status. */
export interface Status {
  state: ClientState
  kernel: Kernel
  proxyMode: ProxyMode
  pausedByWifi: boolean
  currentSsid: string
  activeProfileId: string
  activeProfileName: string
  pid: number
  configPath: string
  lastError: string
  mixedPort: number
  controllerAddr: string
  appVersion?: string
}

/** Result returned by GET /api/update/check. */
export interface UpdateCheckResult {
  currentVersion: string
  latestVersion: string
  tagName: string
  hasUpdate: boolean
  notes: string
  releaseUrl: string
  downloadUrl: string
  sha256Url: string
  assetName: string
  publishedAt: string
}

/** A paired J-Box router known to this client. */
export interface ServerProfile {
  id: string
  name: string
  serverUrl: string
  deviceId: string
  deviceName: string
  routerId: string
  routerName: string
  token: string
  lastSyncAt: string
  syncError: string
  offline?: boolean
}

/** Client-wide preferences. */
export interface Preferences {
  activeProfileId: string
  kernel: Kernel
  proxyMode: ProxyMode
  mixedPort: number
  controllerAddr: string
  controllerSecret: string
  autoStart: boolean
  theme: ThemeMode
  language: string
  pauseWifiSsids: string[]
  directDnsMode: DirectDnsMode
  /** Optional per-client DNS overrides (omitted = follow the router). */
  directDns?: string
  proxyDns?: string
  fakeIp?: boolean
  singBoxPath: string
  mihomoPath: string
}

/** DNS state returned by GET /api/dns. */
export interface DNSSettings {
  /** The client DNS engine is always enabled. */
  enabled: boolean
  directDnsMode: DirectDnsMode
  /** Per-client direct DNS override, '' = follow the router. */
  directDns: string
  /** Per-client proxy DNS override, '' = follow the router. */
  proxyDns: string
  /** DoH bootstrap nameservers patched into generated configs. */
  defaultNameservers: string[]
  /** Proxy-server-domain resolvers (system / 223.5.5.5 / 119.29.29.29). */
  proxyServerNameservers: string[]
  fakeIp: boolean
  routerDirectDns: string
  routerProxyDns: string
}

/** One proxy or proxy group as reported by the Clash API. */
export interface ProxyInfo {
  name: string
  type: string
  now: string
  all?: string[]
  history?: DelayHistory[]
  alive?: boolean
  udp?: boolean
}

export interface DelayHistory {
  time: string
  delay: number
}

/** A group of proxies (Selector / URLTest / Fallback / ...). */
export interface ProxyGroup extends ProxyInfo {
  all: string[]
}

export interface ProxiesResponse {
  /** Map keyed by proxy/group name. */
  proxies: Record<string, ProxyInfo>
  /** Editable outbound group modes keyed by group name. */
  groupModes?: Record<string, string>
}

/** Metadata attached to an active connection. */
export interface ConnectionMetadata {
  host?: string
  destinationIP?: string
  destinationPort?: string
  sourceIP?: string
  sourcePort?: string
  network?: string
  type?: string
}

export interface Connection {
  id: string
  metadata: ConnectionMetadata
  upload: number
  download: number
  start: string
  chains: string[]
  rule: string
  rulePayload: string
}

export interface ConnectionsResponse {
  uploadTotal: number
  downloadTotal: number
  connections: Connection[]
}

/** One /traffic sample. */
export interface TrafficSample {
  up: number
  down: number
}

/** Result of a delay test. */
export interface DelayResult {
  name: string
  delay: number
}
