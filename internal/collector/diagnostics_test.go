package collector

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"jbox/internal/storage"
)

func TestScrubTextMasksSecretsAndPublicIPs(t *testing.T) {
	in := strings.Join([]string{
		"dial 8.8.8.4:443 from 192.168.1.10 via 10.0.0.5 / 172.16.17.246 / 127.0.0.1",
		"Authorization: Bearer abc123DEF456ghi",
		"X-API-Key: secretkey99",
		"apikey jbx_deadbeef1234",
		"https://user:pass@93.184.216.34/api?token=abcdef123&foo=bar&password=hunter2&secret=s3&key=k9",
	}, "\n")

	got := ScrubText(in)

	// Public IPv4 must be masked; private + loopback must survive verbatim.
	if strings.Contains(got, "8.8.8.4") || strings.Contains(got, "93.184.216.34") {
		t.Fatalf("public IPv4 leaked: %q", got)
	}
	if !strings.Contains(got, "<wan1-ipv4>") {
		t.Fatalf("expected <wan1-ipv4> placeholder, got %q", got)
	}
	for _, private := range []string{"192.168.1.10", "10.0.0.5", "172.16.17.246", "127.0.0.1"} {
		if !strings.Contains(got, private) {
			t.Fatalf("private IP %s was masked: %q", private, got)
		}
	}

	// Every kind of secret must be gone.
	for _, secret := range []string{"abc123DEF456ghi", "secretkey99", "deadbeef", "abcdef123", "hunter2", "s3", "k9", "user:pass"} {
		if strings.Contains(got, secret) {
			t.Fatalf("secret fragment %q leaked: %q", secret, got)
		}
	}
	// Non-sensitive query params stay readable.
	if !strings.Contains(got, "foo=bar") {
		t.Fatalf("non-sensitive query param removed: %q", got)
	}
	if !strings.Contains(got, "***@") {
		t.Fatalf("userinfo not masked with ***@: %q", got)
	}
	if ScrubText("") != "" {
		t.Fatal("ScrubText(\"\") must return empty string")
	}
}

// testRollbackELF builds a minimal ELF buffer accepted by validateELFBinary on
// both linux and non-linux hosts; tag differentiates payloads.
func testRollbackELF(tag byte) []byte {
	b := make([]byte, 64)
	copy(b, "\x7fELF")
	switch runtime.GOARCH {
	case "amd64":
		b[18] = 62
	case "arm64":
		b[18] = 183
	}
	b[63] = tag
	return b
}

func TestHandleRollbackSwapsNewestValidBackup(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	livePath := filepath.Join(binDir, "jbox-panel")
	current := testRollbackELF(1)
	if err := os.WriteFile(livePath, current, 0o755); err != nil {
		t.Fatal(err)
	}

	olderBackup := filepath.Join(binDir, "jbox-panel.bak.20260101")
	olderData := testRollbackELF(2)
	if err := os.WriteFile(olderBackup, olderData, 0o755); err != nil {
		t.Fatal(err)
	}
	newestBackup := filepath.Join(binDir, "jbox-panel.bak.20260202")
	newestData := testRollbackELF(3)
	if err := os.WriteFile(newestBackup, newestData, 0o755); err != nil {
		t.Fatal(err)
	}
	oldTime := time.Now().Add(-time.Hour)
	if err := os.Chtimes(olderBackup, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	svc := NewService(root, nil)
	restarted := make(chan struct{}, 1)
	svc.restartPanel = func() {
		select {
		case restarted <- struct{}{}:
		default:
		}
	}

	rec := httptest.NewRecorder()
	svc.HandleRollback(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/rollback", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ok, _ := resp["ok"].(bool); !ok {
		t.Fatalf("ok not true: %v", resp)
	}
	if target, _ := resp["target"].(string); target != "jbox-panel.bak.20260202" {
		t.Fatalf("target=%q, want newest backup", target)
	}
	if restarting, _ := resp["restarting"].(bool); !restarting {
		t.Fatalf("restarting not true: %v", resp)
	}

	// Live binary must now equal the newest backup; previous current is kept.
	gotLive, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotLive) != string(newestData) {
		t.Fatalf("live binary not replaced by backup (got %d bytes, want %d)", len(gotLive), len(newestData))
	}
	gotPrev, err := os.ReadFile(filepath.Join(binDir, "jbox-panel.pre-rollback"))
	if err != nil {
		t.Fatalf("pre-rollback snapshot missing: %v", err)
	}
	if string(gotPrev) != string(current) {
		t.Fatalf("pre-rollback snapshot does not hold previous binary")
	}

	select {
	case <-restarted:
	case <-time.After(2 * time.Second):
		t.Fatal("restart hook was not invoked")
	}
}

func TestHandleRollbackNoUsableBackupReturns404(t *testing.T) {
	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "jbox-panel"), testRollbackELF(1), 0o755); err != nil {
		t.Fatal(err)
	}
	// Invalid candidate: non-empty but not an ELF image.
	if err := os.WriteFile(filepath.Join(binDir, "jbox-panel.bak.bad"), []byte("not-an-elf"), 0o755); err != nil {
		t.Fatal(err)
	}

	svc := NewService(root, nil)
	called := false
	svc.restartPanel = func() { called = true }

	rec := httptest.NewRecorder()
	svc.HandleRollback(rec, httptest.NewRequest(http.MethodPost, "/api/jbox/rollback", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status=%d, want 404; body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if ok, _ := resp["ok"].(bool); ok {
		t.Fatalf("ok must be false without backup: %v", resp)
	}
	if msg, _ := resp["error"].(string); msg == "" {
		t.Fatalf("expected clear error message, got %v", resp)
	}
	if called {
		t.Fatal("restart hook must not fire when rollback fails")
	}
}

func TestCollapseDayHostsFoldsTailIntoOther(t *testing.T) {
	const total = 25
	records := make([]storage.TrafficDetailRow, 0, total)
	for i := 0; i < total; i++ {
		records = append(records, storage.TrafficDetailRow{
			Day:      "2026-12-01",
			Hour:     10,
			Client:   "172.16.17.88",
			Node:     "直连",
			Host:     "host-" + string(rune('a'+i)) + ".example",
			IsDirect: true,
			Upload:   int64((i + 1) * 100),
			Download: int64((i + 1) * 10),
			Conns:    1,
		})
	}

	var wantUp, wantDown, wantConns int64
	for _, r := range records {
		wantUp += r.Upload
		wantDown += r.Download
		wantConns += r.Conns
	}

	out := CollapseDayHosts(records, 20)
	if len(out) != 21 {
		t.Fatalf("expected 20 kept hosts + __other__, got %d rows", len(out))
	}
	var gotUp, gotDown, gotConns int64
	var other *storage.TrafficDetailRow
	for i := range out {
		gotUp += out[i].Upload
		gotDown += out[i].Download
		gotConns += out[i].Conns
		if out[i].Host == "__other__" {
			other = &out[i]
		}
	}
	if gotUp != wantUp || gotDown != wantDown || gotConns != wantConns {
		t.Fatalf("totals changed by collapse: got up=%d down=%d conns=%d, want up=%d down=%d conns=%d",
			gotUp, gotDown, gotConns, wantUp, wantDown, wantConns)
	}
	if other == nil {
		t.Fatal("missing __other__ bucket")
	}
	// The 5 lowest-traffic hosts (i=0..4) must be folded.
	var wantOtherUp, wantOtherDown int64
	for i := 0; i < 5; i++ {
		wantOtherUp += int64((i + 1) * 100)
		wantOtherDown += int64((i + 1) * 10)
	}
	if other.Upload != wantOtherUp || other.Download != wantOtherDown || other.Conns != 5 {
		t.Fatalf("__other__ = up=%d down=%d conns=%d, want up=%d down=%d conns=5",
			other.Upload, other.Download, other.Conns, wantOtherUp, wantOtherDown)
	}

	// Under the keep threshold records must be returned unchanged.
	small := records[:5]
	unchanged := CollapseDayHosts(small, 20)
	if len(unchanged) != len(small) {
		t.Fatalf("collapse must be a no-op below threshold: got %d rows", len(unchanged))
	}
}

func TestCollapseDayHostsMergesPerTuple(t *testing.T) {
	records := []storage.TrafficDetailRow{
		{Day: "2026-12-01", Hour: 1, Client: "c1", Node: "n1", Host: "top1", Upload: 1000},
		{Day: "2026-12-01", Hour: 1, Client: "c1", Node: "n1", Host: "top2", Upload: 900},
		{Day: "2026-12-01", Hour: 1, Client: "c1", Node: "n1", Host: "low1", Upload: 10, Download: 5, Conns: 2},
		{Day: "2026-12-01", Hour: 1, Client: "c1", Node: "n1", Host: "low2", Upload: 20, Download: 7, Conns: 3},
		{Day: "2026-12-01", Hour: 2, Client: "c1", Node: "n1", Host: "low3", Upload: 30, Download: 1, Conns: 1},
	}
	out := CollapseDayHosts(records, 2)
	// hour1: top1, top2, __other__ merged low1+low2; hour2: __other__ for low3.
	if len(out) != 4 {
		t.Fatalf("expected 4 rows after collapse, got %d: %+v", len(out), out)
	}
	var h1Other, h2Other *storage.TrafficDetailRow
	for i := range out {
		r := &out[i]
		if r.Host != "__other__" {
			continue
		}
		switch r.Hour {
		case 1:
			h1Other = r
		case 2:
			h2Other = r
		}
	}
	if h1Other == nil || h1Other.Upload != 30 || h1Other.Download != 12 || h1Other.Conns != 5 {
		t.Fatalf("hour1 __other__ not merged: %+v", h1Other)
	}
	if h2Other == nil || h2Other.Upload != 30 || h2Other.Download != 1 || h2Other.Conns != 1 {
		t.Fatalf("hour2 __other__ not merged: %+v", h2Other)
	}
}

func TestParseARPActiveCount(t *testing.T) {
	sample := "IP address       HW type     Flags       HW address            Mask     Device\n" +
		"172.16.17.1      0x1         0x2         aa:bb:cc:dd:ee:01     *        eth0\n" +
		"172.16.17.20     0x1         0x2         aa:bb:cc:dd:ee:02     *        eth0\n" +
		"172.16.17.20     0x1         0x2         aa:bb:cc:dd:ee:02     *        eth0\n" +
		"172.16.17.99     0x1         0x0         00:00:00:00:00:00     *        eth0\n" +
		"172.16.17.5      0x1         0x6         aa:bb:cc:dd:ee:04     *        eth0\n" +
		"0.0.0.0          0x1         0x2         00:00:00:00:00:00     *        eth0\n" +
		"8.8.8.8          0x1         0x2         aa:bb:cc:dd:ee:03     *        eth0\n"
	if got := parseARPActiveCount(sample); got != 3 {
		t.Fatalf("parseARPActiveCount = %d, want 3", got)
	}
	if got := parseARPActiveCount(""); got != 0 {
		t.Fatalf("empty ARP table = %d, want 0", got)
	}
	// Incomplete entries alone must not count.
	incomplete := "IP address HW type Flags HW address Mask Device\n172.16.17.99 0x1 0x0 00:00:00:00:00:00 * eth0\n"
	if got := parseARPActiveCount(incomplete); got != 0 {
		t.Fatalf("incomplete ARP entry counted: %d", got)
	}
}
