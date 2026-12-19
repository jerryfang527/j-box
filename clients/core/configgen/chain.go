package configgen

import (
	"fmt"

	"jbox/clients/core/store"
)

// --- proxy chaining (Wave A) ---
//
// A chain entry couples a "front" hop with a "landing" hop: traffic that
// would exit through the LandingTag node is first forwarded through the
// FrontTag node. On sing-box this is expressed as a `detour` on the landing
// outbound; on mihomo as `dialer-proxy` on the landing proxy.
//
// Both kernels are post-processed over the engine output so chains apply
// identically to router and standalone bundles.

// ValidateChainProxies reports whether the enabled chain entries can be
// applied: every entry needs non-empty, distinct FrontTag and LandingTag, and
// the enabled entries must not form a cycle (a chain may not loop back onto
// itself, e.g. A→B followed by B→A).
func ValidateChainProxies(chains []store.ChainProxy) error {
	var enabled []store.ChainProxy
	for _, c := range chains {
		if !c.Enabled {
			continue
		}
		enabled = append(enabled, c)
	}
	if len(enabled) == 0 {
		return nil
	}
	for i, c := range enabled {
		if c.FrontTag == "" {
			return fmt.Errorf("chain [%d]: 前置节点 (frontTag) 不能为空", i)
		}
		if c.LandingTag == "" {
			return fmt.Errorf("chain [%d]: 落地节点 (landingTag) 不能为空", i)
		}
		if c.FrontTag == c.LandingTag {
			return fmt.Errorf("chain [%d]: 前置节点与落地节点不能相同 (%q == %q)", i, c.FrontTag, c.LandingTag)
		}
	}
	if hasChainCycle(enabled) {
		return fmt.Errorf("链式代理存在环路（如 A→B→A），请检查网络设置")
	}
	return nil
}

// hasChainCycle reports whether the enabled chain edges form a directed cycle.
func hasChainCycle(enabled []store.ChainProxy) bool {
	graph := map[string]string{}
	for _, c := range enabled {
		graph[c.FrontTag] = c.LandingTag
	}
	const gray, black = 1, 2
	color := map[string]int{}
	var visit func(node string) bool
	visit = func(node string) bool {
		switch color[node] {
		case gray:
			return true // back edge → cycle
		case black:
			return false
		}
		color[node] = gray
		if next, ok := graph[node]; ok {
			if visit(next) {
				return true
			}
		}
		color[node] = black
		return false
	}
	for node := range graph {
		if color[node] == 0 && visit(node) {
			return true
		}
	}
	return false
}

// enabledChains filters to entries that are both Enabled and carry non-empty,
// distinct tags (matching ValidateChainProxies). It returns nil when nothing
// can or should be applied.
func enabledChainHops(chains []store.ChainProxy) []store.ChainProxy {
	var out []store.ChainProxy
	for _, c := range chains {
		if !c.Enabled || c.FrontTag == "" || c.LandingTag == "" || c.FrontTag == c.LandingTag {
			continue
		}
		out = append(out, c)
	}
	if hasChainCycle(out) {
		return nil
	}
	return out
}

// singBoxSkippedDetourTypes are outbound kinds that must never receive a
// `detour` — they are either built-ins (direct/block/dns) or group selectors
// that do not forward to a single node and cannot be chained.
var singBoxSkippedDetourTypes = map[string]bool{
	"direct":   true,
	"block":    true,
	"dns":      true,
	"selector": true,
	"urltest":  true,
}

// applySingBoxChainProxies rewrites the generated sing-box config so each
// enabled landing outbound gets a `detour` pointing at its front outbound.
// Hops whose front/landing tags are not both present in the outbounds, landing
// on a skipped outbound type, or that form a cycle are skipped.
func applySingBoxChainProxies(cfg map[string]any, chains []store.ChainProxy) {
	hops := enabledChainHops(chains)
	if len(hops) == 0 {
		return
	}
	outbounds, ok := cfg["outbounds"].([]any)
	if !ok || len(outbounds) == 0 {
		return
	}
	byTag := map[string]map[string]any{}
	for _, raw := range outbounds {
		ob, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if tag, _ := ob["tag"].(string); tag != "" {
			byTag[tag] = ob
		}
	}
	for _, c := range hops {
		front, hasFront := byTag[c.FrontTag]
		if !hasFront {
			continue
		}
		landing, hasLanding := byTag[c.LandingTag]
		if !hasLanding {
			continue
		}
		lType, _ := landing["type"].(string)
		if singBoxSkippedDetourTypes[lType] {
			continue
		}
		// Chain to the front outbound so the landing hop is reached through it.
		landing["detour"] = front["tag"]
	}
}

// applyMihomoChainProxies rewrites the generated mihomo config so each enabled
// landing proxy gets a `dialer-proxy` pointing at its front proxy. Only actual
// entries in `proxies` (not proxy-groups) are touched, so selector/url-test
// groups are never chained. Hops with missing or cyclic references are skipped.
func applyMihomoChainProxies(cfg map[string]any, chains []store.ChainProxy) {
	hops := enabledChainHops(chains)
	if len(hops) == 0 {
		return
	}
	proxies, ok := cfg["proxies"].([]any)
	if !ok || len(proxies) == 0 {
		return
	}
	byName := map[string]map[string]any{}
	for _, raw := range proxies {
		p, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := p["name"].(string); name != "" {
			byName[name] = p
		}
	}
	for _, c := range hops {
		front, hasFront := byName[c.FrontTag]
		if !hasFront {
			continue
		}
		landing, hasLanding := byName[c.LandingTag]
		if !hasLanding {
			continue
		}
		landing["dialer-proxy"] = front["name"]
	}
}
