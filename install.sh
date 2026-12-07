#!/bin/sh
# Jbox 一键安装脚本 (Debian / Ubuntu x86_64)
# 直连 GitHub:
#   curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh
# 国内加速（自动回退镜像，也可显式加前缀）:
#   curl -fsSL https://ghfast.top/https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh
# 指定端口:
#   curl -fsSL https://raw.githubusercontent.com/jerryfang527/j-box/main/install.sh | sh -s -- --port 3080
set -e

REPO="${JBOX_REPO:-jerryfang527/j-box}"
VERSION="${JBOX_VERSION:-v2.0.12}"
JBOX_ROOT="${JBOX_ROOT:-/opt/jbox}"
DEFAULT_PORT="${PORT:-7777}"
TARBALL="${JBOX_TARBALL:-}"
GH_PROXY="${GH_PROXY:-}"
PORT_SPECIFIED=""
[ -n "${PORT:-}" ] && PORT_SPECIFIED="1"

while [ $# -gt 0 ]; do
  case "$1" in
    --port|-p)
      [ -n "${2:-}" ] || { echo "[jbox] --port 需要指定端口号" >&2; exit 1; }
      DEFAULT_PORT="$2"
      PORT_SPECIFIED="1"
      shift 2
      ;;
    *)
      shift
      ;;
  esac
done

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
echo "[jbox] 预检通过 (架构 ${ARCH} -> ${ARCH_TAG})。"

check_port_available() {
  _p="$1"
  case "$_p" in
    ''|*[!0-9]*) echo "[jbox] 端口必须是 1-65535 的数字" >&2; return 1 ;;
  esac
  [ "$_p" -ge 1 ] && [ "$_p" -le 65535 ] || { echo "[jbox] 端口超出范围 [1-65535]" >&2; return 1; }
  if command -v ss >/dev/null 2>&1; then
    _cur_port=""
    [ -f "$JBOX_ROOT/data/panel-port" ] && _cur_port="$(tr -d '[:space:]' < "$JBOX_ROOT/data/panel-port")"
    if [ "$_p" != "$_cur_port" ] && ss -tln 2>/dev/null | awk '{print $4}' | grep -qE "[:.]${_p}$"; then
      echo "[jbox] 端口 $_p 已被其他程序占用，请更换端口" >&2
      return 1
    fi
  fi
  return 0
}

if [ -z "$PORT_SPECIFIED" ] && [ -r /dev/tty ]; then
  while true; do
    printf "面板端口 [%s] (直接回车用这个): " "$DEFAULT_PORT" > /dev/tty
    IFS= read -r INPUT_PORT < /dev/tty || true
    [ -n "$INPUT_PORT" ] || INPUT_PORT="$DEFAULT_PORT"
    if check_port_available "$INPUT_PORT"; then
      DEFAULT_PORT="$INPUT_PORT"
      break
    fi
  done
else
  check_port_available "$DEFAULT_PORT" || exit 1
fi
echo "[jbox] 面板端口: ${DEFAULT_PORT}"

if ! command -v curl >/dev/null 2>&1 || ! command -v nft >/dev/null 2>&1 || ! command -v ip >/dev/null 2>&1; then
  if command -v apt-get >/dev/null 2>&1; then
    systemctl stop jbox >/dev/null 2>&1 || true
    echo "[jbox] 正在检查并补齐系统依赖 (curl ca-certificates nftables iproute2)..."
    _apt_opts="-o Acquire::http::Timeout=10 -o Acquire::https::Timeout=10 -o Acquire::Retries=1"
    DEBIAN_FRONTEND=noninteractive apt-get $_apt_opts update -qq >/dev/null 2>&1 || \
      echo "[jbox] 警告: apt-get update 失败(软件源不通?), 仍尝试安装..."
    if DEBIAN_FRONTEND=noninteractive apt-get $_apt_opts install -y -qq curl ca-certificates nftables iproute2 >/dev/null 2>&1; then
      echo "[jbox] 系统依赖已补齐。"
    else
      echo "[jbox] 警告: 部分依赖安装失败，继续尝试安装..."
    fi
  fi
fi

for cmd in tar systemctl ip curl; do
  if ! command -v "$cmd" >/dev/null 2>&1; then
    echo "[jbox] 缺少依赖命令: $cmd" >&2
    exit 1
  fi
done

if [ -z "$TARBALL" ]; then
  TARBALL="/tmp/jbox-${VERSION}-${ARCH_TAG}.tar.gz"
  if [ -n "${JBOX_URL:-}" ]; then
    DL_URL="${GH_PROXY}${JBOX_URL}"
    echo "[jbox] 下载发布包: $DL_URL"
    curl -fsSL -o "$TARBALL" "$DL_URL"
  else
    RAW_DL="https://github.com/${REPO}/releases/download/${VERSION}/jbox-${VERSION}-${ARCH_TAG}.tar.gz"
    if [ -n "$GH_PROXY" ]; then
      DL_URL="${GH_PROXY}${RAW_DL}"
      echo "[jbox] 通过代理下载发布包: $DL_URL"
      curl -fsSL -o "$TARBALL" "$DL_URL"
    else
      echo "[jbox] 下载发布包: jbox-${VERSION}-${ARCH_TAG}.tar.gz"
      if ! curl -fsSL --connect-timeout 10 --speed-limit 30720 --speed-time 15 -o "$TARBALL" "$RAW_DL" 2>/dev/null; then
        _dl_ok=0
        for _mirror in "https://ghfast.top/" "https://gh-proxy.com/" "https://gh.llkk.cc/"; do
          echo "[jbox] 警告: 从 GitHub 直连失败或低速，换 ${_mirror} 再试..."
          if curl -fsSL --connect-timeout 10 -o "$TARBALL" "${_mirror}${RAW_DL}"; then
            _dl_ok=1
            break
          fi
        done
        if [ "$_dl_ok" -ne 1 ]; then
          echo "[jbox] 错误: 发布包下载失败，请检查网络或指定 GH_PROXY=..." >&2
          exit 1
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

if [ -x "$JBOX_ROOT/debian/bin/jbox" ]; then
  rm -f /usr/local/bin/jbox
  ln -sf "$JBOX_ROOT/debian/bin/jbox" /usr/local/bin/jbox
  chmod +x /usr/local/bin/jbox
fi

echo "$DEFAULT_PORT" > "$JBOX_ROOT/data/panel-port"

cp "$JBOX_ROOT/debian/systemd/jbox.service" /etc/systemd/system/jbox.service
cp "$JBOX_ROOT/debian/systemd/jbox-panel.service" /etc/systemd/system/jbox-panel.service
if [ -f "$JBOX_ROOT/debian/systemd/jbox-mosdns.service" ]; then
  cp "$JBOX_ROOT/debian/systemd/jbox-mosdns.service" /etc/systemd/system/jbox-mosdns.service
fi

echo "[jbox] 检查面板程序能否运行..."
"$JBOX_ROOT/bin/jbox-panel" password >/dev/null 2>&1 || true

systemctl daemon-reload
systemctl enable jbox >/dev/null 2>&1 || true
systemctl enable jbox-panel >/dev/null 2>&1 || true
systemctl restart jbox-panel

sleep 2
if ! systemctl is-active --quiet jbox-panel; then
  echo "[jbox] 面板启动失败，请查看: journalctl -u jbox-panel -n 30" >&2
  exit 1
fi
if [ -f /etc/systemd/system/jbox-mosdns.service ] && [ -x "$JBOX_ROOT/bin/mosdns" ]; then
  systemctl enable jbox-mosdns >/dev/null 2>&1 || true
  systemctl restart jbox-mosdns >/dev/null 2>&1 || true
fi
systemctl restart jbox >/dev/null 2>&1 || true

HOST_IP="$(ip -4 route get 1.1.1.1 2>/dev/null | awk '{for(i=1;i<=NF;i++) if($i=="src") print $(i+1)}' | head -n1)"
[ -n "$HOST_IP" ] || HOST_IP="127.0.0.1"

echo ""
echo "========================================"
echo " Jbox 安装完成 (${VERSION})"
echo "========================================"
echo "面板地址: http://${HOST_IP}:${DEFAULT_PORT}"
echo "首次打开面板需要设置管理密码。"
echo "以后忘了面板密码、改端口、重启或升级: SSH 登上机器后运行  jbox"
echo "  (菜单: 1 面板地址与密码 / 2 重启 / 3 停止 / 4 修改端口 / 5 升级 / 6 卸载)"
echo "如面板无法访问: systemctl status jbox-panel 看原因；紧急停止内核恢复直连: systemctl stop jbox"
echo ""
