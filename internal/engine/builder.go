package engine

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"jbox/internal/storage"
)

// DNSModeSystem is the DirectDNS sentinel meaning "use the OS resolver".
const DNSModeSystem = "system"

// RulesetCacheDir is the default directory holding locally cached sing-box
// binary rule-sets (<tag>.srs). BuildSingBoxJSON prefers a non-empty local
// file over a remote download so a cold start / weak network never blocks
// sing-box startup on an unreachable CDN. Override via Profile.RulesetCacheDir
// or by setting this package variable (e.g. in tests).
var RulesetCacheDir = "/opt/jbox/data/rulesets"

// localRulesetPath returns the cached local rule-set path for tag when a
// non-empty <tag>.srs file exists in dir, otherwise "".
func localRulesetPath(dir, tag string) string {
	if dir == "" || tag == "" {
		return ""
	}
	p := filepath.Join(dir, tag+".srs")
	info, err := os.Stat(p)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return ""
	}
	return p
}

// CollectDirectHosts extracts unique, sorted, non-IP server hostnames from
// nodes. These are injected into sing-box DNS rules so proxy node domains are
// always resolved via direct-dns, preventing a cold-start DNS deadlock where
// resolving the node domain itself requires the proxy that is not yet up.
func CollectDirectHosts(nodes []storage.Node) []string {
	seen := make(map[string]struct{}, len(nodes))
	out := make([]string, 0, len(nodes))
	for _, n := range nodes {
		srv := strings.TrimSpace(n.Server)
		if srv == "" {
			continue
		}
		host := strings.Trim(srv, "[]")
		if net.ParseIP(host) != nil {
			continue
		}
		host = strings.ToLower(host)
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	sort.Strings(out)
	return out
}

// ProfileDNS defines the nested DNS settings expected by the frontend Routing/DNS pages.
type ProfileDNS struct {
	Direct         string `json:"direct"`
	DirectProtocol string `json:"directProtocol"`
	DirectPort     int    `json:"directPort"`
	DirectExtras   []any  `json:"directExtras"`
	Proxy          string `json:"proxy"`
	ProxyProtocol  string `json:"proxyProtocol"`
	ProxyPort      int    `json:"proxyPort"`
	ProxyExtras    []any  `json:"proxyExtras"`
	FakeIP         bool   `json:"fakeIp"`
}

// ProfileRules defines the nested routing rule flags expected by the frontend.
type ProfileRules struct {
	BypassLAN bool           `json:"bypassLan"`
	BypassCN  bool           `json:"bypassCn"`
	Final     string         `json:"final"`
	Flags     map[string]any `json:"flags,omitempty"`
}

// ProfileRouting defines the nested routing object expected by RoutingPage/PoliciesCard.
type ProfileRouting struct {
	DNS          ProfileDNS   `json:"dns"`
	Rules        ProfileRules `json:"rules"`
	Policies     []any        `json:"policies"`
	Custom       any          `json:"custom"`
	FallbackName string       `json:"fallbackName"`
}

// OpenboxUpdateSchedule defines automatic update schedule settings.
type OpenboxUpdateSchedule struct {
	Auto bool `json:"auto"`
	Days int  `json:"days"`
	Hour int  `json:"hour"`
}

// ProfileUpdates holds update schedules inside Profile.
type ProfileUpdates struct {
	Openbox OpenboxUpdateSchedule `json:"jbox"`
}

// ChainProxy defines a chained (dialer-proxy / detour) landing proxy configured in Jbox.
type ChainProxy struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Link     string `json:"link"`
	Upstream string `json:"upstream"`
	Enabled  bool   `json:"enabled"`
}

// Profile defines the user-configurable proxy, DNS, and routing profile.
type Profile struct {
	Kernel         string         `json:"kernel"`         // "sing-box" or "mihomo"
	ControllerAddr string         `json:"controllerAddr"` // default "127.0.0.1:9090"
	ControllerSec  string         `json:"controllerSecret"`
	TunEnable      bool           `json:"tunEnable"`
	TunStack       string         `json:"tunStack"` // "system", "gvisor", "mixed"
	MixedPort      int            `json:"mixedPort"`
	DirectDNS      string         `json:"directDns"`
	ProxyDNS       string         `json:"proxyDns"`
	IPv6           bool           `json:"ipv6"`
	Sniffer        *bool          `json:"sniffer"`
	DNS            ProfileDNS     `json:"dns"`
	Rules          ProfileRules   `json:"rules"`
	Routing        ProfileRouting    `json:"routing"`
	Updates        ProfileUpdates    `json:"updates"`
	ChainProxies   []ChainProxy      `json:"chainProxies,omitempty"`
	Selections     map[string]string `json:"selections,omitempty"`
	// RulesetCacheDir optionally overrides the local .srs cache directory used
	// by BuildSingBoxJSON; empty falls back to the package RulesetCacheDir.
	RulesetCacheDir string `json:"rulesetCacheDir,omitempty"`
}

func parseChainProxyLink(raw string) (proto, server string, port int, user, pass string, useTLS bool, ok bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", 0, "", "", false, false
	}
	if !strings.Contains(s, "://") {
		s = "socks5://" + s
	}
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" {
		return "", "", 0, "", "", false, false
	}
	scheme := strings.ToLower(u.Scheme)
	switch scheme {
	case "socks5", "socks5h", "socks":
		proto = "socks5"
	case "http":
		proto = "http"
	case "https":
		proto = "http"
		useTLS = true
	default:
		return "", "", 0, "", "", false, false
	}
	port = 1080
	if proto == "http" {
		port = 80
		if useTLS {
			port = 443
		}
	}
	if pStr := u.Port(); pStr != "" {
		if pv, err := strconv.Atoi(pStr); err == nil && pv > 0 && pv <= 65535 {
			port = pv
		}
	}
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	return proto, u.Hostname(), port, user, pass, useTLS, true
}

// SnifferEnabled reports whether domain sniffing is enabled (defaults to true).
func (p Profile) SnifferEnabled() bool {
	if p.Sniffer == nil {
		return true
	}
	return *p.Sniffer
}

func boolPtr(v bool) *bool { return &v }

// DefaultProfile returns a sensible baseline profile matching Jbox defaults.
func DefaultProfile() Profile {
	dns := ProfileDNS{
		Direct:         "223.5.5.5",
		DirectProtocol: "udp",
		DirectPort:     53,
		DirectExtras:   []any{},
		Proxy:          "1.1.1.1",
		ProxyProtocol:  "tcp",
		ProxyPort:      53,
		ProxyExtras:    []any{},
		FakeIP:         false,
	}
	rules := ProfileRules{
		BypassLAN: true,
		BypassCN:  true,
		Final:     "proxy",
		Flags:     map[string]any{},
	}
	return Profile{
		Kernel:         "sing-box",
		ControllerAddr: "127.0.0.1:9090",
		TunEnable:      true,
		TunStack:       "mixed",
		MixedPort:      7890,
		DirectDNS:      "223.5.5.5",
		ProxyDNS:       "https://dns.google/dns-query",
		IPv6:           false,
		Sniffer:        boolPtr(true),
		DNS:            dns,
		Rules:          rules,
		Routing: ProfileRouting{
			DNS:   dns,
			Rules: rules,
			Policies: []any{
				map[string]any{"id": "gemini", "name": "gemini", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-google-gemini"}},
				map[string]any{"id": "speed", "name": "Speed", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-openspeedtest"}},
				map[string]any{"id": "ai", "name": "AI", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-category-ai-!cn"}},
				map[string]any{"id": "youtube", "name": "Youtube", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-youtube"}},
				map[string]any{"id": "tiktok", "name": "TikTok", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-tiktok", "geosite-tiktok@!cn"}},
				map[string]any{"id": "netflix", "name": "Netflix", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-netflix", "geoip-netflix"}},
				map[string]any{"id": "github", "name": "Github", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-github"}},
				map[string]any{"id": "google", "name": "Google", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-google"}},
				map[string]any{"id": "microsoft", "name": "Microsoft", "enabled": true, "outbound": "直连", "rulesets": []string{"geosite-microsoft"}},
				map[string]any{"id": "apple", "name": "Apple", "enabled": true, "outbound": "直连", "rulesets": []string{"geosite-apple"}},
				map[string]any{"id": "games", "name": "Games", "enabled": true, "outbound": "直连", "rulesets": []string{"geosite-steam", "geosite-sony"}},
				map[string]any{"id": "overseas", "name": "国外", "enabled": true, "outbound": "所有-自动", "rulesets": []string{"geosite-gfw", "geoip-cloudflare", "geoip-facebook", "geoip-cloudfront", "geoip-fastly", "geoip-google", "geoip-netflix", "geoip-telegram", "geoip-tor", "geoip-twitter"}},
				map[string]any{"id": "cn", "name": "国内", "enabled": true, "outbound": "直连", "rulesets": []string{"geosite-cn", "geoip-cn", "geoip-private"}},
			},
			Custom:       []any{},
			FallbackName: "兜底-自动",
		},
		Updates: ProfileUpdates{
			Openbox: OpenboxUpdateSchedule{
				Auto: false,
				Days: 1,
				Hour: 4,
			},
		},
	}
}

func strField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func strSliceField(m map[string]any, key string) []string {
	switch arr := m[key].(type) {
	case []string:
		out := make([]string, 0, len(arr))
		for _, s := range arr {
			if s != "" {
				out = append(out, s)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(arr))
		for _, it := range arr {
			if s, ok := it.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func applySelection(obs []string, sel string) []string {
	sel = strings.TrimSpace(sel)
	if sel == "" || len(obs) <= 1 {
		return obs
	}
	found := false
	for _, c := range obs {
		if c == sel {
			found = true
			break
		}
	}
	if !found {
		return obs
	}
	reordered := make([]string, 0, len(obs))
	reordered = append(reordered, sel)
	for _, c := range obs {
		if c != sel {
			reordered = append(reordered, c)
		}
	}
	return reordered
}

func filterMembers(candidates []string, valid map[string]bool, fallback []string) []string {
	out := make([]string, 0, len(candidates))
	for _, c := range candidates {
		if valid[c] {
			out = append(out, c)
		}
	}
	if len(out) == 0 {
		return fallback
	}
	return out
}

func resolveGroupMembers(g storage.Group, nodes []storage.Node, allTags []string, groupNames ...string) []string {
	valid := map[string]bool{
		"DIRECT": true, "REJECT": true, "AUTO": true, "PROXY": true,
		"direct": true, "block": true, "auto": true, "proxy": true,
	}
	for _, t := range allTags {
		valid[t] = true
	}
	for _, gn := range groupNames {
		if gn != "" {
			valid[gn] = true
		}
	}
	if g.Mode != "dynamic" && len(g.Members) > 0 {
		return filterMembers(g.Members, valid, allTags)
	}
	if len(g.Outbounds) > 0 && len(g.Keywords) == 0 && len(g.ExcludeKeywords) == 0 && len(g.SubscriptionIDs) == 0 {
		return filterMembers(g.Outbounds, valid, allTags)
	}
	subSet := map[string]bool{}
	for _, sid := range g.SubscriptionIDs {
		subSet[sid] = true
	}
	var out []string
	for _, n := range nodes {
		if len(subSet) > 0 && !subSet[n.SubID] {
			continue
		}
		lowerTag := strings.ToLower(n.Tag)
		excluded := false
		for _, ek := range g.ExcludeKeywords {
			ek = strings.TrimSpace(strings.ToLower(ek))
			if ek != "" && strings.Contains(lowerTag, ek) {
				excluded = true
				break
			}
		}
		if excluded {
			continue
		}
		if len(g.Keywords) > 0 {
			if strings.EqualFold(g.KeywordMode, "and") {
				allMatch := true
				for _, kw := range g.Keywords {
					kw = strings.TrimSpace(strings.ToLower(kw))
					if kw != "" && !strings.Contains(lowerTag, kw) {
						allMatch = false
						break
					}
				}
				if !allMatch {
					continue
				}
			} else {
				anyMatch := false
				for _, kw := range g.Keywords {
					kw = strings.TrimSpace(strings.ToLower(kw))
					if kw != "" && strings.Contains(lowerTag, kw) {
						anyMatch = true
						break
					}
				}
				if !anyMatch {
					continue
				}
			}
		}
		out = append(out, n.Tag)
	}
	if len(out) == 0 {
		return allTags
	}
	return out
}

func dedupNodeTags(nodes []storage.Node) []storage.Node {
	out := make([]storage.Node, len(nodes))
	copy(out, nodes)
	seen := make(map[string]int, len(out))
	for i := range out {
		base := out[i].Tag
		if base == "" {
			base = fmt.Sprintf("node-%d", i+1)
		}
		if cnt, ok := seen[base]; ok {
			seen[base] = cnt + 1
			candidate := fmt.Sprintf("%s (%d)", base, cnt+1)
			for seen[candidate] > 0 {
				cnt++
				candidate = fmt.Sprintf("%s (%d)", base, cnt+1)
			}
			seen[candidate] = 1
			out[i].Tag = candidate
		} else {
			seen[base] = 1
			out[i].Tag = base
		}
	}
	return out
}

// BuildSingBoxJSON generates a sing-box JSON configuration from profile, nodes, and groups.
func BuildSingBoxJSON(p Profile, nodes []storage.Node, groups []storage.Group) (string, error) {
	nodes = dedupNodeTags(nodes)
	if p.ControllerAddr == "" {
		p.ControllerAddr = "127.0.0.1:9090"
	}
	if p.MixedPort == 0 {
		p.MixedPort = 7890
	}

	nodeTags := make([]string, 0, len(nodes))
	outbounds := []map[string]any{}
	supportedNodes := make([]storage.Node, 0, len(nodes))

	for _, n := range nodes {
		ob := buildSingBoxOutbound(n)
		if ob == nil {
			continue
		}
		nodeTags = append(nodeTags, n.Tag)
		outbounds = append(outbounds, ob)
		supportedNodes = append(supportedNodes, n)
	}
	nodes = supportedNodes

	var sbChainTags []string
	for _, cp := range p.ChainProxies {
		if !cp.Enabled || strings.TrimSpace(cp.Name) == "" {
			continue
		}
		proto, srv, prt, user, pass, useTLS, ok := parseChainProxyLink(cp.Link)
		if !ok {
			continue
		}
		sbType := "socks"
		if proto == "http" {
			sbType = "http"
		}
		ob := map[string]any{
			"type":        sbType,
			"tag":         cp.Name,
			"server":      srv,
			"server_port": prt,
		}
		if user != "" {
			ob["username"] = user
		}
		if pass != "" {
			ob["password"] = pass
		}
		if useTLS {
			ob["tls"] = map[string]any{"enabled": true, "insecure": true}
		}
		if up := strings.TrimSpace(cp.Upstream); up != "" && up != "直连" && up != "DIRECT" && up != "direct" {
			ob["detour"] = up
		}
		outbounds = append(outbounds, ob)
		sbChainTags = append(sbChainTags, cp.Name)
	}

	if len(nodeTags) == 0 {
		nodeTags = []string{"direct"}
	}

	selectorOutbounds := append(append([]string{"auto"}, sbChainTags...), nodeTags...)
	proxyGroup := map[string]any{
		"type":      "selector",
		"tag":       "proxy",
		"outbounds": selectorOutbounds,
	}
	autoGroup := map[string]any{
		"type":      "urltest",
		"tag":       "auto",
		"outbounds": nodeTags,
		"url":       "http://www.gstatic.com/generate_204",
		"interval":  "5m",
	}

	allOutbounds := []map[string]any{proxyGroup, autoGroup}
	var sbGroupNames []string
	for _, g := range groups {
		if g.Name != "" {
			sbGroupNames = append(sbGroupNames, g.Name)
		}
	}
	for _, g := range groups {
		if !g.Enabled || g.Kind == "direct" || g.Kind == "block" || g.Type == "direct" || g.Type == "block" {
			continue
		}
		if g.Type == "failover" && g.Raw != nil {
			if rawLanes, ok := g.Raw["lanes"].([]any); ok && len(rawLanes) > 0 {
				var laneRefs []string
				for _, rl := range rawLanes {
					lm, ok := rl.(map[string]any)
					if !ok {
						continue
					}
					lid, _ := lm["id"].(string)
					if lid == "" {
						continue
					}
					lType, _ := lm["type"].(string)
					if lType == "" || lType == "select" || lType == "selector" {
						lType = "selector"
					} else {
						lType = "urltest"
					}
					lg := storage.Group{
						ID:              lid,
						Name:            lid,
						Type:            lType,
						Mode:            strField(lm, "mode"),
						Enabled:         true,
						Members:         strSliceField(lm, "members"),
						Keywords:        strSliceField(lm, "keywords"),
						ExcludeKeywords: strSliceField(lm, "excludeKeywords"),
						SubscriptionIDs: strSliceField(lm, "subscriptionIds"),
						KeywordMode:     strField(lm, "keywordMode"),
					}
					lMembers := resolveGroupMembers(lg, nodes, nodeTags)
					if len(lMembers) == 1 {
						laneRefs = append(laneRefs, lMembers[0])
					} else if len(lMembers) > 1 {
						subTag := "__fo:" + g.ID + ":" + lid
						if lType == "selector" && len(p.Selections) > 0 {
							lMembers = applySelection(lMembers, p.Selections[subTag])
						}
						subEntry := map[string]any{
							"type":      lType,
							"tag":       subTag,
							"outbounds": lMembers,
						}
						if lType == "selector" && len(lMembers) > 0 {
							subEntry["default"] = lMembers[0]
						}
						allOutbounds = append(allOutbounds, subEntry)
						laneRefs = append(laneRefs, subTag)
					}
				}
				if len(laneRefs) > 0 {
					if len(p.Selections) > 0 {
						laneRefs = applySelection(laneRefs, p.Selections[g.Name])
					}
					allOutbounds = append(allOutbounds, map[string]any{
						"type":      "selector",
						"tag":       g.Name,
						"outbounds": laneRefs,
						"default":   laneRefs[0],
					})
					continue
				}
			}
		}
		gType := g.Type
		switch gType {
		case "", "select", "failover", "fallback", "loadbalance", "load-balance":
			gType = "selector"
		case "url-test":
			gType = "urltest"
		}
		obs := resolveGroupMembers(g, nodes, nodeTags, sbGroupNames...)
		if gType == "selector" && len(p.Selections) > 0 {
			obs = applySelection(obs, p.Selections[g.Name])
		}
		obEntry := map[string]any{
			"type":      gType,
			"tag":       g.Name,
			"outbounds": obs,
		}
		if gType == "selector" && len(obs) > 0 {
			obEntry["default"] = obs[0]
		}
		allOutbounds = append(allOutbounds, obEntry)
	}
	seenSB := map[string]bool{"proxy": true, "auto": true, "direct": true, "block": true}
	enabledSB := map[string]bool{"direct": true, "block": true, "auto": true, "proxy": true}
	sbChoices := []string{"direct"}
	for _, g := range groups {
		seenSB[g.Name] = true
		if !g.Enabled || g.Kind == "direct" || g.Type == "direct" {
			continue
		}
		if g.Kind == "block" || g.Type == "block" {
			sbChoices = append(sbChoices, "block")
			continue
		}
		enabledSB[g.Name] = true
		sbChoices = append(sbChoices, g.Name)
	}
	for _, cn := range sbChainTags {
		seenSB[cn] = true
		enabledSB[cn] = true
		sbChoices = append(sbChoices, cn)
	}
	if len(sbChoices) == 1 {
		sbChoices = append(sbChoices, "auto", "block")
	}
	defaultProxySB := "auto"
	for _, c := range sbChoices {
		if c != "direct" && c != "block" {
			defaultProxySB = c
			break
		}
	}
	for _, pol := range p.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" || seenSB[name] {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		seenSB[name] = true
		obs := append([]string{}, sbChoices...)
		defOut := strings.TrimSpace(p.Selections[name])
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "outbound"))
		}
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "group"))
		}
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "target"))
		}
		if defOut != "" && defOut != name {
			switch strings.ToUpper(defOut) {
			case "DIRECT", "直连":
				defOut = "direct"
			case "REJECT", "BLOCK", "拒绝":
				defOut = "block"
			case "PROXY":
				defOut = "proxy"
			case "AUTO":
				defOut = "auto"
			}
			if !enabledSB[defOut] {
				defOut = defaultProxySB
			}
			if enabledSB[defOut] {
				reordered := []string{defOut}
				for _, c := range obs {
					if c != defOut {
						reordered = append(reordered, c)
					}
				}
				obs = reordered
			}
		}
		sbSel := map[string]any{
			"type":      "selector",
			"tag":       name,
			"outbounds": obs,
		}
		if len(obs) > 0 {
			sbSel["default"] = obs[0]
		}
		allOutbounds = append(allOutbounds, sbSel)
	}
	sbFallbackName := strings.TrimSpace(p.Routing.FallbackName)
	if sbFallbackName == "" {
		sbFallbackName = "兜底-自动"
	}
	if !seenSB[sbFallbackName] {
		seenSB[sbFallbackName] = true
		fbObs := append([]string{}, sbChoices...)
		defOut := "所有-自动"
		if strings.EqualFold(p.Routing.Rules.Final, "direct") || p.Routing.Rules.Final == "直连" || strings.EqualFold(p.Rules.Final, "direct") {
			defOut = "direct"
		} else if !enabledSB[defOut] {
			defOut = defaultProxySB
		}
		if enabledSB[defOut] {
			reordered := []string{defOut}
			for _, c := range fbObs {
				if c != defOut {
					reordered = append(reordered, c)
				}
			}
			fbObs = reordered
		}
		fbSel := map[string]any{
			"type":      "selector",
			"tag":       sbFallbackName,
			"outbounds": fbObs,
		}
		if len(fbObs) > 0 {
			fbSel["default"] = fbObs[0]
		}
		allOutbounds = append(allOutbounds, fbSel)
	}
	for i := 0; i < 16; i++ {
		allOutbounds = append(allOutbounds, map[string]any{
			"type":      "selector",
			"tag":       fmt.Sprintf("__AI_PROBE_%d__", i),
			"outbounds": nodeTags,
		})
	}
	allOutbounds = append(allOutbounds, outbounds...)
	allOutbounds = append(allOutbounds,
		map[string]any{"type": "direct", "tag": "direct"},
		map[string]any{"type": "block", "tag": "block"},
	)

	inbounds := []map[string]any{
		{
			"type":        "mixed",
			"tag":         "mixed-in",
			"listen":      "0.0.0.0",
			"listen_port": p.MixedPort,
		},
	}
	for i := 0; i < 16; i++ {
		inbounds = append(inbounds, map[string]any{
			"type":        "mixed",
			"tag":         fmt.Sprintf("ai-probe-in-%d", i),
			"listen":      "127.0.0.1",
			"listen_port": 17890 + i,
		})
	}
	if p.TunEnable {
		stack := p.TunStack
		if stack == "" {
			stack = "mixed"
		}
		inbounds = append(inbounds, map[string]any{
			"type":           "tun",
			"tag":            "tun-in",
			"interface_name": "tun0",
			"address":        []string{"172.19.0.1/30"},
			"auto_route":     true,
			"auto_redirect":  true,
			"strict_route":   true,
			"stack":          stack,
		})
	}

	var sbRules []map[string]any
	if p.SnifferEnabled() {
		sbRules = append(sbRules,
			map[string]any{"action": "sniff"},
			map[string]any{"protocol": "dns", "action": "hijack-dns"},
		)
	} else {
		sbRules = append(sbRules,
			map[string]any{"port": 53, "action": "hijack-dns"},
		)
	}
	for i := 0; i < 16; i++ {
		sbRules = append(sbRules, map[string]any{
			"inbound":  []string{fmt.Sprintf("ai-probe-in-%d", i)},
			"outbound": fmt.Sprintf("__AI_PROBE_%d__", i),
		})
	}
	if p.Rules.BypassLAN || p.Routing.Rules.BypassLAN {
		sbRules = append(sbRules, map[string]any{"ip_is_private": true, "outbound": "direct"})
	}
	sbRules = append(sbRules, map[string]any{"network": "udp", "port": 123, "outbound": "direct"})
	for _, cm := range ExtractCustomRuleMaps(p.Routing.Custom) {
		if en, has := cm["enabled"].(bool); has && !en {
			continue
		}
		out := mapTargetOutbound(strField(cm, "outbound"), false, enabledSB)
		rule := map[string]any{"outbound": out}
		hasMatch := false
		if ds := strSliceField(cm, "domain_suffix"); len(ds) > 0 {
			rule["domain_suffix"] = ds
			hasMatch = true
		}
		if dm := strSliceField(cm, "domain"); len(dm) > 0 {
			rule["domain"] = dm
			hasMatch = true
		}
		if dk := strSliceField(cm, "domain_keyword"); len(dk) > 0 {
			rule["domain_keyword"] = dk
			hasMatch = true
		}
		if ip := strSliceField(cm, "ip_cidr"); len(ip) > 0 {
			rule["ip_cidr"] = ip
			hasMatch = true
		}
		if hasMatch {
			sbRules = append(sbRules, rule)
		}
	}

	rsSeen := map[string]bool{}
	var ruleSets []map[string]any
	cacheDir := p.RulesetCacheDir
	if cacheDir == "" {
		cacheDir = RulesetCacheDir
	}
	addRuleSet := func(tag string) {
		if tag == "" || rsSeen[tag] {
			return
		}
		if u := singBoxRulesetURL(tag); u != "" {
			rsSeen[tag] = true
			if lp := localRulesetPath(cacheDir, tag); lp != "" {
				ruleSets = append(ruleSets, map[string]any{
					"tag":    tag,
					"type":   "local",
					"format": "binary",
					"path":   lp,
				})
				return
			}
			ruleSets = append(ruleSets, map[string]any{
				"tag":             tag,
				"type":            "remote",
				"format":          "binary",
				"url":             u,
				"download_detour": "direct",
				"update_interval": "7d",
			})
		}
	}
	addRuleSet("geosite-cn")

	hasCNPolicy := false
	for _, pol := range p.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" || !seenSB[name] {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		if name == "国内" {
			hasCNPolicy = true
		}
		var validRS []string
		for _, rs := range strSliceField(pm, "rulesets") {
			if singBoxRulesetURL(rs) != "" {
				addRuleSet(rs)
				validRS = append(validRS, rs)
			}
		}
		if len(validRS) > 0 {
			sbRules = append(sbRules, map[string]any{
				"rule_set": validRS,
				"outbound": name,
			})
		}
		dm := firstNonEmptySlice(strSliceField(pm, "domain"), nil)
		ds := firstNonEmptySlice(strSliceField(pm, "domain_suffix"), strSliceField(pm, "domainSuffix"))
		dk := firstNonEmptySlice(strSliceField(pm, "domain_keyword"), strSliceField(pm, "domainKeyword"))
		ip := firstNonEmptySlice(strSliceField(pm, "ip_cidr"), strSliceField(pm, "ipCidr"))
		if len(dm) > 0 || len(ds) > 0 || len(dk) > 0 {
			r := map[string]any{"outbound": name}
			if len(dm) > 0 {
				r["domain"] = dm
			}
			if len(ds) > 0 {
				r["domain_suffix"] = ds
			}
			if len(dk) > 0 {
				r["domain_keyword"] = dk
			}
			sbRules = append(sbRules, r)
		}
		if len(ip) > 0 {
			sbRules = append(sbRules, map[string]any{
				"ip_cidr":  ip,
				"outbound": name,
			})
		}
	}
	if !hasCNPolicy && (p.Rules.BypassCN || p.Routing.Rules.BypassCN) {
		addRuleSet("geosite-cn")
		addRuleSet("geoip-cn")
		addRuleSet("geoip-private")
		sbRules = append(sbRules, map[string]any{
			"rule_set": []string{"geosite-cn", "geoip-cn", "geoip-private"},
			"outbound": "direct",
		})
	}
	sbFinal := sbFallbackName
	if !seenSB[sbFinal] {
		sbFinal = "proxy"
		if strings.EqualFold(p.Routing.Rules.Final, "direct") || p.Routing.Rules.Final == "直连" || strings.EqualFold(p.Rules.Final, "direct") {
			sbFinal = "direct"
		}
	}

	dnsFinal := "proxy-dns"
	if len(supportedNodes) == 0 {
		dnsFinal = "direct-dns"
	}

	// Resolve proxy node server domains via direct-dns first so a cold start
	// never deadlocks resolving the node hostname through the proxy itself.
	dnsRules := []map[string]any{}
	if directHosts := CollectDirectHosts(supportedNodes); len(directHosts) > 0 {
		dnsRules = append(dnsRules, map[string]any{
			"domain": directHosts,
			"server": "direct-dns",
		})
	}
	dnsRules = append(dnsRules, map[string]any{
		"rule_set": []string{"geosite-cn"},
		"server":   "direct-dns",
	})

	cfg := map[string]any{
		"log": map[string]any{"level": "info", "timestamp": true},
		"dns": map[string]any{
			"servers": []map[string]any{
				buildSingBoxDNSServer("proxy-dns", p.ProxyDNS, "proxy"),
				buildSingBoxDNSServer("direct-dns", p.DirectDNS, ""),
			},
			"rules": dnsRules,
			"final": dnsFinal,
		},
		"inbounds":  inbounds,
		"outbounds": allOutbounds,
		"route": map[string]any{
			"auto_detect_interface":   true,
			"default_domain_resolver": "direct-dns",
			"rule_set":                ruleSets,
			"final":                   sbFinal,
			"rules":                   sbRules,
		},
		"experimental": map[string]any{
			"clash_api": map[string]any{
				"external_controller": p.ControllerAddr,
				"secret":              p.ControllerSec,
			},
		},
	}

	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BuildMihomoYAML generates a Mihomo (Clash Meta) YAML configuration.
func BuildMihomoYAML(p Profile, nodes []storage.Node, groups []storage.Group) (string, error) {
	nodes = dedupNodeTags(nodes)
	if p.ControllerAddr == "" {
		p.ControllerAddr = "127.0.0.1:9090"
	}
	if p.MixedPort == 0 {
		p.MixedPort = 7890
	}

	proxies := make([]map[string]any, 0, len(nodes))
	names := make([]string, 0, len(nodes))
	for _, n := range nodes {
		names = append(names, n.Tag)
		m := map[string]any{
			"name":   n.Tag,
			"type":   n.Protocol,
			"server": n.Server,
			"port":   n.Port,
		}
		for k, v := range n.Extra {
			if k == "uri" || k == "name" {
				continue
			}
			m[k] = v
		}
		proxies = append(proxies, m)
	}
	var mhChainNames []string
	for _, cp := range p.ChainProxies {
		if !cp.Enabled || strings.TrimSpace(cp.Name) == "" {
			continue
		}
		proto, srv, prt, user, pass, useTLS, ok := parseChainProxyLink(cp.Link)
		if !ok {
			continue
		}
		m := map[string]any{
			"name":   cp.Name,
			"type":   proto,
			"server": srv,
			"port":   prt,
		}
		if user != "" {
			m["username"] = user
		}
		if pass != "" {
			m["password"] = pass
		}
		if proto == "socks5" {
			m["udp"] = true
		}
		if useTLS {
			m["tls"] = true
			m["skip-cert-verify"] = true
		}
		if up := strings.TrimSpace(cp.Upstream); up != "" {
			switch up {
			case "直连", "direct", "DIRECT":
				// Direct dial: omit dialer-proxy
			case "拒绝", "block", "REJECT":
				m["dialer-proxy"] = "REJECT"
			default:
				m["dialer-proxy"] = up
			}
		}
		proxies = append(proxies, m)
		mhChainNames = append(mhChainNames, cp.Name)
	}
	if len(names) == 0 {
		names = []string{"DIRECT"}
	}

	proxyGroups := []map[string]any{
		{"name": "PROXY", "type": "select", "proxies": append(append([]string{"AUTO"}, mhChainNames...), names...)},
		{"name": "AUTO", "type": "url-test", "proxies": names, "url": "http://www.gstatic.com/generate_204", "interval": 300},
	}
	var mhGroupNames []string
	for _, g := range groups {
		if g.Name != "" {
			mhGroupNames = append(mhGroupNames, g.Name)
		}
	}
	for _, g := range groups {
		if !g.Enabled || g.Kind == "direct" || g.Kind == "block" || g.Type == "direct" || g.Type == "block" {
			continue
		}
		if g.Type == "failover" && g.Raw != nil {
			if rawLanes, ok := g.Raw["lanes"].([]any); ok && len(rawLanes) > 0 {
				var laneRefs []string
				for _, rl := range rawLanes {
					lm, ok := rl.(map[string]any)
					if !ok {
						continue
					}
					lid, _ := lm["id"].(string)
					if lid == "" {
						continue
					}
					lType, _ := lm["type"].(string)
					switch lType {
					case "", "selector":
						lType = "select"
					case "urltest":
						lType = "url-test"
					case "loadbalance":
						lType = "load-balance"
					}
					lg := storage.Group{
						ID:              lid,
						Name:            lid,
						Type:            lType,
						Mode:            strField(lm, "mode"),
						Enabled:         true,
						Members:         strSliceField(lm, "members"),
						Keywords:        strSliceField(lm, "keywords"),
						ExcludeKeywords: strSliceField(lm, "excludeKeywords"),
						SubscriptionIDs: strSliceField(lm, "subscriptionIds"),
						KeywordMode:     strField(lm, "keywordMode"),
					}
					lMembers := resolveGroupMembers(lg, nodes, names)
					if len(lMembers) == 1 {
						laneRefs = append(laneRefs, lMembers[0])
					} else if len(lMembers) > 1 {
						subTag := "__fo:" + g.ID + ":" + lid
						subGrp := map[string]any{
							"name":    subTag,
							"type":    lType,
							"proxies": lMembers,
							"hidden":  true,
						}
						if lType == "url-test" || lType == "fallback" || lType == "load-balance" {
							subGrp["url"] = "http://www.gstatic.com/generate_204"
							subGrp["interval"] = 300
						}
						proxyGroups = append(proxyGroups, subGrp)
						laneRefs = append(laneRefs, subTag)
					}
				}
				if len(laneRefs) > 0 {
					proxyGroups = append(proxyGroups, map[string]any{
						"name":     g.Name,
						"type":     "fallback",
						"proxies":  laneRefs,
						"url":      "http://www.gstatic.com/generate_204",
						"interval": 300,
					})
					continue
				}
			}
		}
		gType := g.Type
		switch gType {
		case "", "selector":
			gType = "select"
		case "urltest":
			gType = "url-test"
		case "failover":
			gType = "fallback"
		case "loadbalance":
			gType = "load-balance"
		}
		obs := resolveGroupMembers(g, nodes, names, mhGroupNames...)
		if gType == "select" && len(p.Selections) > 0 {
			obs = applySelection(obs, p.Selections[g.Name])
		}
		grp := map[string]any{
			"name":    g.Name,
			"type":    gType,
			"proxies": obs,
		}
		if gType == "url-test" || gType == "fallback" || gType == "load-balance" {
			grp["url"] = "http://www.gstatic.com/generate_204"
			interval := 300
			switch v := g.Interval.(type) {
			case int:
				if v > 0 {
					interval = v
				}
			case float64:
				if int(v) > 0 {
					interval = int(v)
				}
			}
			grp["interval"] = interval
			if gType == "url-test" && g.Tolerance > 0 {
				grp["tolerance"] = g.Tolerance
			}
		}
		proxyGroups = append(proxyGroups, grp)
	}
	// Emit policy selector groups pointing to enabled outbound groups so 代理 -> 策略 shows 策略穿透
	seenGroup := map[string]bool{"PROXY": true, "AUTO": true}
	enabledGroup := map[string]bool{"DIRECT": true, "REJECT": true, "AUTO": true, "PROXY": true}
	policyChoices := []string{"DIRECT"}
	for _, g := range groups {
		seenGroup[g.Name] = true
		if !g.Enabled || g.Kind == "direct" || g.Type == "direct" {
			continue
		}
		if g.Kind == "block" || g.Type == "block" {
			policyChoices = append(policyChoices, "REJECT")
			continue
		}
		enabledGroup[g.Name] = true
		policyChoices = append(policyChoices, g.Name)
	}
	for _, cn := range mhChainNames {
		seenGroup[cn] = true
		enabledGroup[cn] = true
		policyChoices = append(policyChoices, cn)
	}
	if len(policyChoices) == 1 {
		policyChoices = append(policyChoices, "AUTO", "REJECT")
	}
	defaultProxyMH := "AUTO"
	for _, c := range policyChoices {
		if c != "DIRECT" && c != "REJECT" {
			defaultProxyMH = c
			break
		}
	}
	for _, pol := range p.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" || seenGroup[name] {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		seenGroup[name] = true
		obs := append([]string{}, policyChoices...)
		defOut := strings.TrimSpace(p.Selections[name])
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "outbound"))
		}
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "group"))
		}
		if defOut == "" {
			defOut = strings.TrimSpace(strField(pm, "target"))
		}
		if defOut != "" && defOut != name {
			switch strings.ToUpper(defOut) {
			case "DIRECT", "直连":
				defOut = "DIRECT"
			case "REJECT", "BLOCK", "拒绝":
				defOut = "REJECT"
			case "PROXY":
				defOut = "PROXY"
			case "AUTO":
				defOut = "AUTO"
			}
			if !enabledGroup[defOut] {
				defOut = defaultProxyMH
			}
			if enabledGroup[defOut] {
				reordered := []string{defOut}
				for _, c := range obs {
					if c != defOut {
						reordered = append(reordered, c)
					}
				}
				obs = reordered
			}
		}
		proxyGroups = append(proxyGroups, map[string]any{
			"name":    name,
			"type":    "select",
			"proxies": obs,
		})
	}
	mhFallbackName := strings.TrimSpace(p.Routing.FallbackName)
	if mhFallbackName == "" {
		mhFallbackName = "兜底-自动"
	}
	if !seenGroup[mhFallbackName] {
		seenGroup[mhFallbackName] = true
		fbObs := append([]string{}, policyChoices...)
		defOut := "所有-自动"
		if strings.EqualFold(p.Routing.Rules.Final, "direct") || p.Routing.Rules.Final == "直连" || strings.EqualFold(p.Rules.Final, "direct") {
			defOut = "DIRECT"
		} else if !enabledGroup[defOut] {
			defOut = defaultProxyMH
		}
		if enabledGroup[defOut] {
			reordered := []string{defOut}
			for _, c := range fbObs {
				if c != defOut {
					reordered = append(reordered, c)
				}
			}
			fbObs = reordered
		}
		proxyGroups = append(proxyGroups, map[string]any{
			"name":    mhFallbackName,
			"type":    "select",
			"proxies": fbObs,
		})
	}

	for i := 0; i < 16; i++ {
		proxyGroups = append(proxyGroups, map[string]any{
			"name":    fmt.Sprintf("__AI_PROBE_%d__", i),
			"type":    "select",
			"hidden":  true,
			"proxies": names,
		})
	}

	mhListeners := make([]map[string]any, 0, 16)
	for i := 0; i < 16; i++ {
		mhListeners = append(mhListeners, map[string]any{
			"name":   fmt.Sprintf("ai-probe-%d", i),
			"type":   "mixed",
			"port":   17890 + i,
			"listen": "127.0.0.1",
			"proxy":  fmt.Sprintf("__AI_PROBE_%d__", i),
		})
	}

	mhFallbackDNS := []string{p.ProxyDNS}
	if len(nodes) == 0 {
		mhFallbackDNS = []string{p.DirectDNS}
	}
	mhRuleProviders, mhRules := buildMihomoRulesAndProviders(p, seenGroup, enabledGroup)
	mhSniffer := map[string]any{"enable": false}
	if p.SnifferEnabled() {
		mhSniffer = map[string]any{
			"enable":               true,
			"force-dns-mapping":    true,
			"parse-pure-ip":        true,
			"override-destination": true,
			"sniff": map[string]any{
				"HTTP": map[string]any{
					"ports":                []any{80, "8080-8880"},
					"override-destination": true,
				},
				"TLS": map[string]any{
					"ports": []any{443, 8443},
				},
				"QUIC": map[string]any{
					"ports": []any{443, 8443},
				},
			},
			"skip-domain": []string{
				"Mijia Cloud",
				"dlg.io.mi.com",
				"+.push.apple.com",
			},
			"skip-dst-address": []string{
				"127.0.0.0/8",
				"10.0.0.0/8",
				"172.16.0.0/12",
				"192.168.0.0/16",
				"fc00::/7",
				"fe80::/10",
			},
		}
	}
	mhNameserver := []string{p.DirectDNS}
	mhDirectNameserver := []string{}
	if p.DirectDNS == DNSModeSystem {
		// Use fast domestic DNS for Mihomo nameserver instead of overseas ProxyDNS
		// (which fails on domestic direct networks when resolving airport node domains).
		mhNameserver = []string{"223.5.5.5", "119.29.29.29"}
		mhDirectNameserver = []string{"223.5.5.5", "119.29.29.29"}
	}
	mhDNS := map[string]any{
		"enable":        true,
		"enhanced-mode": "fake-ip",
		"nameserver":    mhNameserver,
		"fallback":      mhFallbackDNS,
		"fallback-filter": map[string]any{
			"geoip": false,
		},
	}
	if len(mhDirectNameserver) > 0 {
		mhDNS["direct-nameserver"] = mhDirectNameserver
	}

	cfg := map[string]any{
		"mixed-port":          p.MixedPort,
		"allow-lan":           true,
		"mode":                "rule",
		"log-level":           "info",
		"ipv6":                p.IPv6,
		"external-controller": p.ControllerAddr,
		"secret":              p.ControllerSec,
		"listeners":           mhListeners,
		"tun": map[string]any{
			"enable":                p.TunEnable,
			"stack":                 p.TunStack,
			"auto-route":            true,
			"auto-detect-interface": true,
		},
		"sniffer": mhSniffer,
		"dns":      mhDNS,
		"proxies":        proxies,
		"proxy-groups":   proxyGroups,
		"rule-providers": mhRuleProviders,
		"rules":          mhRules,
	}

	b, err := yaml.Marshal(cfg)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func buildSingBoxOutbound(n storage.Node) map[string]any {
	proto := strings.ToLower(n.Protocol)
	switch proto {
	case "ss":
		proto = "shadowsocks"
	case "hy2":
		proto = "hysteria2"
	}
	ob := map[string]any{
		"type":        proto,
		"tag":         n.Tag,
		"server":      n.Server,
		"server_port": n.Port,
	}
	ex := n.Extra
	if ex == nil {
		ex = map[string]any{}
	}

	tlsEnabled, _ := ex["tls"].(bool)
	sni := strField(ex, "servername")
	if sni == "" {
		sni = strField(ex, "sni")
	}
	insecure, _ := ex["skip-cert-verify"].(bool)
	var alpn []string
	if rawAlpn, ok := ex["alpn"].([]any); ok {
		for _, a := range rawAlpn {
			if s, ok := a.(string); ok && s != "" {
				alpn = append(alpn, s)
			}
		}
	}
	fp := strField(ex, "client-fingerprint")

	buildTLS := func(forceEnable bool) map[string]any {
		if !tlsEnabled && !forceEnable {
			return nil
		}
		tlsObj := map[string]any{"enabled": true}
		if sni != "" {
			tlsObj["server_name"] = sni
		}
		if insecure {
			tlsObj["insecure"] = true
		}
		if len(alpn) > 0 {
			tlsObj["alpn"] = alpn
		}
		if fp != "" {
			tlsObj["utls"] = map[string]any{"enabled": true, "fingerprint": fp}
		}
		if ro, ok := ex["reality-opts"].(map[string]any); ok {
			pubKey := strField(ro, "public-key")
			shortID := strField(ro, "short-id")
			if pubKey != "" {
				tlsObj["reality"] = map[string]any{
					"enabled":    true,
					"public_key": pubKey,
					"short_id":   shortID,
				}
			}
		}
		return tlsObj
	}

	buildTransport := func() map[string]any {
		netType := strings.ToLower(strField(ex, "network"))
		switch netType {
		case "ws":
			tr := map[string]any{"type": "ws"}
			if wo, ok := ex["ws-opts"].(map[string]any); ok {
				if p := strField(wo, "path"); p != "" {
					tr["path"] = p
				}
				if h, ok := wo["headers"].(map[string]any); ok && len(h) > 0 {
					tr["headers"] = h
				}
			}
			return tr
		case "grpc":
			tr := map[string]any{"type": "grpc"}
			if go2, ok := ex["grpc-opts"].(map[string]any); ok {
				if sn := strField(go2, "grpc-service-name"); sn != "" {
					tr["service_name"] = sn
				}
			}
			return tr
		case "http", "h2":
			tr := map[string]any{"type": "http"}
			if ho, ok := ex["http-opts"].(map[string]any); ok {
				if p := strField(ho, "path"); p != "" {
					tr["path"] = p
				}
			}
			return tr
		case "httpupgrade":
			tr := map[string]any{"type": "httpupgrade"}
			return tr
		}
		return nil
	}

	switch proto {
	case "vless":
		netType := strings.ToLower(strField(ex, "network"))
		if netType == "xhttp" {
			return nil
		}
		if enc := strField(ex, "encryption"); enc != "" && !strings.EqualFold(enc, "none") {
			return nil
		}
		ob["uuid"] = strField(ex, "uuid")
		if flow := strField(ex, "flow"); flow != "" && tlsEnabled && (netType == "" || netType == "tcp") {
			ob["flow"] = flow
		}
		if t := buildTLS(false); t != nil {
			ob["tls"] = t
		}
		if tr := buildTransport(); tr != nil {
			ob["transport"] = tr
		}
	case "vmess":
		ob["uuid"] = strField(ex, "uuid")
		sec := strField(ex, "cipher")
		if sec == "" {
			sec = "auto"
		}
		ob["security"] = sec
		if aid, ok := ex["alterId"]; ok {
			ob["alter_id"] = aid
		}
		if t := buildTLS(false); t != nil {
			ob["tls"] = t
		}
		if tr := buildTransport(); tr != nil {
			ob["transport"] = tr
		}
	case "trojan":
		ob["password"] = strField(ex, "password")
		if t := buildTLS(true); t != nil {
			ob["tls"] = t
		}
		if tr := buildTransport(); tr != nil {
			ob["transport"] = tr
		}
	case "shadowsocks":
		method := strField(ex, "cipher")
		if method == "" {
			method = strField(ex, "method")
		}
		ob["method"] = method
		ob["password"] = strField(ex, "password")
	case "hysteria2":
		ob["password"] = strField(ex, "password")
		if t := buildTLS(true); t != nil {
			ob["tls"] = t
		}
	case "tuic":
		ob["uuid"] = strField(ex, "uuid")
		ob["password"] = strField(ex, "password")
		if cc := strField(ex, "congestion-controller"); cc != "" {
			ob["congestion_control"] = cc
		}
		if urm := strField(ex, "udp-relay-mode"); urm != "" {
			ob["udp_relay_mode"] = urm
		}
		if rtt, ok := ex["reduce-rtt"].(bool); ok && rtt {
			ob["zero_rtt_handshake"] = true
		}
		if t := buildTLS(true); t != nil {
			if ds, ok := ex["disable-sni"].(bool); ok && ds {
				t["disable_sni"] = true
			}
			ob["tls"] = t
		}
	case "anytls":
		ob["password"] = strField(ex, "password")
		if t := buildTLS(true); t != nil {
			ob["tls"] = t
		}
	case "socks", "http":
		if u := strField(ex, "username"); u != "" {
			ob["username"] = u
		}
		if p := strField(ex, "password"); p != "" {
			ob["password"] = p
		}
		if t := buildTLS(false); t != nil {
			ob["tls"] = t
		}
	default:
		return nil
	}
	return ob
}

func splitHostPortMaybe(raw string) (string, int) {
	if h, pStr, err := net.SplitHostPort(raw); err == nil && h != "" {
		if p, perr := strconv.Atoi(pStr); perr == nil && p > 0 && p <= 65535 {
			return h, p
		}
	}
	return raw, 0
}

func buildSingBoxDNSServer(tag, addr, detour string) map[string]any {
	srv := map[string]any{"tag": tag}
	if detour != "" {
		srv["detour"] = detour
	}
	if addr == DNSModeSystem {
		// "system" means resolve through the OS resolver.
		srv["type"] = "local"
		return srv
	}
	switch {
	case strings.HasPrefix(addr, "https://"):
		u, err := url.Parse(addr)
		if err == nil && u.Hostname() != "" {
			srv["type"] = "https"
			srv["server"] = u.Hostname()
			if ps := u.Port(); ps != "" {
				if p, perr := strconv.Atoi(ps); perr == nil && p > 0 {
					srv["server_port"] = p
				}
			}
			if u.Path != "" && u.Path != "/" {
				srv["path"] = u.Path
			}
			return srv
		}
	case strings.HasPrefix(addr, "tls://"):
		srv["type"] = "tls"
		h, p := splitHostPortMaybe(strings.TrimPrefix(addr, "tls://"))
		srv["server"] = h
		if p > 0 {
			srv["server_port"] = p
		}
		return srv
	case strings.HasPrefix(addr, "tcp://"):
		srv["type"] = "tcp"
		h, p := splitHostPortMaybe(strings.TrimPrefix(addr, "tcp://"))
		srv["server"] = h
		if p > 0 {
			srv["server_port"] = p
		}
		return srv
	}
	srv["type"] = "udp"
	h, p := splitHostPortMaybe(strings.TrimPrefix(addr, "udp://"))
	srv["server"] = h
	if p > 0 {
		srv["server_port"] = p
	}
	return srv
}

func mapTargetOutbound(out string, mihomo bool, valid map[string]bool) string {
	switch out {
	case "", "proxy", "PROXY":
		if mihomo {
			return "PROXY"
		}
		return "proxy"
	case "direct", "DIRECT", "直连":
		if mihomo {
			return "DIRECT"
		}
		return "direct"
	case "block", "REJECT", "拒绝":
		if mihomo {
			return "REJECT"
		}
		return "block"
	default:
		if valid[out] {
			return out
		}
		if mihomo {
			return "PROXY"
		}
		return "proxy"
	}
}

func cnDomainSuffixes() []string {
	return []string{
		"cn", "baidu.com", "bdstatic.com", "bcebos.com",
		"qq.com", "weixin.qq.com", "wechat.com",
		"taobao.com", "tmall.com", "alicdn.com", "aliyun.com", "aliyuncs.com",
		"jd.com", "360buyimg.com", "bilibili.com", "hdslb.com",
		"163.com", "126.com", "netease.com", "sina.com.cn", "weibo.com",
		"zhihu.com", "douyin.com", "bytedance.com", "toutiao.com",
		"xiaomi.com", "mi.com", "huawei.com", "meituan.com", "pinduoduo.com",
		"ctrip.com", "douban.com", "csdn.net", "gitee.com",
	}
}

// RulesetDomainSuffixes returns well-known domain suffixes for built-in ruleset names.
func RulesetDomainSuffixes(rs string) []string {
	switch strings.ToLower(strings.TrimSpace(rs)) {
	case "geosite-google-gemini":
		return []string{
			"gemini.google.com", "generativelanguage.googleapis.com", "aistudio.google.com",
			"ai.google.dev", "makersuite.google.com", "bard.google.com",
			"deepmind.com", "deepmind.google", "proactivebackend-pa.googleapis.com",
		}
	case "geosite-category-ai-!cn":
		return []string{
			"openai.com", "chatgpt.com", "oaistatic.com", "oaiusercontent.com",
			"anthropic.com", "claude.ai", "perplexity.ai", "poe.com", "x.ai", "grok.com",
		}
	case "geosite-youtube":
		return []string{"youtube.com", "youtu.be", "ytimg.com", "googlevideo.com", "youtube-nocookie.com"}
	case "geosite-tiktok", "geosite-tiktok@!cn":
		return []string{"tiktok.com", "tiktokv.com", "tiktokcdn.com", "musical.ly", "byteoversea.com"}
	case "geosite-netflix":
		return []string{"netflix.com", "netflix.net", "nflxvideo.net", "nflximg.net", "nflxext.com", "nflxso.net"}
	case "geosite-github":
		return []string{"github.com", "github.io", "githubusercontent.com", "githubassets.com", "githubapp.com"}
	case "geosite-google":
		return []string{"google.com", "googleapis.com", "gstatic.com", "googleusercontent.com", "gmail.com", "g.co"}
	case "geosite-microsoft":
		return []string{"microsoft.com", "live.com", "office.com", "bing.com", "msn.com", "windowsupdate.com", "azure.com"}
	case "geosite-apple":
		return []string{"apple.com", "icloud.com", "mzstatic.com", "cdn-apple.com", "itunes.apple.com"}
	case "geosite-steam", "geosite-sony":
		return []string{"steampowered.com", "steamcommunity.com", "steamstatic.com", "playstation.com", "sony.com"}
	default:
		return nil
	}
}

// ExtractCustomRuleMaps normalizes routing.custom from either an object ({enabled, rules}) or []any.
func ExtractCustomRuleMaps(custom any) []map[string]any {
	var rawList []any
	switch v := custom.(type) {
	case []any:
		rawList = v
	case map[string]any:
		if en, has := v["enabled"].(bool); has && !en {
			return nil
		}
		if r, ok := v["rules"].([]any); ok {
			rawList = r
		}
	default:
		return nil
	}
	var out []map[string]any
	for _, item := range rawList {
		cm, ok := item.(map[string]any)
		if !ok {
			continue
		}
		// Frontend RoutingPage stores typed single-value items: {type: "domainSuffix", value: "example.com", outbound: "直连"}
		if t := strings.TrimSpace(strField(cm, "type")); t != "" {
			val := strings.TrimSpace(strField(cm, "value"))
			if val == "" {
				continue
			}
			norm := map[string]any{"outbound": strField(cm, "outbound")}
			if en, has := cm["enabled"].(bool); has {
				norm["enabled"] = en
			}
			switch strings.ToLower(t) {
			case "domainsuffix", "domain_suffix":
				norm["domain_suffix"] = []any{val}
			case "domain":
				norm["domain"] = []any{val}
			case "domainkeyword", "domain_keyword":
				norm["domain_keyword"] = []any{val}
			case "ipcidr", "ip_cidr":
				norm["ip_cidr"] = []any{val}
			default:
				continue
			}
			out = append(out, norm)
			continue
		}
		out = append(out, cm)
	}
	return out
}

func firstNonEmptySlice(a, b []string) []string {
	if len(a) > 0 {
		return a
	}
	return b
}

func singBoxRulesetURL(tag string) string {
	t := strings.ToLower(strings.TrimSpace(tag))
	if strings.HasPrefix(t, "geosite-") {
		name := strings.TrimPrefix(t, "geosite-")
		return "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@sing/geo/geosite/" + name + ".srs"
	}
	if strings.HasPrefix(t, "geoip-") {
		name := strings.TrimPrefix(t, "geoip-")
		return "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@sing/geo/geoip/" + name + ".srs"
	}
	return ""
}

func mihomoRulesetProvider(tag string) (map[string]any, bool) {
	t := strings.ToLower(strings.TrimSpace(tag))
	var urlStr, behavior string
	if strings.HasPrefix(t, "geosite-") {
		name := strings.TrimPrefix(t, "geosite-")
		urlStr = "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geosite/" + name + ".mrs"
		behavior = "domain"
	} else if strings.HasPrefix(t, "geoip-") {
		name := strings.TrimPrefix(t, "geoip-")
		urlStr = "https://testingcf.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@meta/geo/geoip/" + name + ".mrs"
		behavior = "ipcidr"
	} else {
		return nil, false
	}
	return map[string]any{
		"type":     "http",
		"behavior": behavior,
		"format":   "mrs",
		"url":      urlStr,
		"path":     "./ruleset/" + t + ".mrs",
		"interval": 604800,
	}, true
}

func buildMihomoRulesAndProviders(p Profile, seenGroup, enabledGroup map[string]bool) (map[string]any, []string) {
	providers := map[string]any{}
	var rules []string
	if p.Rules.BypassLAN || p.Routing.Rules.BypassLAN {
		rules = append(rules,
			"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
			"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
			"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
			"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		)
	}
	for _, cm := range ExtractCustomRuleMaps(p.Routing.Custom) {
		if en, has := cm["enabled"].(bool); has && !en {
			continue
		}
		out := mapTargetOutbound(strField(cm, "outbound"), true, enabledGroup)
		for _, ds := range strSliceField(cm, "domain_suffix") {
			rules = append(rules, "DOMAIN-SUFFIX,"+ds+","+out)
		}
		for _, dm := range strSliceField(cm, "domain") {
			rules = append(rules, "DOMAIN,"+dm+","+out)
		}
		for _, dk := range strSliceField(cm, "domain_keyword") {
			rules = append(rules, "DOMAIN-KEYWORD,"+dk+","+out)
		}
		for _, ip := range strSliceField(cm, "ip_cidr") {
			rules = append(rules, "IP-CIDR,"+ip+","+out+",no-resolve")
		}
	}
	hasCNPolicy := false
	for _, pol := range p.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		name, _ := pm["name"].(string)
		if name == "" || !seenGroup[name] {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		if name == "国内" {
			hasCNPolicy = true
		}
		for _, rs := range strSliceField(pm, "rulesets") {
			if prov, ok := mihomoRulesetProvider(rs); ok {
				providers[rs] = prov
				if strings.HasPrefix(strings.ToLower(rs), "geoip-") {
					rules = append(rules, "RULE-SET,"+rs+","+name+",no-resolve")
				} else {
					rules = append(rules, "RULE-SET,"+rs+","+name)
				}
			}
		}
		for _, dm := range strSliceField(pm, "domain") {
			rules = append(rules, "DOMAIN,"+dm+","+name)
		}
		for _, ds := range firstNonEmptySlice(strSliceField(pm, "domain_suffix"), strSliceField(pm, "domainSuffix")) {
			rules = append(rules, "DOMAIN-SUFFIX,"+ds+","+name)
		}
		for _, dk := range firstNonEmptySlice(strSliceField(pm, "domain_keyword"), strSliceField(pm, "domainKeyword")) {
			rules = append(rules, "DOMAIN-KEYWORD,"+dk+","+name)
		}
		for _, ip := range firstNonEmptySlice(strSliceField(pm, "ip_cidr"), strSliceField(pm, "ipCidr")) {
			rules = append(rules, "IP-CIDR,"+ip+","+name+",no-resolve")
		}
	}
	if !hasCNPolicy && (p.Rules.BypassCN || p.Routing.Rules.BypassCN) {
		for _, rs := range []string{"geosite-cn", "geoip-cn", "geoip-private"} {
			if prov, ok := mihomoRulesetProvider(rs); ok {
				providers[rs] = prov
				if strings.HasPrefix(rs, "geoip-") {
					rules = append(rules, "RULE-SET,"+rs+",DIRECT,no-resolve")
				} else {
					rules = append(rules, "RULE-SET,"+rs+",DIRECT")
				}
			}
		}
	}
	finalTarget := strings.TrimSpace(p.Routing.FallbackName)
	if finalTarget == "" {
		finalTarget = "兜底-自动"
	}
	if !seenGroup[finalTarget] {
		finalTarget = "PROXY"
		if strings.EqualFold(p.Routing.Rules.Final, "direct") || p.Routing.Rules.Final == "直连" || strings.EqualFold(p.Rules.Final, "direct") {
			finalTarget = "DIRECT"
		}
	}
	rules = append(rules, "MATCH,"+finalTarget)
	return providers, rules
}

// MihomoRulesetSupported reports whether tag can be mapped to a Mihomo
// rule-provider by BuildMihomoYAML (geosite-* / geoip-*).
func MihomoRulesetSupported(tag string) bool {
	_, ok := mihomoRulesetProvider(tag)
	return ok
}
