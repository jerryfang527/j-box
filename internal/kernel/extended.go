package kernel

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

// mihomoSupportedProtocols lists node protocol names Mihomo can consume
// directly (lowercase). Anything else needs conversion or is unsupported.
var mihomoSupportedProtocols = map[string]bool{
	"ss": true, "ssr": true, "vmess": true, "vless": true, "trojan": true,
	"hysteria": true, "hysteria2": true, "tuic": true, "anytls": true,
	"socks5": true, "http": true, "snell": true, "wireguard": true,
	"ssh": true, "mieru": true, "direct": true,
}

// mihomoProtocolAliases maps protocol names produced by subscription parsers
// that Mihomo expects under a different literal type name.
var mihomoProtocolAliases = map[string]string{
	"hy2":   "hysteria2",
	"socks": "socks5",
}

// scanMihomoCompat performs the real compatibility scan: unsupported protocols,
// alias protocols that would be emitted verbatim, sing-box-only transport/option
// shapes, ruleset tags Mihomo cannot provide.
func scanMihomoCompat(profile engine.Profile, nodes []storage.Node) []string {
	warnings := []string{}
	unsupported := map[string]int{}
	aliases := map[string]int{}
	tlsObjectNodes := 0
	badTransport := map[string]int{}

	for _, n := range nodes {
		proto := strings.ToLower(strings.TrimSpace(n.Protocol))
		if proto == "" {
			continue
		}
		if want, isAlias := mihomoProtocolAliases[proto]; isAlias {
			aliases[fmt.Sprintf("%s→%s", proto, want)]++
		} else if !mihomoSupportedProtocols[proto] {
			unsupported[proto]++
		}
		if ex := n.Extra; ex != nil {
			if _, isMap := ex["tls"].(map[string]any); isMap {
				tlsObjectNodes++
			}
			if netType, _ := ex["network"].(string); netType != "" {
				switch strings.ToLower(netType) {
				case "xhttp", "kcp", "httpupgrade":
					// mihomo handles ws/grpc/h2/httpupgrade(xray-style may differ);
					// flag transports known to be rejected by mihomo config parse.
					if strings.ToLower(netType) != "httpupgrade" {
						badTransport[strings.ToLower(netType)]++
					}
				}
			}
		}
	}
	for proto, cnt := range unsupported {
		warnings = append(warnings, fmt.Sprintf("%d 个节点使用 mihomo 不支持的协议 %q，切换后将被跳过", cnt, proto))
	}
	for alias, cnt := range aliases {
		warnings = append(warnings, fmt.Sprintf("%d 个节点协议 %s 需要映射为 mihomo 类型名，当前将原样输出可能导致 mihomo 解析失败", cnt, alias))
	}
	if tlsObjectNodes > 0 {
		warnings = append(warnings, fmt.Sprintf("%d 个节点的 tls 字段是对象（sing-box 风格），mihomo 需要布尔值 tls: true", tlsObjectNodes))
	}
	for netType, cnt := range badTransport {
		warnings = append(warnings, fmt.Sprintf("%d 个节点使用 mihomo 不支持的传输 %q", cnt, netType))
	}

	// Policy rulesets: Mihomo can only serve geosite-/geoip- tags.
	for _, pol := range profile.Routing.Policies {
		pm, ok := pol.(map[string]any)
		if !ok {
			continue
		}
		if en, has := pm["enabled"].(bool); has && !en {
			continue
		}
		name, _ := pm["name"].(string)
		for _, rs := range strSliceAny(pm["rulesets"]) {
			if rs == "" {
				continue
			}
			if !engine.MihomoRulesetSupported(rs) {
				warnings = append(warnings, fmt.Sprintf("策略 %q 引用的规则集 %q 无法映射到 mihomo provider", name, rs))
			}
		}
	}

	return warnings
}

func strSliceAny(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s, ok := item.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// HandleMihomoCompat serves GET /api/jbox/kernel/mihomo/compatibility.
func (m *Manager) HandleMihomoCompat(w http.ResponseWriter, r *http.Request) {
	profile := m.profileOrDefault()
	var nodes []storage.Node
	if m.store != nil {
		if list, err := m.store.ListNodes(true); err == nil {
			nodes = list
		}
	}
	warnings := scanMihomoCompat(profile, nodes)
	if warnings == nil {
		warnings = []string{}
	}
	binPath := filepath.Join(m.rootDir, "bin", "mihomo")
	info, statErr := os.Stat(binPath)
	installed := statErr == nil && !info.IsDir()
	writeJSON(w, http.StatusOK, map[string]any{
		"compatible": len(warnings) == 0,
		"installed":  installed,
		"active":     profile.Kernel == "mihomo",
		"nodeCount":  len(nodes),
		"warnings":   warnings,
	})
}

// HandleMihomoDelete serves DELETE /api/jbox/kernel/mihomo. It refuses (409)
// while mihomo is the active kernel; otherwise it deletes bin/mihomo and
// reports the released bytes.
func (m *Manager) HandleMihomoDelete(w http.ResponseWriter, r *http.Request) {
	profile := m.profileOrDefault()
	if profile.Kernel == "mihomo" {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":  "mihomo is the active kernel; switch to sing-box before deleting",
			"kernel": profile.Kernel,
		})
		return
	}
	binPath := filepath.Join(m.rootDir, "bin", "mihomo")
	info, err := os.Stat(binPath)
	if err != nil {
		if os.IsNotExist(err) {
			writeJSON(w, http.StatusOK, map[string]any{
				"ok":            true,
				"deleted":       false,
				"released":      int64(0),
				"releasedBytes": int64(0),
			})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	if info.IsDir() {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "bin/mihomo is a directory"})
		return
	}
	size := info.Size()
	if err := os.Remove(binPath); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":            true,
		"deleted":       true,
		"released":      size,
		"releasedBytes": size,
	})
}

// portInUse reports whether a TCP listener is already bound on 127.0.0.1:port
// (or a wildcard bind covering it).
func portInUse(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return true
	}
	_ = ln.Close()
	return false
}

// addrPort extracts the numeric port from host:port (or bare port).
func addrPort(addr string) int {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return 0
	}
	if _, pStr, err := net.SplitHostPort(addr); err == nil {
		if p, perr := strconv.Atoi(pStr); perr == nil {
			return p
		}
	}
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		if p, err := strconv.Atoi(addr[i+1:]); err == nil {
			return p
		}
	}
	if p, err := strconv.Atoi(addr); err == nil {
		return p
	}
	return 0
}

// binaryExecutable checks that path exists, is a regular file, and has at
// least one execute bit set.
func binaryExecutable(path string) (exists bool, executable bool, size int64) {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false, false, 0
	}
	return true, info.Mode().Perm()&0o111 != 0, info.Size()
}

// HandleKernelSwitchPreflight serves GET /api/jbox/kernel/switch/preflight
// with real checks: target binary presence/executability, mixedPort and
// controller port conflicts (distinguishing the active core's own listeners),
// mihomo compatibility, local ruleset cache, config build/preflight, firewall
// bypass files and DNS guard.
func (m *Manager) HandleKernelSwitchPreflight(w http.ResponseWriter, r *http.Request) {
	target := r.URL.Query().Get("kernel")
	if target == "" {
		target = r.URL.Query().Get("target")
	}
	if target == "" {
		target = "mihomo"
	}
	profile := m.profileOrDefault()

	validTarget := target == "sing-box" || target == "mihomo"
	coreUp := m.coreRunning()

	var nodes []storage.Node
	if m.store != nil {
		if list, err := m.store.ListNodes(true); err == nil {
			nodes = list
		}
	}
	groups := []storage.Group{}
	if m.store != nil {
		if g, err := m.store.ListGroups(); err == nil {
			groups = g
		}
	}

	checks := make([]map[string]any, 0, 8)

	// 1. target binary.
	{
		status := "passed"
		detail := ""
		if !validTarget {
			status = "failed"
			detail = fmt.Sprintf("unknown kernel %q", target)
		} else {
			binPath := filepath.Join(m.rootDir, "bin", target)
			exists, exec, size := binaryExecutable(binPath)
			switch {
			case !exists:
				status = "failed"
				detail = "binary missing: " + binPath
			case !exec:
				status = "failed"
				detail = fmt.Sprintf("binary not executable: %s", binPath)
			default:
				detail = fmt.Sprintf("binary ok: %s (%d bytes)", binPath, size)
			}
		}
		checks = append(checks, map[string]any{"id": "target", "status": status, "detail": detail})
	}

	// 2. system.
	{
		status := "passed"
		detail := runtime.GOOS + "/" + runtime.GOARCH
		if runtime.GOOS != "linux" {
			detail += " (dev host; core service not managed)"
		}
		checks = append(checks, map[string]any{"id": "system", "status": status, "detail": detail})
	}

	// 3. port conflicts: mixedPort and controllerAddr.
	{
		mixedPort := profile.MixedPort
		if mixedPort == 0 {
			mixedPort = 7890
		}
		ctrlAddr := profile.ControllerAddr
		if ctrlAddr == "" {
			ctrlAddr = "127.0.0.1:9090"
		}
		ctrlPort := addrPort(ctrlAddr)

		status := "passed"
		var parts []string
		checkPort := func(name string, port int) {
			if port <= 0 {
				parts = append(parts, fmt.Sprintf("%s: invalid port %d", name, port))
				status = "failed"
				return
			}
			if !portInUse(port) {
				parts = append(parts, fmt.Sprintf("%s port %d free", name, port))
				return
			}
			if coreUp {
				parts = append(parts, fmt.Sprintf("%s port %d in use by active core (handed over on switch)", name, port))
				return
			}
			parts = append(parts, fmt.Sprintf("%s port %d occupied by another process", name, port))
			status = "failed"
		}
		checkPort("mixedPort", mixedPort)
		checkPort("controllerAddr", ctrlPort)
		checks = append(checks, map[string]any{"id": "conflicts", "status": status, "detail": strings.Join(parts, "; ")})
	}

	// 4. compatibility.
	{
		status := "passed"
		detail := "no compatibility issues"
		if target == "mihomo" {
			warnings := scanMihomoCompat(profile, nodes)
			if len(warnings) > 0 {
				status = "warning"
				detail = strings.Join(warnings, "; ")
			}
		}
		checks = append(checks, map[string]any{"id": "compatibility", "status": status, "detail": detail})
	}

	// 5. rulesets (local .srs cache).
	{
		dir := profile.RulesetCacheDir
		if dir == "" {
			dir = engine.RulesetCacheDir
		}
		count := 0
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() || !strings.HasSuffix(e.Name(), ".srs") {
					continue
				}
				if info, ierr := e.Info(); ierr == nil && info.Size() > 0 {
					count++
				}
			}
		}
		status := "passed"
		detail := fmt.Sprintf("%d cached rule-set(s) in %s", count, dir)
		if count == 0 {
			status = "warning"
			detail = fmt.Sprintf("no cached .srs in %s; cold start will fetch remote rule-sets", dir)
		}
		checks = append(checks, map[string]any{"id": "rulesets", "status": status, "detail": detail})
	}

	// 6. config build + preflight validation.
	{
		status := "passed"
		detail := ""
		if !validTarget {
			status = "failed"
			detail = "skipped: invalid target kernel"
		} else {
			p := profile
			p.Kernel = target
			etcDir := filepath.Join(m.rootDir, "etc")
			files, err := buildKernelConfigFiles(p, nodes, groups, etcDir)
			if err != nil {
				status = "failed"
				detail = "config build failed: " + err.Error()
			} else {
				primary := filepath.Join(etcDir, primaryConfigName(target))
				content, ok := files[primary]
				if !ok {
					status = "failed"
					detail = "generated config missing " + primaryConfigName(target)
				} else if verr := m.validateKernelConfig(target, string(content)); verr != nil {
					status = "failed"
					detail = verr.Error()
				} else {
					detail = fmt.Sprintf("config generated (%d bytes)", len(content))
				}
			}
		}
		checks = append(checks, map[string]any{"id": "config", "status": status, "detail": detail})
	}

	// 7. firewall bypass files.
	{
		status := "passed"
		detail := "bypass CN disabled"
		if profile.Rules.BypassCN || profile.Routing.Rules.BypassCN {
			etcDir := filepath.Join(m.rootDir, "etc")
			sb := filepath.Join(etcDir, "entry-bypass.nft")
			mh := filepath.Join(etcDir, "mihomo-entry-bypass.nft")
			if _, e1 := os.Stat(sb); e1 == nil {
				detail = "entry-bypass.nft present"
			} else if _, e2 := os.Stat(mh); e2 == nil {
				detail = "mihomo-entry-bypass.nft present"
			} else {
				status = "warning"
				detail = "bypass CN enabled but no nft bypass file found yet (generated on deploy)"
			}
		}
		checks = append(checks, map[string]any{"id": "firewall", "status": status, "detail": detail})
	}

	// 8. dns guard: direct DNS configured.
	{
		status := "passed"
		detail := "direct DNS: " + profile.DirectDNS
		if strings.TrimSpace(profile.DirectDNS) == "" {
			status = "warning"
			detail = "direct DNS not configured"
		}
		checks = append(checks, map[string]any{"id": "dnsGuard", "status": status, "detail": detail})
	}

	if strings.Contains(r.Header.Get("Accept"), "application/x-ndjson") {
		w.Header().Set("Content-Type", "application/x-ndjson; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		for _, chk := range checks {
			b, _ := json.Marshal(map[string]any{"check": chk})
			_, _ = w.Write(append(b, '\n'))
			if flusher != nil {
				flusher.Flush()
			}
		}
		doneLine, _ := json.Marshal(map[string]any{"done": true, "kernel": target})
		_, _ = w.Write(append(doneLine, '\n'))
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"kernel": target,
		"checks": checks,
	})
}
