package mosdns

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestBuildConfigYAMLDefaultsAndAntiLoop(t *testing.T) {
	cfg := DefaultConfig()
	yml, err := BuildConfigYAML(cfg, "/opt/jbox/data/mosdns", 7890)
	if err != nil {
		t.Fatalf("BuildConfigYAML error: %v", err)
	}
	var parsed map[string]any
	if err := yaml.Unmarshal([]byte(yml), &parsed); err != nil {
		t.Fatalf("generated YAML invalid: %v", err)
	}
	if !strings.Contains(yml, "so_mark: 33554432") {
		t.Errorf("expected bypass so_mark (0x02000000 = 33554432) in forward_local")
	}
	if !strings.Contains(yml, "socks5: 127.0.0.1:7890") {
		t.Errorf("expected forward_remote to route via local socks5 127.0.0.1:7890")
	}
	if !strings.Contains(yml, "[::]:53") {
		t.Errorf("expected server listen on [::]:53")
	}
	if !strings.Contains(yml, "reject_adlist") || !strings.Contains(yml, "reject_qtype65") {
		t.Errorf("expected adlist and qtype65 rejection plugins enabled by default")
	}
}

func TestParsePrometheusMetrics(t *testing.T) {
	sample := `
mosdns_cache_hit_total{tag="lazy_cache"} 4432
mosdns_cache_lazy_hit_total{tag="lazy_cache"} 3241
mosdns_cache_query_total{tag="lazy_cache"} 4878
mosdns_cache_size_current{tag="lazy_cache"} 2170
mosdns_metrics_collector_err_total{name="metrics"} 78
mosdns_metrics_collector_query_total{name="metrics"} 14187
mosdns_metrics_collector_response_latency_millisecond_sum{name="metrics"} 46755
mosdns_metrics_collector_response_latency_millisecond_count{name="metrics"} 14109
`
	s := parsePrometheusMetrics(sample)
	if !s.Available || s.TotalQueries != 14187 || s.CacheHits != 4432 || s.CacheSize != 2170 {
		t.Fatalf("unexpected metrics snapshot: %+v", s)
	}
	if s.CacheHitRate < 90 || s.CacheHitRate > 91.5 {
		t.Errorf("expected ~90.9%% hit rate, got %.2f", s.CacheHitRate)
	}
	if s.AvgLatencyMs < 3.0 || s.AvgLatencyMs > 3.5 {
		t.Errorf("expected ~3.31ms avg latency, got %.2f", s.AvgLatencyMs)
	}
}

func TestExtractAdblockDomains(t *testing.T) {
	raw := `[Adblock Plus]
! comment
||telemetry.001-studio.com^
||ad.001zb.com^
@@||whitelist.example.com^
not-a-rule
`
	out := extractAdblockDomains(raw)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || lines[0] != "telemetry.001-studio.com" || lines[1] != "ad.001zb.com" {
		t.Fatalf("unexpected extracted domains: %#v", lines)
	}
}

func TestQueryLogsParsingAndFiltering(t *testing.T) {
	tmp := t.TempDir()
	mgr := NewManager(tmp, "systemd", nil, nil)
	if err := os.MkdirAll(mgr.dataDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	logContent := strings.Join([]string{
		"2026-12-05T22:42:51.999+0800\tINFO\tlocal_sequence.r0\tforward_local\t{\"uqid\": 1, \"client\": \"::ffff:172.16.17.55\", \"qname\": \"www.baidu.com.\", \"qtype\": 1, \"qclass\": 1, \"rcode\": 0, \"elapsed\": \"691µs\"}",
		"2026-12-05T22:42:53.947+0800\tINFO\treject_adlist.r0\treject_adlist\t{\"uqid\": 2, \"client\": \"::ffff:172.16.17.55\", \"qname\": \"ad.example.com.\", \"qtype\": 1, \"qclass\": 1, \"rcode\": 3, \"elapsed\": \"91µs\"}",
		"2026-12-05T22:42:56.514+0800\tINFO\tremote_sequence.r0\tforward_remote\t{\"uqid\": 3, \"client\": \"::ffff:192.168.77.2\", \"qname\": \"www.google.com.\", \"qtype\": 28, \"qclass\": 1, \"rcode\": 0, \"elapsed\": \"163ms\"}",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(mgr.dataDir(), "mosdns.log"), []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	entries, sum, topBlocked, topClients := mgr.QueryLogs("", "all", "", 50)
	if sum.Total != 3 || sum.Local != 1 || sum.Remote != 1 || sum.Blocked != 1 || sum.BlockedAd != 1 {
		t.Fatalf("unexpected summary: %+v", sum)
	}
	if len(entries) != 3 || entries[0].Domain != "www.google.com" || entries[0].QType != "AAAA" || entries[0].Client != "192.168.77.2" {
		t.Fatalf("unexpected newest-first entry: %+v", entries)
	}
	if len(topBlocked) != 1 || topBlocked[0]["domain"] != "ad.example.com" {
		t.Fatalf("unexpected topBlocked: %+v", topBlocked)
	}
	if len(topClients) != 2 || topClients[0]["client"] != "172.16.17.55" {
		t.Fatalf("unexpected topClients: %+v", topClients)
	}

	blockedOnly, _, _, _ := mgr.QueryLogs("ad.example", "blocked", "", 50)
	if len(blockedOnly) != 1 || blockedOnly[0].Action != "block_ad" {
		t.Fatalf("expected 1 filtered blocked entry, got %+v", blockedOnly)
	}
}
