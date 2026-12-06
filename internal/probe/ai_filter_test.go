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
}
