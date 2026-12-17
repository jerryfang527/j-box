package configapi

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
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

// parseShareLink normalizes a single share link into a storage.Node whose Extra
// map uses the Clash/Mihomo field names that engine.BuildMihomoYAML passes
// through verbatim and engine.buildSingBoxOutbound reads (tls, servername,
// skip-cert-verify, alpn, client-fingerprint, reality-opts, network,
// ws-opts, grpc-opts, uuid, password, cipher, alterId, flow, ...).
func parseShareLink(subID, link string) (storage.Node, error) {
	link = strings.TrimSpace(link)
	switch {
	case strings.HasPrefix(link, "ss://"):
		return parseSSLink(subID, link)
	case strings.HasPrefix(link, "vmess://"):
		return parseVMessLink(subID, link)
	case strings.HasPrefix(link, "vless://"):
		return parseVLESSLink(subID, link)
	case strings.HasPrefix(link, "trojan://"), strings.HasPrefix(link, "trojan-go://"):
		return parseTrojanLink(subID, link)
	case strings.HasPrefix(link, "hysteria2://"), strings.HasPrefix(link, "hy2://"):
		return parseHysteria2Link(subID, link)
	case strings.HasPrefix(link, "tuic://"):
		return parseTUICLink(subID, link)
	}
	return storage.Node{}, fmt.Errorf("unsupported scheme")
}

func newShareNode(subID, proto, tag, server string, port int, extra map[string]any) storage.Node {
	if tag == "" {
		tag = fmt.Sprintf("%s:%d", server, port)
	}
	if extra == nil {
		extra = map[string]any{}
	}
	return storage.Node{
		ID:       uuid.NewString(),
		SubID:    subID,
		Tag:      tag,
		Protocol: proto,
		Server:   server,
		Port:     port,
		Extra:    extra,
	}
}

// splitHostPortLoose splits "host:port" / "[v6]:port" tolerantly.
func splitHostPortLoose(s string) (string, int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0, false
	}
	if h, p, err := net.SplitHostPort(s); err == nil {
		if pv, perr := strconv.Atoi(p); perr == nil && pv > 0 && pv <= 65535 {
			return strings.Trim(h, "[]"), pv, true
		}
	}
	idx := strings.LastIndex(s, ":")
	if idx <= 0 {
		return "", 0, false
	}
	h := strings.Trim(s[:idx], "[]")
	pv, err := strconv.Atoi(strings.TrimSpace(s[idx+1:]))
	if err != nil || pv <= 0 || pv > 65535 {
		return "", 0, false
	}
	return h, pv, true
}

// splitLinkParts separates a share link body into payload, raw query and name.
func splitLinkParts(body string) (payload, rawQuery, name string) {
	payload = body
	if i := strings.Index(payload, "#"); i >= 0 {
		name, _ = url.QueryUnescape(payload[i+1:])
		if name == "" {
			name = payload[i+1:]
		}
		payload = payload[:i]
	}
	if i := strings.Index(payload, "?"); i >= 0 {
		rawQuery = payload[i+1:]
		payload = payload[:i]
	}
	return payload, rawQuery, strings.TrimSpace(name)
}

func firstQuery(q url.Values, keys ...string) string {
	for _, k := range keys {
		for _, v := range q[k] {
			if t := strings.TrimSpace(v); t != "" {
				return t
			}
		}
	}
	return ""
}

func queryBool(q url.Values, keys ...string) bool {
	v := strings.ToLower(firstQuery(q, keys...))
	switch v {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

func alpnFromQuery(q url.Values) []any {
	seen := map[string]bool{}
	var out []any
	for _, raw := range q["alpn"] {
		for _, part := range strings.Split(raw, ",") {
			p := strings.TrimSpace(part)
			if p != "" && !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func alpnFromString(raw string) []any {
	seen := map[string]bool{}
	var out []any
	for _, part := range strings.Split(raw, ",") {
		p := strings.TrimSpace(part)
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// applyTLSOptions fills the TLS-related Extra fields shared by every protocol.
// Both "servername" and "sni" are set: Mihomo reads per-protocol keys
// (servername for vmess/vless, sni for trojan/hysteria2/tuic) while
// buildSingBoxOutbound reads servername then falls back to sni.
func applyTLSOptions(extra map[string]any, sni string, insecure bool, alpn []any, fingerprint string) {
	extra["tls"] = true
	if sni != "" {
		extra["servername"] = sni
		extra["sni"] = sni
	}
	if insecure {
		extra["skip-cert-verify"] = true
	}
	if len(alpn) > 0 {
		extra["alpn"] = alpn
	}
	if fp := strings.TrimSpace(fingerprint); fp != "" {
		extra["client-fingerprint"] = fp
	}
}

func applyTransportOptions(extra map[string]any, network, host, path, serviceName string) {
	netType := strings.ToLower(strings.TrimSpace(network))
	switch netType {
	case "", "tcp", "raw":
		return
	case "ws", "websocket":
		extra["network"] = "ws"
		opts := map[string]any{}
		p := strings.TrimSpace(path)
		if p == "" {
			p = "/"
		}
		opts["path"] = p
		if h := strings.TrimSpace(host); h != "" {
			opts["headers"] = map[string]any{"Host": h}
		}
		extra["ws-opts"] = opts
	case "grpc", "gun":
		extra["network"] = "grpc"
		sn := strings.TrimSpace(serviceName)
		if sn == "" {
			sn = strings.TrimSpace(path)
		}
		opts := map[string]any{}
		if sn != "" {
			opts["grpc-service-name"] = sn
		}
		extra["grpc-opts"] = opts
	case "http", "h2":
		extra["network"] = "h2"
		opts := map[string]any{}
		if p := strings.TrimSpace(path); p != "" {
			opts["path"] = p
		}
		if h := strings.TrimSpace(host); h != "" {
			opts["headers"] = map[string]any{"Host": h}
		}
		extra["http-opts"] = opts
	case "httpupgrade":
		extra["network"] = "httpupgrade"
		if p := strings.TrimSpace(path); p != "" {
			extra["http-opts"] = map[string]any{"path": p}
		}
	default:
		extra["network"] = netType
	}
}

// parseSSLink handles both SIP002 (ss://base64(method:password)@host:port) and
// the legacy fully-base64 form (ss://base64(method:password@host:port)).
func parseSSLink(subID, link string) (storage.Node, error) {
	body := strings.TrimPrefix(link, "ss://")
	payload, rawQuery, name := splitLinkParts(body)
	if payload == "" {
		return storage.Node{}, fmt.Errorf("ss: empty payload")
	}

	var method, password, hostport string
	if idx := strings.LastIndex(payload, "@"); idx >= 0 {
		m, p, ok := decodeSSUserinfo(payload[:idx])
		if !ok {
			return storage.Node{}, fmt.Errorf("ss: invalid userinfo")
		}
		method, password, hostport = m, p, payload[idx+1:]
	} else {
		decoded, err := decodeBase64Flexible(payload)
		if err != nil {
			return storage.Node{}, fmt.Errorf("ss: %w", err)
		}
		at := strings.LastIndex(decoded, "@")
		if at <= 0 {
			return storage.Node{}, fmt.Errorf("ss: malformed legacy link")
		}
		m, p, ok := decodeSSUserinfo(decoded[:at])
		if !ok {
			return storage.Node{}, fmt.Errorf("ss: invalid userinfo")
		}
		method, password, hostport = m, p, decoded[at+1:]
	}

	host, port, ok := splitHostPortLoose(hostport)
	if !ok || host == "" {
		return storage.Node{}, fmt.Errorf("ss: invalid host:port")
	}
	extra := map[string]any{
		"cipher":   method,
		"password": password,
		"udp":      true,
	}

	if rawQuery != "" {
		if q, err := url.ParseQuery(rawQuery); err == nil {
			if plugin := firstQuery(q, "plugin"); plugin != "" {
				applySSPlugin(extra, plugin)
			}
		}
	}
	return newShareNode(subID, "ss", name, host, port, extra), nil
}

// decodeSSUserinfo decodes "method:password", accepting plain, percent-encoded
// and base64 forms.
func decodeSSUserinfo(raw string) (method, password string, ok bool) {
	ui := strings.TrimSpace(raw)
	if dec, err := url.PathUnescape(ui); err == nil {
		ui = dec
	}
	if !strings.Contains(ui, ":") {
		if dec, err := decodeBase64Flexible(raw); err == nil && strings.Contains(dec, ":") {
			ui = dec
		}
	}
	idx := strings.Index(ui, ":")
	if idx <= 0 {
		return "", "", false
	}
	return ui[:idx], ui[idx+1:], true
}

// applySSPlugin maps a SIP002 plugin descriptor onto Clash plugin/plugin-opts.
func applySSPlugin(extra map[string]any, plugin string) {
	parts := strings.Split(plugin, ";")
	name := strings.TrimSpace(parts[0])
	if name == "" {
		return
	}
	opts := map[string]any{}
	for _, kv := range parts[1:] {
		kv = strings.TrimSpace(kv)
		if kv == "" {
			continue
		}
		k, v, found := strings.Cut(kv, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !found || k == "" {
			// bare flag, e.g. ";tls"
			opts[k] = true
			continue
		}
		switch k {
		case "obfs":
			opts["mode"] = v
		case "obfs-host":
			opts["host"] = v
		case "tls":
			opts["tls"] = v == "" || strings.EqualFold(v, "true") || v == "1"
		case "host", "path", "mode":
			opts[k] = v
		default:
			opts[k] = v
		}
	}
	switch name {
	case "obfs-local", "simple-obfs", "obfs":
		extra["plugin"] = "obfs"
	case "v2ray-plugin":
		extra["plugin"] = "v2ray-plugin"
	default:
		extra["plugin"] = name
	}
	if len(opts) > 0 {
		extra["plugin-opts"] = opts
	}
}

// parseVMessLink parses the v2rayN base64-JSON vmess format.
func parseVMessLink(subID, link string) (storage.Node, error) {
	raw := strings.TrimPrefix(link, "vmess://")
	if i := strings.Index(raw, "#"); i >= 0 {
		raw = raw[:i]
	}
	decoded, err := decodeBase64Flexible(raw)
	if err != nil {
		return storage.Node{}, err
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(decoded), &m); err != nil {
		return storage.Node{}, err
	}
	server := strings.TrimSpace(strOf(m["add"]))
	port := toInt(m["port"])
	if server == "" || port <= 0 {
		return storage.Node{}, fmt.Errorf("vmess: missing add/port")
	}
	tag := strings.TrimSpace(strOf(m["ps"]))
	extra := map[string]any{
		"uuid": strOf(m["id"]),
	}
	extra["alterId"] = toInt(m["aid"])
	cipher := strings.TrimSpace(strOf(m["scy"]))
	if cipher == "" {
		cipher = strings.TrimSpace(strOf(m["cipher"]))
	}
	if cipher == "" {
		cipher = "auto"
	}
	extra["cipher"] = cipher

	network := strings.ToLower(strings.TrimSpace(strOf(m["net"])))
	if network == "" {
		network = "tcp"
	}
	host := strings.TrimSpace(strOf(m["host"]))
	path := strings.TrimSpace(strOf(m["path"]))
	applyTransportOptions(extra, network, host, path, path)

	if tlsOn(m["tls"]) {
		sni := strings.TrimSpace(strOf(m["sni"]))
		if sni == "" {
			sni = host
		}
		applyTLSOptions(extra, sni, false, alpnFromString(strOf(m["alpn"])), strOf(m["fp"]))
	}
	return newShareNode(subID, "vmess", tag, server, port, extra), nil
}

// tlsOn normalizes the various "tls" encodings seen in share links.
func tlsOn(v any) bool {
	switch val := v.(type) {
	case bool:
		return val
	case string:
		s := strings.ToLower(strings.TrimSpace(val))
		return s == "tls" || s == "reality" || s == "xtls" || s == "true" || s == "1"
	case float64:
		return val != 0
	case int:
		return val != 0
	}
	return false
}

func strOf(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case float64:
		if val == float64(int64(val)) {
			return strconv.FormatInt(int64(val), 10)
		}
		return strconv.FormatFloat(val, 'f', -1, 64)
	case int:
		return strconv.Itoa(val)
	case int64:
		return strconv.FormatInt(val, 10)
	case bool:
		if val {
			return "true"
		}
		return "false"
	}
	return ""
}

// parseVLESSLink parses vless://uuid@host:port?...#name including reality.
func parseVLESSLink(subID, link string) (storage.Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return storage.Node{}, err
	}
	host := u.Hostname()
	port := portOrDefault(u.Port(), 443)
	if host == "" || port <= 0 {
		return storage.Node{}, fmt.Errorf("vless: invalid host:port")
	}
	q := u.Query()
	id := ""
	if u.User != nil {
		id = u.User.Username()
	}
	extra := map[string]any{"uuid": id}
	if enc := firstQuery(q, "encryption"); enc != "" {
		extra["encryption"] = enc
	}
	if flow := firstQuery(q, "flow"); flow != "" {
		extra["flow"] = flow
	}
	security := strings.ToLower(firstQuery(q, "security"))
	applyTransportOptions(extra,
		firstQuery(q, "type", "network"),
		firstQuery(q, "host"),
		firstQuery(q, "path"),
		firstQuery(q, "serviceName", "servicename", "service_name"))
	if security == "tls" || security == "reality" || security == "xtls" {
		sni := firstQuery(q, "sni", "peer", "serverName")
		if sni == "" {
			sni = firstQuery(q, "host")
		}
		applyTLSOptions(extra, sni,
			queryBool(q, "allowInsecure", "allow_insecure", "insecure"),
			alpnFromQuery(q), firstQuery(q, "fp"))
		if security == "reality" {
			ro := map[string]any{}
			if pbk := firstQuery(q, "pbk", "publicKey", "public_key"); pbk != "" {
				ro["public-key"] = pbk
			}
			if sid := firstQuery(q, "sid", "shortId", "short_id"); sid != "" {
				ro["short-id"] = sid
			}
			if len(ro) > 0 {
				extra["reality-opts"] = ro
			}
		}
	}
	tag := ""
	if u.Fragment != "" {
		tag, _ = url.QueryUnescape(u.Fragment)
	}
	return newShareNode(subID, "vless", strings.TrimSpace(tag), host, port, extra), nil
}

// parseTrojanLink parses trojan://password@host:port?...#name (TLS always on).
func parseTrojanLink(subID, link string) (storage.Node, error) {
	raw := link
	if strings.HasPrefix(raw, "trojan-go://") {
		raw = "trojan://" + strings.TrimPrefix(raw, "trojan-go://")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return storage.Node{}, err
	}
	host := u.Hostname()
	port := portOrDefault(u.Port(), 443)
	if host == "" || port <= 0 {
		return storage.Node{}, fmt.Errorf("trojan: invalid host:port")
	}
	q := u.Query()
	password := ""
	if u.User != nil {
		password = u.User.Username()
		if pw, ok := u.User.Password(); ok {
			password = pw
		}
	}
	if password == "" {
		password = firstQuery(q, "password")
	}
	extra := map[string]any{"password": password}
	sni := firstQuery(q, "sni", "peer", "servername")
	if sni == "" {
		sni = firstQuery(q, "host")
	}
	applyTLSOptions(extra, sni,
		queryBool(q, "allowInsecure", "allow_insecure", "insecure", "skip-cert-verify"),
		alpnFromQuery(q), firstQuery(q, "fp"))
	applyTransportOptions(extra,
		firstQuery(q, "type", "network"),
		firstQuery(q, "host"),
		firstQuery(q, "path"),
		firstQuery(q, "serviceName", "servicename", "service_name"))
	tag := ""
	if u.Fragment != "" {
		tag, _ = url.QueryUnescape(u.Fragment)
	}
	return newShareNode(subID, "trojan", strings.TrimSpace(tag), host, port, extra), nil
}

// parseHysteria2Link parses hysteria2:// / hy2:// links.
func parseHysteria2Link(subID, link string) (storage.Node, error) {
	raw := link
	for _, prefix := range []string{"hysteria2://", "hy2://"} {
		if strings.HasPrefix(raw, prefix) {
			raw = strings.TrimPrefix(raw, prefix)
			break
		}
	}
	// Hysteria2 passwords frequently contain characters that break url.Parse
	// userinfo parsing, so split by hand.
	payload, rawQuery, name := splitLinkParts(raw)
	auth := ""
	hostport := payload
	if idx := strings.LastIndex(payload, "@"); idx >= 0 {
		auth = payload[:idx]
		hostport = payload[idx+1:]
		if dec, err := url.PathUnescape(auth); err == nil {
			auth = dec
		}
	}
	host, port, ok := splitHostPortLoose(hostport)
	if !ok || host == "" {
		return storage.Node{}, fmt.Errorf("hysteria2: invalid host:port")
	}
	q, _ := url.ParseQuery(rawQuery)
	if auth == "" {
		auth = firstQuery(q, "password", "auth")
	}
	extra := map[string]any{"password": auth}
	applyTLSOptions(extra, firstQuery(q, "sni", "peer"),
		queryBool(q, "insecure", "allowInsecure", "allow_insecure", "skip-cert-verify"),
		alpnFromQuery(q), firstQuery(q, "fp"))
	if obfs := firstQuery(q, "obfs"); obfs != "" {
		extra["obfs"] = obfs
		if pw := firstQuery(q, "obfs-password", "obfs_password", "obfsParam"); pw != "" {
			extra["obfs-password"] = pw
		}
	}
	if ports := firstQuery(q, "ports", "mport"); ports != "" {
		extra["ports"] = ports
	}
	return newShareNode(subID, "hysteria2", name, host, port, extra), nil
}

// parseTUICLink parses tuic://uuid:password@host:port?...#name.
func parseTUICLink(subID, link string) (storage.Node, error) {
	u, err := url.Parse(link)
	if err != nil {
		return storage.Node{}, err
	}
	host := u.Hostname()
	port := portOrDefault(u.Port(), 443)
	if host == "" || port <= 0 {
		return storage.Node{}, fmt.Errorf("tuic: invalid host:port")
	}
	q := u.Query()
	id, password := "", ""
	if u.User != nil {
		id = u.User.Username()
		password, _ = u.User.Password()
	}
	if password == "" {
		password = firstQuery(q, "password")
	}
	if id == "" {
		id = firstQuery(q, "uuid")
	}
	extra := map[string]any{
		"uuid":     id,
		"password": password,
	}
	applyTLSOptions(extra, firstQuery(q, "sni", "peer"),
		queryBool(q, "allow_insecure", "allowInsecure", "insecure", "skip-cert-verify"),
		alpnFromQuery(q), firstQuery(q, "fp"))
	if cc := firstQuery(q, "congestion_control", "congestion-controller", "congestionControl"); cc != "" {
		extra["congestion-controller"] = cc
	}
	if urm := firstQuery(q, "udp_relay_mode", "udp-relay-mode", "udpRelayMode"); urm != "" {
		extra["udp-relay-mode"] = urm
	}
	if queryBool(q, "reduce_rtt", "reduce-rtt") {
		extra["reduce-rtt"] = true
	}
	if queryBool(q, "disable_sni", "disable-sni") {
		extra["disable-sni"] = true
	}
	tag := ""
	if u.Fragment != "" {
		tag, _ = url.QueryUnescape(u.Fragment)
	}
	return newShareNode(subID, "tuic", strings.TrimSpace(tag), host, port, extra), nil
}

func portOrDefault(raw string, def int) int {
	if raw == "" {
		return def
	}
	p, err := strconv.Atoi(raw)
	if err != nil || p <= 0 || p > 65535 {
		return def
	}
	return p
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
