package configapi

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"jbox/internal/engine"
	"jbox/internal/storage"
)

// buildMihomoProxies renders nodes through engine.BuildMihomoYAML and returns
// the parsed proxies list keyed by proxy name.
func buildMihomoProxies(t *testing.T, nodes []storage.Node) map[string]map[string]any {
	t.Helper()
	p := engine.DefaultProfile()
	p.Kernel = "mihomo"
	out, err := engine.BuildMihomoYAML(p, nodes, nil)
	if err != nil {
		t.Fatalf("BuildMihomoYAML: %v", err)
	}
	var cfg struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("parse mihomo yaml: %v", err)
	}
	res := map[string]map[string]any{}
	for _, pr := range cfg.Proxies {
		if name, _ := pr["name"].(string); name != "" {
			res[name] = pr
		}
	}
	return res
}

// buildSingBoxOutbounds renders nodes through engine.BuildSingBoxJSON and
// returns outbounds keyed by tag.
func buildSingBoxOutbounds(t *testing.T, nodes []storage.Node) map[string]map[string]any {
	t.Helper()
	p := engine.DefaultProfile()
	p.Kernel = "sing-box"
	out, err := engine.BuildSingBoxJSON(p, nodes, nil)
	if err != nil {
		t.Fatalf("BuildSingBoxJSON: %v", err)
	}
	var cfg struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(out), &cfg); err != nil {
		t.Fatalf("parse sing-box json: %v", err)
	}
	res := map[string]map[string]any{}
	for _, ob := range cfg.Outbounds {
		if tag, _ := ob["tag"].(string); tag != "" {
			res[tag] = ob
		}
	}
	return res
}

func mustParseOne(t *testing.T, link string) storage.Node {
	t.Helper()
	nodes, err := ParseSubscriptionContent("sub-test", link)
	if err != nil {
		t.Fatalf("ParseSubscriptionContent(%q): %v", link, err)
	}
	if len(nodes) != 1 {
		t.Fatalf("expected 1 node from %q, got %d", link, len(nodes))
	}
	return nodes[0]
}

func TestParseSSSIP002(t *testing.T) {
	userinfo := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:secretpass"))
	link := "ss://" + userinfo + "@1.2.3.4:8388#SS%20SIP002"
	n := mustParseOne(t, link)
	if n.Protocol != "ss" || n.Server != "1.2.3.4" || n.Port != 8388 {
		t.Fatalf("unexpected node: %+v", n)
	}
	if n.Tag != "SS SIP002" {
		t.Errorf("tag = %q, want %q", n.Tag, "SS SIP002")
	}
	if got := n.Extra["cipher"]; got != "aes-256-gcm" {
		t.Errorf("cipher = %v, want aes-256-gcm", got)
	}
	if got := n.Extra["password"]; got != "secretpass" {
		t.Errorf("password = %v, want secretpass", got)
	}

	mh := buildMihomoProxies(t, []storage.Node{n})
	pr, ok := mh["SS SIP002"]
	if !ok {
		t.Fatalf("mihomo proxies missing node, got %v", mh)
	}
	if pr["type"] != "ss" || pr["cipher"] != "aes-256-gcm" || pr["password"] != "secretpass" {
		t.Errorf("mihomo ss proxy = %#v", pr)
	}

	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob, ok := sb["SS SIP002"]
	if !ok {
		t.Fatalf("sing-box outbounds missing node, got %v", sb)
	}
	if ob["type"] != "shadowsocks" || ob["method"] != "aes-256-gcm" || ob["password"] != "secretpass" {
		t.Errorf("sing-box ss outbound = %#v", ob)
	}
}

func TestParseSSLegacyBase64(t *testing.T) {
	inner := base64.StdEncoding.EncodeToString([]byte("chacha20-ietf-poly1305:legacypw@5.6.7.8:443"))
	link := "ss://" + inner + "#Legacy%20SS"
	n := mustParseOne(t, link)
	if n.Server != "5.6.7.8" || n.Port != 443 {
		t.Fatalf("server/port = %s:%d", n.Server, n.Port)
	}
	if n.Extra["cipher"] != "chacha20-ietf-poly1305" || n.Extra["password"] != "legacypw" {
		t.Errorf("extra = %#v", n.Extra)
	}
	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	if ob := sb["Legacy SS"]; ob == nil || ob["method"] != "chacha20-ietf-poly1305" {
		t.Errorf("sing-box outbound = %#v", ob)
	}
}

func TestParseSSPluginObfs(t *testing.T) {
	userinfo := base64.StdEncoding.EncodeToString([]byte("aes-128-gcm:pw"))
	link := "ss://" + userinfo + "@9.9.9.9:8443?plugin=obfs-local%3Bobfs%3Dhttp%3Bobfs-host%3Dbing.com#SS%20Obfs"
	n := mustParseOne(t, link)
	if n.Extra["plugin"] != "obfs" {
		t.Errorf("plugin = %v, want obfs", n.Extra["plugin"])
	}
	opts, ok := n.Extra["plugin-opts"].(map[string]any)
	if !ok {
		t.Fatalf("plugin-opts missing: %#v", n.Extra)
	}
	if opts["mode"] != "http" || opts["host"] != "bing.com" {
		t.Errorf("plugin-opts = %#v", opts)
	}
	mh := buildMihomoProxies(t, []storage.Node{n})
	pr := mh["SS Obfs"]
	if pr == nil || pr["plugin"] != "obfs" {
		t.Errorf("mihomo proxy = %#v", pr)
	}
	if _, ok := pr["plugin-opts"].(map[string]any); !ok {
		t.Errorf("mihomo plugin-opts missing: %#v", pr)
	}
}

func TestParseVMessWebSocketTLS(t *testing.T) {
	payload := map[string]any{
		"v":    "2",
		"ps":   "VMess WS",
		"add":  "vm.example.com",
		"port": "443",
		"id":   "b831381d-6324-4d53-ad4f-8cda48b30811",
		"aid":  "0",
		"scy":  "auto",
		"net":  "ws",
		"type": "none",
		"host": "cdn.example.com",
		"path": "/ray",
		"tls":  "tls",
		"sni":  "cdn.example.com",
		"alpn": "h2,http/1.1",
		"fp":   "chrome",
	}
	raw, _ := json.Marshal(payload)
	link := "vmess://" + base64.StdEncoding.EncodeToString(raw)
	n := mustParseOne(t, link)

	if n.Protocol != "vmess" || n.Server != "vm.example.com" || n.Port != 443 {
		t.Fatalf("unexpected node: %+v", n)
	}
	if n.Extra["uuid"] != "b831381d-6324-4d53-ad4f-8cda48b30811" {
		t.Errorf("uuid = %v", n.Extra["uuid"])
	}
	if toInt(n.Extra["alterId"]) != 0 {
		t.Errorf("alterId = %v", n.Extra["alterId"])
	}
	if n.Extra["cipher"] != "auto" {
		t.Errorf("cipher = %v", n.Extra["cipher"])
	}
	if n.Extra["network"] != "ws" {
		t.Errorf("network = %v", n.Extra["network"])
	}
	if n.Extra["tls"] != true {
		t.Errorf("tls = %v", n.Extra["tls"])
	}
	if n.Extra["servername"] != "cdn.example.com" {
		t.Errorf("servername = %v", n.Extra["servername"])
	}
	ws, ok := n.Extra["ws-opts"].(map[string]any)
	if !ok || ws["path"] != "/ray" {
		t.Fatalf("ws-opts = %#v", n.Extra["ws-opts"])
	}
	if hdr, ok := ws["headers"].(map[string]any); !ok || hdr["Host"] != "cdn.example.com" {
		t.Errorf("ws-opts.headers = %#v", ws["headers"])
	}

	mh := buildMihomoProxies(t, []storage.Node{n})
	pr := mh["VMess WS"]
	if pr == nil {
		t.Fatalf("mihomo proxy missing: %v", mh)
	}
	if pr["uuid"] != "b831381d-6324-4d53-ad4f-8cda48b30811" || pr["cipher"] != "auto" {
		t.Errorf("mihomo vmess = %#v", pr)
	}
	if pr["tls"] != true || pr["servername"] != "cdn.example.com" {
		t.Errorf("mihomo tls fields = %#v", pr)
	}
	if pr["network"] != "ws" {
		t.Errorf("mihomo network = %v", pr["network"])
	}

	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["VMess WS"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing: %v", sb)
	}
	if ob["type"] != "vmess" || ob["uuid"] != "b831381d-6324-4d53-ad4f-8cda48b30811" || ob["security"] != "auto" {
		t.Errorf("sing-box vmess = %#v", ob)
	}
	tlsObj, ok := ob["tls"].(map[string]any)
	if !ok || tlsObj["enabled"] != true || tlsObj["server_name"] != "cdn.example.com" {
		t.Errorf("sing-box tls = %#v", ob["tls"])
	}
	utls, ok := tlsObj["utls"].(map[string]any)
	if !ok || utls["fingerprint"] != "chrome" {
		t.Errorf("sing-box utls = %#v", tlsObj["utls"])
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["type"] != "ws" || tr["path"] != "/ray" {
		t.Errorf("sing-box transport = %#v", ob["transport"])
	}
}

func TestParseVMessGRPC(t *testing.T) {
	payload := map[string]any{
		"ps": "VMess gRPC", "add": "g.example.com", "port": 2053,
		"id": "11111111-2222-3333-4444-555555555555", "aid": 2,
		"net": "grpc", "path": "myservice", "tls": "tls", "sni": "g.example.com",
	}
	raw, _ := json.Marshal(payload)
	n := mustParseOne(t, "vmess://"+base64.StdEncoding.EncodeToString(raw))
	if n.Extra["network"] != "grpc" {
		t.Fatalf("network = %v", n.Extra["network"])
	}
	grpcOpts, ok := n.Extra["grpc-opts"].(map[string]any)
	if !ok || grpcOpts["grpc-service-name"] != "myservice" {
		t.Fatalf("grpc-opts = %#v", n.Extra["grpc-opts"])
	}
	if toInt(n.Extra["alterId"]) != 2 {
		t.Errorf("alterId = %v", n.Extra["alterId"])
	}
	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["VMess gRPC"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	if toInt(ob["alter_id"]) != 2 {
		t.Errorf("sing-box alter_id = %v", ob["alter_id"])
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["type"] != "grpc" || tr["service_name"] != "myservice" {
		t.Errorf("sing-box transport = %#v", ob["transport"])
	}
}

func TestParseVLESSReality(t *testing.T) {
	link := "vless://7f2c8e2a-1111-2222-3333-444455556666@r.example.com:443" +
		"?encryption=none&security=reality&sni=www.microsoft.com&fp=chrome" +
		"&pbk=Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZg&sid=ab12&flow=xtls-rprx-vision&type=tcp#VLESS%20Reality"
	n := mustParseOne(t, link)
	if n.Protocol != "vless" || n.Server != "r.example.com" || n.Port != 443 {
		t.Fatalf("unexpected node: %+v", n)
	}
	if n.Extra["uuid"] != "7f2c8e2a-1111-2222-3333-444455556666" {
		t.Errorf("uuid = %v", n.Extra["uuid"])
	}
	if n.Extra["encryption"] != "none" {
		t.Errorf("encryption = %v", n.Extra["encryption"])
	}
	if n.Extra["tls"] != true || n.Extra["servername"] != "www.microsoft.com" {
		t.Errorf("tls fields = %#v", n.Extra)
	}
	if n.Extra["client-fingerprint"] != "chrome" {
		t.Errorf("client-fingerprint = %v", n.Extra["client-fingerprint"])
	}
	ro, ok := n.Extra["reality-opts"].(map[string]any)
	if !ok {
		t.Fatalf("reality-opts missing: %#v", n.Extra)
	}
	if ro["public-key"] != "Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZg" || ro["short-id"] != "ab12" {
		t.Errorf("reality-opts = %#v", ro)
	}

	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["VLESS Reality"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing (vless dropped): %v", sb)
	}
	if ob["uuid"] != "7f2c8e2a-1111-2222-3333-444455556666" {
		t.Errorf("sing-box uuid = %v", ob["uuid"])
	}
	if ob["flow"] != "xtls-rprx-vision" {
		t.Errorf("sing-box flow = %v", ob["flow"])
	}
	tlsObj, ok := ob["tls"].(map[string]any)
	if !ok || tlsObj["enabled"] != true {
		t.Fatalf("sing-box tls = %#v", ob["tls"])
	}
	if tlsObj["server_name"] != "www.microsoft.com" {
		t.Errorf("sing-box server_name = %v", tlsObj["server_name"])
	}
	reality, ok := tlsObj["reality"].(map[string]any)
	if !ok || reality["public_key"] != "Zm9vYmFyYmF6cXV4MTIzNDU2Nzg5MGFiY2RlZg" || reality["short_id"] != "ab12" {
		t.Errorf("sing-box reality = %#v", tlsObj["reality"])
	}
	if utls, ok := tlsObj["utls"].(map[string]any); !ok || utls["fingerprint"] != "chrome" {
		t.Errorf("sing-box utls = %#v", tlsObj["utls"])
	}

	mh := buildMihomoProxies(t, []storage.Node{n})
	pr := mh["VLESS Reality"]
	if pr == nil {
		t.Fatalf("mihomo proxy missing")
	}
	if pr["flow"] != "xtls-rprx-vision" || pr["client-fingerprint"] != "chrome" {
		t.Errorf("mihomo vless = %#v", pr)
	}
	if _, ok := pr["reality-opts"].(map[string]any); !ok {
		t.Errorf("mihomo reality-opts missing: %#v", pr)
	}
}

func TestParseVLESSWebSocket(t *testing.T) {
	link := "vless://aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee@ws.example.com:8443" +
		"?encryption=none&security=tls&sni=ws.example.com&type=ws&host=ws.example.com&path=%2Fws#VLESS%20WS"
	n := mustParseOne(t, link)
	if n.Extra["network"] != "ws" {
		t.Fatalf("network = %v", n.Extra["network"])
	}
	ws, ok := n.Extra["ws-opts"].(map[string]any)
	if !ok || ws["path"] != "/ws" {
		t.Fatalf("ws-opts = %#v", n.Extra["ws-opts"])
	}
	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["VLESS WS"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["type"] != "ws" || tr["path"] != "/ws" {
		t.Errorf("sing-box transport = %#v", ob["transport"])
	}
	if hdrs, ok := tr["headers"].(map[string]any); !ok || hdrs["Host"] != "ws.example.com" {
		t.Errorf("sing-box ws headers = %#v", tr["headers"])
	}
}

func TestParseVLESSGRPC(t *testing.T) {
	link := "vless://aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee@g.example.com:443" +
		"?encryption=none&security=tls&sni=g.example.com&type=grpc&serviceName=svc#VLESS%20gRPC"
	n := mustParseOne(t, link)
	grpcOpts, ok := n.Extra["grpc-opts"].(map[string]any)
	if !ok || grpcOpts["grpc-service-name"] != "svc" {
		t.Fatalf("grpc-opts = %#v", n.Extra["grpc-opts"])
	}
	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["VLESS gRPC"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["type"] != "grpc" || tr["service_name"] != "svc" {
		t.Errorf("sing-box transport = %#v", ob["transport"])
	}
}

func TestParseTrojan(t *testing.T) {
	link := "trojan://trojanpw@t.example.com:443?sni=t.example.com&alpn=h2%2Chttp%2F1.1" +
		"&fp=firefox&type=ws&host=t.example.com&path=%2Ftj&allowInsecure=1#Trojan%20WS"
	n := mustParseOne(t, link)
	if n.Protocol != "trojan" || n.Server != "t.example.com" || n.Port != 443 {
		t.Fatalf("unexpected node: %+v", n)
	}
	if n.Extra["password"] != "trojanpw" {
		t.Errorf("password = %v", n.Extra["password"])
	}
	if n.Extra["tls"] != true || n.Extra["sni"] != "t.example.com" || n.Extra["servername"] != "t.example.com" {
		t.Errorf("tls fields = %#v", n.Extra)
	}
	if n.Extra["skip-cert-verify"] != true {
		t.Errorf("skip-cert-verify = %v", n.Extra["skip-cert-verify"])
	}
	if n.Extra["client-fingerprint"] != "firefox" {
		t.Errorf("client-fingerprint = %v", n.Extra["client-fingerprint"])
	}

	mh := buildMihomoProxies(t, []storage.Node{n})
	pr := mh["Trojan WS"]
	if pr == nil {
		t.Fatalf("mihomo proxy missing")
	}
	if pr["password"] != "trojanpw" || pr["sni"] != "t.example.com" || pr["skip-cert-verify"] != true {
		t.Errorf("mihomo trojan = %#v", pr)
	}

	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["Trojan WS"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	if ob["type"] != "trojan" || ob["password"] != "trojanpw" {
		t.Errorf("sing-box trojan = %#v", ob)
	}
	tlsObj, ok := ob["tls"].(map[string]any)
	if !ok || tlsObj["enabled"] != true || tlsObj["server_name"] != "t.example.com" {
		t.Fatalf("sing-box tls = %#v", ob["tls"])
	}
	if tlsObj["insecure"] != true {
		t.Errorf("sing-box insecure = %v", tlsObj["insecure"])
	}
	if _, ok := tlsObj["alpn"].([]any); !ok {
		t.Errorf("sing-box alpn = %#v", tlsObj["alpn"])
	}
	tr, ok := ob["transport"].(map[string]any)
	if !ok || tr["type"] != "ws" || tr["path"] != "/tj" {
		t.Errorf("sing-box transport = %#v", ob["transport"])
	}
}

func TestParseHysteria2(t *testing.T) {
	link := "hy2://hy2pass@h.example.com:8443?sni=h.example.com&insecure=1&obfs=salamander&obfs-password=obfspw#HY2%20Node"
	n := mustParseOne(t, link)
	if n.Protocol != "hysteria2" {
		t.Fatalf("protocol = %q, want hysteria2", n.Protocol)
	}
	if n.Server != "h.example.com" || n.Port != 8443 {
		t.Fatalf("server/port = %s:%d", n.Server, n.Port)
	}
	if n.Extra["password"] != "hy2pass" {
		t.Errorf("password = %v", n.Extra["password"])
	}
	if n.Extra["obfs"] != "salamander" || n.Extra["obfs-password"] != "obfspw" {
		t.Errorf("obfs = %#v", n.Extra)
	}
	if n.Extra["skip-cert-verify"] != true {
		t.Errorf("skip-cert-verify = %v", n.Extra["skip-cert-verify"])
	}

	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["HY2 Node"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	if ob["type"] != "hysteria2" || ob["password"] != "hy2pass" {
		t.Errorf("sing-box hysteria2 = %#v", ob)
	}
	tlsObj, ok := ob["tls"].(map[string]any)
	if !ok || tlsObj["enabled"] != true || tlsObj["server_name"] != "h.example.com" {
		t.Errorf("sing-box tls = %#v", ob["tls"])
	}

	mh := buildMihomoProxies(t, []storage.Node{n})
	pr := mh["HY2 Node"]
	if pr == nil || pr["type"] != "hysteria2" || pr["password"] != "hy2pass" {
		t.Errorf("mihomo hysteria2 = %#v", pr)
	}
}

func TestParseTUIC(t *testing.T) {
	link := "tuic://uuid-1234:tuicpw@tu.example.com:443?sni=tu.example.com&alpn=h3" +
		"&congestion_control=bbr&udp_relay_mode=native&allow_insecure=1#TUIC%20Node"
	n := mustParseOne(t, link)
	if n.Protocol != "tuic" {
		t.Fatalf("protocol = %q", n.Protocol)
	}
	if n.Extra["uuid"] != "uuid-1234" || n.Extra["password"] != "tuicpw" {
		t.Errorf("credentials = %#v", n.Extra)
	}
	if n.Extra["congestion-controller"] != "bbr" || n.Extra["udp-relay-mode"] != "native" {
		t.Errorf("tuic opts = %#v", n.Extra)
	}
	sb := buildSingBoxOutbounds(t, []storage.Node{n})
	ob := sb["TUIC Node"]
	if ob == nil {
		t.Fatalf("sing-box outbound missing")
	}
	if ob["uuid"] != "uuid-1234" || ob["password"] != "tuicpw" {
		t.Errorf("sing-box tuic = %#v", ob)
	}
	if ob["congestion_control"] != "bbr" || ob["udp_relay_mode"] != "native" {
		t.Errorf("sing-box tuic opts = %#v", ob)
	}
}

func TestParseSubscriptionContentBase64Bundle(t *testing.T) {
	userinfo := base64.StdEncoding.EncodeToString([]byte("aes-256-gcm:pw"))
	links := strings.Join([]string{
		"ss://" + userinfo + "@1.1.1.1:8388#A",
		"trojan://pw@2.2.2.2:443?sni=2.2.2.2#B",
	}, "\n")
	bundle := base64.StdEncoding.EncodeToString([]byte(links))
	nodes, err := ParseSubscriptionContent("sub-bundle", bundle)
	if err != nil {
		t.Fatalf("ParseSubscriptionContent bundle: %v", err)
	}
	if len(nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(nodes))
	}
	if nodes[0].Protocol != "ss" || nodes[1].Protocol != "trojan" {
		t.Errorf("protocols = %q,%q", nodes[0].Protocol, nodes[1].Protocol)
	}
}
