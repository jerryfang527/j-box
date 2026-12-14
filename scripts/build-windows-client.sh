#!/usr/bin/env bash
set -euo pipefail

VERSION="${1:-v0.1.0}"
ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
DIST_DIR="${ROOT_DIR}/dist"
STAGE_DIR="${DIST_DIR}/jbox-windows-${VERSION}-amd64"
ZIP_PATH="${DIST_DIR}/jbox-windows-${VERSION}-amd64.zip"

echo "==> [1/4] Building desktop Vue 3 frontend..."
cd "${ROOT_DIR}/clients/desktop/frontend"
if [ -f package-lock.json ]; then
  npm ci
else
  npm install
fi
npm run build

echo "==> [2/4] Cross-compiling Windows amd64 binaries..."
cd "${ROOT_DIR}"
rm -rf "${STAGE_DIR}"
mkdir -p "${STAGE_DIR}/bin"
cat > "${STAGE_DIR}/bin/.keep" <<'EOF'
Place the proxy kernel binaries here before first run:
  - sing-box.exe  (SagerNet/sing-box, Windows amd64)
  - mihomo.exe    (MetaCubeX/mihomo, Windows amd64)
The client auto-detects bin/<kernel>.exe next to jbox-desktop.exe.
Official GitHub Actions release zips already bundle both kernels.
EOF

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -ldflags="-s -w -H=windowsgui" \
  -o "${STAGE_DIR}/jbox-desktop.exe" \
  ./clients/desktop/cmd/jbox-desktop

GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build \
  -ldflags="-s -w" \
  -o "${STAGE_DIR}/jbox-daemon.exe" \
  ./clients/daemon/cmd/jbox-daemon

echo "==> [3/4] Writing Windows portable guide..."
cat > "${STAGE_DIR}/README.txt" <<'EOF'
J-Box Windows Client (Dual-Kernel: Sing-Box + Mihomo)
=====================================================

1. Put kernel binaries into the `bin\` folder next to jbox-desktop.exe:
     bin\sing-box.exe  = SagerNet/sing-box Windows amd64 release (unzip the asset)
     bin\mihomo.exe    = MetaCubeX/mihomo Windows amd64 release (the .exe inside the zip)
   Both present = dual-kernel switching. One present = that kernel only.
   The client auto-detects bin/<kernel>.exe at startup. CI release zips bundle both,
   so skip this step when using an official GitHub Actions artifact.
2. Double-click `jbox-desktop.exe` to open the desktop UI (http://127.0.0.1:17779).
3. In Settings -> Add/Pair Server, paste the J-Box pair link (jbox://pair?host=...&port=7777)
   or a plain server URL (e.g. http://172.16.17.247:7777), enter the 4-digit pairing code
   shown in the J-Box panel, then click "Pair & Sync".
4. On the Home page, switch freely between Sing-Box / Mihomo kernels and
   System Proxy / TUN mode. TUN mode requires Administrator privilege.
5. Settings -> Wi-Fi auto-pause list: SSIDs (comma or newline separated) that pause
   the VPN on connect and resume on leave.
Exiting the client restores the system proxy automatically.
EOF

echo "==> [4/4] Packaging ${ZIP_PATH}..."
rm -f "${ZIP_PATH}" "${ZIP_PATH}.sha256"
cd "${DIST_DIR}"
zip -qr "$(basename "${ZIP_PATH}")" "$(basename "${STAGE_DIR}")"
if command -v shasum >/dev/null 2>&1; then
  shasum -a 256 "$(basename "${ZIP_PATH}")" > "${ZIP_PATH}.sha256"
elif command -v sha256sum >/dev/null 2>&1; then
  sha256sum "$(basename "${ZIP_PATH}")" > "${ZIP_PATH}.sha256"
fi

echo "==> Done: ${ZIP_PATH}"
ls -lh "${ZIP_PATH}"
