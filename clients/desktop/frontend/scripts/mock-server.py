#!/usr/bin/env python3
"""Mock J-Box backend + static server used to smoke-test the built SPA.

Serves clients/desktop/dist with SPA fallback and implements the /api
contract from clients/daemon/ipc/server.go and clients/core/store.
"""
import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

DIST = os.path.join(os.path.dirname(__file__), "..", "dist")

STATE = {
    "state": "connected",
    "kernel": "sing-box",
    "proxyMode": "sysproxy",
    "pausedByWifi": False,
    "currentSsid": "HomeWiFi",
    "activeProfileId": "cli-abc123",
    "activeProfileName": "客厅路由器",
    "pid": 4821,
    "configPath": "/tmp/jbox/client-sing-box.json",
    "lastError": "",
    "mixedPort": 7890,
    "controllerAddr": "127.0.0.1:19090",
}

PREFS = {
    "activeProfileId": "cli-abc123",
    "kernel": "sing-box",
    "proxyMode": "sysproxy",
    "mixedPort": 7890,
    "controllerAddr": "127.0.0.1:19090",
    "controllerSecret": "",
    "autoStart": True,
    "theme": "dark",
    "language": "zh-CN",
    "pauseWifiSsids": ["HomeWiFi"],
    "directDnsMode": "router",
    "singBoxPath": "",
    "mihomoPath": "",
}

PROFILES = [
    {
        "id": "cli-abc123",
        "name": "客厅路由器",
        "serverUrl": "http://172.16.17.247:7777",
        "deviceId": "cli-abc123",
        "deviceName": "MacBook Pro",
        "routerId": "router-1",
        "routerName": "客厅路由器",
        "token": "tok_xxx",
        "lastSyncAt": "2026-12-14T08:12:00+08:00",
        "syncError": "",
    },
    {
        "id": "cli-def456",
        "name": "备用节点",
        "serverUrl": "http://172.16.17.249:7777",
        "deviceId": "cli-def456",
        "deviceName": "MacBook Pro",
        "routerId": "router-2",
        "routerName": "备用节点",
        "token": "tok_yyy",
        "lastSyncAt": "2026-12-10T21:00:00+08:00",
        "syncError": "syncclient: client sync disabled",
    },
]

PROXIES = {
    "proxies": {
        "🚀 节点选择": {
            "type": "Selector",
            "now": "香港 01",
            "all": ["香港 01", "日本 02", "新加坡 03"],
        },
        "♻️ 自动选择": {
            "type": "URLTest",
            "now": "日本 02",
            "all": ["香港 01", "日本 02", "新加坡 03"],
        },
        "香港 01": {"type": "Shadowsocks", "history": [{"time": "x", "delay": 88}]},
        "日本 02": {"type": "Shadowsocks", "history": [{"time": "x", "delay": 310}]},
        "新加坡 03": {"type": "Shadowsocks", "history": [{"time": "x", "delay": 720}]},
    }
}

CONNECTIONS = {
    "uploadTotal": 10485760,
    "downloadTotal": 125829120,
    "connections": [
        {
            "id": "conn-1",
            "metadata": {
                "host": "registry.npmjs.org",
                "destinationIP": "104.16.26.34",
                "destinationPort": "443",
                "network": "tcp",
                "type": "HTTPS",
            },
            "upload": 4096,
            "download": 1048576,
            "start": "2026-12-14T09:20:00+08:00",
            "chains": ["🚀 节点选择", "香港 01"],
            "rule": "DOMAIN-SUFFIX",
            "rulePayload": "npmjs.org",
        },
        {
            "id": "conn-2",
            "metadata": {
                "host": "",
                "destinationIP": "1.1.1.1",
                "destinationPort": "443",
                "network": "tcp",
                "type": "TLS",
            },
            "upload": 512,
            "download": 20480,
            "start": "2026-12-14T09:22:10+08:00",
            "chains": ["♻️ 自动选择", "日本 02"],
            "rule": "MATCH",
            "rulePayload": "Final",
        },
    ],
}

LOGS = [
    "2026-12-14T09:20:01Z INFO  sing-box started, mixed port 7890",
    "2026-12-14T09:20:02Z INFO  clash api listening on 127.0.0.1:19090",
    "2026-12-14T09:20:44Z INFO  outbound 香港 01 -> registry.npmjs.org:443",
    "2026-12-14T09:22:10Z WARN  connection slow: 1.1.1.1:443 (1200ms)",
]


class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def _json(self, payload, code=200):
        body = json.dumps(payload).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def _static(self, path):
        rel = path.lstrip("/") or "index.html"
        target = os.path.join(DIST, rel)
        if not os.path.isfile(target):
            target = os.path.join(DIST, "index.html")  # SPA fallback
        if not os.path.isfile(target):
            self.send_error(404)
            return
        ctype = "application/javascript" if target.endswith(".js") else (
            "text/css" if target.endswith(".css") else "text/html; charset=utf-8"
        )
        body = open(target, "rb").read()
        self.send_response(200)
        self.send_header("Content-Type", ctype)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        path = self.path.split("?")[0]
        if path == "/api/status":
            return self._json(STATE)
        if path == "/api/prefs":
            return self._json(PREFS)
        if path == "/api/profiles":
            return self._json({"profiles": PROFILES})
        if path == "/api/proxies":
            return self._json(PROXIES)
        if path == "/api/connections":
            return self._json(CONNECTIONS)
        if path == "/api/traffic":
            up = 240 * 1024
            down = 1_600_000 + int(time.time() * 1000) % 500_000
            return self._json({"up": up, "down": down})
        if path == "/api/logs":
            return self._json({"logs": LOGS})
        if path.startswith("/api/"):
            return self._json({"error": "not implemented"}, 404)
        return self._static(path)

    def do_POST(self):
        path = self.path.split("?")[0]
        length = int(self.headers.get("Content-Length") or 0)
        if length:
            self.rfile.read(length)
        if path in ("/api/connect", "/api/disconnect"):
            STATE["state"] = "connected" if path.endswith("connect") else "disconnected"
            return self._json(STATE)
        if path in ("/api/switch-kernel", "/api/switch-mode"):
            return self._json(STATE)
        if path == "/api/profiles/pair":
            return self._json(PROFILES[0])
        if path.endswith("/sync"):
            return self._json(PROFILES[0])
        if path.endswith("/activate"):
            return self._json(STATE)
        if path == "/api/proxies/delay":
            return self._json({"name": "香港 01", "delay": 95})
        return self._json({"error": "not implemented"}, 404)

    def do_PUT(self):
        path = self.path.split("?")[0]
        length = int(self.headers.get("Content-Length") or 0)
        raw = self.rfile.read(length) if length else b"{}"
        if path == "/api/prefs":
            try:
                PREFS.update(json.loads(raw))
            except Exception:
                pass
            return self._json(PREFS)
        if path == "/api/proxies/select":
            return self._json({}, 204)
        return self._json({"error": "not implemented"}, 404)

    def do_DELETE(self):
        path = self.path.split("?")[0]
        if path == "/api/connections" or path.startswith("/api/connections/"):
            return self._json({}, 204)
        if path.startswith("/api/profiles/"):
            return self._json({}, 204)
        return self._json({"error": "not implemented"}, 404)


if __name__ == "__main__":
    port = int(sys.argv[1]) if len(sys.argv) > 1 else 17779
    ThreadingHTTPServer(("127.0.0.1", port), Handler).serve_forever()
