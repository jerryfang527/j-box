#!/usr/bin/env bash
# End-to-end local build script for the J-Box Android client (Sing-Box + Mihomo dual-kernel).
# Produces:
#   1. clients/android/app/libs/jboxcore.aar (via gomobile bind)
#   2. dist/jbox-android-<version>-arm64.apk
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
VERSION="${1:-v0.2.0}"

# Toolchain paths (Homebrew defaults on Apple Silicon macOS)
if [ -z "${JAVA_HOME:-}" ]; then
  if [ -d "/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home" ]; then
    export JAVA_HOME="/opt/homebrew/opt/openjdk@21/libexec/openjdk.jdk/Contents/Home"
  elif [ -d "/opt/homebrew/opt/openjdk@21" ]; then
    export JAVA_HOME="/opt/homebrew/opt/openjdk@21"
  fi
fi
export ANDROID_HOME="${ANDROID_HOME:-$HOME/Library/Android/sdk}"
export ANDROID_SDK_ROOT="$ANDROID_HOME"
export ANDROID_NDK_HOME="${ANDROID_NDK_HOME:-$(ls -d "$ANDROID_HOME/ndk/"* 2>/dev/null | sort -V | tail -n 1)}"
export PATH="${JAVA_HOME:+$JAVA_HOME/bin:}/opt/homebrew/bin:/usr/local/bin:$HOME/go/bin:$ANDROID_HOME/platform-tools:$PATH"

echo ">>> Environment:"
echo "    JAVA_HOME=$JAVA_HOME"
echo "    ANDROID_HOME=$ANDROID_HOME"
echo "    ANDROID_NDK_HOME=$ANDROID_NDK_HOME"

# 1. Prepare kernels, hev-socks5-tunnel.aar, and offline rulesets
bash "$ROOT_DIR/scripts/prepare-android-assets.sh"

# 2. Run Go unit tests for mobile core
echo ">>> Running Go tests (./clients/mobile/...)..."
(cd "$ROOT_DIR" && go test -race ./clients/mobile/...)

# 3. Compile clients/mobile into jboxcore.aar via gomobile bind
echo ">>> Building jboxcore.aar via gomobile bind..."
mkdir -p "$ROOT_DIR/clients/android/app/libs"
(
  cd "$ROOT_DIR"
  gomobile bind \
    -target=android/arm64 \
    -androidapi=29 \
    -ldflags="-s -w" \
    -o "$ROOT_DIR/clients/android/app/libs/jboxcore.aar" \
    ./clients/mobile
)

# 4. Build Android APK with Gradle (use local cache dir so builds work on SMB/NAS volumes)
echo ">>> Building Android APK..."
GRADLE_CACHE_DIR="${GRADLE_PROJECT_CACHE_DIR:-$HOME/.cache/jbox-android-gradle}"
mkdir -p "$GRADLE_CACHE_DIR"
cd "$ROOT_DIR/clients/android"
if [ -x "./gradlew" ]; then
  ./gradlew --project-cache-dir "$GRADLE_CACHE_DIR" assembleRelease
else
  gradle --project-cache-dir "$GRADLE_CACHE_DIR" assembleRelease
fi

mkdir -p "$ROOT_DIR/dist"
APK_SRC="$ROOT_DIR/clients/android/app/build/outputs/apk/release/app-release.apk"
APK_OUT="$ROOT_DIR/dist/jbox-android-${VERSION}-arm64.apk"
cp "$APK_SRC" "$APK_OUT"

echo ">>> Build complete!"
ls -lh "$APK_OUT"
