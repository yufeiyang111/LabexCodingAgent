#!/usr/bin/env bash
set -euo pipefail

# LabexAgent Linux 用户级安装与卸载脚本（G7）。
# 仅写入用户主目录（默认 ~/.local/share/labex-agent 与 ~/.local/share/applications），
# 不写 /usr、/opt 或 system-wide systemd 服务，不下载浏览器也不自动调用包管理器。

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

MODE="install"
DRY_RUN=0
CUSTOM_BINARY=""

usage() {
  cat <<'EOF'
用法:
  ./install.sh                  检查系统环境并将 LabexAgent 安装到当前用户目录
  ./install.sh --check          仅检查 OS/架构、图形会话、系统浏览器与共享库，不写入文件
  ./install.sh --binary <路径>  指定待安装的 labex-daemon 可执行文件路径
  ./install.sh --uninstall      仅移除应用二进制与桌面快捷方式，保留配置、凭据、journal 与工作区
  ./install.sh --help           显示此帮助信息
EOF
}

while [ "$#" -gt 0 ]; do
  case "$1" in
    --uninstall)
      MODE="uninstall"
      shift
      ;;
    --check|--dry-run)
      DRY_RUN=1
      shift
      ;;
    --binary)
      if [ "$#" -lt 2 ]; then
        echo "错误: --binary 需要提供路径参数。" >&2
        exit 2
      fi
      CUSTOM_BINARY="$2"
      shift 2
      ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "错误: 未知参数: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

if [ -z "${HOME:-}" ]; then
  echo "错误: HOME 未设置，拒绝安装以免写入非用户目录。" >&2
  exit 1
fi

DATA_HOME="${XDG_DATA_HOME:-${HOME}/.local/share}"
case "$DATA_HOME" in
  /usr|/usr/*|/opt|/opt/*|/etc|/etc/*)
    echo "错误: 目标数据目录 $DATA_HOME 位于系统目录，本安装器仅支持用户级路径。" >&2
    exit 1
    ;;
esac

APP_DIR="${DATA_HOME}/labex-agent"
BIN_DIR="${APP_DIR}/bin"
BIN_TARGET="${BIN_DIR}/labex-daemon"
APPS_DIR="${DATA_HOME}/applications"
MENU_DESKTOP="${APPS_DIR}/labex-agent.desktop"
ICON_DIR="${DATA_HOME}/icons/hicolor/scalable/apps"
ICON_TARGET="${ICON_DIR}/labex-agent.svg"

detect_writable_desktop_dir() {
  local desktop_dir=""
  if [ -n "${XDG_DESKTOP_DIR:-}" ]; then
    desktop_dir="$XDG_DESKTOP_DIR"
  elif command -v xdg-user-dir >/dev/null 2>&1; then
    desktop_dir="$(xdg-user-dir DESKTOP 2>/dev/null || true)"
  else
    desktop_dir="${HOME}/Desktop"
  fi
  if [ -n "$desktop_dir" ] && [ "$desktop_dir" != "$HOME" ] && [ -d "$desktop_dir" ] && [ -w "$desktop_dir" ]; then
    printf '%s\n' "$desktop_dir"
  fi
}

do_uninstall() {
  local desktop_dir=""
  desktop_dir="$(detect_writable_desktop_dir || true)"

  rm -f "$BIN_TARGET" \
    "${APP_DIR}/install.sh" \
    "${APP_DIR}/uninstall.sh" \
    "${APP_DIR}/labex-agent.desktop.in" \
    "${APP_DIR}/labex-agent.svg" \
    "${APP_DIR}/VERSION" \
    "${APP_DIR}/README.md" \
    "$MENU_DESKTOP" \
    "$ICON_TARGET"

  if [ -n "$desktop_dir" ]; then
    rm -f "${desktop_dir}/labex-agent.desktop"
  fi

  rmdir "$BIN_DIR" 2>/dev/null || true
  rmdir "$APP_DIR" 2>/dev/null || true

  if command -v update-desktop-database >/dev/null 2>&1; then
    update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
  fi

  echo "已卸载 LabexAgent 应用文件与快捷方式。"
  echo "已保留用户数据：配置、同步状态与 journal（~/.config/labex-agent 或 \$XDG_CONFIG_HOME/labex-agent，含 journal/）、系统凭据与项目工作区均未删除。"
}

if [ "$MODE" = "uninstall" ]; then
  do_uninstall
  exit 0
fi

# 1. OS 与架构校验
os_name="$(uname -s)"
if [ "$os_name" != "Linux" ]; then
  echo "错误: 本安装脚本仅支持 Linux（当前系统: $os_name）。" >&2
  exit 1
fi

raw_arch="$(uname -m)"
case "$raw_arch" in
  x86_64|amd64)
    TARGET_ARCH="amd64"
    WANT_ELF_MACHINE="3e00"
    ;;
  aarch64|arm64)
    TARGET_ARCH="arm64"
    WANT_ELF_MACHINE="b700"
    ;;
  *)
    echo "错误: 不支持的 CPU 架构: $raw_arch（仅支持 Linux amd64/x86_64 与 arm64/aarch64）。" >&2
    exit 1
    ;;
esac

# 2. 图形会话校验（缺失时不留死入口）
if [ -z "${DISPLAY:-}" ] && [ -z "${WAYLAND_DISPLAY:-}" ]; then
  echo "错误: 未检测到 Linux 图形桌面会话（DISPLAY 与 WAYLAND_DISPLAY 均为空）。" >&2
  echo "说明: 桌面窗口入口依赖图形会话；为避免创建无法打开的菜单项，本次未写入任何文件。" >&2
  echo "建议: 请登录 X11 或 Wayland 桌面环境后重新运行 ./install.sh；纯无头同步可直接运行 labex-daemon run 或 desktop-service。" >&2
  exit 1
fi

# 3. 检查已安装系统 Chrome/Chromium（绝不自动运行包管理器或下载浏览器）
find_system_browser() {
  if [ -n "${LABEX_LINUX_BROWSER:-}" ]; then
    if [[ "${LABEX_LINUX_BROWSER}" == */* ]]; then
      if [ -f "${LABEX_LINUX_BROWSER}" ] && [ -x "${LABEX_LINUX_BROWSER}" ]; then
        printf '%s\n' "${LABEX_LINUX_BROWSER}"
        return 0
      fi
    elif command -v "${LABEX_LINUX_BROWSER}" >/dev/null 2>&1; then
      command -v "${LABEX_LINUX_BROWSER}"
      return 0
    fi
    return 1
  fi
  local cand
  for cand in google-chrome google-chrome-stable chromium chromium-browser; do
    if command -v "$cand" >/dev/null 2>&1; then
      command -v "$cand"
      return 0
    fi
  done
  return 1
}

if ! BROWSER_PATH="$(find_system_browser)"; then
  cat >&2 <<'EOF'
错误: 未在 PATH 中检测到受支持的系统浏览器（google-chrome / google-chrome-stable / chromium / chromium-browser）。
说明: LabexAgent 不会下载、捆绑浏览器或静默调用系统包管理器；为避免创建无法使用的桌面快捷方式，本次未写入快捷方式。

请先按您的 Linux 发行版手动安装浏览器：
  - Ubuntu / Debian:
      sudo apt update && sudo apt install -y chromium
      （若发行版提供 chromium-browser 包名，可改为 sudo apt install -y chromium-browser；也可安装 Google Chrome 官方 .deb）
  - Fedora / RHEL:
      sudo dnf install -y chromium
  - Arch Linux:
      sudo pacman -S chromium

安装完成后请重新执行以下命令完成安装：
  ./install.sh
EOF
  exit 1
fi

# 4. 校验系统浏览器直连 ELF 的共享库依赖（shell wrapper 或 snap 由浏览器运行时检查）
if command -v od >/dev/null 2>&1; then
  browser_magic="$(od -An -tx1 -N4 "$BROWSER_PATH" 2>/dev/null | tr -d ' \t\n' || true)"
  if [ "$browser_magic" = "7f454c46" ] && command -v ldd >/dev/null 2>&1; then
    missing_libs="$(LC_ALL=C ldd "$BROWSER_PATH" 2>&1 | awk '/=>[[:space:]]+not found/ { libs = (libs ? libs ", " : "") $1 } END { print libs }' || true)"
    if [ -n "$missing_libs" ]; then
      echo "错误: 系统浏览器 $BROWSER_PATH 缺少共享运行库: $missing_libs" >&2
      echo "请修复或重装系统浏览器依赖包后重新执行 ./install.sh。" >&2
      exit 1
    fi
  fi
fi

# 5. 定位并校验待安装的 labex-daemon 二进制与模板
resolve_binary() {
  if [ -n "$CUSTOM_BINARY" ]; then
    printf '%s\n' "$CUSTOM_BINARY"
    return 0
  fi
  if [ -f "${SCRIPT_DIR}/labex-daemon" ]; then
    printf '%s\n' "${SCRIPT_DIR}/labex-daemon"
    return 0
  fi
  if [ -f "${SCRIPT_DIR}/labex-daemon-linux-${TARGET_ARCH}" ]; then
    printf '%s\n' "${SCRIPT_DIR}/labex-daemon-linux-${TARGET_ARCH}"
    return 0
  fi
  if [ -f "${SCRIPT_DIR}/bin/labex-daemon" ]; then
    printf '%s\n' "${SCRIPT_DIR}/bin/labex-daemon"
    return 0
  fi
  if { [ "$SCRIPT_DIR" = "$APP_DIR" ] || { [ -d "$APP_DIR" ] && [ "$SCRIPT_DIR" -ef "$APP_DIR" ]; }; } && [ -f "$BIN_TARGET" ]; then
    printf '%s\n' "$BIN_TARGET"
    return 0
  fi
  return 1
}

if ! BINARY_SRC="$(resolve_binary)"; then
  echo "错误: 未找到可安装的 labex-daemon（请在解压安装包目录运行 ./install.sh，或通过 --binary <路径> 指定新版二进制；若从已安装目录升级请传入 --binary）。" >&2
  exit 1
fi
if [ ! -f "$BINARY_SRC" ]; then
  echo "错误: 二进制文件不存在: $BINARY_SRC" >&2
  exit 1
fi

if command -v od >/dev/null 2>&1; then
  elf_magic="$(od -An -tx1 -N4 "$BINARY_SRC" 2>/dev/null | tr -d ' \t\n' || true)"
  if [ "$elf_magic" != "7f454c46" ]; then
    echo "错误: $BINARY_SRC 不是有效的 Linux ELF 可执行文件。" >&2
    exit 1
  fi
  elf_class="$(od -An -tx1 -j4 -N1 "$BINARY_SRC" 2>/dev/null | tr -d ' \t\n' || true)"
  elf_machine="$(od -An -tx1 -j18 -N2 "$BINARY_SRC" 2>/dev/null | tr -d ' \t\n' || true)"
  if [ "$elf_class" != "02" ] || [ "$elf_machine" != "$WANT_ELF_MACHINE" ]; then
    echo "错误: $BINARY_SRC 架构与当前主机 linux/$TARGET_ARCH 不匹配（e_machine=$elf_machine, want $WANT_ELF_MACHINE）。" >&2
    exit 1
  fi
fi

TEMPLATE_SRC="${SCRIPT_DIR}/labex-agent.desktop.in"
if [ ! -f "$TEMPLATE_SRC" ]; then
  echo "错误: 缺少桌面快捷方式模板 $TEMPLATE_SRC。" >&2
  exit 1
fi

echo "环境检查通过：linux/$TARGET_ARCH · 浏览器=$BROWSER_PATH"
if [ "$DRY_RUN" = "1" ]; then
  echo "已完成 --check 预检，未写入任何文件。"
  exit 0
fi

# 6. 写入用户目录，绝不触碰系统目录或覆盖用户数据
mkdir -p "$BIN_DIR" "$APPS_DIR"
chmod 700 "$APP_DIR"
REUSED_INSTALLED_BINARY=0
if [ "$BINARY_SRC" = "$BIN_TARGET" ] || { [ -e "$BIN_TARGET" ] && [ "$BINARY_SRC" -ef "$BIN_TARGET" ]; }; then
  REUSED_INSTALLED_BINARY=1
  chmod 0755 "$BIN_TARGET"
else
  install -m 0755 "$BINARY_SRC" "$BIN_TARGET"
fi
if [ ! "$SCRIPT_DIR" -ef "$APP_DIR" ]; then
  install -m 0755 "${SCRIPT_DIR}/install.sh" "${APP_DIR}/install.sh"
  install -m 0644 "$TEMPLATE_SRC" "${APP_DIR}/labex-agent.desktop.in"
  if [ -f "${SCRIPT_DIR}/README.md" ]; then
    install -m 0644 "${SCRIPT_DIR}/README.md" "${APP_DIR}/README.md"
  fi
  if [ -f "${SCRIPT_DIR}/VERSION" ]; then
    install -m 0644 "${SCRIPT_DIR}/VERSION" "${APP_DIR}/VERSION"
  fi
fi

ICON_VALUE="utilities-terminal"
if [ -f "${SCRIPT_DIR}/labex-agent.svg" ]; then
  mkdir -p "$ICON_DIR"
  install -m 0644 "${SCRIPT_DIR}/labex-agent.svg" "$ICON_TARGET"
  if [ ! "$SCRIPT_DIR" -ef "$APP_DIR" ]; then
    install -m 0644 "${SCRIPT_DIR}/labex-agent.svg" "${APP_DIR}/labex-agent.svg"
  fi
  ICON_VALUE="$ICON_TARGET"
fi

cat > "${APP_DIR}/uninstall.sh" <<EOF
#!/usr/bin/env bash
exec "${APP_DIR}/install.sh" --uninstall "\$@"
EOF
chmod 0755 "${APP_DIR}/uninstall.sh"

escaped_exec="${BIN_TARGET//\\/\\\\}"
escaped_exec="${escaped_exec//\"/\\\"}"
EXEC_LINE="\"${escaped_exec}\" desktop"

render_desktop_file() {
  local dest="$1"
  local content
  content="$(<"$TEMPLATE_SRC")"
  content="${content//@EXEC_LINE@/$EXEC_LINE}"
  content="${content//@ICON_VALUE@/$ICON_VALUE}"
  printf '%s\n' "$content" > "$dest"
}

render_desktop_file "$MENU_DESKTOP"
chmod 0644 "$MENU_DESKTOP"

if command -v update-desktop-database >/dev/null 2>&1; then
  update-desktop-database "$APPS_DIR" >/dev/null 2>&1 || true
fi

DESKTOP_SHORTCUT_MSG="未创建桌面快捷方式（XDG Desktop 目录不存在或不可写；应用菜单已可用）"
if desktop_dir="$(detect_writable_desktop_dir || true)" && [ -n "$desktop_dir" ]; then
  desktop_shortcut="${desktop_dir}/labex-agent.desktop"
  render_desktop_file "$desktop_shortcut"
  chmod 0755 "$desktop_shortcut"
  if command -v gio >/dev/null 2>&1; then
    gio set "$desktop_shortcut" metadata::trusted true >/dev/null 2>&1 || true
  fi
  DESKTOP_SHORTCUT_MSG="$desktop_shortcut"
fi

echo ""
echo "LabexAgent 安装完成（用户级安装）："
echo "  程序目录:   $APP_DIR"
echo "  可执行文件: $BIN_TARGET"
echo "  应用菜单项: $MENU_DESKTOP"
echo "  桌面快捷方式: $DESKTOP_SHORTCUT_MSG"
echo "  卸载方式:   ${APP_DIR}/uninstall.sh （或 ./install.sh --uninstall）"
if [ "$REUSED_INSTALLED_BINARY" = "1" ]; then
  echo "提示: 本次沿用已安装的 ${BIN_TARGET} 刷新快捷方式；如需替换为新版二进制，请运行 ${APP_DIR}/install.sh --binary <新版 labex-daemon 路径> 或解压新版归档执行 ./install.sh。"
fi
echo "升级提示：若此前正运行旧版无 runtime 锁的 labex-daemon，请先手动退出旧进程再打开新版本。"
