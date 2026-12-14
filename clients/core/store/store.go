// Package store provides local persistence for the J-Box desktop client:
// paired server profiles and user preferences.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"jbox/internal/collector"
)

// Kernel / proxy-mode / theme / language / dns constants used as defaults.
const (
	KernelSingBox = "sing-box"
	KernelMihomo  = "mihomo"

	ProxyModeSysProxy = "sysproxy"
	ProxyModeTUN      = "tun"

	DefaultMixedPort      = 7890
	DefaultControllerAddr = "127.0.0.1:19090"
	DefaultTheme          = "system"
	DefaultLanguage       = "zh-CN"
	DefaultDirectDNSMode  = "system"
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
}

// Preferences holds client-wide settings persisted to prefs.json.
type Preferences struct {
	ActiveProfileID  string   `json:"activeProfileId"`
	Kernel           string   `json:"kernel"`           // "sing-box" | "mihomo"
	ProxyMode        string   `json:"proxyMode"`        // "sysproxy" | "tun"
	MixedPort        int      `json:"mixedPort"`        // default 7890
	ControllerAddr   string   `json:"controllerAddr"`   // default 127.0.0.1:19090
	ControllerSecret string   `json:"controllerSecret"`
	AutoStart        bool     `json:"autoStart"`
	Theme            string   `json:"theme"`    // default "system"
	Language         string   `json:"language"` // default "zh-CN"
	PauseWiFiSSIDs   []string `json:"pauseWifiSsids"`
	DirectDNSMode    string   `json:"directDnsMode"` // default "system"
	// Optional per-client DNS overrides (empty/nil = follow the router's
	// profile settings).
	DirectDNS string `json:"directDns,omitempty"` // "system" | "223.5.5.5" | DoH URL | ...
	ProxyDNS  string `json:"proxyDns,omitempty"`  // "https://dns.google/dns-query" | "tcp://1.1.1.1" | ...
	FakeIP    *bool  `json:"fakeIp,omitempty"`
	SingBoxPath string `json:"singBoxPath"`
	MihomoPath  string `json:"mihomoPath"`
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
		Kernel:         KernelSingBox,
		ProxyMode:      ProxyModeSysProxy,
		MixedPort:      DefaultMixedPort,
		ControllerAddr: DefaultControllerAddr,
		Theme:          DefaultTheme,
		Language:       DefaultLanguage,
		PauseWiFiSSIDs: []string{},
		DirectDNSMode:  DefaultDirectDNSMode,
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
	return p
}

// GetPrefs returns a copy of the current preferences.
func (s *Store) GetPrefs() Preferences {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := s.prefs
	if s.prefs.PauseWiFiSSIDs != nil {
		out.PauseWiFiSSIDs = append([]string{}, s.prefs.PauseWiFiSSIDs...)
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
	return out
}

// GetProfile looks up a profile by ID.
func (s *Store) GetProfile(id string) (ServerProfile, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, p := range s.profiles {
		if p.ID == id {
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
