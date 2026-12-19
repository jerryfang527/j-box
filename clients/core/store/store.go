// Package store provides local persistence for the J-Box desktop client:
// paired server profiles and user preferences.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"jbox/internal/collector"
)

// Kernel / proxy-mode / theme / language / dns constants used as defaults.
const (
	KernelSingBox = "sing-box"
	KernelMihomo  = "mihomo"

	ProxyModeSysProxy = "sysproxy"
	ProxyModeTUN      = "tun"

	// Profile source types (ServerProfile.SourceType). Legacy profiles
	// persisted before this field existed are inferred from ServerURL.
	SourceRouter     = "router"     // paired with a J-Box router/panel
	SourceStandalone = "standalone" // local airport subscription(s), no server
	SourceOffline    = "offline"    // imported backup file, no server

	// Per-app split modes (Preferences.AppsMode). Empty string means "all".
	AppsModeAll     = "all"
	AppsModeInclude = "include"
	AppsModeExclude = "exclude"

	DefaultMixedPort      = 7890
	DefaultControllerAddr = "127.0.0.1:19090"
	DefaultTheme          = "system"
	DefaultLanguage       = "zh-CN"
	DefaultDirectDNSMode  = "system"

	DefaultSpeedtestURL       = "https://www.gstatic.com/generate_204"
	DefaultSpeedtestTimeoutMs = 5000
	DefaultLatencyLowMs       = 200
	DefaultLatencyMedMs       = 500
	DefaultUpdateSource       = "auto"
)

// ServerProfile is one paired J-Box server (router) known to this client.
type ServerProfile struct {
	ID         string                      `json:"id"`
	Name       string                      `json:"name"`
	ServerURL  string                      `json:"serverUrl"`
	DeviceID   string                      `json:"deviceId"`
	DeviceName string                      `json:"deviceName"`
	RouterID   string                      `json:"routerId"`
	RouterName string                      `json:"routerName"`
	Token      string                      `json:"token"`
	LastSyncAt string                      `json:"lastSyncAt"`
	SyncError  string                      `json:"syncError"`
	Bundle     *collector.ClientSyncBundle `json:"bundle,omitempty"`
	// SourceType records how this profile was created: "router" (paired),
	// "standalone" (airport subscription / pasted nodes, no server) or
	// "offline" (imported backup). Omitted when empty; legacy data is
	// inferred via EffectiveSourceType.
	SourceType string `json:"sourceType,omitempty"`
}

// EffectiveSourceType returns the persisted SourceType, or infers it for
// legacy profiles: a non-empty ServerURL means "router"; otherwise a bundle
// tagged "standalone" means "standalone"; everything else is "offline".
func (p ServerProfile) EffectiveSourceType() string {
	switch strings.TrimSpace(p.SourceType) {
	case SourceRouter, SourceStandalone, SourceOffline:
		return strings.TrimSpace(p.SourceType)
	}
	if strings.TrimSpace(p.ServerURL) != "" {
		return SourceRouter
	}
	if p.Bundle != nil && strings.EqualFold(strings.TrimSpace(p.Bundle.RouterID), SourceStandalone) {
		return SourceStandalone
	}
	return SourceOffline
}

// CustomRule is a single user-defined routing rule injected into the generated
// client config ahead of the CN-split rules (highest routing priority).
type CustomRule struct {
	ID     string `json:"id"`
	Type   string `json:"type"` // "domain_suffix", "domain", "domain_keyword", "ip_cidr"
	Value  string `json:"value"`
	Action string `json:"action"` // "proxy", "direct", "block"
	Remark string `json:"remark,omitempty"`
}

// ChainProxy is one entry in a proxy chaining sequence: traffic lands on the
// node identified by LandingTag and is first passed through the node/outbound
// identified by FrontTag. Enabled selects whether the hop is applied when the
// client config is generated.
type ChainProxy struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	FrontTag   string `json:"frontTag"`
	LandingTag string `json:"landingTag"`
	Enabled    bool   `json:"enabled"`
}

// enabledChains returns the chain entries with Enabled set to true.
func (p Preferences) enabledChains() []ChainProxy {
	if len(p.ChainProxies) == 0 {
		return nil
	}
	out := make([]ChainProxy, 0, len(p.ChainProxies))
	for _, c := range p.ChainProxies {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out
}

// Preferences holds client-wide settings persisted to prefs.json.
type Preferences struct {
	ActiveProfileID  string   `json:"activeProfileId"`
	Kernel           string   `json:"kernel"`         // "sing-box" | "mihomo"
	ProxyMode        string   `json:"proxyMode"`      // "sysproxy" | "tun"
	MixedPort        int      `json:"mixedPort"`      // default 7890
	ControllerAddr   string   `json:"controllerAddr"` // default 127.0.0.1:19090
	ControllerSecret string   `json:"controllerSecret"`
	AutoStart        bool     `json:"autoStart"`
	Theme            string   `json:"theme"`    // default "system"
	Language         string   `json:"language"` // default "zh-CN"
	PauseWiFiSSIDs   []string `json:"pauseWifiSsids"`
	DirectDNSMode    string   `json:"directDnsMode"` // default "system"
	// Optional per-client DNS overrides (empty/nil = follow the router's
	// profile settings).
	DirectDNS   string `json:"directDns,omitempty"` // "system" | "223.5.5.5" | DoH URL | ...
	ProxyDNS    string `json:"proxyDns,omitempty"`  // "https://dns.google/dns-query" | "tcp://1.1.1.1" | ...
	FakeIP      *bool  `json:"fakeIp,omitempty"`
	SingBoxPath string `json:"singBoxPath"`
	MihomoPath  string `json:"mihomoPath"`
	// Feature toggles surfaced by the v0.1.518 first-tier parity work. All are
	// additive with zero-value defaults so legacy prefs.json loads unchanged.
	IPv6               bool         `json:"ipv6"`
	AllTraffic         bool         `json:"allTraffic"`
	DirectBypass       bool         `json:"directBypass"`
	ConnectOnStartup   bool         `json:"connectOnStartup"`
	CustomRules        []CustomRule `json:"customRules,omitempty"`
	SpeedtestURL       string       `json:"speedtestUrl,omitempty"`
	SpeedtestTimeoutMs int          `json:"speedtestTimeoutMs,omitempty"`
	LatencyLowMs       int          `json:"latencyLowMs,omitempty"`
	LatencyMedMs       int          `json:"latencyMedMs,omitempty"`
	UpdateSource       string       `json:"updateSource,omitempty"`
	// Wave A (v0.1.518 second tier) toggles. All optional with zero-value
	// defaults so legacy prefs.json keeps loading unchanged.
	// AutoRefreshHours re-pulls standalone subscriptions client-side
	// (0 = off; typical values 6/12/24/72).
	AutoRefreshHours int `json:"autoRefreshHours,omitempty"`
	// GoogleCnRewrite resolves Google's .cn domains through a local DNS
	// rewrite server (configgen.BuildOptions.GoogleCnDNSAddr) and routes
	// google.cn / googleapis.cn / g.cn through the main proxy group.
	GoogleCnRewrite bool `json:"googleCnRewrite,omitempty"`
	// AppsMode selects the per-app split: "all" (default), "include" (only
	// AppsList uses the proxy) or "exclude" (AppsList always goes direct).
	AppsMode string   `json:"appsMode,omitempty"`
	AppsList []string `json:"appsList,omitempty"`
	// ChainProxies defines a sequence of proxy hops: front hop -> landing hop.
	// Each chain entry has a FrontTag (prepend proxy) and LandingTag (target proxy).
	ChainProxies []ChainProxy `json:"chainProxies,omitempty"`
}

// Store is a JSON-file backed client store. It is safe for concurrent use.
type Store struct {
	dir string

	mu       sync.RWMutex
	prefs    Preferences
	profiles []ServerProfile
}

const (
	prefsFile    = "prefs.json"
	profilesFile = "profiles.json"
)

// Open loads (or initialises) the store rooted at dir.
func Open(dir string) (*Store, error) {
	if dir == "" {
		return nil, errors.New("store: empty directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("store: create dir: %w", err)
	}
	s := &Store{dir: dir, prefs: DefaultPreferences(), profiles: []ServerProfile{}}

	prefsPath := filepath.Join(dir, prefsFile)
	if data, err := os.ReadFile(prefsPath); err == nil {
		var p Preferences
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, fmt.Errorf("store: parse %s: %w", prefsFile, err)
		}
		s.prefs = normalizePrefs(p)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: read %s: %w", prefsFile, err)
	}

	profilesPath := filepath.Join(dir, profilesFile)
	if data, err := os.ReadFile(profilesPath); err == nil {
		var list []ServerProfile
		if err := json.Unmarshal(data, &list); err != nil {
			return nil, fmt.Errorf("store: parse %s: %w", profilesFile, err)
		}
		if list != nil {
			s.profiles = list
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: read %s: %w", profilesFile, err)
	}

	return s, nil
}

// Dir returns the directory backing the store.
func (s *Store) Dir() string { return s.dir }

// DefaultPreferences returns preferences populated with all defaults.
func DefaultPreferences() Preferences {
	return Preferences{
		Kernel:             KernelSingBox,
		ProxyMode:          ProxyModeSysProxy,
		MixedPort:          DefaultMixedPort,
		ControllerAddr:     DefaultControllerAddr,
		Theme:              DefaultTheme,
		Language:           DefaultLanguage,
		PauseWiFiSSIDs:     []string{},
		DirectDNSMode:      DefaultDirectDNSMode,
		CustomRules:        []CustomRule{},
		SpeedtestURL:       DefaultSpeedtestURL,
		SpeedtestTimeoutMs: DefaultSpeedtestTimeoutMs,
		LatencyLowMs:       DefaultLatencyLowMs,
		LatencyMedMs:       DefaultLatencyMedMs,
		UpdateSource:       DefaultUpdateSource,
	}
}

// normalizePrefs fills empty/invalid fields with defaults without touching
// explicitly configured values.
func normalizePrefs(p Preferences) Preferences {
	def := DefaultPreferences()
	switch p.Kernel {
	case KernelSingBox, KernelMihomo:
	default:
		p.Kernel = def.Kernel
	}
	switch p.ProxyMode {
	case ProxyModeSysProxy, ProxyModeTUN:
	default:
		p.ProxyMode = def.ProxyMode
	}
	if p.MixedPort <= 0 || p.MixedPort > 65535 {
		p.MixedPort = def.MixedPort
	}
	if p.ControllerAddr == "" {
		p.ControllerAddr = def.ControllerAddr
	}
	if p.Theme == "" {
		p.Theme = def.Theme
	}
	if p.Language == "" {
		p.Language = def.Language
	}
	if p.DirectDNSMode == "" {
		p.DirectDNSMode = def.DirectDNSMode
	}
	if p.PauseWiFiSSIDs == nil {
		p.PauseWiFiSSIDs = []string{}
	}
	if p.CustomRules == nil {
		p.CustomRules = []CustomRule{}
	}
	if p.SpeedtestURL == "" {
		p.SpeedtestURL = def.SpeedtestURL
	}
	if p.SpeedtestTimeoutMs <= 0 {
		p.SpeedtestTimeoutMs = def.SpeedtestTimeoutMs
	}
	if p.LatencyLowMs <= 0 {
		p.LatencyLowMs = def.LatencyLowMs
	}
	if p.LatencyMedMs <= p.LatencyLowMs {
		p.LatencyMedMs = def.LatencyMedMs
	}
	if p.UpdateSource == "" {
		p.UpdateSource = def.UpdateSource
	}
	if p.AutoRefreshHours < 0 {
		p.AutoRefreshHours = 0
	}
	switch p.AppsMode {
	case "", AppsModeAll, AppsModeInclude, AppsModeExclude:
	default:
		// Unknown values fall back to "all" (no per-app split), never to a
		// restrictive include list.
		p.AppsMode = AppsModeAll
	}
	p.AppsList = normalizeAppsList(p.AppsList)
	// Deep-copy the chain slice so the normalized result never aliases the
	// caller's backing array (nil stays nil to match DefaultPreferences).
	if p.ChainProxies != nil {
		p.ChainProxies = append([]ChainProxy{}, p.ChainProxies...)
	}
	return p
}

// normalizeAppsList trims, de-duplicates and drops empty process names.
func normalizeAppsList(raw []string) []string {
	if raw == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// AppsSplitActive reports whether the per-app split is configured: an
// include/exclude mode with at least one process name.
func (p Preferences) AppsSplitActive() bool {
	return p.AppsMode != "" && p.AppsMode != AppsModeAll && len(p.AppsList) > 0
}

// GetPrefs returns a copy of the current preferences.
func (s *Store) GetPrefs() Preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.prefs
	if s.prefs.PauseWiFiSSIDs != nil {
		out.PauseWiFiSSIDs = append([]string{}, s.prefs.PauseWiFiSSIDs...)
	}
	if s.prefs.CustomRules != nil {
		out.CustomRules = append([]CustomRule{}, s.prefs.CustomRules...)
	}
	if s.prefs.AppsList != nil {
		out.AppsList = append([]string{}, s.prefs.AppsList...)
	}
	if s.prefs.ChainProxies != nil {
		out.ChainProxies = append([]ChainProxy{}, s.prefs.ChainProxies...)
	}
	return out
}

// SavePrefs normalises and persists preferences.
func (s *Store) SavePrefs(p Preferences) error {
	p = normalizePrefs(p)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := writeJSONAtomic(filepath.Join(s.dir, prefsFile), p); err != nil {
		return err
	}
	s.prefs = p
	return nil
}

// ListProfiles returns a copy of all known server profiles.
func (s *Store) ListProfiles() []ServerProfile {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]ServerProfile, len(s.profiles))
	copy(out, s.profiles)
	for i := range out {
		out[i].SourceType = out[i].EffectiveSourceType()
	}
	return out
}

// GetProfile looks up a profile by ID.
func (s *Store) GetProfile(id string) (ServerProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.profiles {
		if s.profiles[i].ID == id {
			p := s.profiles[i]
			p.SourceType = p.EffectiveSourceType()
			return p, true
		}
	}
	return ServerProfile{}, false
}

// UpsertProfile inserts or replaces a profile by ID and persists the list.
func (s *Store) UpsertProfile(p ServerProfile) error {
	if p.ID == "" {
		return errors.New("store: profile id is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]ServerProfile, len(s.profiles))
	copy(next, s.profiles)
	found := false
	for i := range next {
		if next[i].ID == p.ID {
			next[i] = p
			found = true
			break
		}
	}
	if !found {
		next = append(next, p)
	}
	if err := writeJSONAtomic(filepath.Join(s.dir, profilesFile), next); err != nil {
		return err
	}
	s.profiles = next
	return nil
}

// DeleteProfile removes a profile by ID. Deleting an unknown ID is a no-op.
func (s *Store) DeleteProfile(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := make([]ServerProfile, 0, len(s.profiles))
	for _, p := range s.profiles {
		if p.ID == id {
			continue
		}
		next = append(next, p)
	}
	if len(next) == len(s.profiles) {
		return nil
	}
	if err := writeJSONAtomic(filepath.Join(s.dir, profilesFile), next); err != nil {
		return err
	}
	s.profiles = next
	return nil
}

// ActiveProfile returns the profile referenced by prefs.ActiveProfileID.
func (s *Store) ActiveProfile() (ServerProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	id := s.prefs.ActiveProfileID
	if id == "" {
		return ServerProfile{}, false
	}
	for _, p := range s.profiles {
		if p.ID == id {
			p.SourceType = p.EffectiveSourceType()
			return p, true
		}
	}
	return ServerProfile{}, false
}

// writeJSONAtomic marshals v and writes it via a temp file + rename so a crash
// can never leave a half-written JSON document behind.
func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("store: marshal %s: %w", filepath.Base(path), err)
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("store: temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer func() {
		if tmpName != "" {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("store: write temp: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("store: sync temp: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("store: close temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("store: rename temp: %w", err)
	}
	tmpName = ""
	return nil
}
