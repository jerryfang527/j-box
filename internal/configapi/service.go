package configapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

const kvProfileKey = "__internal_profile_json"
const kvSelectionsKey = "__internal_proxy_selections"

// SaveProxySelection persists a user's manual proxy/policy selection in SQLite
// and updates the matching policy's outbound in __internal_profile_json so both
// backup export and client sync carry over the exact chosen routing.
func (s *Service) SaveProxySelection(group, selected string) {
	group = strings.TrimSpace(group)
	selected = strings.TrimSpace(selected)
	if group == "" || selected == "" || strings.HasPrefix(group, "__") {
		return
	}
	selMap := map[string]string{}
	if raw, ok, err := s.store.GetKV(kvSelectionsKey); err == nil && ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &selMap)
	}
	selMap[group] = selected
	if b, err := json.Marshal(selMap); err == nil {
		_ = s.store.SetKV(kvSelectionsKey, string(b))
	}
	// Also sync policy outbound in profile JSON when group matches a routing policy.
	pmap := s.getProfileMap()
	if routing, ok := pmap["routing"].(map[string]any); ok {
		if pols, ok := routing["policies"].([]any); ok {
			changed := false
			for _, item := range pols {
				pm, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if name, _ := pm["name"].(string); strings.EqualFold(strings.TrimSpace(name), group) {
					pm["outbound"] = selected
					changed = true
				}
			}
			if changed {
				if b, err := json.Marshal(pmap); err == nil {
					_ = s.store.SetKV(kvProfileKey, string(b))
				}
			}
		}
	}
}

// Service provides HTTP handlers for storage, profile, subscriptions, and groups.
type Service struct {
	store           *storage.Store
	client          *http.Client
	OnConfigChanged func()
	OnSubRefreshed  func()
}

func (s *Service) notifyConfigChanged() {
	if s.OnConfigChanged != nil {
		go s.OnConfigChanged()
	}
}

// NewService creates a configapi Service.
func NewService(store *storage.Store) *Service {
	return &Service{
		store: store,
		client: &http.Client{
			Timeout: 60 * time.Second,
		},
	}
}

// HandleStorage handles GET/PUT/PATCH /api/storage for frontend settings persistence.
func (s *Service) HandleStorage(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		kv, err := s.store.GetAllKV()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, kv)
	case http.MethodPut, http.MethodPatch:
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		for k, v := range payload {
			if strings.HasPrefix(k, "__internal_") {
				continue
			}
			if v == nil {
				_ = s.store.DeleteKV(k)
				continue
			}
			str, ok := v.(string)
			if !ok {
				b, _ := json.Marshal(v)
				str = string(b)
			}
			_ = s.store.SetKV(k, str)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func mergeDefaultPolicies(existing []any, defaults []any) []any {
	seen := map[string]bool{}
	for _, pol := range existing {
		if pm, ok := pol.(map[string]any); ok {
			if name, _ := pm["name"].(string); name != "" {
				seen[strings.ToLower(name)] = true
			}
		}
	}
	out := append([]any{}, existing...)
	for _, pol := range defaults {
		if pm, ok := pol.(map[string]any); ok {
			if name, _ := pm["name"].(string); name != "" && !seen[strings.ToLower(name)] {
				out = append(out, pol)
				seen[strings.ToLower(name)] = true
			}
		}
	}
	return out
}

// GetProfile loads the saved profile or returns defaults.
func (s *Service) GetProfile() engine.Profile {
	def := engine.DefaultProfile()
	p := def
	raw, ok, err := s.store.GetKV(kvProfileKey)
	if err == nil && ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &p)
	}
	if len(p.Routing.Policies) == 0 {
		p.Routing.Policies = def.Routing.Policies
	} else if m, ok := p.Routing.Policies[0].(map[string]any); ok {
		if _, hasRS := m["rulesets"]; !hasRS {
			p.Routing.Policies = def.Routing.Policies
		} else {
			p.Routing.Policies = mergeDefaultPolicies(p.Routing.Policies, def.Routing.Policies)
		}
	}
	return p
}

func (s *Service) getProfileMap() map[string]any {
	def := engine.DefaultProfile()
	defBytes, _ := json.Marshal(def)
	merged := map[string]any{}
	_ = json.Unmarshal(defBytes, &merged)

	raw, ok, err := s.store.GetKV(kvProfileKey)
	if err == nil && ok && raw != "" {
		var saved map[string]any
		if json.Unmarshal([]byte(raw), &saved) == nil {
			deepMergeMap(merged, saved)
		}
	}
	if routing, ok := merged["routing"].(map[string]any); ok {
		defRouting := map[string]any{}
		if b, err := json.Marshal(def.Routing); err == nil && json.Unmarshal(b, &defRouting) == nil {
			if defPols, ok := defRouting["policies"].([]any); ok {
				if pols, ok := routing["policies"].([]any); !ok || len(pols) == 0 {
					routing["policies"] = defPols
				} else {
					routing["policies"] = mergeDefaultPolicies(pols, defPols)
				}
			}
		}
	}
	return merged
}

func deepMergeMap(dst, src map[string]any) {
	for k, v := range src {
		if srcMap, ok := v.(map[string]any); ok {
			if dstMap, ok2 := dst[k].(map[string]any); ok2 {
				deepMergeMap(dstMap, srcMap)
				continue
			}
		}
		dst[k] = v
	}
}

func (s *Service) profileResponse(p engine.Profile) map[string]any {
	groups, _ := s.store.ListGroups()
	nodes, _ := s.store.ListNodes(true)
	subs, _ := s.store.ListSubscriptions()
	pmap := s.getProfileMap()
	return map[string]any{
		"profile":        pmap,
		"kernel":         p.Kernel,
		"controllerAddr": p.ControllerAddr,
		"tunEnable":      p.TunEnable,
		"tunStack":       p.TunStack,
		"mixedPort":      p.MixedPort,
		"directDns":      p.DirectDNS,
		"proxyDns":       p.ProxyDNS,
		"ipv6":           p.IPv6,
		"sniffer":        p.SnifferEnabled(),
		"dns":            pmap["dns"],
		"rules":          pmap["rules"],
		"routing":        pmap["routing"],
		"updates":        pmap["updates"],
		"groups":         groups,
		"availableNodes": nodes,
		"subscriptions":  subs,
	}
}

// HandleProfile handles GET/PUT/PATCH /api/jbox/profile.
func (s *Service) HandleProfile(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, s.profileResponse(s.GetProfile()))
	case http.MethodPut, http.MethodPost, http.MethodPatch:
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		var incoming map[string]any
		if err := json.Unmarshal(body, &incoming); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if wrapped, ok := incoming["profile"].(map[string]any); ok {
			incoming = wrapped
		}
		merged := s.getProfileMap()
		deepMergeMap(merged, incoming)
		b, _ := json.Marshal(merged)
		if err := s.store.SetKV(kvProfileKey, string(b)); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.notifyConfigChanged()
		writeJSON(w, http.StatusOK, s.profileResponse(s.GetProfile()))
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleProfileDefaults handles GET /api/jbox/profile/defaults.
func (s *Service) HandleProfileDefaults(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, engine.DefaultProfile())
}

type subURLEntry struct {
	URL     string `json:"url"`
	Enabled bool   `json:"enabled"`
}

func pickSubscriptionURL(urlStr string, urls []string, entries []subURLEntry) string {
	if u := strings.TrimSpace(urlStr); u != "" {
		return u
	}
	for _, u := range urls {
		if t := strings.TrimSpace(u); t != "" {
			return t
		}
	}
	for _, e := range entries {
		if e.Enabled && strings.TrimSpace(e.URL) != "" {
			return strings.TrimSpace(e.URL)
		}
	}
	for _, e := range entries {
		if strings.TrimSpace(e.URL) != "" {
			return strings.TrimSpace(e.URL)
		}
	}
	return ""
}

// HandleSubscriptions handles GET/POST /api/jbox/subscriptions.
func (s *Service) HandleSubscriptions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		list, err := s.store.ListSubscriptions()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"subscriptions": list})
	case http.MethodPost:
		var req struct {
			Name          string          `json:"name"`
			URL           string          `json:"url"`
			URLs          []string        `json:"urls"`
			URLEntries    []subURLEntry   `json:"urlEntries"`
			Enabled       *bool           `json:"enabled"`
			AutoUpdate    json.RawMessage `json:"autoUpdate"`
			RenameOptions map[string]any  `json:"renameOptions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		subURL := pickSubscriptionURL(req.URL, req.URLs, req.URLEntries)
		auCfg := storage.AutoUpdateConfig{Enabled: false, Days: 1, Hour: 4, Mode: "days"}
		if len(req.AutoUpdate) > 0 {
			var bVal bool
			if json.Unmarshal(req.AutoUpdate, &bVal) == nil {
				auCfg.Enabled = bVal
			} else {
				_ = json.Unmarshal(req.AutoUpdate, &auCfg)
			}
		}
		renameOpts := req.RenameOptions
		if renameOpts == nil {
			renameOpts = DefaultRenameOptions()
		}
		sub := storage.Subscription{
			ID:            uuid.NewString(),
			Name:          strings.TrimSpace(req.Name),
			URL:           subURL,
			Enabled:       req.Enabled == nil || *req.Enabled,
			AutoUpdate:    auCfg,
			RenameOptions: renameOpts,
		}
		if sub.Name == "" {
			sub.Name = "Subscription"
		}
		if err := s.store.UpsertSubscription(sub); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if sub.URL != "" {
			_ = s.fetchAndSaveSub(sub)
		}
		list, _ := s.store.ListSubscriptions()
		for _, item := range list {
			if item.ID == sub.ID {
				sub = item
				break
			}
		}
		s.notifyConfigChanged()
		writeJSON(w, http.StatusOK, map[string]any{"subscription": sub, "subscriptions": list})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleSubscriptionByID handles PUT/PATCH/DELETE /api/jbox/subscriptions/{id} and POST /api/jbox/subscriptions/{id}/refresh.
func (s *Service) HandleSubscriptionByID(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if id == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "missing subscription id"})
		return
	}
	if strings.HasSuffix(r.URL.Path, "/refresh") && r.Method == http.MethodPost {
		subs, err := s.store.ListSubscriptions()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		for _, sub := range subs {
			if sub.ID == id {
				if err := s.fetchAndSaveSub(sub); err != nil {
					writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
					return
				}
				writeJSON(w, http.StatusOK, map[string]any{"ok": true})
				return
			}
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "subscription not found"})
		return
	}

	if r.Method == http.MethodPut || r.Method == http.MethodPatch {
		subs, _ := s.store.ListSubscriptions()
		var existing *storage.Subscription
		for i := range subs {
			if subs[i].ID == id {
				existing = &subs[i]
				break
			}
		}
		if existing == nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "subscription not found"})
			return
		}
		var req struct {
			Name          *string         `json:"name"`
			URL           *string         `json:"url"`
			URLs          []string        `json:"urls"`
			URLEntries    []subURLEntry   `json:"urlEntries"`
			Enabled       *bool           `json:"enabled"`
			AutoUpdate    json.RawMessage `json:"autoUpdate"`
			RenameOptions map[string]any  `json:"renameOptions"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		oldName := existing.Name
		if req.Name != nil && strings.TrimSpace(*req.Name) != "" {
			existing.Name = strings.TrimSpace(*req.Name)
		}
		oldURL := existing.URL
		if req.URL != nil || len(req.URLs) > 0 || len(req.URLEntries) > 0 {
			var rawURL string
			if req.URL != nil {
				rawURL = *req.URL
			}
			if picked := pickSubscriptionURL(rawURL, req.URLs, req.URLEntries); picked != "" || req.URL != nil {
				existing.URL = picked
			}
		}
		if req.Enabled != nil {
			existing.Enabled = *req.Enabled
		}
		if req.RenameOptions != nil {
			existing.RenameOptions = req.RenameOptions
		}
		if len(req.AutoUpdate) > 0 {
			var bVal bool
			if json.Unmarshal(req.AutoUpdate, &bVal) == nil {
				existing.AutoUpdate.Enabled = bVal
			} else {
				_ = json.Unmarshal(req.AutoUpdate, &existing.AutoUpdate)
			}
		}
		if err := s.store.UpsertSubscription(*existing); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		if existing.URL != "" && existing.URL != oldURL {
			_ = s.fetchAndSaveSub(*existing)
		} else if req.RenameOptions != nil || existing.Name != oldName {
			allNodes, _ := s.store.ListNodes(false)
			var subNodes []storage.Node
			for _, n := range allNodes {
				if n.SubID == existing.ID {
					subNodes = append(subNodes, n)
				}
			}
			if len(subNodes) > 0 {
				kept, _, _ := ApplyRenameOptions(existing.Name, subNodes, existing.RenameOptions)
				existing.NodeCount = len(kept)
				_ = s.store.UpsertSubscription(*existing)
				_ = s.store.ReplaceSubNodes(existing.ID, kept)
			} else if existing.URL != "" {
				_ = s.fetchAndSaveSub(*existing)
			}
		}
		list, _ := s.store.ListSubscriptions()
		for _, item := range list {
			if item.ID == existing.ID {
				*existing = item
				break
			}
		}
		s.notifyConfigChanged()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "subscription": *existing, "subscriptions": list})
		return
	}

	if r.Method == http.MethodDelete {
		if err := s.store.DeleteSubscription(id); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.notifyConfigChanged()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (s *Service) doFetchSub(rawURL string, client *http.Client) ([]byte, error) {
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "clash-verge/v1.7.7")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 16<<20))
}

func (s *Service) fetchAndSaveSub(sub storage.Subscription) error {
	body, err := s.doFetchSub(sub.URL, s.client)
	if err != nil {
		// Fallback to local kernel mixed proxy when direct fetch is blocked/reset (e.g. EOF from GFW/CF).
		mixedPort := s.GetProfile().MixedPort
		if mixedPort <= 0 {
			mixedPort = 7890
		}
		if proxyURL, perr := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", mixedPort)); perr == nil {
			proxyClient := &http.Client{
				Timeout: 45 * time.Second,
				Transport: &http.Transport{
					Proxy:             http.ProxyURL(proxyURL),
					DisableKeepAlives: true,
				},
			}
			if pBody, perr2 := s.doFetchSub(sub.URL, proxyClient); perr2 == nil {
				body, err = pBody, nil
			}
		}
	}
	if err != nil {
		sub.LastError = err.Error()
		_ = s.store.UpsertSubscription(sub)
		return err
	}
	nodes, err := ParseSubscriptionContent(sub.ID, string(body))
	if err != nil {
		sub.LastError = err.Error()
		_ = s.store.UpsertSubscription(sub)
		return err
	}
	kept, _, _ := ApplyRenameOptions(sub.Name, nodes, sub.RenameOptions)
	sub.LastError = ""
	sub.NodeCount = len(kept)
	_ = s.store.UpsertSubscription(sub)
	err = s.store.ReplaceSubNodes(sub.ID, kept)
	if err == nil && s.OnSubRefreshed != nil {
		go s.OnSubRefreshed()
	}
	return err
}

// HandleGroups handles GET/PUT /api/jbox/groups.
func (s *Service) HandleGroups(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		groups, err := s.store.ListGroups()
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		nodes, _ := s.store.ListNodes(true)
		subs, _ := s.store.ListSubscriptions()
		availGroups := make([]string, 0, len(groups))
		for _, g := range groups {
			if g.Kind == "" && g.Name != "" {
				availGroups = append(availGroups, g.Name)
			}
		}
		rawGroups := make([]any, 0, len(groups))
		for _, g := range groups {
			if g.Raw != nil {
				rawGroups = append(rawGroups, g.Raw)
			} else {
				rawGroups = append(rawGroups, g)
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"groups":          rawGroups,
			"availableGroups": availGroups,
			"availableNodes":  nodes,
			"subscriptions":   subs,
			"bandwidth":       map[string]any{},
			"types":           []string{"selector", "urltest", "failover", "loadbalance"},
		})
	case http.MethodPut:
		var req struct {
			Groups []map[string]any `json:"groups"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		if err := s.store.ReplaceRawGroups(req.Groups); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		s.notifyConfigChanged()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "groups": req.Groups})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandleConfigPreview handles GET /api/jbox/config/preview.
func (s *Service) HandleConfigPreview(w http.ResponseWriter, r *http.Request) {
	profile := s.GetProfile()
	nodes, _ := s.store.ListNodes(true)
	groups, _ := s.store.ListGroups()

	if profile.Kernel == "mihomo" {
		raw, err := engine.BuildMihomoYAML(profile, nodes, groups)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"kernel": "mihomo", "format": "yaml", "content": raw})
		return
	}
	raw, err := engine.BuildSingBoxJSON(profile, nodes, groups)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"kernel": "sing-box", "format": "json", "content": raw})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
