#!/bin/sh
# 编译 Linux x86_64 二进制并打包发布包 dist/jbox-<version>-linux-amd64.tar.gz
set -e

SCRIPT_DIR="$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)"
REPO_ROOT="$(CDPATH= cd -- "$SCRIPT_DIR/.." && pwd)"
cd "$REPO_ROOT"

VERSION="${1:-$(grep -oE 'v[0-9]+\.[0-9]+\.[0-9]+' install.sh | head -n1)}"
[ -n "$VERSION" ] || { echo "无法解析版本号，请传入参数: sh scripts/build-release.sh v2.0.2" >&2; exit 1; }

echo "[build] 运行测试..."
go test ./...

echo "[build] 交叉编译 jbox-panel (linux/amd64)..."
mkdir -p bin dist
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o bin/jbox-panel-linux-amd64 ./cmd/jbox-panel
cp bin/jbox-panel-linux-amd64 runtime/bin/jbox-panel

OUT="dist/jbox-${VERSION}-linux-amd64.tar.gz"
echo "[build] 打包 ${OUT}..."
COPYFILE_DISABLE=1 tar -czf "$OUT" -C runtime \
  --exclude='./bin/openbox-panel' \
  --exclude='./data' \
  --exclude='./etc' \
  --exclude='.DS_Store' \
  --exclude='*.sqlite*' \
  ./bin ./panel ./debian ./openwrt

ls -lh "$OUT"
echo "[build] 完成: $OUT"
