#!/usr/bin/env bash
set -euo pipefail

# 验证 deploy/linux/desktop/package.sh 与 install.sh 的端到端隔离行为（仅操作临时 HOME/XDG）。
# 用法: ./install_test.sh <path-to-linux-daemon-binary>

if [ "$#" -lt 1 ] || [ ! -f "$1" ]; then
  echo "用法: $0 <path-to-linux-daemon-binary>" >&2
  exit 2
fi

DAEMON_BIN="$1"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

WORK_DIR="$(mktemp -d)"
trap 'rm -rf "$WORK_DIR"' EXIT

# 构造只包含基础 coreutils、绝不含浏览器也不含真实桌面的隔离 PATH。
CLEAN_BIN="${WORK_DIR}/clean-bin"
mkdir -p "$CLEAN_BIN"
for tool in bash sh uname mkdir chmod install rm rmdir tr od awk cat cp cmp dirname basename mktemp head printf env sed grep ls tar; do
  if p="$(command -v "$tool" 2>/dev/null || true)" && [ -n "$p" ]; then
    ln -sf "$p" "${CLEAN_BIN}/${tool}"
  fi
done

host_arch="$(uname -m)"
case "$host_arch" in
  x86_64|amd64)
    PKG_ARCH="amd64"
    HOST_ELF_BYTES='\177ELF\002\001\001\000\000\000\000\000\000\000\000\000\002\000\076\000'
    WRONG_ARCH_BYTES='\177ELF\002\001\001\000\000\000\000\000\000\000\000\000\002\000\267\000'
    ;;
  aarch64|arm64)
    PKG_ARCH="arm64"
    HOST_ELF_BYTES='\177ELF\002\001\001\000\000\000\000\000\000\000\000\000\002\000\267\000'
    WRONG_ARCH_BYTES='\177ELF\002\001\001\000\000\000\000\000\000\000\000\000\002\000\076\000'
    ;;
  *)
    echo "跳过未知宿主架构: $host_arch" >&2
    exit 0
    ;;
esac

# 1. 验证 package.sh 生成符合架构的 tar.gz 归档
TAR_OUT="${WORK_DIR}/labex-agent-desktop-linux-${PKG_ARCH}.tar.gz"
bash "${SCRIPT_DIR}/package.sh" "$PKG_ARCH" "$DAEMON_BIN" "$TAR_OUT" "v0.0.0-test"
tar_listing="$(tar -tzf "$TAR_OUT")"
for required in \
  "labex-agent-desktop-linux-${PKG_ARCH}/labex-daemon" \
  "labex-agent-desktop-linux-${PKG_ARCH}/install.sh" \
  "labex-agent-desktop-linux-${PKG_ARCH}/labex-agent.desktop.in" \
  "labex-agent-desktop-linux-${PKG_ARCH}/VERSION"; do
  printf '%s\n' "$tar_listing" | grep -Fx "$required" >/dev/null || {
    echo "FAIL: 归档缺少 $required" >&2
    exit 1
  }
done

UNPACK_DIR="${WORK_DIR}/unpack"
mkdir -p "$UNPACK_DIR"
tar -C "$UNPACK_DIR" -xzf "$TAR_OUT"
PKG_ROOT="${UNPACK_DIR}/labex-agent-desktop-linux-${PKG_ARCH}"

# 2. 缺少图形会话（DISPLAY/WAYLAND_DISPLAY 均为空）必须拒绝且不生成死入口
HOME_NO_DISPLAY="${WORK_DIR}/home-no-display"
mkdir -p "$HOME_NO_DISPLAY"
set +e
no_disp_out="$(env -i HOME="$HOME_NO_DISPLAY" PATH="$CLEAN_BIN" bash "${PKG_ROOT}/install.sh" 2>&1)"
no_disp_rc=$?
set -e
if [ "$no_disp_rc" -eq 0 ]; then
  echo "FAIL: 缺少 DISPLAY/WAYLAND_DISPLAY 时 install.sh 必须失败" >&2
  exit 1
fi
printf '%s\n' "$no_disp_out" | grep -q "DISPLAY" || {
  echo "FAIL: 缺少图形会话输出未提及 DISPLAY: $no_disp_out" >&2
  exit 1
}
if [ -e "${HOME_NO_DISPLAY}/.local/share/applications/labex-agent.desktop" ] || [ -e "${HOME_NO_DISPLAY}/.local/share/labex-agent" ]; then
  echo "FAIL: 缺少图形会话时不得遗留 .desktop 或应用目录" >&2
  exit 1
fi

# 3. 缺少 Chrome/Chromium 时必须提示发行版安装步骤与重试命令，不留死入口
HOME_NO_BROWSER="${WORK_DIR}/home-no-browser"
mkdir -p "$HOME_NO_BROWSER"
set +e
no_browser_out="$(env -i HOME="$HOME_NO_BROWSER" DISPLAY=":99" PATH="$CLEAN_BIN" bash "${PKG_ROOT}/install.sh" 2>&1)"
no_browser_rc=$?
set -e
if [ "$no_browser_rc" -eq 0 ]; then
  echo "FAIL: 无浏览器时 install.sh 必须失败" >&2
  exit 1
fi
for want in "apt" "dnf" "./install.sh" "chromium"; do
  printf '%s\n' "$no_browser_out" | grep -q "$want" || {
    echo "FAIL: 无浏览器提示缺少 $want: $no_browser_out" >&2
    exit 1
  }
done
if [ -e "${HOME_NO_BROWSER}/.local/share/applications/labex-agent.desktop" ] || [ -e "${HOME_NO_BROWSER}/.local/share/labex-agent" ]; then
  echo "FAIL: 无浏览器时不得创建死桌面入口" >&2
  exit 1
fi

# 4. ELF 浏览器缺少共享库时必须拒绝安装并列出缺库名
BROWSER_PATH_BAD_LIB="${WORK_DIR}/browser-bad-lib"
mkdir -p "$BROWSER_PATH_BAD_LIB"
printf '\177ELF\002\001\001\000\000\000\000\000\000\000\000\000\002\000\076\000' > "${BROWSER_PATH_BAD_LIB}/chromium"
chmod +x "${BROWSER_PATH_BAD_LIB}/chromium"
cat > "${BROWSER_PATH_BAD_LIB}/ldd" <<'EOF'
#!/usr/bin/env bash
echo -e "\tlibnss3.so => not found"
EOF
chmod +x "${BROWSER_PATH_BAD_LIB}/ldd"
set +e
bad_lib_out="$(env -i HOME="$HOME_NO_BROWSER" DISPLAY=":99" PATH="${BROWSER_PATH_BAD_LIB}:${CLEAN_BIN}" bash "${PKG_ROOT}/install.sh" 2>&1)"
bad_lib_rc=$?
set -e
if [ "$bad_lib_rc" -eq 0 ]; then
  echo "FAIL: ELF 浏览器缺库时 install.sh 必须失败" >&2
  exit 1
fi
printf '%s\n' "$bad_lib_out" | grep -q "libnss3.so" || {
  echo "FAIL: 缺库错误未指出 libnss3.so: $bad_lib_out" >&2
  exit 1
}

# 5. 错误 ELF 架构必须被拒绝
WRONG_BIN="${WORK_DIR}/wrong-arch-daemon"
printf '%b' "$WRONG_ARCH_BYTES" > "$WRONG_BIN"
chmod +x "$WRONG_BIN"
BROWSER_PATH_OK="${WORK_DIR}/browser-ok"
mkdir -p "$BROWSER_PATH_OK"
printf '#!/bin/sh\nexit 0\n' > "${BROWSER_PATH_OK}/google-chrome"
chmod +x "${BROWSER_PATH_OK}/google-chrome"
set +e
wrong_arch_out="$(env -i HOME="$HOME_NO_BROWSER" DISPLAY=":99" PATH="${BROWSER_PATH_OK}:${CLEAN_BIN}" bash "${PKG_ROOT}/install.sh" --binary "$WRONG_BIN" 2>&1)"
wrong_arch_rc=$?
set -e
if [ "$wrong_arch_rc" -eq 0 ]; then
  echo "FAIL: 错误架构 ELF 二进制必须被拒绝" >&2
  exit 1
fi
printf '%s\n' "$wrong_arch_out" | grep -q "架构" || {
  echo "FAIL: 架构 mismatch 未报出明确提示: $wrong_arch_out" >&2
  exit 1
}

# 6. 正常用户级安装、安装目录重跑自升级与卸载保留真实 journal 测试（使用带空格 HOME 路径额外验证 Exec 引号）
HOME_OK="${WORK_DIR}/User Home"
XDG_DATA="${HOME_OK}/.local/share"
XDG_CONFIG="${HOME_OK}/.config"
mkdir -p "${HOME_OK}/Desktop" "${XDG_CONFIG}/labex-agent/journal" "${XDG_DATA}/keyrings" "${HOME_OK}/work/proj"
printf '{"bindings":[]}\n' > "${XDG_CONFIG}/labex-agent/config.json"
printf '{"version":1,"cursor":12}\n' > "${XDG_CONFIG}/labex-agent/journal/42.jsonl"
printf 'keep-secret\n' > "${XDG_DATA}/keyrings/default.keyring"
printf 'keep-code\n' > "${HOME_OK}/work/proj/main.txt"

env -i HOME="$HOME_OK" XDG_DATA_HOME="$XDG_DATA" XDG_CONFIG_HOME="$XDG_CONFIG" \
  WAYLAND_DISPLAY="wayland-0" PATH="${BROWSER_PATH_OK}:${CLEAN_BIN}" \
  bash "${PKG_ROOT}/install.sh"

INSTALLED_BIN="${XDG_DATA}/labex-agent/bin/labex-daemon"
INSTALLED_SCRIPT="${XDG_DATA}/labex-agent/install.sh"
MENU_DESKTOP="${XDG_DATA}/applications/labex-agent.desktop"
DESKTOP_LINK="${HOME_OK}/Desktop/labex-agent.desktop"
test -x "$INSTALLED_BIN"
test -x "$INSTALLED_SCRIPT"
test -f "$MENU_DESKTOP"
test -x "$DESKTOP_LINK"
grep -Fx "Exec=\"${INSTALLED_BIN}\" desktop" "$MENU_DESKTOP" >/dev/null
grep -Fx "Terminal=false" "$MENU_DESKTOP" >/dev/null

# 6b. 从已安装目录重跑 install.sh（无 --binary 时应找到 $APP_DIR/bin/labex-daemon 并给出升级提示；带 --binary 时应原地替换升级）
self_rerun_out="$(cd "${XDG_DATA}/labex-agent" && env -i HOME="$HOME_OK" XDG_DATA_HOME="$XDG_DATA" XDG_CONFIG_HOME="$XDG_CONFIG" \
  WAYLAND_DISPLAY="wayland-0" PATH="${BROWSER_PATH_OK}:${CLEAN_BIN}" \
  bash ./install.sh 2>&1)"
printf '%s\n' "$self_rerun_out" | grep -q -- "--binary" || {
  echo "FAIL: 从安装目录无参数重跑未提示 --binary 升级方法: $self_rerun_out" >&2
  exit 1
}
cmp -s "$DAEMON_BIN" "$INSTALLED_BIN"

printf '%b' "$HOST_ELF_BYTES" > "$INSTALLED_BIN"
chmod +x "$INSTALLED_BIN"
if cmp -s "$DAEMON_BIN" "$INSTALLED_BIN"; then
  echo "FAIL: 测试前置占位旧二进制不能与新二进制相同" >&2
  exit 1
fi
(cd "${XDG_DATA}/labex-agent" && env -i HOME="$HOME_OK" XDG_DATA_HOME="$XDG_DATA" XDG_CONFIG_HOME="$XDG_CONFIG" \
  WAYLAND_DISPLAY="wayland-0" PATH="${BROWSER_PATH_OK}:${CLEAN_BIN}" \
  bash ./install.sh --binary "$DAEMON_BIN")
cmp -s "$DAEMON_BIN" "$INSTALLED_BIN"

# 7. 卸载仅删除应用文件与快捷方式，保留配置、$XDG_CONFIG_HOME/labex-agent/journal、keyring 与工作区
uninstall_out="$(env -i HOME="$HOME_OK" XDG_DATA_HOME="$XDG_DATA" XDG_CONFIG_HOME="$XDG_CONFIG" \
  PATH="${CLEAN_BIN}" bash "${XDG_DATA}/labex-agent/uninstall.sh" 2>&1)"
if printf '%s\n' "$uninstall_out" | grep -q '\.local/state/labex-agent'; then
  echo "FAIL: 卸载输出不应仍包含错误路径 .local/state/labex-agent: $uninstall_out" >&2
  exit 1
fi
printf '%s\n' "$uninstall_out" | grep -q '\.config/labex-agent' || {
  echo "FAIL: 卸载输出应说明保留 ~/.config/labex-agent: $uninstall_out" >&2
  exit 1
}

test ! -e "$INSTALLED_BIN"
test ! -e "$MENU_DESKTOP"
test ! -e "$DESKTOP_LINK"
test ! -e "${XDG_DATA}/labex-agent"
test -f "${XDG_CONFIG}/labex-agent/config.json"
test -f "${XDG_CONFIG}/labex-agent/journal/42.jsonl"
test -f "${XDG_DATA}/keyrings/default.keyring"
test -f "${HOME_OK}/work/proj/main.txt"

# 8. 无 Desktop 目录时不创建无效桌面文件夹，仅写入应用菜单
HOME_NO_DESK="${WORK_DIR}/home-no-desktop"
mkdir -p "$HOME_NO_DESK"
env -i HOME="$HOME_NO_DESK" DISPLAY=":0" PATH="${BROWSER_PATH_OK}:${CLEAN_BIN}" \
  bash "${PKG_ROOT}/install.sh"
test -f "${HOME_NO_DESK}/.local/share/applications/labex-agent.desktop"
test ! -e "${HOME_NO_DESK}/Desktop"

echo "PASS: install_test.sh all scenarios verified (${PKG_ARCH})"
