#!/bin/sh
# 将编译好的 Linux x86-64 jbox-panel 部署到目标 Linux 服务器并重启服务
set -e

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)"

HOST="${1:-172.16.17.242}"
USER="${2:-root}"
BIN_PATH="${REPO_ROOT}/bin/jbox-panel-linux-amd64"

if [ ! -f "$BIN_PATH" ]; then
  echo "未找到二进制: $BIN_PATH，请先运行 sh scripts/build-release.sh 或 go build" >&2
  exit 1
fi

echo "正在上传 jbox-panel 到 $USER@$HOST:/opt/jbox/bin/jbox-panel ..."
scp -o StrictHostKeyChecking=no "$BIN_PATH" "$USER@$HOST:/opt/jbox/bin/jbox-panel.new"
ssh -o StrictHostKeyChecking=no "$USER@$HOST" "chmod +x /opt/jbox/bin/jbox-panel.new && mv /opt/jbox/bin/jbox-panel.new /opt/jbox/bin/jbox-panel && systemctl restart jbox-panel && systemctl status jbox-panel --no-pager | head -n 10"
