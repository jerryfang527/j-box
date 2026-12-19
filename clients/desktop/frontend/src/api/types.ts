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
  isElevated?: boolean
  appVersion?: string
  /** The most recently probed Wi-Fi SSID (same value as currentSsid). */
  currentWifiSsid?: string
  /** Nodes dropped by config sanitization during the last build. */
  skippedNodes?: SkippedNode[]
}

/** A node dropped during config sanitization, with a human-readable reason. */
export interface SkippedNode {
  tag: string
  reason: string
  detail?: string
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

/** A single client release returned by GET /api/update/releases. */
export interface ReleaseInfo {
  version: string
  tagName: string
  notes: string
  releaseUrl: string
  publishedAt: string
  prerelease: boolean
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

/** A user-defined routing rule injected ahead of CN-split rules. */
export interface CustomRule {
  id: string
  type: 'domain_suffix' | 'domain' | 'domain_keyword' | 'ip_cidr'
  value: string
  action: 'proxy' | 'direct' | 'block'
  remark?: string
}

/** One entry in a proxy chaining sequence (front hop → landing hop). */
export interface ChainProxy {
  id: string
  name: string
  frontTag: string
  landingTag: string
  enabled: boolean
}

/** A single node's unlock badge for one platform (from GET /api/unlock-snapshots). */
export interface NodeUnlockBadge {
  platform: string
  status: string
  region?: string
  checkedAt?: string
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
  /** v0.1.518 first-tier parity toggles & tunables. */
  ipv6: boolean
  allTraffic: boolean
  directBypass: boolean
  connectOnStartup: boolean
  customRules: CustomRule[]
  speedtestUrl: string
  speedtestTimeoutMs: number
  latencyLowMs: number
  latencyMedMs: number
  updateSource: string
  /** v0.1.518 second-tier parity. */
  autoRefreshHours: number
  googleCnRewrite: boolean
  appsMode: 'all' | 'include' | 'exclude'
  appsList: string[]
  /** v0.1.518 Wave B (third tier): proxy chaining. */
  chainProxies: ChainProxy[]
}

/** One subscription inside a profile's bundle (from /api/profiles/{id}/subscriptions). */
export interface SubscriptionItem {
  id: string
  name: string
  url: string
  enabled: boolean
  nodeCount: number
  updatedAt: string
  upload: number
  download: number
  total: number
  expire: number
}

/** Result of a local subscription refresh (from POST /api/profiles/{id}/subscriptions/refresh). */
export interface LocalRefreshReport {
  updatedSubs: number
  failedSubs: number
  totalNodes: number
  refreshedNodes: number
  errors?: Record<string, string>
}

/** An installed desktop app returned by GET /api/apps (Windows-only). */
export interface InstalledApp {
  name: string
  processName: string
  path?: string
}

/** Simulated routing outcome returned by POST /api/diagnose/route. */
export interface RouteEvalResult {
  target: string
  action: 'proxy' | 'direct' | 'block' | ''
  matchedRule: string
  detail: string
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
