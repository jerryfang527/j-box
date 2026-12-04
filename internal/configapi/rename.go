package configapi

import (
	"fmt"
	"strings"

	"jbox/internal/storage"
)

// DefaultRenameOptions returns the default subscription rename/exclude rules matching Open-Box.
func DefaultRenameOptions() map[string]any {
	return map[string]any{
		"enabled":         true,
		"usePrefix":       true,
		"template":        "{region}-{feature}-{seq}",
		"seqPad":          2,
		"unknownLabel":    "其他",
		"disabled":        []string{},
		"overrides":       map[string]any{},
		"excludeKeywords": []string{"官网", "工单", "客服", "下载", "失效", "复制", "客户端", "如果", "网站", "剩余", "套餐", "重置", "到期", "流量"},
		"featureKeywords": []string{"iepl", "iplc", "ipv6", "专线", "家宽", "2x", "tud", "vm", "ALi", "AnGe", "zo", "org", "yy", "RN", "0.5"},
		"regionDict": []any{
			map[string]any{"code": "US", "name": "美国", "keywords": []string{"us", "united states", "america", "美国", "美國", "洛杉矶", "洛杉磯", "硅谷", "圣何塞", "西雅图", "纽约"}},
			map[string]any{"code": "HK", "name": "香港", "keywords": []string{"hk", "hong kong", "hongkong", "香港", "深港"}},
			map[string]any{"code": "JP", "name": "日本", "keywords": []string{"jp", "japan", "日本", "东京", "東京", "大阪", "Tokyo"}},
			map[string]any{"code": "SG", "name": "新加坡", "keywords": []string{"sg", "singapore", "新加坡", "狮城", "獅城"}},
			map[string]any{"code": "TW", "name": "台湾", "keywords": []string{"tw", "taiwan", "台湾", "台灣", "臺灣", "台北"}},
			map[string]any{"code": "KR", "name": "韩国", "keywords": []string{"kr", "korea", "韩国", "韓國", "首尔", "首爾", "Seoul"}},
			map[string]any{"code": "GB", "name": "英国", "keywords": []string{"uk", "gb", "united kingdom", "britain", "英国", "英國", "伦敦", "倫敦"}},
			map[string]any{"code": "DE", "name": "德国", "keywords": []string{"de", "germany", "德国", "德國", "法兰克福", "法蘭克福"}},
			map[string]any{"code": "CN", "name": "中国", "keywords": []string{"cn", "china", "中国", "中國", "回国", "回國", "back to china"}},
		},
	}
}

// ApplyRenameOptions applies subscription rename/exclude/prefix rules to nodes.
// Each node's original tag is preserved in Extra["originalTag"].
func ApplyRenameOptions(subName string, nodes []storage.Node, opts map[string]any) (kept []storage.Node, excluded []string, disabled []string) {
	if len(nodes) == 0 {
		return nil, []string{}, []string{}
	}
	enabled, _ := opts["enabled"].(bool)
	usePrefix, _ := opts["usePrefix"].(bool)
	unknownLabel, _ := opts["unknownLabel"].(string)
	if strings.TrimSpace(unknownLabel) == "" {
		unknownLabel = "其他"
	}
	tmpl, _ := opts["template"].(string)
	if strings.TrimSpace(tmpl) == "" {
		tmpl = "{region}-{feature}-{seq}"
	}
	seqPad := 2
	switch v := opts["seqPad"].(type) {
	case float64:
		if int(v) >= 1 && int(v) <= 4 {
			seqPad = int(v)
		}
	case int:
		if v >= 1 && v <= 4 {
			seqPad = v
		}
	}

	excludeKWs := toStringSlice(opts["excludeKeywords"])
	featureKWs := toStringSlice(opts["featureKeywords"])
	disabledSet := map[string]bool{}
	for _, d := range toStringSlice(opts["disabled"]) {
		disabledSet[d] = true
	}
	overrides := map[string]string{}
	if ov, ok := opts["overrides"].(map[string]any); ok {
		for k, v := range ov {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				overrides[k] = strings.TrimSpace(s)
			}
		}
	}

	type regionRule struct {
		name     string
		keywords []string
	}
	var regions []regionRule
	if rawRD, ok := opts["regionDict"].([]any); ok {
		for _, item := range rawRD {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			rName, _ := m["name"].(string)
			kws := toStringSlice(m["keywords"])
			if strings.TrimSpace(rName) != "" && len(kws) > 0 {
				regions = append(regions, regionRule{name: strings.TrimSpace(rName), keywords: kws})
			}
		}
	}

	excluded = []string{}
	disabled = []string{}
	kept = make([]storage.Node, 0, len(nodes))
	seqCounters := map[string]int{}
	seenTags := map[string]int{}

	for _, n := range nodes {
		orig := n.Tag
		if n.Extra != nil {
			if ot, ok := n.Extra["originalTag"].(string); ok && strings.TrimSpace(ot) != "" {
				orig = ot
			}
		} else {
			n.Extra = map[string]any{}
		}
		n.Extra["originalTag"] = orig
		n.Name = orig

		lowerOrig := strings.ToLower(orig)
		if enabled {
			isExcluded := false
			for _, ek := range excludeKWs {
				ekLower := strings.ToLower(strings.TrimSpace(ek))
				if ekLower != "" && strings.Contains(lowerOrig, ekLower) {
					isExcluded = true
					break
				}
			}
			if isExcluded {
				excluded = append(excluded, orig)
				continue
			}
		}

		if disabledSet[orig] {
			disabled = append(disabled, orig)
			continue
		}

		var newTag string
		if ovName, ok := overrides[orig]; ok {
			newTag = ovName
		} else if enabled {
			region := unknownLabel
			for _, rr := range regions {
				matched := false
				for _, kw := range rr.keywords {
					kwLower := strings.ToLower(strings.TrimSpace(kw))
					if kwLower != "" && strings.Contains(lowerOrig, kwLower) {
						matched = true
						break
					}
				}
				if matched {
					region = rr.name
					break
				}
			}

			var matchedFeatures []string
			for _, fk := range featureKWs {
				fkTrim := strings.TrimSpace(fk)
				if fkTrim != "" && strings.Contains(lowerOrig, strings.ToLower(fkTrim)) {
					matchedFeatures = append(matchedFeatures, strings.ToUpper(fkTrim))
				}
			}
			featureStr := strings.Join(matchedFeatures, "-")

			counterKey := region + "|" + featureStr
			seqCounters[counterKey]++
			seqStr := fmt.Sprintf("%0*d", seqPad, seqCounters[counterKey])

			r := strings.NewReplacer(
				"{region}", region,
				"{feature}", featureStr,
				"{seq}", seqStr,
			)
			newTag = r.Replace(tmpl)
			for strings.Contains(newTag, "--") {
				newTag = strings.ReplaceAll(newTag, "--", "-")
			}
			newTag = strings.Trim(newTag, "- ")
			if newTag == "" {
				newTag = orig
			}
		} else {
			newTag = orig
		}

		if (enabled || usePrefix) && usePrefix && strings.TrimSpace(subName) != "" {
			prefix := strings.TrimSpace(subName) + " | "
			if !strings.HasPrefix(newTag, prefix) {
				newTag = prefix + newTag
			}
		}

		if cnt, ok := seenTags[newTag]; ok {
			seenTags[newTag] = cnt + 1
			cand := fmt.Sprintf("%s (%d)", newTag, cnt+1)
			for seenTags[cand] > 0 {
				cnt++
				cand = fmt.Sprintf("%s (%d)", newTag, cnt+1)
			}
			seenTags[cand] = 1
			newTag = cand
		} else {
			seenTags[newTag] = 1
		}

		n.Tag = newTag
		kept = append(kept, n)
	}
	return kept, excluded, disabled
}

func toStringSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		if ss, ok2 := v.([]string); ok2 {
			return ss
		}
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
