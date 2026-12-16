#!/usr/bin/env bash
# 编译 quark-cookie 的静态二进制文件。
#
# 用法：
#   bash scripts/build.sh          # Linux + Termux（若设置了 ANDROID_NDK_HOME 则包含 armv7/x86_64）
#   bash scripts/build.sh linux
#   bash scripts/build.sh termux
#
# Termux arm64 版本不需要 NDK；armv7 与 x86_64 需要 NDK 的 clang（cgo 外部链接）。
set -euo pipefail

cd "$(dirname "$0")/.."
mkdir -p dist
LDFLAGS='-s -w -buildid='

build_linux() {
  local arch="$1" goarm="$2" name="$3"
  echo "==> $name (linux/$arch)"
  if [ -n "$goarm" ]; then
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" GOARM="$goarm" \
      go build -trimpath -ldflags "$LDFLAGS" -o "dist/$name" ./cmd/quark-cookie
  else
    CGO_ENABLED=0 GOOS=linux GOARCH="$arch" \
      go build -trimpath -ldflags "$LDFLAGS" -o "dist/$name" ./cmd/quark-cookie
  fi
}

build_termux_arm64() {
  echo "==> quark-cookie-termux-arm64 (android/arm64, pure Go)"
  CGO_ENABLED=0 GOOS=android GOARCH=arm64 \
    go build -buildmode=pie -trimpath -ldflags "$LDFLAGS" \
    -o dist/quark-cookie-termux-arm64 ./cmd/quark-cookie
}

build_termux_cgo() {
  local arch="$1" goarm="$2" cc="$3" name="$4"
  echo "==> $name (android/$arch, cgo + NDK)"
  # x86_64 也按 16 KB 对齐，兼容开启 16 KB 内存页的设备 / 模拟器。
  local ldflags="$LDFLAGS"
  if [ "$arch" = "amd64" ]; then
    ldflags="$ldflags -extldflags=-Wl,-z,max-page-size=16384"
  fi
  if [ -n "$goarm" ]; then
    CC="$cc" CGO_ENABLED=1 GOOS=android GOARCH="$arch" GOARM="$goarm" \
      go build -buildmode=pie -trimpath -ldflags "$ldflags" \
      -o "dist/$name" ./cmd/quark-cookie
  else
    CC="$cc" CGO_ENABLED=1 GOOS=android GOARCH="$arch" \
      go build -buildmode=pie -trimpath -ldflags "$ldflags" \
      -o "dist/$name" ./cmd/quark-cookie
  fi
}

ndk_host_tag() {
  case "$(uname -s)" in
    Linux) echo "linux-x86_64" ;;
    Darwin) echo "darwin-x86_64" ;;
    *) echo "" ;;
  esac
}

do_linux() {
  build_linux amd64 "" quark-cookie-linux-amd64
  build_linux arm64 "" quark-cookie-linux-arm64
  build_linux arm 7 quark-cookie-linux-armv7
}

do_termux() {
  build_termux_arm64
  if [ -z "${ANDROID_NDK_HOME:-}" ]; then
    echo "提示：未设置 ANDROID_NDK_HOME，跳过 termux-armv7 / termux-x86_64"
    return
  fi
  local host_tag
  host_tag="$(ndk_host_tag)"
  if [ -z "$host_tag" ]; then
    echo "警告：当前主机不受此脚本的 NDK 路径支持，跳过 termux-armv7 / termux-x86_64" >&2
    return
  fi
  local bin="$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/$host_tag/bin"
  build_termux_cgo arm 7 "$bin/armv7a-linux-androideabi24-clang" quark-cookie-termux-armv7
  build_termux_cgo amd64 "" "$bin/x86_64-linux-android24-clang" quark-cookie-termux-x86_64
}

write_checksums() {
  echo "==> SHA256SUMS"
  (
    cd dist
    if command -v sha256sum >/dev/null 2>&1; then
      sha256sum quark-cookie-* > SHA256SUMS
    else
      shasum -a 256 quark-cookie-* > SHA256SUMS
    fi
  )
}

case "${1:-all}" in
  all)
    do_linux
    do_termux
    ;;
  linux)
    do_linux
    ;;
  termux)
    do_termux
    ;;
  *)
    echo "usage: $0 [all|linux|termux]" >&2
    exit 2
    ;;
esac

write_checksums
echo "完成，产物位于 dist/。"
