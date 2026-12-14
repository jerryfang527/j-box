#!/usr/bin/env bash
# Downloads official Android arm64 Sing-Box & Mihomo kernel binaries,
# hev-socks5-tunnel.aar, and offline GeoSite/GeoIP rulesets (.srs & .mrs)
# into clients/android/app/ for zero-CDN, zero-root dual-kernel operation.
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
APP_DIR="$ROOT_DIR/clients/android/app"
JNI_ARM64="$APP_DIR/src/main/jniLibs/arm64-v8a"
LIBS_DIR="$APP_DIR/libs"
RULESETS_DIR="$APP_DIR/src/main/assets/rulesets"

SING_BOX_VERSION="${SING_BOX_VERSION:-1.14.9}"
MIHOMO_VERSION="${MIHOMO_VERSION:-v1.19.10}"
HEV_VERSION="${HEV_VERSION:-2.21.0}"

mkdir -p "$JNI_ARM64" "$LIBS_DIR" "$RULESETS_DIR"
TMP_DIR="$(mktemp -d)"
trap 'rm -rf "$TMP_DIR"' EXIT

if [ ! -f "$LIBS_DIR/hev-socks5-tunnel.aar" ]; then
  echo ">>> Downloading hev-socks5-tunnel.aar (${HEV_VERSION})..."
  curl -fsSL "https://github.com/heiher/hev-socks5-tunnel/releases/download/${HEV_VERSION}/hev-socks5-tunnel.aar" \
    -o "$LIBS_DIR/hev-socks5-tunnel.aar"
else
  echo ">>> hev-socks5-tunnel.aar already present"
fi

if [ ! -f "$JNI_ARM64/libsingbox.so" ]; then
  echo ">>> Downloading sing-box ${SING_BOX_VERSION} (android-arm64)..."
  curl -fsSL "https://github.com/SagerNet/sing-box/releases/download/v${SING_BOX_VERSION}/sing-box-${SING_BOX_VERSION}-android-arm64.tar.gz" \
    -o "$TMP_DIR/sing-box.tar.gz"
  tar -xzf "$TMP_DIR/sing-box.tar.gz" -C "$TMP_DIR"
  SB_BIN="$(find "$TMP_DIR" -type f -name 'sing-box' | head -n 1)"
  cp "$SB_BIN" "$JNI_ARM64/libsingbox.so"
  chmod 755 "$JNI_ARM64/libsingbox.so"
else
  echo ">>> libsingbox.so already present"
fi

if [ ! -f "$JNI_ARM64/libmihomo.so" ]; then
  echo ">>> Downloading mihomo ${MIHOMO_VERSION} (android-arm64-v8)..."
  curl -fsSL "https://github.com/MetaCubeX/mihomo/releases/download/${MIHOMO_VERSION}/mihomo-android-arm64-v8-${MIHOMO_VERSION}.gz" \
    -o "$TMP_DIR/mihomo.gz"
  gzip -dc "$TMP_DIR/mihomo.gz" > "$JNI_ARM64/libmihomo.so"
  chmod 755 "$JNI_ARM64/libmihomo.so"
else
  echo ">>> libmihomo.so already present"
fi

echo ">>> Ensuring offline GeoSite & GeoIP rulesets (.srs & .mrs)..."
GEOSITES=(
  cn google-gemini youtube telegram google "category-ai-!cn"
  openspeedtest tiktok "tiktok@!cn" netflix github microsoft
  apple steam sony gfw
)
GEOIPS=(
  cn private telegram netflix cloudflare facebook
  cloudfront fastly google tor twitter
)

download_ruleset() {
  local out="$1"
  local branch="$2"
  local rel="$3"
  [ -f "$out" ] && [ -s "$out" ] && return 0
  curl -fsSL --retry 2 --connect-timeout 10 "https://fastly.jsdelivr.net/gh/MetaCubeX/meta-rules-dat@${branch}/${rel}" -o "$out" \
    || curl -fsSL --retry 2 --connect-timeout 10 "https://raw.githubusercontent.com/MetaCubeX/meta-rules-dat/${branch}/${rel}" -o "$out"
}

for g in "${GEOSITES[@]}"; do
  download_ruleset "$RULESETS_DIR/geosite-$g.srs" "sing" "geo/geosite/$g.srs"
  download_ruleset "$RULESETS_DIR/geosite-$g.mrs" "meta" "geo/geosite/$g.mrs"
done

for g in "${GEOIPS[@]}"; do
  download_ruleset "$RULESETS_DIR/geoip-$g.srs" "sing" "geo/geoip/$g.srs"
  download_ruleset "$RULESETS_DIR/geoip-$g.mrs" "meta" "geo/geoip/$g.mrs"
done

echo ">>> Android assets ready!"
ls -lh "$LIBS_DIR" "$JNI_ARM64"
