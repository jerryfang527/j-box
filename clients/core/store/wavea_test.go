package store

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"jbox/internal/collector"
)

func TestServerProfileSourceType(t *testing.T) {
	cases := []struct {
		name    string
		profile ServerProfile
		want    string
	}{
		{"legacy paired profile is inferred as router", ServerProfile{ID: "p1", ServerURL: "http://192.168.1.2:7777"}, SourceRouter},
		{"legacy profile without server is offline", ServerProfile{ID: "p2"}, SourceOffline},
		{"legacy standalone bundle", ServerProfile{ID: "p3", Bundle: &collector.ClientSyncBundle{RouterID: SourceStandalone}}, SourceStandalone},
		{"explicit value wins over inference", ServerProfile{ID: "p4", ServerURL: "http://192.168.1.2:7777", SourceType: SourceOffline}, SourceOffline},
		{"unknown value falls back to inference", ServerProfile{ID: "p5", SourceType: "bogus"}, SourceOffline},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.profile.EffectiveSourceType(); got != c.want {
				t.Fatalf("EffectiveSourceType() = %q, want %q", got, c.want)
			}
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, profilesFile), mustJSON(t, []ServerProfile{c.profile}), 0o644); err != nil {
				t.Fatal(err)
			}
			s, err := Open(dir)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			// Legacy data is inferred on read; the file is not rewritten.
			if got := s.ListProfiles()[0].SourceType; got != c.want {
				t.Errorf("ListProfiles SourceType = %q, want %q", got, c.want)
			}
			got, ok := s.GetProfile(c.profile.ID)
			if !ok || got.SourceType != c.want {
				t.Errorf("GetProfile = %+v, want %q", got, c.want)
			}
			if err := s.UpsertProfile(c.profile); err != nil {
				t.Fatal(err)
			}
			if _, ok := s.ActiveProfile(); ok {
				t.Error("no active profile expected")
			}
			if err := s.SavePrefs(Preferences{ActiveProfileID: c.profile.ID}); err != nil {
				t.Fatal(err)
			}
			if got, ok := s.ActiveProfile(); !ok || got.SourceType != c.want {
				t.Errorf("ActiveProfile = %+v, want %q", got, c.want)
			}
		})
	}

	// SourceType is omitted from JSON when empty, so old files stay compatible.
	if data := mustJSON(t, ServerProfile{ID: "x"}); strings.Contains(string(data), "sourceType") {
		t.Errorf("empty sourceType must be omitted: %s", data)
	}
	if data := mustJSON(t, ServerProfile{ID: "x", SourceType: SourceStandalone}); !strings.Contains(string(data), `"sourceType":"standalone"`) {
		t.Errorf("sourceType not persisted: %s", data)
	}
}

func TestPreferencesWaveAFieldsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	def := s.GetPrefs()
	if def.AutoRefreshHours != 0 || def.GoogleCnRewrite || def.AppsMode != "" || def.AppsList != nil || def.AppsSplitActive() {
		t.Errorf("new fields must default to zero values: %+v", def)
	}

	// A prefs.json written before these fields existed still loads.
	legacy := `{"kernel":"mihomo","proxyMode":"tun","mixedPort":7891,"customRules":[]}`
	if err := os.WriteFile(filepath.Join(dir, prefsFile), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err = Open(dir)
	if err != nil {
		t.Fatalf("Open legacy prefs: %v", err)
	}
	if p := s.GetPrefs(); p.Kernel != KernelMihomo || p.MixedPort != 7891 || p.AutoRefreshHours != 0 || p.AppsMode != "" || p.AppsList != nil {
		t.Errorf("legacy prefs: %+v", p)
	}

	for _, hours := range []int{6, 12, 24, 72} {
		want := DefaultPreferences()
		want.AutoRefreshHours = hours
		want.GoogleCnRewrite = true
		want.AppsMode = AppsModeInclude
		want.AppsList = []string{"chrome.exe", "steam.exe"}
		if err := s.SavePrefs(want); err != nil {
			t.Fatalf("SavePrefs: %v", err)
		}
		s2, err := Open(dir)
		if err != nil {
			t.Fatalf("re-Open: %v", err)
		}
		if got := s2.GetPrefs(); !reflect.DeepEqual(got, want) || !got.AppsSplitActive() {
			t.Fatalf("round trip (hours=%d) = %+v, want %+v", hours, got, want)
		}
		raw, _ := os.ReadFile(filepath.Join(dir, prefsFile))
		for _, key := range []string{`"autoRefreshHours": ` + itoa(hours), `"googleCnRewrite": true`, `"appsMode": "include"`, `"appsList": [`} {
			if !strings.Contains(string(raw), key) {
				t.Errorf("prefs.json missing %s: %s", key, raw)
			}
		}
		// GetPrefs returns a copy.
		got := s2.GetPrefs()
		got.AppsList[0] = "mutated.exe"
		if s2.GetPrefs().AppsList[0] != "chrome.exe" {
			t.Error("GetPrefs must copy AppsList")
		}
	}
}

func TestSavePrefsNormalizesWaveAFields(t *testing.T) {
	s, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p := DefaultPreferences()
	p.AutoRefreshHours = -5
	p.AppsMode = "only" // unknown
	p.AppsList = []string{" a.exe ", "", "a.exe", "b.exe"}
	if err := s.SavePrefs(p); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	got := s.GetPrefs()
	if got.AutoRefreshHours != 0 {
		t.Errorf("AutoRefreshHours = %d, want 0", got.AutoRefreshHours)
	}
	if got.AppsMode != AppsModeAll {
		t.Errorf("AppsMode = %q, want %q", got.AppsMode, AppsModeAll)
	}
	if !reflect.DeepEqual(got.AppsList, []string{"a.exe", "b.exe"}) {
		t.Errorf("AppsList = %v", got.AppsList)
	}
	if got.AppsSplitActive() {
		t.Error("mode all must not count as an active split")
	}

	p = DefaultPreferences()
	p.AppsMode = AppsModeExclude
	p.AppsList = []string{"x.exe"}
	if err := s.SavePrefs(p); err != nil {
		t.Fatal(err)
	}
	if got := s.GetPrefs(); !got.AppsSplitActive() || got.AppsMode != AppsModeExclude {
		t.Errorf("exclude mode: %+v", got)
	}

	// An include mode with only blank names keeps the mode but stays inactive.
	p.AppsMode = AppsModeInclude
	p.AppsList = []string{"  "}
	if err := s.SavePrefs(p); err != nil {
		t.Fatal(err)
	}
	if got := s.GetPrefs(); got.AppsList != nil || got.AppsSplitActive() || got.AppsMode != AppsModeInclude {
		t.Errorf("empty list: %+v", got)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func itoa(n int) string {
	data, _ := json.Marshal(n)
	return string(data)
}
