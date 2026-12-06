package mosdns

import (
	"fmt"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// BypassSOMark matches jbox-mosdns-ctl's ip rule fwmark (0x02000000 = 33554432)
// so MosDNS domestic upstream queries always bypass Mihomo/sing-box TUN and never loop.
const BypassSOMark = 0x02000000

// Config defines user-configurable settings for the built-in MosDNS server.
type Config struct {
	Enabled             bool     `json:"enabled"`
	ListenPort          int      `json:"listenPort"`
	APIPort             int      `json:"apiPort"`
	LocalUpstreams      []string `json:"localUpstreams"`
	RemoteUpstreams     []string `json:"remoteUpstreams"`
	UseLocalProxy       bool     `json:"useLocalProxy"`
	CustomProxy         string   `json:"customProxy"`
	CacheSize           int      `json:"cacheSize"`
	LazyCacheTTL        int      `json:"lazyCacheTtl"`
	AdBlock             bool     `json:"adBlock"`
	BlockQType65        bool     `json:"blockQtype65"`
	BlockIPv6           bool     `json:"blockIpv6"`
	AutoUpdate          bool     `json:"autoUpdate"`
	UpdateIntervalHours int      `json:"updateIntervalHours"`
	Whitelist           string   `json:"whitelist"`
	Blacklist           string   `json:"blacklist"`
	Hosts               string   `json:"hosts"`
}

// DefaultConfig returns sensible out-of-the-box MosDNS defaults for J-box.
func DefaultConfig() Config {
	return Config{
		Enabled:             true,
		ListenPort:          53,
		APIPort:             8338,
		LocalUpstreams:      []string{"223.5.5.5:53", "119.29.29.29:53"},
		RemoteUpstreams:     []string{"https://dns.google/dns-query", "https://cloudflare-dns.com/dns-query"},
		UseLocalProxy:       true,
		CustomProxy:         "",
		CacheSize:           16384,
		LazyCacheTTL:        86400,
		AdBlock:             true,
		BlockQType65:        true,
		BlockIPv6:           false,
		AutoUpdate:          true,
		UpdateIntervalHours: 168,
		Whitelist:           "",
		Blacklist:           "",
		Hosts:               "",
	}
}

func (c *Config) normalize() {
	def := DefaultConfig()
	if c.ListenPort <= 0 || c.ListenPort > 65535 {
		c.ListenPort = def.ListenPort
	}
	if c.APIPort <= 0 || c.APIPort > 65535 {
		c.APIPort = def.APIPort
	}
	c.LocalUpstreams = cleanStringSlice(c.LocalUpstreams)
	if len(c.LocalUpstreams) == 0 {
		c.LocalUpstreams = def.LocalUpstreams
	}
	c.RemoteUpstreams = cleanStringSlice(c.RemoteUpstreams)
	if len(c.RemoteUpstreams) == 0 {
		c.RemoteUpstreams = def.RemoteUpstreams
	}
	if c.CacheSize < 512 {
		c.CacheSize = def.CacheSize
	}
	if c.CacheSize > 131072 {
		c.CacheSize = 131072
	}
	if c.LazyCacheTTL < 60 {
		c.LazyCacheTTL = def.LazyCacheTTL
	}
	if c.UpdateIntervalHours < 6 {
		c.UpdateIntervalHours = def.UpdateIntervalHours
	}
	c.CustomProxy = strings.TrimSpace(c.CustomProxy)
}

func cleanStringSlice(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func formatUpstreamAddr(addr string) string {
	addr = strings.TrimSpace(addr)
	if strings.Contains(addr, "://") {
		return addr
	}
	if !strings.Contains(addr, ":") {
		return addr + ":53"
	}
	return addr
}

// BuildConfigYAML generates a MosDNS v5 YAML configuration matching J-box anti-loop & logging conventions.
func BuildConfigYAML(cfg Config, dataDir string, mixedPort int) (string, error) {
	cfg.normalize()
	if mixedPort <= 0 {
		mixedPort = 7890
	}
	rulesDir := filepath.Join(dataDir, "rules")
	logPath := filepath.Join(dataDir, "mosdns.log")
	cacheDump := filepath.Join(dataDir, "cache.dump")

	localUps := make([]map[string]any, 0, len(cfg.LocalUpstreams))
	for _, u := range cfg.LocalUpstreams {
		localUps = append(localUps, map[string]any{
			"addr":                 formatUpstreamAddr(u),
			"enable_pipeline":      false,
			"insecure_skip_verify": false,
			"idle_timeout":         30,
			"enable_http3":         false,
			"so_mark":              BypassSOMark,
		})
	}
	localConc := len(localUps)
	if localConc > 2 {
		localConc = 2
	}

	socksAddr := ""
	if cfg.CustomProxy != "" {
		socksAddr = strings.TrimPrefix(cfg.CustomProxy, "socks5://")
		socksAddr = strings.TrimPrefix(socksAddr, "socks5h://")
	} else if cfg.UseLocalProxy {
		socksAddr = fmt.Sprintf("127.0.0.1:%d", mixedPort)
	}

	remoteUps := make([]map[string]any, 0, len(cfg.RemoteUpstreams))
	for _, u := range cfg.RemoteUpstreams {
		entry := map[string]any{
			"addr":                 formatUpstreamAddr(u),
			"insecure_skip_verify": false,
			"idle_timeout":         30,
			"enable_http3":         false,
		}
		if socksAddr != "" {
			entry["socks5"] = socksAddr
		} else {
			entry["so_mark"] = BypassSOMark
		}
		remoteUps = append(remoteUps, entry)
	}
	remoteConc := len(remoteUps)
	if remoteConc > 2 {
		remoteConc = 2
	}

	rejectSeq := []map[string]any{
		{"matches": "qname $blacklist", "exec": "$reject_blacklist"},
	}
	if cfg.AdBlock {
		rejectSeq = append(rejectSeq, map[string]any{"matches": "qname $adlist", "exec": "$reject_adlist"})
	}
	if cfg.BlockQType65 {
		rejectSeq = append(rejectSeq, map[string]any{"matches": "qtype 65", "exec": "$reject_qtype65"})
	}
	if cfg.BlockIPv6 {
		rejectSeq = append(rejectSeq, map[string]any{"matches": "qtype 28", "exec": "$reject_ipv6"})
	}

	cacheSkipMatches := []string{"!qname $blacklist"}
	if cfg.AdBlock {
		cacheSkipMatches = append(cacheSkipMatches, "!qname $adlist")
	}

	plugins := []map[string]any{
		{
			"tag":  "geosite_cn",
			"type": "domain_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "geosite_cn.txt")}},
		},
		{
			"tag":  "geoip_cn",
			"type": "ip_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "geoip_cn.txt")}},
		},
		{
			"tag":  "geosite_noncn",
			"type": "domain_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "geosite_noncn.txt")}},
		},
		{
			"tag":  "adlist",
			"type": "domain_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "adlist.txt")}},
		},
		{
			"tag":  "whitelist",
			"type": "domain_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "whitelist.txt")}},
		},
		{
			"tag":  "blacklist",
			"type": "domain_set",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "blacklist.txt")}},
		},
		{
			"tag":  "hosts",
			"type": "hosts",
			"args": map[string]any{"files": []string{filepath.Join(rulesDir, "hosts.txt")}},
		},
		{
			"tag":  "lazy_cache",
			"type": "cache",
			"args": map[string]any{
				"size":           cfg.CacheSize,
				"lazy_cache_ttl": cfg.LazyCacheTTL,
				"dump_file":      cacheDump,
				"dump_interval":  3600,
			},
		},
		{
			"tag":  "reject_3",
			"type": "sequence",
			"args": []map[string]any{{"exec": "reject 3"}},
		},
		{
			"tag":  "reject_blacklist",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary reject_blacklist"},
				{"exec": "$reject_3"},
			},
		},
		{
			"tag":  "reject_adlist",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary reject_adlist"},
				{"exec": "$reject_3"},
			},
		},
		{
			"tag":  "reject_qtype65",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary reject_qtype65"},
				{"exec": "$reject_3"},
			},
		},
		{
			"tag":  "reject_ipv6",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary reject_ipv6"},
				{"exec": "reject 0"},
			},
		},
		{
			"tag":  "forward_local",
			"type": "forward",
			"args": map[string]any{
				"concurrent": localConc,
				"upstreams":  localUps,
			},
		},
		{
			"tag":  "forward_remote",
			"type": "forward",
			"args": map[string]any{
				"concurrent": remoteConc,
				"upstreams":  remoteUps,
			},
		},
		{
			"tag":  "local_sequence",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary forward_local"},
				{"exec": "$forward_local"},
			},
		},
		{
			"tag":  "remote_sequence",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "query_summary forward_remote"},
				{"exec": "$forward_remote"},
			},
		},
		{
			"tag":  "has_resp_sequence",
			"type": "sequence",
			"args": []map[string]any{
				{"matches": "has_resp", "exec": "ttl 0-0"},
				{"matches": "has_resp", "exec": "accept"},
			},
		},
		{
			"tag":  "query_is_reject_domain",
			"type": "sequence",
			"args": rejectSeq,
		},
		{
			"tag":  "fallback_sequence",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "$remote_sequence"},
				{"matches": "resp_ip $geoip_cn", "exec": "$local_sequence"},
				{"matches": "has_resp", "exec": "ttl 0-0"},
				{"matches": "has_resp", "exec": "accept"},
			},
		},
		{
			"tag":  "main_sequence",
			"type": "sequence",
			"args": []map[string]any{
				{"exec": "metrics_collector metrics"},
				{"exec": "$hosts"},
				{"exec": "jump has_resp_sequence"},
				{"matches": "qname $whitelist", "exec": "$local_sequence"},
				{"exec": "jump has_resp_sequence"},
				{"exec": "$query_is_reject_domain"},
				{"exec": "jump has_resp_sequence"},
				{"matches": cacheSkipMatches, "exec": "$lazy_cache"},
				{"matches": "qname $geosite_cn", "exec": "$local_sequence"},
				{"exec": "jump has_resp_sequence"},
				{"matches": "qname $geosite_noncn", "exec": "$remote_sequence"},
				{"exec": "jump has_resp_sequence"},
				{"exec": "$fallback_sequence"},
			},
		},
		{
			"tag":  "udp_server",
			"type": "udp_server",
			"args": map[string]any{
				"entry":  "main_sequence",
				"listen": fmt.Sprintf("[::]:%d", cfg.ListenPort),
			},
		},
		{
			"tag":  "tcp_server",
			"type": "tcp_server",
			"args": map[string]any{
				"entry":  "main_sequence",
				"listen": fmt.Sprintf("[::]:%d", cfg.ListenPort),
			},
		},
	}

	root := map[string]any{
		"log": map[string]any{
			"level": "info",
			"file":  logPath,
		},
		"api": map[string]any{
			"http": fmt.Sprintf("127.0.0.1:%d", cfg.APIPort),
		},
		"include": []any{},
		"plugins": plugins,
	}

	b, err := yaml.Marshal(root)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
