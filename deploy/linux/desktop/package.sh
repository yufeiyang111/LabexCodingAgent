#!/usr/bin/env bash
set -euo pipefail

# 按架构生成 LabexAgent Linux 用户桌面发布归档 (.tar.gz + .sha256)。
# 用法: package.sh <amd64|arm64> <daemon-binary> <output-tar-gz> [version]

if [ "$#" -lt 3 ] || [ "$#" -gt 4 ]; then
  echo "用法: $0 <amd64|arm64> <daemon-binary> <output-tar-gz> [version]" >&2
  exit 2
fi

ARCH="$1"
BIN_PATH="$2"
OUT_TGZ="$3"
VERSION="${4:-}"

case "$ARCH" in
  amd64|arm64) ;;
  *)
    echo "错误: 不支持的目标架构 $ARCH（仅允许 amd64 或 arm64）。" >&2
    exit 2
    ;;
esac

if [ ! -f "$BIN_PATH" ]; then
  echo "错误: daemon 二进制不存在: $BIN_PATH" >&2
  exit 1
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/../../.." && pwd)"
PKG_ROOT="labex-agent-desktop-linux-${ARCH}"

OUT_DIR="$(dirname "$OUT_TGZ")"
mkdir -p "$OUT_DIR"

STAGE_DIR="$(mktemp -d)"
trap 'rm -rf "$STAGE_DIR"' EXIT

PKG_DIR="${STAGE_DIR}/${PKG_ROOT}"
mkdir -p "$PKG_DIR"

install -m 0755 "$BIN_PATH" "${PKG_DIR}/labex-daemon"
install -m 0755 "${SCRIPT_DIR}/install.sh" "${PKG_DIR}/install.sh"
install -m 0644 "${SCRIPT_DIR}/labex-agent.desktop.in" "${PKG_DIR}/labex-agent.desktop.in"
if [ -f "${SCRIPT_DIR}/README.md" ]; then
  install -m 0644 "${SCRIPT_DIR}/README.md" "${PKG_DIR}/README.md"
fi
SVG_SRC="${REPO_ROOT}/frontend/public/brand/labex-mark.svg"
if [ -f "$SVG_SRC" ]; then
  install -m 0644 "$SVG_SRC" "${PKG_DIR}/labex-agent.svg"
fi
if [ -n "$VERSION" ]; then
  printf '%s\n' "$VERSION" > "${PKG_DIR}/VERSION"
fi

tar -C "$STAGE_DIR" -czf "$OUT_TGZ" "$PKG_ROOT"
echo "已生成 Linux 桌面归档: $OUT_TGZ"
