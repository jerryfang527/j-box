#!/bin/sh
# Jbox 一键卸载脚本
set -e

if [ "$(id -u)" -ne 0 ]; then
  echo "[jbox] 请使用 root 权限运行本脚本" >&2
  exit 1
fi

JBOX_ROOT="${JBOX_ROOT:-/opt/jbox}"

systemctl stop jbox >/dev/null 2>&1 || true
systemctl stop jbox-mosdns >/dev/null 2>&1 || true
systemctl stop jbox-panel >/dev/null 2>&1 || true
systemctl disable jbox >/dev/null 2>&1 || true
systemctl disable jbox-mosdns >/dev/null 2>&1 || true
systemctl disable jbox-panel >/dev/null 2>&1 || true

if [ -x "$JBOX_ROOT/debian/bin/jbox-mosdns-ctl" ]; then
  "$JBOX_ROOT/debian/bin/jbox-mosdns-ctl" restore-resolved >/dev/null 2>&1 || true
fi

rm -f /etc/systemd/system/jbox.service /etc/systemd/system/jbox-mosdns.service /etc/systemd/system/jbox-panel.service /usr/local/bin/jbox
systemctl daemon-reload

if command -v nft >/dev/null 2>&1; then
  nft delete table inet jbox >/dev/null 2>&1 || true
  nft delete table inet sing-box >/dev/null 2>&1 || true
  nft delete table inet mihomo >/dev/null 2>&1 || true
fi

rm -rf "$JBOX_ROOT"
echo "[jbox] 已卸载完成"
