package store

import (
	"os"
	"path/filepath"
	"testing"

	"jbox/internal/collector"
	"jbox/internal/engine"
)

func TestOpenCreatesDefaults(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	p := s.GetPrefs()
	if p.Kernel != KernelSingBox {
		t.Errorf("kernel = %q, want %q", p.Kernel, KernelSingBox)
	}
	if p.ProxyMode != ProxyModeSysProxy {
		t.Errorf("proxyMode = %q, want %q", p.ProxyMode, ProxyModeSysProxy)
	}
	if p.MixedPort != DefaultMixedPort {
		t.Errorf("mixedPort = %d, want %d", p.MixedPort, DefaultMixedPort)
	}
	if p.ControllerAddr != DefaultControllerAddr {
		t.Errorf("controllerAddr = %q, want %q", p.ControllerAddr, DefaultControllerAddr)
	}
	if p.Theme != DefaultTheme {
		t.Errorf("theme = %q, want %q", p.Theme, DefaultTheme)
	}
	if p.Language != DefaultLanguage {
		t.Errorf("language = %q, want %q", p.Language, DefaultLanguage)
	}
	if p.DirectDNSMode != DefaultDirectDNSMode {
		t.Errorf("directDnsMode = %q, want %q", p.DirectDNSMode, DefaultDirectDNSMode)
	}
	if len(s.ListProfiles()) != 0 {
		t.Errorf("expected empty profile list")
	}
}

func TestOpenRejectsEmptyDir(t *testing.T) {
	if _, err := Open(""); err == nil {
		t.Fatalf("expected error for empty dir")
	}
}

func TestSavePrefsPersists(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	p := s.GetPrefs()
	p.Kernel = KernelMihomo
	p.ProxyMode = ProxyModeTUN
	p.MixedPort = 1080
	p.ControllerAddr = "0.0.0.0:9090"
	p.ControllerSecret = "abc"
	p.AutoStart = true
	p.Theme = "dark"
	p.Language = "en-US"
	p.PauseWiFiSSIDs = []string{"Home", "Office"}
	p.DirectDNSMode = "dns.google"
	p.SingBoxPath = "/opt/sing-box"
	p.MihomoPath = "/opt/mihomo"
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, prefsFile)); err != nil {
		t.Fatalf("prefs.json not written: %v", err)
	}

	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := s2.GetPrefs()
	if got.Kernel != KernelMihomo || got.ProxyMode != ProxyModeTUN || got.MixedPort != 1080 {
		t.Errorf("round-trip mismatch: %#v", got)
	}
	if got.ControllerAddr != "0.0.0.0:9090" || got.ControllerSecret != "abc" || !got.AutoStart {
		t.Errorf("round-trip mismatch: %#v", got)
	}
	if len(got.PauseWiFiSSIDs) != 2 || got.PauseWiFiSSIDs[0] != "Home" {
		t.Errorf("pauseWifiSsids mismatch: %#v", got.PauseWiFiSSIDs)
	}
	if got.SingBoxPath != "/opt/sing-box" || got.MihomoPath != "/opt/mihomo" {
		t.Errorf("kernel paths mismatch: %#v", got)
	}
}

func TestSavePrefsNormalizesInvalidValues(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.SavePrefs(Preferences{Kernel: "v2ray", ProxyMode: "bogus", MixedPort: -5}); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	got := s.GetPrefs()
	if got.Kernel != KernelSingBox {
		t.Errorf("kernel = %q, want default", got.Kernel)
	}
	if got.ProxyMode != ProxyModeSysProxy {
		t.Errorf("proxyMode = %q, want default", got.ProxyMode)
	}
	if got.MixedPort != DefaultMixedPort {
		t.Errorf("mixedPort = %d, want default", got.MixedPort)
	}
	if got.ControllerAddr != DefaultControllerAddr {
		t.Errorf("controllerAddr = %q, want default", got.ControllerAddr)
	}
	if got.PauseWiFiSSIDs == nil {
		t.Errorf("pauseWifiSsids should be non-nil empty slice")
	}
}

func TestProfileCRUD(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	bundle := &collector.ClientSyncBundle{
		SchemaVersion: 1,
		RouterID:      "r1",
		RouterName:    "router-1",
		Profile:       engine.DefaultProfile(),
	}
	prof := ServerProfile{
		ID:         "p1",
		Name:       "Home",
		ServerURL:  "http://172.16.17.247:7777",
		DeviceID:   "dev1",
		DeviceName: "Mac mini",
		RouterID:   "r1",
		RouterName: "router-1",
		Token:      "tok",
		Bundle:     bundle,
	}
	if err := s.UpsertProfile(prof); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	if err := s.UpsertProfile(ServerProfile{Name: "no id"}); err == nil {
		t.Errorf("expected error for empty ID")
	}
	if got := s.ListProfiles(); len(got) != 1 || got[0].ID != "p1" {
		t.Fatalf("ListProfiles = %#v", got)
	}
	if got, ok := s.GetProfile("p1"); !ok || got.Name != "Home" || got.Bundle == nil {
		t.Fatalf("GetProfile = %#v, ok=%v", got, ok)
	}
	if _, ok := s.GetProfile("missing"); ok {
		t.Errorf("expected miss for unknown id")
	}

	prof.Name = "Home (updated)"
	prof.SyncError = "boom"
	if err := s.UpsertProfile(prof); err != nil {
		t.Fatalf("UpsertProfile update: %v", err)
	}
	if got := s.ListProfiles(); len(got) != 1 || got[0].Name != "Home (updated)" || got[0].SyncError != "boom" {
		t.Fatalf("update not applied: %#v", got)
	}

	// Persistence across reopen.
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if got, ok := s2.GetProfile("p1"); !ok || got.Name != "Home (updated)" || got.Token != "tok" {
		t.Fatalf("reloaded profile = %#v, ok=%v", got, ok)
	}

	if err := s.DeleteProfile("p1"); err != nil {
		t.Fatalf("DeleteProfile: %v", err)
	}
	if len(s.ListProfiles()) != 0 {
		t.Errorf("profile not deleted")
	}
	if err := s.DeleteProfile("p1"); err != nil {
		t.Errorf("deleting unknown profile should be a no-op, got %v", err)
	}
}

func TestActiveProfile(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, ok := s.ActiveProfile(); ok {
		t.Fatalf("expected no active profile initially")
	}
	if err := s.UpsertProfile(ServerProfile{ID: "p1", Name: "A"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	p := s.GetPrefs()
	p.ActiveProfileID = "p1"
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	if got, ok := s.ActiveProfile(); !ok || got.ID != "p1" {
		t.Fatalf("ActiveProfile = %#v, ok=%v", got, ok)
	}
	p.ActiveProfileID = "gone"
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	if _, ok := s.ActiveProfile(); ok {
		t.Errorf("expected no active profile for dangling id")
	}
}

func TestDefaultPrefsFeatureToggles(t *testing.T) {
	p := DefaultPreferences()
	if p.SpeedtestURL != DefaultSpeedtestURL {
		t.Errorf("speedtestUrl = %q, want %q", p.SpeedtestURL, DefaultSpeedtestURL)
	}
	if p.SpeedtestTimeoutMs != 5000 {
		t.Errorf("speedtestTimeoutMs = %d, want 5000", p.SpeedtestTimeoutMs)
	}
	if p.LatencyLowMs != 200 || p.LatencyMedMs != 500 {
		t.Errorf("latency = %d/%d, want 200/500", p.LatencyLowMs, p.LatencyMedMs)
	}
	if p.UpdateSource != "auto" {
		t.Errorf("updateSource = %q, want auto", p.UpdateSource)
	}
	if p.CustomRules == nil {
		t.Errorf("customRules should be non-nil empty slice")
	}
}

func TestSavePrefsNormalizesNewFields(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	// Zero/invalid values must be normalized to defaults on save.
	if err := s.SavePrefs(Preferences{
		Kernel:             KernelSingBox,
		SpeedtestTimeoutMs: 0,
		LatencyLowMs:       -1,
		LatencyMedMs:       10, // <= LatencyLowMs (200) -> reset to 500
		UpdateSource:       "",
		SpeedtestURL:       "",
	}); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	got := s.GetPrefs()
	if got.SpeedtestTimeoutMs != 5000 {
		t.Errorf("speedtestTimeoutMs = %d, want 5000", got.SpeedtestTimeoutMs)
	}
	if got.LatencyLowMs != 200 {
		t.Errorf("latencyLowMs = %d, want 200", got.LatencyLowMs)
	}
	if got.LatencyMedMs != 500 {
		t.Errorf("latencyMedMs = %d, want 500", got.LatencyMedMs)
	}
	if got.UpdateSource != "auto" {
		t.Errorf("updateSource = %q, want auto", got.UpdateSource)
	}
	if got.SpeedtestURL != DefaultSpeedtestURL {
		t.Errorf("speedtestUrl = %q, want default", got.SpeedtestURL)
	}
}

func TestCustomRulesRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	p := s.GetPrefs()
	p.CustomRules = []CustomRule{
		{ID: "r1", Type: "domain_suffix", Value: "example.com", Action: "proxy", Remark: "test"},
	}
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := s2.GetPrefs()
	if len(got.CustomRules) != 1 || got.CustomRules[0].Value != "example.com" || got.CustomRules[0].Action != "proxy" {
		t.Errorf("customRules round-trip = %#v", got.CustomRules)
	}
}

func TestChainProxiesRoundTripAndDeepCopy(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	p := s.GetPrefs()
	p.ChainProxies = []ChainProxy{
		{ID: "c1", Name: "HK 前置", FrontTag: "HK-01", LandingTag: "SG-02", Enabled: true},
		{ID: "c2", Name: "JP 前置", FrontTag: "JP-03", LandingTag: "US-04", Enabled: false},
	}
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}

	// Persistence across reopen.
	s2, err := Open(dir)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got := s2.GetPrefs()
	if len(got.ChainProxies) != 2 {
		t.Fatalf("chainProxies round-trip = %#v", got.ChainProxies)
	}
	if !got.ChainProxies[0].Enabled || got.ChainProxies[0].FrontTag != "HK-01" || got.ChainProxies[0].LandingTag != "SG-02" {
		t.Errorf("chainProxies[0] = %#v", got.ChainProxies[0])
	}
	// enabledChains only reports the enabled hop.
	if ec := got.enabledChains(); len(ec) != 1 || ec[0].ID != "c1" {
		t.Errorf("enabledChains = %#v", ec)
	}

	// GetPrefs must return a deep copy: mutating it must not affect the store.
	got.ChainProxies[0].FrontTag = "MUTATED"
	after := s2.GetPrefs()
	if after.ChainProxies[0].FrontTag == "MUTATED" {
		t.Error("GetPrefs returned a shared ChainProxies slice")
	}
}

func TestAtomicWriteLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if err := s.UpsertProfile(ServerProfile{ID: "p1"}); err != nil {
		t.Fatalf("UpsertProfile: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if e.Name() != profilesFile && e.Name() != prefsFile {
			t.Errorf("unexpected leftover file %q", e.Name())
		}
	}
}

func TestConcurrentAccess(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			_ = s.UpsertProfile(ServerProfile{ID: "p"})
			_ = s.ListProfiles()
			p := s.GetPrefs()
			p.MixedPort = 7890 + i
			_ = s.SavePrefs(p)
			_, _ = s.ActiveProfile()
		}(i)
	}
	for i := 0; i < 8; i++ {
		<-done
	}
}
