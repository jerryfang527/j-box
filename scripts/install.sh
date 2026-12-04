#!/bin/sh
# Jbox 一键安装脚本 (Debian / Ubuntu x86_64)
# 直接访问 GitHub:
#   curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh
# 国内/无法直连 GitHub (加前缀代理，例如 https://ghfast.top/ 或 https://gh-proxy.com/):
#   curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | GH_PROXY=https://ghfast.top/ sh
set -e

REPO="${JBOX_REPO:-jerryfang527/j-box}"
VERSION="${JBOX_VERSION:-v1.0.0}"
JBOX_ROOT="${JBOX_ROOT:-/opt/jbox}"
DEFAULT_PORT="${PORT:-3036}"
TARBALL="${JBOX_TARBALL:-}"
GH_PROXY="${GH_PROXY:-}"

# 规范化代理前缀（确保末尾带 /）
if [ -n "$GH_PROXY" ]; then
  case "$GH_PROXY" in
    */) ;;
    *) GH_PROXY="${GH_PROXY}/" ;;
  esac
fi

echo "[jbox] 开始预检..."
ARCH="$(uname -m)"
case "$ARCH" in
  x86_64|amd64) ARCH_TAG="linux-amd64" ;;
  *)
    echo "[jbox] 错误: 当前仅支持 x86_64/amd64，检测到架构: $ARCH" >&2
    exit 1
    ;;
esac

if [ "$(id -u)" -ne 0 ]; then
  echo "[jbox] 请使用 root 权限运行本脚本 (sudo sh install.sh)" >&2
  exit 1
fi

if ! command -v curl >/dev/null 2>&1 || ! command -v nft >/dev/null 2>&1 || ! command -v ip >/dev/null 2>&1; then
  if command -v apt-get >/dev/null 2>&1; then
    systemctl stop jbox >/dev/null 2>&1 || true
    echo "[jbox] 正在安装系统依赖 (curl ca-certificates nftables iproute2)..."
    DEBIAN_FRONTEND=noninteractive apt-get -o Acquire::http::Timeout=15 update -qq >/dev/null 2>&1 && \
      DEBIAN_FRONTEND=noninteractive apt-get install -y -qq curl ca-certificates nftables iproute2 >/dev/null 2>&1 || \
      echo "[jbox] 警告: 自动安装依赖失败，继续尝试安装..."
  fi
fi

for cmd in tar systemctl ip curl; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "[jbox] 缺少依赖命令: $cmd" >&2
    exit 1
  fi
done

if [ -t 0 ] && [ -z "${PORT:-}" ]; then
  printf "面板端口 [%s] (直接回车使用默认): " "$DEFAULT_PORT"
  read -r INPUT_PORT || true
  if [ -n "$INPUT_PORT" ]; then
    DEFAULT_PORT="$INPUT_PORT"
  fi
fi

if [ -z "$TARBALL" ]; then
  TARBALL="/tmp/jbox-${VERSION}-${ARCH_TAG}.tar.gz"
  if [ -n "${JBOX_URL:-}" ]; then
    DL_URL="${GH_PROXY}${JBOX_URL}"
    echo "[jbox] 正在下载安装包: $DL_URL"
    curl -fsSL -o "$TARBALL" "$DL_URL"
  else
    RAW_DL="https://github.com/${REPO}/releases/download/${VERSION}/jbox-${VERSION}-${ARCH_TAG}.tar.gz"
    if [ -n "$GH_PROXY" ]; then
      DL_URL="${GH_PROXY}${RAW_DL}"
      echo "[jbox] 正在通过代理下载安装包: $DL_URL"
      curl -fsSL -o "$TARBALL" "$DL_URL"
    else
      echo "[jbox] 正在下载安装包: $RAW_DL"
      if ! curl -fsSL --connect-timeout 10 -o "$TARBALL" "$RAW_DL"; then
        echo "[jbox] 直连 GitHub 失败，尝试使用代理前缀 https://ghfast.top/ ..."
        if ! curl -fsSL -o "$TARBALL" "https://ghfast.top/${RAW_DL}"; then
          echo "[jbox] 尝试备用代理前缀 https://gh-proxy.com/ ..."
          curl -fsSL -o "$TARBALL" "https://gh-proxy.com/${RAW_DL}"
        fi
      fi
    fi
  fi
fi

echo "[jbox] 正在安装到 $JBOX_ROOT (端口: $DEFAULT_PORT)..."
systemctl stop jbox-panel >/dev/null 2>&1 || true
systemctl stop jbox >/dev/null 2>&1 || true

mkdir -p "$JBOX_ROOT/data" "$JBOX_ROOT/etc"
tar -xzf "$TARBALL" -C "$JBOX_ROOT"

chmod +x "$JBOX_ROOT"/bin/* \
  "$JBOX_ROOT"/debian/bin/* \
  "$JBOX_ROOT"/debian/shim/* \
  "$JBOX_ROOT"/openwrt/bin/* \
  "$JBOX_ROOT"/openwrt/initd/* 2>/dev/null || true

echo "$DEFAULT_PORT" > "$JBOX_ROOT/data/panel-port"

cp "$JBOX_ROOT/debian/systemd/jbox.service" /etc/systemd/system/jbox.service
cp "$JBOX_ROOT/debian/systemd/jbox-panel.service" /etc/systemd/system/jbox-panel.service

systemctl daemon-reload
systemctl enable jbox >/dev/null 2>&1 || true
systemctl enable jbox-panel >/dev/null 2>&1 || true
systemctl restart jbox-panel

sleep 2
if ! systemctl is-active --quiet jbox-panel; then
  echo "[jbox] 面板启动失败，请查看: journalctl -u jbox-panel -n 30" >&2
  exit 1
fi

HOST_IP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}' | head -n1)"
[ -n "$HOST_IP" ] || HOST_IP="127.0.0.1"

echo ""
echo "========================================"
echo " Jbox 安装完成"
echo "========================================"
echo "面板地址: http://${HOST_IP}:${DEFAULT_PORT}"
echo "服务状态: systemctl status jbox-panel jbox"
echo "重启面板: systemctl restart jbox-panel"
echo "停止内核: systemctl stop jbox"
echo ""
