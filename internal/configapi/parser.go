package configapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"

	"jbox/internal/storage"
)

// ParseSubscriptionContent parses Clash YAML, sing-box JSON, or Base64/plain share-link lists into Nodes.
func ParseSubscriptionContent(subID, raw string) ([]storage.Node, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty subscription content")
	}

	// 1. Try Clash/Mihomo YAML
	if strings.Contains(trimmed, "proxies:") {
		var clash struct {
			Proxies []map[string]any `yaml:"proxies"`
		}
		if err := yaml.Unmarshal([]byte(trimmed), &clash); err == nil && len(clash.Proxies) > 0 {
			nodes := make([]storage.Node, 0, len(clash.Proxies))
			for _, p := range clash.Proxies {
				tag, _ := p["name"].(string)
				proto, _ := p["type"].(string)
				server, _ := p["server"].(string)
				port := toInt(p["port"])
				if tag == "" || server == "" || port <= 0 {
					continue
				}
				nodes = append(nodes, storage.Node{
					ID:       uuid.NewString(),
					SubID:    subID,
					Tag:      tag,
					Protocol: strings.ToLower(proto),
					Server:   server,
					Port:     port,
					Extra:    p,
				})
			}
			if len(nodes) > 0 {
				return nodes, nil
			}
		}
	}

	// 2. Try sing-box JSON
	if strings.HasPrefix(trimmed, "{") {
		var sb struct {
			Outbounds []map[string]any `json:"outbounds"`
		}
		if err := json.Unmarshal([]byte(trimmed), &sb); err == nil && len(sb.Outbounds) > 0 {
			nodes := make([]storage.Node, 0, len(sb.Outbounds))
			for _, ob := range sb.Outbounds {
				proto, _ := ob["type"].(string)
				if proto == "direct" || proto == "block" || proto == "dns" || proto == "selector" || proto == "urltest" {
					continue
				}
				tag, _ := ob["tag"].(string)
				server, _ := ob["server"].(string)
				port := toInt(ob["server_port"])
				if tag == "" || server == "" || port <= 0 {
					continue
				}
				nodes = append(nodes, storage.Node{
					ID:       uuid.NewString(),
					SubID:    subID,
					Tag:      tag,
					Protocol: strings.ToLower(proto),
					Server:   server,
					Port:     port,
					Extra:    ob,
				})
			}
			if len(nodes) > 0 {
				return nodes, nil
			}
		}
	}

	// 3. Try Base64 decode if not obviously plain links
	text := trimmed
	if !strings.Contains(text, "://") {
		if decoded, err := decodeBase64Flexible(text); err == nil {
			text = decoded
		}
	}

	var nodes []storage.Node
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if n, err := parseShareLink(subID, line); err == nil {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("no valid nodes parsed")
	}
	return nodes, nil
}

func parseShareLink(subID, link string) (storage.Node, error) {
	switch {
	case strings.HasPrefix(link, "vmess://"):
		raw := strings.TrimPrefix(link, "vmess://")
		decoded, err := decodeBase64Flexible(raw)
		if err != nil {
			return storage.Node{}, err
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(decoded), &m); err != nil {
			return storage.Node{}, err
		}
		tag, _ := m["ps"].(string)
		server, _ := m["add"].(string)
		port := toInt(m["port"])
		if tag == "" {
			tag = fmt.Sprintf("%s:%d", server, port)
		}
		return storage.Node{
			ID:       uuid.NewString(),
			SubID:    subID,
			Tag:      tag,
			Protocol: "vmess",
			Server:   server,
			Port:     port,
			Extra:    m,
		}, nil

	case strings.HasPrefix(link, "vless://"),
		strings.HasPrefix(link, "trojan://"),
		strings.HasPrefix(link, "hysteria2://"),
		strings.HasPrefix(link, "hy2://"),
		strings.HasPrefix(link, "tuic://"),
		strings.HasPrefix(link, "ss://"):
		u, err := url.Parse(link)
		if err != nil {
			return storage.Node{}, err
		}
		proto := strings.ToLower(u.Scheme)
		if proto == "hy2" {
			proto = "hysteria2"
		}
		host := u.Hostname()
		port, _ := strconv.Atoi(u.Port())
		if port == 0 {
			port = 443
		}
		tag, _ := url.QueryUnescape(u.Fragment)
		if tag == "" {
			tag = fmt.Sprintf("%s:%d", host, port)
		}
		extra := map[string]any{
			"uri":   link,
			"user":  u.User.Username(),
			"query": u.Query(),
		}
		if pass, ok := u.User.Password(); ok {
			extra["password"] = pass
		}
		return storage.Node{
			ID:       uuid.NewString(),
			SubID:    subID,
			Tag:      tag,
			Protocol: proto,
			Server:   host,
			Port:     port,
			Extra:    extra,
		}, nil
	default:
		return storage.Node{}, fmt.Errorf("unsupported scheme")
	}
}

func decodeBase64Flexible(s string) (string, error) {
	s = strings.TrimSpace(s)
	if m := len(s) % 4; m != 0 {
		s += strings.Repeat("=", 4-m)
	}
	if b, err := base64.StdEncoding.DecodeString(s); err == nil {
		return string(b), nil
	}
	if b, err := base64.URLEncoding.DecodeString(s); err == nil {
		return string(b), nil
	}
	return "", fmt.Errorf("invalid base64")
}

func toInt(v any) int {
	switch val := v.(type) {
	case int:
		return val
	case int64:
		return int(val)
	case float64:
		return int(val)
	case string:
		n, _ := strconv.Atoi(strings.TrimSpace(val))
		return n
	default:
		return 0
	}
}
