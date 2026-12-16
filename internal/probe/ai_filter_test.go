package probe

import "testing"

func TestExtractGeminiCountryCode(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{"us", `..."vXmutd":"%.@.\"US\",\"ZZ\",\"rOr9Hw\\u003d\\u003d\"]"...`, "US"},
		{"ir", `..."vXmutd":"%.@.\"IR\",\"ZZ\",\"KgF+Aw==\"]"...`, "IR"},
		{"zz", `..."vXmutd":"%.@.\"ZZ\",\"ZZ\",\"Kgm6xW==\"]"...`, "ZZ"},
		{"nl", `..."vXmutd":"%.@.\"NL\",\"ZZ\",\"abc\"]"...`, "NL"},
		{"missing", `<html>hello</html>`, ""},
	}
	for _, tc := range cases {
		if got := extractGeminiCountryCode(tc.body); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestFormatRealRegionTag(t *testing.T) {
	cases := []struct {
		tag, slug, label, want string
	}{
		{"飞鸟云 | 新加坡-13", "us", "美国", "飞鸟云 | 🇺🇸美国·新加坡-13"},
		{"飞鸟云 | 🇺🇸美国·新加坡-13", "us", "美国", "飞鸟云 | 🇺🇸美国·新加坡-13"},
		{"vps | 🇳🇱荷兰·🇬🇧英国·🇳🇱荷兰·🇺🇸美国·🇳🇱荷兰·香港-01", "nl", "荷兰", "vps | 🇳🇱荷兰·香港-01"},
		{"vps | 🇸🇬新加坡·🇺🇸美国·新加坡-18", "sg", "新加坡", "vps | 新加坡-18"},
		{"vps | 美国-11", "us", "美国", "vps | 美国-11"},
	}
	for _, tc := range cases {
		if got := formatRealRegionTag(tc.tag, tc.slug, tc.label); got != tc.want {
			t.Errorf("formatRealRegionTag(%q, %q, %q) = %q, want %q", tc.tag, tc.slug, tc.label, got, tc.want)
		}
	}
}

func TestEvaluateGeminiSamples(t *testing.T) {
	ok, loc, reason := evaluateGeminiSamples([]geminiProbeSample{
		{ok: true, loc: "US"},
		{ok: true, loc: "US"},
		{ok: true, loc: "US"},
	})
	if !ok || loc != "US" || reason != "" {
		t.Fatalf("expected 3x US to pass, got ok=%v loc=%q reason=%q", ok, loc, reason)
	}

	ok, _, reason = evaluateGeminiSamples([]geminiProbeSample{
		{ok: true, loc: "US"},
		{ok: false, loc: "IR", reason: "google geo-blocked (IR)"},
		{ok: true, loc: "US"},
	})
	if ok || reason != "google geo-blocked (IR)" {
		t.Fatalf("expected mixed US/IR to fail, got ok=%v reason=%q", ok, reason)
	}

	ok, _, reason = evaluateGeminiSamples([]geminiProbeSample{
		{ok: true, loc: "US"},
		{ok: true, loc: "SG"},
		{ok: true, loc: "US"},
	})
	if ok || reason == "" {
		t.Fatalf("expected inconsistent US/SG to fail, got ok=%v reason=%q", ok, reason)
	}

	ok, _, reason = evaluateGeminiSamples([]geminiProbeSample{
		{ok: true, loc: ""},
		{ok: true, loc: ""},
		{ok: true, loc: ""},
	})
	if ok || reason == "" {
		t.Fatalf("expected missing country code to fail, got ok=%v reason=%q", ok, reason)
	}

	ok, _, reason = evaluateGeminiSamples([]geminiProbeSample{
		{ok: true, loc: "EG"},
		{ok: true, loc: "EG"},
		{ok: true, loc: "EG"},
	})
	if ok || reason == "" {
		t.Fatalf("expected unsupported country EG to fail, got ok=%v reason=%q", ok, reason)
	}
}

func TestIsCloudflareSharedExitIP(t *testing.T) {
	if !isCloudflareSharedExitIP("104.28.165.53") {
		t.Fatal("expected 104.28.165.53 to be detected as Cloudflare WARP/Workers shared exit")
	}
	if !isCloudflareSharedExitIP("2a09:bac5:1234::1") {
		t.Fatal("expected 2a09:bac5:: to be detected as Cloudflare WARP IPv6")
	}
	if isCloudflareSharedExitIP("192.238.244.97") {
		t.Fatal("expected 192.238.244.97 (QQG VPS) not to be flagged as Cloudflare shared exit")
	}
	if isCloudflareSharedExitIP("1.162.157.75") {
		t.Fatal("expected 1.162.157.75 (TW Hinet) not to be flagged as Cloudflare shared exit")
	}
}

func TestAINodeStabilityScore(t *testing.T) {
	vlessStable := AINodeResult{Tag: "vps | 美国-ALI-02", Protocol: "vless", LatencyMs: 180, JitterMs: 8}
	hy2Fast := AINodeResult{Tag: "飞鸟云 | 美国-08", Protocol: "hysteria2", LatencyMs: 145, JitterMs: 20}
	hy2Jittery := AINodeResult{Tag: "飞鸟云 | 美国-01", Protocol: "hysteria2", LatencyMs: 150, JitterMs: 210}
	vlessSlow := AINodeResult{Tag: "vps | 美国-SLOW", Protocol: "vless", LatencyMs: 380, JitterMs: 10}

	if aiNodeStabilityScore(vlessStable) >= aiNodeStabilityScore(hy2Fast) {
		t.Fatalf("expected stable vless (%d) to beat hy2 (%d)", aiNodeStabilityScore(vlessStable), aiNodeStabilityScore(hy2Fast))
	}
	if aiNodeStabilityScore(hy2Fast) >= aiNodeStabilityScore(hy2Jittery) {
		t.Fatalf("expected low-jitter hy2 (%d) to beat jittery hy2 (%d)", aiNodeStabilityScore(hy2Fast), aiNodeStabilityScore(hy2Jittery))
	}
	if aiNodeStabilityScore(hy2Fast) >= aiNodeStabilityScore(vlessSlow) {
		t.Fatalf("expected low-jitter hy2 (%d) to beat slow vless (%d)", aiNodeStabilityScore(hy2Fast), aiNodeStabilityScore(vlessSlow))
	}
	cfSharedFast := AINodeResult{Tag: "vps | 美国-13", Protocol: "vless", LatencyMs: 120, JitterMs: 10, CFShared: true}
	if aiNodeStabilityScore(vlessStable) >= aiNodeStabilityScore(cfSharedFast) {
		t.Fatalf("expected native vless (%d) to beat CF shared exit (%d)", aiNodeStabilityScore(vlessStable), aiNodeStabilityScore(cfSharedFast))
	}
	if aiNodeStabilityScore(hy2Fast) >= aiNodeStabilityScore(cfSharedFast) {
		t.Fatalf("expected native hy2 (%d) to beat CF shared exit (%d)", aiNodeStabilityScore(hy2Fast), aiNodeStabilityScore(cfSharedFast))
	}
}
