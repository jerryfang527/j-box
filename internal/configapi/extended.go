package configapi

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

// HandleDefaultsGroups serves GET /api/jbox/defaults/groups.
func (s *Service) HandleDefaultsGroups(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"groups": []map[string]any{
			{"id": "proxy", "name": "PROXY", "type": "select"},
			{"id": "auto", "name": "AUTO", "type": "url-test"},
		},
	})
}

// HandleDefaultsRouting serves GET /api/jbox/defaults/routing.
func (s *Service) HandleDefaultsRouting(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, engine.DefaultProfile().Routing)
}

// HandleTargetRouting serves GET/POST/DELETE /api/jbox/profile/target-routing.
func (s *Service) HandleTargetRouting(w http.ResponseWriter, r *http.Request) {
	const key = "__internal_target_routing"
	switch r.Method {
	case http.MethodGet:
		raw, ok, _ := s.store.GetKV(key)
		if !ok || raw == "" {
			writeJSON(w, http.StatusOK, map[string]any{"routes": []any{}})
			return
		}
		var out any
		_ = json.Unmarshal([]byte(raw), &out)
		writeJSON(w, http.StatusOK, out)
	case http.MethodPost, http.MethodPut:
		body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		_ = s.store.SetKV(key, string(body))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	case http.MethodDelete:
		_ = s.store.DeleteKV(key)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// HandlePoliciesEntries serves GET /api/jbox/policies/entries.
func (s *Service) HandlePoliciesEntries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := strings.TrimSpace(q.Get("name"))
	tab := strings.ToLower(strings.TrimSpace(q.Get("tab")))
	if tab == "" {
		tab = "all"
	}
	search := strings.ToLower(strings.TrimSpace(q.Get("q")))
	dir := strings.ToLower(strings.TrimSpace(q.Get("dir")))
	offset := 0
	if v, err := strconv.Atoi(q.Get("offset")); err == nil && v >= 0 {
		offset = v
	}
	limit := 100
	if v, err := strconv.Atoi(q.Get("limit")); err == nil && v > 0 && v <= 500 {
		limit = v
	}

	type policyEntry struct {
		Type    string `json:"type"`
		Family  string `json:"family"`
		Content string `json:"content"`
		Source  string `json:"source"`
	}

	profile := s.GetProfile()
	fallback := name != "" && strings.EqualFold(name, profile.Routing.FallbackName)

	var allEntries []policyEntry
	missing := []string{}
	savedRulesets, _ := s.store.ListRulesets()
	rsIDByName := map[string]string{}
	for _, rs := range savedRulesets {
		rsIDByName[strings.ToLower(rs.Name)] = rs.ID
	}

	for _, pol := range profile.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		pName, _ := pm["name"].(string)
		if name != "" && !strings.EqualFold(pName, name) {
			continue
		}
		if rawRS, ok := pm["rulesets"].([]any); ok {
			for _, item := range rawRS {
				rsName, _ := item.(string)
				if rsName == "" {
					continue
				}
				added := 0
				if rid, ok := rsIDByName[strings.ToLower(rsName)]; ok {
					if full, err := s.store.GetRulesetContent(rid); err == nil && full.Content != "" {
						for _, line := range strings.Split(full.Content, "\n") {
							t := strings.TrimSpace(line)
							if t == "" || strings.HasPrefix(t, "#") {
								continue
							}
							allEntries = append(allEntries, policyEntry{
								Type:    "domain_suffix",
								Family:  "domain",
								Content: t,
								Source:  rsName,
							})
							added++
						}
					}
				}
				if added == 0 {
					for _, ds := range engine.RulesetDomainSuffixes(rsName) {
						allEntries = append(allEntries, policyEntry{
							Type:    "domain_suffix",
							Family:  "domain",
							Content: ds,
							Source:  rsName,
						})
						added++
					}
				}
				if added == 0 && strings.HasPrefix(strings.ToLower(rsName), "geoip-") {
					allEntries = append(allEntries, policyEntry{
						Type:    "ip_cidr",
						Family:  "ip",
						Content: rsName,
						Source:  rsName,
					})
					added++
				}
				if added == 0 {
					missing = append(missing, rsName)
				}
			}
		}
	}

	for _, cm := range engine.ExtractCustomRuleMaps(profile.Routing.Custom) {
		out, _ := cm["outbound"].(string)
		if name != "" && !strings.EqualFold(out, name) {
			continue
		}
		for _, field := range []struct {
			key    string
			rType  string
			family string
		}{
			{"domain", "domain", "domain"},
			{"domain_suffix", "domain_suffix", "domain"},
			{"domain_keyword", "domain_keyword", "domain"},
			{"ip_cidr", "ip_cidr", "ip"},
		} {
			if arr, ok := cm[field.key].([]any); ok {
				for _, v := range arr {
					if sv, ok := v.(string); ok && sv != "" {
						allEntries = append(allEntries, policyEntry{
							Type:    field.rType,
							Family:  field.family,
							Content: sv,
							Source:  "custom",
						})
					}
				}
			}
		}
	}

	if dir == "desc" {
		sort.Slice(allEntries, func(i, j int) bool { return allEntries[i].Content > allEntries[j].Content })
	} else {
		sort.Slice(allEntries, func(i, j int) bool { return allEntries[i].Content < allEntries[j].Content })
	}

	var filtered []policyEntry
	var domCnt, ipCnt int
	for _, e := range allEntries {
		if search != "" && !strings.Contains(strings.ToLower(e.Content), search) && !strings.Contains(strings.ToLower(e.Source), search) {
			continue
		}
		if e.Family == "ip" {
			ipCnt++
		} else {
			domCnt++
		}
		if tab == "all" || tab == e.Family {
			filtered = append(filtered, e)
		}
	}
	if filtered == nil {
		filtered = []policyEntry{}
	}
	total := len(filtered)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}
	page := filtered[offset:end]

	writeJSON(w, http.StatusOK, map[string]any{
		"counts": map[string]int{
			"all":    domCnt + ipCnt,
			"domain": domCnt,
			"ip":     ipCnt,
		},
		"entries":  page,
		"fallback": fallback,
		"hasMore":  end < total,
		"missing":  missing,
		"offset":   offset,
		"total":    total,
	})
}

// HandleRulesets serves /api/jbox/rulesets/{entries,preview,import,check,refresh,refresh/status}.
func (s *Service) HandleRulesets(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Path
	switch {
	case strings.HasSuffix(p, "/import") && r.Method == http.MethodPost:
		var req struct {
			Name     string `json:"name"`
			URL      string `json:"url"`
			Format   string `json:"format"`
			Behavior string `json:"behavior"`
			Content  string `json:"content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
		content := req.Content
		if content == "" && req.URL != "" {
			if err := s.validateSubURL(req.URL); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			if resp, err := s.subFetchClient().Get(req.URL); err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				_ = resp.Body.Close()
				content = string(b)
			}
		}
		lines := countNonEmptyLines(content)
		rs := storage.Ruleset{
			ID:         uuid.NewString(),
			Name:       req.Name,
			URL:        req.URL,
			Format:     req.Format,
			Behavior:   req.Behavior,
			EntryCount: lines,
			Content:    content,
		}
		if rs.Name == "" {
			rs.Name = "Ruleset"
		}
		if rs.Format == "" {
			rs.Format = "list"
		}
		if err := s.store.UpsertRuleset(rs); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ruleset": rs})

	case strings.HasSuffix(p, "/preview"):
		id := r.URL.Query().Get("id")
		var lines []string
		if id != "" {
			if rs, err := s.store.GetRulesetContent(id); err == nil {
				for _, l := range strings.Split(rs.Content, "\n") {
					if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
						lines = append(lines, t)
						if len(lines) >= 200 {
							break
						}
					}
				}
			}
		}
		if lines == nil {
			lines = []string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lines": lines})

	case strings.HasSuffix(p, "/refresh") && r.Method == http.MethodPost:
		list, _ := s.store.ListRulesets()
		updated := 0
		for _, rs := range list {
			if rs.URL == "" {
				continue
			}
			if err := s.validateSubURL(rs.URL); err != nil {
				continue
			}
			if resp, err := s.subFetchClient().Get(rs.URL); err == nil {
				b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
				_ = resp.Body.Close()
				rs.Content = string(b)
				rs.EntryCount = countNonEmptyLines(rs.Content)
				_ = s.store.UpsertRuleset(rs)
				updated++
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "updated": updated})

	default:
		entries, err := s.store.ListRulesets()
		if err != nil {
			entries = []storage.Ruleset{}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":      true,
			"entries": entries,
			"lines":   []string{},
			"running": false,
		})
	}
}

func countNonEmptyLines(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(t, "#") {
			n++
		}
	}
	return n
}

// HandleServersPortCheck serves GET/POST /api/jbox/servers/port-check.
func (s *Service) HandleServersPortCheck(w http.ResponseWriter, r *http.Request) {
	portStr := r.URL.Query().Get("port")
	port, _ := strconv.Atoi(portStr)
	available := false
	if port > 0 && port < 65536 {
		ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
		if err == nil {
			_ = ln.Close()
			available = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"port":      port,
		"available": available,
	})
}

// HandleSubscriptionsPreview serves POST /api/jbox/subscriptions/preview.
func (s *Service) HandleSubscriptionsPreview(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID            string         `json:"id"`
		Name          string         `json:"name"`
		URL           string         `json:"url"`
		URLs          []string       `json:"urls"`
		URLEntries    []subURLEntry  `json:"urlEntries"`
		Content       string         `json:"content"`
		RenameOptions map[string]any `json:"renameOptions"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	subURL := pickSubscriptionURL(req.URL, req.URLs, req.URLEntries)
	subName := strings.TrimSpace(req.Name)

	var nodes []storage.Node
	if strings.TrimSpace(req.Content) == "" && (req.ID != "" || subURL != "") {
		subs, _ := s.store.ListSubscriptions()
		var matchedSubID, existingURL string
		for _, sub := range subs {
			if (req.ID != "" && sub.ID == req.ID) || (req.ID == "" && subURL != "" && sub.URL == subURL) {
				matchedSubID = sub.ID
				existingURL = sub.URL
				if subName == "" {
					subName = sub.Name
				}
				if req.RenameOptions == nil {
					req.RenameOptions = sub.RenameOptions
				}
				break
			}
		}
		if matchedSubID != "" && (subURL == "" || subURL == existingURL) {
			all, _ := s.store.ListNodes(false)
			for _, n := range all {
				if n.SubID == matchedSubID {
					nodes = append(nodes, n)
				}
			}
		}
	}

	if len(nodes) == 0 {
		if strings.TrimSpace(req.Content) != "" {
			parsed, err := ParseSubscriptionContent("preview", req.Content)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			nodes = parsed
		} else if subURL != "" {
			if err := s.validateSubURL(subURL); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			httpReq, err := http.NewRequest(http.MethodGet, subURL, nil)
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			httpReq.Header.Set("User-Agent", "clash-verge/v1.7.7")
			resp, err := s.subFetchClient().Do(httpReq)
			if err != nil {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
				return
			}
			defer resp.Body.Close()
			if resp.StatusCode >= 400 {
				writeJSON(w, http.StatusBadGateway, map[string]any{"error": fmt.Sprintf("HTTP %d", resp.StatusCode)})
				return
			}
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			parsed, err := ParseSubscriptionContent("preview", string(b))
			if err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
				return
			}
			nodes = parsed
		}
	}

	kept, excludedList, disabledList := ApplyRenameOptions(subName, nodes, req.RenameOptions)
	excludedObjs := make([]map[string]any, 0, len(excludedList))
	for _, name := range excludedList {
		excludedObjs = append(excludedObjs, map[string]any{"name": name})
	}
	disabledObjs := make([]map[string]any, 0, len(disabledList))
	for _, name := range disabledList {
		disabledObjs = append(disabledObjs, map[string]any{"name": name})
	}
	isSingBox := s.GetProfile().Kernel != "mihomo"
	skippedObjs := []map[string]any{}
	outNodes := make([]map[string]any, 0, len(kept))
	previewItems := make([]map[string]any, 0, len(kept))
	for _, n := range kept {
		orig := n.Tag
		if n.Extra != nil {
			if ot, ok := n.Extra["originalTag"].(string); ok && ot != "" {
				orig = ot
			}
		}
		if isSingBox && strings.EqualFold(n.Protocol, "vless") && n.Extra != nil {
			netType, _ := n.Extra["network"].(string)
			enc, _ := n.Extra["encryption"].(string)
			if strings.EqualFold(netType, "xhttp") {
				skippedObjs = append(skippedObjs, map[string]any{
					"name":   n.Tag,
					"reason": "unsupported-transport",
					"type":   n.Protocol,
					"detail": "xhttp",
				})
				continue
			}
			if enc != "" && !strings.EqualFold(enc, "none") {
				skippedObjs = append(skippedObjs, map[string]any{
					"name":   n.Tag,
					"reason": "unsupported-transport",
					"type":   n.Protocol,
					"detail": "encryption",
				})
				continue
			}
		}
		outNodes = append(outNodes, map[string]any{
			"id":          n.ID,
			"tag":         n.Tag,
			"originalTag": orig,
			"name":        n.Tag,
			"type":        n.Protocol,
			"protocol":    n.Protocol,
			"server":      n.Server,
			"port":        n.Port,
			"rate":        1,
			"enabled":     true,
		})
		previewItems = append(previewItems, map[string]any{
			"originalTag": orig,
			"newTag":      n.Tag,
			"regionCode":  "",
			"protocol":    n.Protocol,
			"server":      n.Server,
			"port":        n.Port,
			"rate":        1,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"nodes":    outNodes,
		"count":    len(outNodes),
		"preview":  previewItems,
		"excluded": excludedObjs,
		"disabled": disabledObjs,
		"skipped":  skippedObjs,
		"groups":   []any{},
		"format":   "clash",
	})
}

// HandleSubscriptionsOrder serves PUT /api/jbox/subscriptions/order.
// It persists the caller-provided subscription ID order so later list calls
// return subscriptions in that order instead of updated_at DESC.
func (s *Service) HandleSubscriptionsOrder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPut && r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		IDs           []string `json:"ids"`
		Order         []string `json:"order"`
		Subscriptions []struct {
			ID string `json:"id"`
		} `json:"subscriptions"`
	}
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if len(strings.TrimSpace(string(body))) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}
	ids := req.IDs
	if len(ids) == 0 {
		ids = req.Order
	}
	if len(ids) == 0 {
		for _, item := range req.Subscriptions {
			ids = append(ids, item.ID)
		}
	}

	existing, err := s.store.ListSubscriptions()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	known := make(map[string]bool, len(existing))
	for _, sub := range existing {
		known[sub.ID] = true
	}

	ordered := make([]string, 0, len(existing))
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || !known[id] {
			continue
		}
		seen[id] = true
		ordered = append(ordered, id)
	}
	changed := len(ordered) > 0
	// Append subscriptions the client did not mention so the persisted order
	// stays complete (avoids silently hiding newly created subscriptions).
	for _, sub := range existing {
		if !seen[sub.ID] {
			ordered = append(ordered, sub.ID)
		}
	}

	if changed {
		if b, mErr := json.Marshal(ordered); mErr == nil {
			if err := s.store.SetKV(kvSubOrderKey, string(b)); err != nil {
				writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				return
			}
		}
	}

	list, _ := s.listSubscriptionsOrdered()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"applied":       changed,
		"changed":       changed,
		"order":         ordered,
		"subscriptions": list,
	})
}

// kvSubOrderKey stores the persisted subscription display order (JSON array of IDs).
const kvSubOrderKey = "__internal_sub_order"

// listSubscriptionsOrdered returns subscriptions sorted by the persisted order,
// falling back to the store's default ordering for unlisted entries.
func (s *Service) listSubscriptionsOrdered() ([]storage.Subscription, error) {
	subs, err := s.store.ListSubscriptions()
	if err != nil {
		return nil, err
	}
	raw, ok, kerr := s.store.GetKV(kvSubOrderKey)
	if kerr != nil || !ok || raw == "" {
		return subs, nil
	}
	var ids []string
	if json.Unmarshal([]byte(raw), &ids) != nil || len(ids) == 0 {
		return subs, nil
	}
	rank := make(map[string]int, len(ids))
	for i, id := range ids {
		rank[id] = i
	}
	sort.SliceStable(subs, func(i, j int) bool {
		ri, iOK := rank[subs[i].ID]
		rj, jOK := rank[subs[j].ID]
		switch {
		case iOK && jOK:
			return ri < rj
		case iOK:
			return true
		case jOK:
			return false
		}
		return false
	})
	return subs, nil
}

// HandleSubscriptionsUpdates serves GET /api/jbox/subscriptions/updates.
func (s *Service) HandleSubscriptionsUpdates(w http.ResponseWriter, r *http.Request) {
	subs, _ := s.store.ListSubscriptions()
	writeJSON(w, http.StatusOK, map[string]any{
		"updates":       []any{},
		"subscriptions": subs,
		"checkedAt":     time.Now().UTC().Format(time.RFC3339),
	})
}

// HandleSubscriptionShares serves /api/jbox/subscription-shares*.
func (s *Service) HandleSubscriptionShares(w http.ResponseWriter, r *http.Request) {
	const key = "__internal_sub_shares"
	raw, _, _ := s.store.GetKV(key)
	var shares []map[string]any
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &shares)
	}
	if shares == nil {
		shares = []map[string]any{}
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
	case http.MethodPost:
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req == nil {
			req = map[string]any{}
		}
		req["id"] = uuid.NewString()
		req["createdAt"] = time.Now().UTC().Format(time.RFC3339)
		shares = append(shares, req)
		b, _ := json.Marshal(shares)
		_ = s.store.SetKV(key, string(b))
		writeJSON(w, http.StatusOK, req)
	case http.MethodDelete:
		id := r.PathValue("id")
		filtered := make([]map[string]any, 0, len(shares))
		for _, sh := range shares {
			if sh["id"] != id {
				filtered = append(filtered, sh)
			}
		}
		b, _ := json.Marshal(filtered)
		_ = s.store.SetKV(key, string(b))
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "shares": shares})
	}
}

// Unused import guard for storage.Subscription if needed.
var _ = storage.Subscription{}
