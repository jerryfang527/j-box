#!/bin/sh
# 将解包出来的开源/明文运行环境复制到本地 runtime/ 目录，配合自编译的 jbox-panel 使用
set -e

SRC="/Users/pretender/.gemini/antigravity/scratch/jbox-analysis/extracted"
DST="/Users/pretender/.gemini/antigravity/scratch/jbox/runtime"

mkdir -p "$DST/panel" "$DST/data" "$DST/etc"
cp -R "$SRC/panel/dist" "$DST/panel/"
cp -R "$SRC/debian" "$DST/"
cp -R "$SRC/openwrt" "$DST/"
cp -R "$SRC/bin" "$DST/"

echo "已同步运行资源到: $DST"
