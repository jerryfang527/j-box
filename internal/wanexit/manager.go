// Package wanexit implements multi-WAN exit discovery, health monitoring and
// policy binding for J-Box (subscription-level exit configs + per-node
// preferred WAN bindings). It mirrors the Open-Box
// panelserver/internal/wanexit surface (interfaces/status/preferred/config/
// check/reset) with the J-Box route prefix /api/jbox/wan-exits.
package wanexit

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"jbox/internal/storage"
)

const (
	// KVSubConfigsKey persists subscription-level exit configs (JSON object
	// keyed by subscription id).
	KVSubConfigsKey = "wanexit_sub_configs"
	// KVNodePreferredKey persists per-node preferred WAN bindings (JSON object
	// keyed by "<subId>\x1f<nodeTag>").
	KVNodePreferredKey = "wanexit_node_preferred"

	// RoutePrefix is the base path mounted by RegisterRoutes.
	RoutePrefix = "/api/jbox/wan-exits"

	defaultPollInterval = 15 * time.Second
	maxHistoryPerLink   = 20
	maxGlobalEvents     = 100

	// nodeKeySep separates subscription id and node tag inside the KV map.
	nodeKeySep = "\x1f"

	// Valid subscription exit modes.
	ModeAuto      = "auto"
	ModePreferred = "preferred"
	ModeStrict    = "strict"
	ModeFallback  = "fallback"
)

// Errors returned by Manager methods; handlers translate them to HTTP codes.
var (
	ErrInvalidArgument = errors.New("invalid argument")
	ErrUnknownInterface = errors.New("unknown interface")
)

// InterfaceInfo describes one discovered physical/WAN network interface.
type InterfaceInfo struct {
	Name       string   `json:"name"`
	MAC        string   `json:"mac,omitempty"`
	IPv4       []string `json:"ipv4,omitempty"`
	IPv6       []string `json:"ipv6,omitempty"`
	Up         bool     `json:"up"`
	Running    bool     `json:"running"`
	Gateway    string   `json:"gateway,omitempty"`
	Metric     int      `json:"metric,omitempty"`
	IsDefault  bool     `json:"isDefault,omitempty"`
}

// DiscoveryResult is the raw output of a discovery pass.
type DiscoveryResult struct {
	Interfaces     []InterfaceInfo
	DefaultWan     string
	DefaultGateway string
}

// DiscoverFunc discovers local WAN interfaces. It can be injected in tests.
type DiscoverFunc func(ctx context.Context) (DiscoveryResult, error)

// LinkEvent records a link state transition of one interface.
type LinkEvent struct {
	Interface string `json:"interface"`
	State     string `json:"state"` // "up" or "down"
	At        string `json:"at"`
}

// InterfacesResponse is the JSON payload of GET /interfaces.
type InterfacesResponse struct {
	Interfaces     []InterfaceInfo `json:"interfaces"`
	DefaultWan     string          `json:"defaultWan,omitempty"`
	DefaultGateway string          `json:"defaultGateway,omitempty"`
	RefreshedAt    string          `json:"refreshedAt"`
}

// InterfaceStatus extends InterfaceInfo with health/history info.
type InterfaceStatus struct {
	InterfaceInfo
	Healthy      bool        `json:"healthy"`
	LastChangeAt string      `json:"lastChangeAt,omitempty"`
	History      []LinkEvent `json:"history,omitempty"`
}

// SubscriptionConfig is the persisted exit policy of one subscription.
type SubscriptionConfig struct {
	Interface            string   `json:"interface,omitempty"`
	Mode                 string   `json:"mode,omitempty"`
	Fallback             []string `json:"fallback,omitempty"`
	LinkDownFastFailover bool     `json:"linkDownFastFailover,omitempty"`
	UpdatedAt            string   `json:"updatedAt,omitempty"`
}

// SubscriptionStatus summarizes one subscription's exit binding health.
type SubscriptionStatus struct {
	ID          string             `json:"id"`
	Config      SubscriptionConfig `json:"config"`
	Bound       bool               `json:"bound"`
	InterfaceUp bool               `json:"interfaceUp"`
	Available   bool               `json:"available"`
}

// NodePreferredEntry is one node-level preferred WAN binding.
type NodePreferredEntry struct {
	SubID        string `json:"subId"`
	NodeTag      string `json:"nodeTag"`
	PreferredWan string `json:"preferredWan"`
}

// SubscriptionCheck is the payload returned by POST /subscriptions/{id}/check.
type SubscriptionCheck struct {
	ID        string `json:"id"`
	Bound     bool   `json:"bound"`
	Interface string `json:"interface,omitempty"`
	Available bool   `json:"available"`
	Status    string `json:"status"` // "up", "down", "missing", "unbound"
	CheckedAt string `json:"checkedAt"`
	Message   string `json:"message,omitempty"`
}

// StatusResponse is the JSON payload of GET /status.
type StatusResponse struct {
	Status         string               `json:"status"`
	ActiveWan      string               `json:"activeWan,omitempty"`
	DefaultWan     string               `json:"defaultWan,omitempty"`
	DefaultGateway string               `json:"defaultGateway,omitempty"`
	Interfaces     []InterfaceStatus    `json:"interfaces"`
	Subscriptions  []SubscriptionStatus `json:"subscriptions"`
	NodePreferred  []NodePreferredEntry `json:"nodePreferred"`
	RecentEvents   []LinkEvent          `json:"recentEvents,omitempty"`
	RefreshedAt    string               `json:"refreshedAt"`
}

type linkState struct {
	Up           bool
	LastChangeAt time.Time
	History      []LinkEvent
}

// Manager owns WAN discovery state, link event history and exit bindings.
type Manager struct {
	store *storage.Store

	// DiscoverFunc overrides the platform discovery implementation (tests).
	DiscoverFunc DiscoverFunc
	// PollInterval controls the background refresh cadence (default 15s).
	PollInterval time.Duration

	refreshMu sync.Mutex // serializes discovery passes

	mu             sync.Mutex
	interfaces     []InterfaceInfo
	defaultWan     string
	defaultGateway string
	refreshedAt    time.Time
	links          map[string]*linkState
	events         []LinkEvent

	// In-memory fallback used only when store is nil.
	memSubConfigs    map[string]SubscriptionConfig
	memNodePreferred map[string]string

	now func() time.Time
}

// NewManager creates a Manager backed by store (KV persistence).
func NewManager(store *storage.Store) *Manager {
	return &Manager{
		store:            store,
		PollInterval:     defaultPollInterval,
		links:            map[string]*linkState{},
		memSubConfigs:    map[string]SubscriptionConfig{},
		memNodePreferred: map[string]string{},
		now:              time.Now,
	}
}

func (m *Manager) nowTime() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// RefreshDiscovery runs one discovery pass and updates link state/history.
func (m *Manager) RefreshDiscovery(ctx context.Context) error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()

	discover := m.DiscoverFunc
	if discover == nil {
		discover = defaultDiscover
	}
	result, err := discover(ctx)
	if err != nil {
		return err
	}

	items := make([]InterfaceInfo, 0, len(result.Interfaces))
	for _, it := range result.Interfaces {
		it.Name = strings.TrimSpace(it.Name)
		if it.Name == "" {
			continue
		}
		items = append(items, it)
	}

	defaultWan := strings.TrimSpace(result.DefaultWan)
	defaultGateway := strings.TrimSpace(result.DefaultGateway)
	if defaultWan == "" {
		defaultWan = chooseDefaultWan(items)
	}
	if defaultGateway == "" {
		for _, it := range items {
			if it.Name == defaultWan {
				defaultGateway = it.Gateway
				break
			}
		}
	}
	for i := range items {
		items[i].IsDefault = items[i].Name == defaultWan
	}
	sortInterfacesDeterministic(items)

	now := m.nowTime()

	m.mu.Lock()
	defer m.mu.Unlock()

	present := make(map[string]bool, len(items))
	for _, it := range items {
		present[it.Name] = true
		up := it.Up && it.Running
		st, ok := m.links[it.Name]
		if !ok {
			m.links[it.Name] = &linkState{Up: up, LastChangeAt: now}
			continue
		}
		if st.Up != up {
			ev := LinkEvent{Interface: it.Name, State: linkStateString(up), At: formatTime(now)}
			st.Up = up
			st.LastChangeAt = now
			st.History = appendCappedEvent(st.History, ev, maxHistoryPerLink)
			m.events = appendCappedEvent(m.events, ev, maxGlobalEvents)
		}
	}
	// Interfaces that vanished from discovery are treated as link down.
	for name, st := range m.links {
		if present[name] || !st.Up {
			continue
		}
		ev := LinkEvent{Interface: name, State: linkStateString(false), At: formatTime(now)}
		st.Up = false
		st.LastChangeAt = now
		st.History = appendCappedEvent(st.History, ev, maxHistoryPerLink)
		m.events = appendCappedEvent(m.events, ev, maxGlobalEvents)
	}

	m.interfaces = items
	m.defaultWan = defaultWan
	m.defaultGateway = defaultGateway
	m.refreshedAt = now
	return nil
}

func linkStateString(up bool) string {
	if up {
		return "up"
	}
	return "down"
}

func appendCappedEvent(list []LinkEvent, ev LinkEvent, limit int) []LinkEvent {
	list = append(list, ev)
	if len(list) > limit {
		list = list[len(list)-limit:]
	}
	return list
}

func chooseDefaultWan(items []InterfaceInfo) string {
	best := ""
	bestMetric := 0
	for _, it := range items {
		if !(it.Up && it.Running) {
			continue
		}
		if it.Metric > 0 && (best == "" || bestMetric == 0 || it.Metric < bestMetric) {
			best = it.Name
			bestMetric = it.Metric
		}
	}
	if best != "" {
		return best
	}
	names := make([]string, 0, len(items))
	for _, it := range items {
		if it.Up && it.Running {
			names = append(names, it.Name)
		}
	}
	if len(names) > 0 {
		sort.Strings(names)
		return names[0]
	}
	return ""
}

func sortInterfacesDeterministic(items []InterfaceInfo) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.IsDefault != b.IsDefault {
			return a.IsDefault
		}
		ma, mb := a.Metric, b.Metric
		if ma <= 0 {
			ma = 1<<30
		}
		if mb <= 0 {
			mb = 1<<30
		}
		if ma != mb {
			return ma < mb
		}
		return a.Name < b.Name
	})
}

// Start runs the background refresh loop until ctx is cancelled. It refreshes
// once immediately, then every PollInterval. It never leaks goroutines.
func (m *Manager) Start(ctx context.Context) {
	interval := m.PollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	_ = m.RefreshDiscovery(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = m.RefreshDiscovery(ctx)
		}
	}
}

// GetInterfaces refreshes discovery and returns the interface snapshot.
func (m *Manager) GetInterfaces(ctx context.Context) InterfacesResponse {
	_ = m.RefreshDiscovery(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	return InterfacesResponse{
		Interfaces:     cloneInterfaces(m.interfaces),
		DefaultWan:     m.defaultWan,
		DefaultGateway: m.defaultGateway,
		RefreshedAt:    formatTime(m.refreshedAt),
	}
}

func cloneInterfaces(in []InterfaceInfo) []InterfaceInfo {
	out := make([]InterfaceInfo, len(in))
	for i, it := range in {
		it.IPv4 = append([]string(nil), it.IPv4...)
		it.IPv6 = append([]string(nil), it.IPv6...)
		out[i] = it
	}
	return out
}

// GetStatus builds the multi-WAN status summary.
func (m *Manager) GetStatus(ctx context.Context) (StatusResponse, error) {
	m.mu.Lock()
	needRefresh := m.refreshedAt.IsZero()
	m.mu.Unlock()
	if needRefresh {
		_ = m.RefreshDiscovery(ctx)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	resp := StatusResponse{
		DefaultWan:     m.defaultWan,
		DefaultGateway: m.defaultGateway,
		RefreshedAt:    formatTime(m.refreshedAt),
		Interfaces:     make([]InterfaceStatus, 0, len(m.interfaces)),
		Subscriptions:  []SubscriptionStatus{},
		NodePreferred:  []NodePreferredEntry{},
		RecentEvents:   append([]LinkEvent(nil), m.events...),
	}

	upCount := 0
	for _, it := range m.interfaces {
		healthy := it.Up && it.Running
		if healthy {
			upCount++
		}
		st := InterfaceStatus{
			InterfaceInfo: it,
			Healthy:       healthy,
		}
		st.IPv4 = append([]string(nil), it.IPv4...)
		st.IPv6 = append([]string(nil), it.IPv6...)
		if ls, ok := m.links[it.Name]; ok {
			st.LastChangeAt = formatTime(ls.LastChangeAt)
			st.History = append([]LinkEvent(nil), ls.History...)
		}
		resp.Interfaces = append(resp.Interfaces, st)
	}

	switch {
	case len(m.interfaces) == 0:
		resp.Status = "unknown"
	case upCount == len(m.interfaces):
		resp.Status = "healthy"
	case upCount == 0:
		resp.Status = "down"
	default:
		resp.Status = "degraded"
	}
	if m.defaultWan != "" {
		for _, it := range m.interfaces {
			if it.Name == m.defaultWan && it.Up && it.Running {
				resp.ActiveWan = it.Name
				break
			}
		}
	}
	if resp.ActiveWan == "" {
		for _, it := range m.interfaces {
			if it.Up && it.Running {
				resp.ActiveWan = it.Name
				break
			}
		}
	}

	subs, err := m.loadSubConfigsLocked()
	if err != nil {
		return StatusResponse{}, err
	}
	ids := make([]string, 0, len(subs))
	for id := range subs {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		cfg := subs[id]
		st := SubscriptionStatus{ID: id, Config: cfg, Bound: cfg.Interface != ""}
		if st.Bound {
			if iface, ok := m.findInterfaceLocked(cfg.Interface); ok {
				st.InterfaceUp = iface.Up && iface.Running
			}
		}
		st.Available = !st.Bound || st.InterfaceUp
		resp.Subscriptions = append(resp.Subscriptions, st)
	}

	pref, err := m.loadNodePreferredLocked()
	if err != nil {
		return StatusResponse{}, err
	}
	resp.NodePreferred = nodePreferredEntries(pref)
	return resp, nil
}

func (m *Manager) findInterfaceLocked(name string) (InterfaceInfo, bool) {
	for _, it := range m.interfaces {
		if it.Name == name {
			return it, true
		}
	}
	return InterfaceInfo{}, false
}

func (m *Manager) interfaceKnownLocked(name string) bool {
	_, ok := m.findInterfaceLocked(name)
	return ok
}

// --- persistence -----------------------------------------------------------

func (m *Manager) loadSubConfigsLocked() (map[string]SubscriptionConfig, error) {
	out := map[string]SubscriptionConfig{}
	if m.store == nil {
		for k, v := range m.memSubConfigs {
			out[k] = v
		}
		return out, nil
	}
	raw, ok, err := m.store.GetKV(KVSubConfigsKey)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) saveSubConfigsLocked(cfgs map[string]SubscriptionConfig) error {
	if m.store == nil {
		m.memSubConfigs = make(map[string]SubscriptionConfig, len(cfgs))
		for k, v := range cfgs {
			m.memSubConfigs[k] = v
		}
		return nil
	}
	raw, err := json.Marshal(cfgs)
	if err != nil {
		return err
	}
	return m.store.SetKV(KVSubConfigsKey, string(raw))
}

func (m *Manager) loadNodePreferredLocked() (map[string]string, error) {
	out := map[string]string{}
	if m.store == nil {
		for k, v := range m.memNodePreferred {
			out[k] = v
		}
		return out, nil
	}
	raw, ok, err := m.store.GetKV(KVNodePreferredKey)
	if err != nil {
		return nil, err
	}
	if !ok || strings.TrimSpace(raw) == "" {
		return out, nil
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) saveNodePreferredLocked(pref map[string]string) error {
	if m.store == nil {
		m.memNodePreferred = make(map[string]string, len(pref))
		for k, v := range pref {
			m.memNodePreferred[k] = v
		}
		return nil
	}
	raw, err := json.Marshal(pref)
	if err != nil {
		return err
	}
	return m.store.SetKV(KVNodePreferredKey, string(raw))
}

func nodePreferredKey(subID, nodeTag string) string {
	return subID + nodeKeySep + nodeTag
}

func splitNodePreferredKey(key string) (string, string) {
	parts := strings.SplitN(key, nodeKeySep, 2)
	if len(parts) != 2 {
		return key, ""
	}
	return parts[0], parts[1]
}

func nodePreferredEntries(pref map[string]string) []NodePreferredEntry {
	entries := make([]NodePreferredEntry, 0, len(pref))
	for k, v := range pref {
		subID, nodeTag := splitNodePreferredKey(k)
		entries = append(entries, NodePreferredEntry{SubID: subID, NodeTag: nodeTag, PreferredWan: v})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].SubID != entries[j].SubID {
			return entries[i].SubID < entries[j].SubID
		}
		return entries[i].NodeTag < entries[j].NodeTag
	})
	return entries
}

// --- node preferred --------------------------------------------------------

// GetNodePreferred returns all node-level preferred WAN bindings.
func (m *Manager) GetNodePreferred() ([]NodePreferredEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pref, err := m.loadNodePreferredLocked()
	if err != nil {
		return nil, err
	}
	return nodePreferredEntries(pref), nil
}

// SetNodePreferred sets (or clears, when preferredWan is empty) the preferred
// WAN for a node. An empty preferredWan unbinds the node.
func (m *Manager) SetNodePreferred(subID, nodeTag, preferredWan string) (NodePreferredEntry, bool, error) {
	subID = strings.TrimSpace(subID)
	nodeTag = strings.TrimSpace(nodeTag)
	preferredWan = strings.TrimSpace(preferredWan)
	if subID == "" || nodeTag == "" {
		return NodePreferredEntry{}, false, ErrInvalidArgument
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if preferredWan != "" && !m.interfaceKnownLocked(preferredWan) {
		return NodePreferredEntry{}, false, ErrUnknownInterface
	}

	pref, err := m.loadNodePreferredLocked()
	if err != nil {
		return NodePreferredEntry{}, false, err
	}
	key := nodePreferredKey(subID, nodeTag)
	cleared := false
	if preferredWan == "" {
		if _, ok := pref[key]; ok {
			delete(pref, key)
			cleared = true
		}
	} else {
		pref[key] = preferredWan
	}
	if err := m.saveNodePreferredLocked(pref); err != nil {
		return NodePreferredEntry{}, false, err
	}
	return NodePreferredEntry{SubID: subID, NodeTag: nodeTag, PreferredWan: preferredWan}, cleared, nil
}

// --- subscription configs --------------------------------------------------

// GetSubscriptionConfig returns the exit config for a subscription (zero value
// when unconfigured).
func (m *Manager) GetSubscriptionConfig(id string) (SubscriptionConfig, bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return SubscriptionConfig{}, false, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cfgs, err := m.loadSubConfigsLocked()
	if err != nil {
		return SubscriptionConfig{}, false, err
	}
	cfg, ok := cfgs[id]
	return cfg, ok, nil
}

// UpdateSubscriptionConfig validates and persists the exit config for id.
func (m *Manager) UpdateSubscriptionConfig(id string, cfg SubscriptionConfig) (SubscriptionConfig, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return SubscriptionConfig{}, ErrInvalidArgument
	}

	cfg.Interface = strings.TrimSpace(cfg.Interface)
	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	if cfg.Mode != "" && !validMode(cfg.Mode) {
		return SubscriptionConfig{}, ErrInvalidArgument
	}
	fallback := make([]string, 0, len(cfg.Fallback))
	seen := map[string]bool{}
	for _, f := range cfg.Fallback {
		f = strings.TrimSpace(f)
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		fallback = append(fallback, f)
	}
	cfg.Fallback = fallback

	m.mu.Lock()
	defer m.mu.Unlock()

	if cfg.Interface != "" && !m.interfaceKnownLocked(cfg.Interface) {
		return SubscriptionConfig{}, ErrUnknownInterface
	}
	for _, f := range cfg.Fallback {
		if !m.interfaceKnownLocked(f) {
			return SubscriptionConfig{}, ErrUnknownInterface
		}
	}

	cfgs, err := m.loadSubConfigsLocked()
	if err != nil {
		return SubscriptionConfig{}, err
	}
	cfg.UpdatedAt = formatTime(m.nowTime())
	cfgs[id] = cfg
	if err := m.saveSubConfigsLocked(cfgs); err != nil {
		return SubscriptionConfig{}, err
	}
	return cfg, nil
}

func validMode(mode string) bool {
	switch mode {
	case ModeAuto, ModePreferred, ModeStrict, ModeFallback:
		return true
	}
	return false
}

// ResetSubscription removes the subscription exit config and any node-level
// preferred bindings scoped to that subscription. It returns whether a
// subscription config existed and how many node bindings were cleared.
func (m *Manager) ResetSubscription(id string) (bool, int, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return false, 0, ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	cfgs, err := m.loadSubConfigsLocked()
	if err != nil {
		return false, 0, err
	}
	existed := false
	if _, ok := cfgs[id]; ok {
		existed = true
		delete(cfgs, id)
		if err := m.saveSubConfigsLocked(cfgs); err != nil {
			return false, 0, err
		}
	}

	pref, err := m.loadNodePreferredLocked()
	if err != nil {
		return existed, 0, err
	}
	cleared := 0
	prefix := id + nodeKeySep
	for k := range pref {
		if strings.HasPrefix(k, prefix) {
			delete(pref, k)
			cleared++
		}
	}
	if cleared > 0 {
		if err := m.saveNodePreferredLocked(pref); err != nil {
			return existed, 0, err
		}
	}
	return existed, cleared, nil
}

// CheckSubscription reports whether the interface bound to a subscription is
// currently available.
func (m *Manager) CheckSubscription(id string) (SubscriptionCheck, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return SubscriptionCheck{}, ErrInvalidArgument
	}
	nowStr := formatTime(m.nowTime())

	m.mu.Lock()
	defer m.mu.Unlock()
	cfgs, err := m.loadSubConfigsLocked()
	if err != nil {
		return SubscriptionCheck{}, err
	}
	cfg, ok := cfgs[id]
	if !ok || strings.TrimSpace(cfg.Interface) == "" {
		return SubscriptionCheck{
			ID:        id,
			Bound:     false,
			Available: true,
			Status:    "unbound",
			CheckedAt: nowStr,
			Message:   "no interface bound",
		}, nil
	}
	iface, found := m.findInterfaceLocked(cfg.Interface)
	if !found {
		return SubscriptionCheck{
			ID:        id,
			Bound:     true,
			Interface: cfg.Interface,
			Available: false,
			Status:    "missing",
			CheckedAt: nowStr,
			Message:   "interface not discovered",
		}, nil
	}
	available := iface.Up && iface.Running
	status := "down"
	msg := "interface link is down"
	if available {
		status = "up"
		msg = ""
	}
	return SubscriptionCheck{
		ID:        id,
		Bound:     true,
		Interface: cfg.Interface,
		Available: available,
		Status:    status,
		CheckedAt: nowStr,
		Message:   msg,
	}, nil
}
