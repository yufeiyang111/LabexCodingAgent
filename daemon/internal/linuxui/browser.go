package linuxui

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	ErrCodeBrowserMissing       = "browser_missing"
	ErrCodeNoGraphicalSession   = "no_graphical_session"
	ErrCodeSharedLibraryMissing = "shared_library_missing"
	ErrCodeRootUnsupported      = "root_unsupported"
	ErrCodeBrowserLaunchFailed  = "browser_launch_failed"
	ErrCodeDevToolsTimeout      = "devtools_timeout"
)

const lddCheckTimeout = 2 * time.Second

// SupportedBrowserNames 定义按优先级从 PATH 查找的系统浏览器名，不下载或捆绑浏览器。
var SupportedBrowserNames = []string{
	"google-chrome",
	"google-chrome-stable",
	"chromium",
	"chromium-browser",
}

// PreflightError 表示 Linux UI 启动前检查或浏览器冷启动阶段的结构化可诊断错误。
type PreflightError struct {
	Code    string
	Message string
	Cause   error
}

func (e *PreflightError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

func (e *PreflightError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// BrowserCandidate 表示已发现并校验通过的系统 Chrome/Chromium 入口。
type BrowserCandidate struct {
	Name string
	Path string
}

// InspectEnvironment 依次校验图形会话、PATH 系统浏览器与直连 ELF 共享库依赖。
func InspectEnvironment() (BrowserCandidate, error) {
	if err := CheckGraphicalSession(os.Getenv); err != nil {
		return BrowserCandidate{}, err
	}
	cand, err := DiscoverBrowser(exec.LookPath, os.Getenv)
	if err != nil {
		return BrowserCandidate{}, err
	}
	if err := CheckSharedLibraries(cand.Path, isELFFile, runSystemLdd); err != nil {
		return BrowserCandidate{}, err
	}
	return cand, nil
}

// CheckGraphicalSession 要求存在 X11 (DISPLAY) 或 Wayland (WAYLAND_DISPLAY) 图形会话。
func CheckGraphicalSession(getenv func(string) string) error {
	if getenv == nil {
		getenv = os.Getenv
	}
	if strings.TrimSpace(getenv("DISPLAY")) == "" && strings.TrimSpace(getenv("WAYLAND_DISPLAY")) == "" {
		return &PreflightError{
			Code:    ErrCodeNoGraphicalSession,
			Message: "未检测到 Linux 图形会话（DISPLAY 与 WAYLAND_DISPLAY 均为空），无法打开桌面窗口；请确认已登录 X11/Wayland 桌面后重试 labex-daemon desktop",
		}
	}
	return nil
}

// DiscoverBrowser 仅从 LABEX_LINUX_BROWSER 显式覆盖或系统 PATH 发现 Chrome/Chromium，绝不调用包管理器。
func DiscoverBrowser(lookPath func(string) (string, error), getenv func(string) string) (BrowserCandidate, error) {
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if override := strings.TrimSpace(getenv("LABEX_LINUX_BROWSER")); override != "" {
		if strings.ContainsAny(override, "\r\n\x00") {
			return BrowserCandidate{}, &PreflightError{
				Code:    ErrCodeBrowserMissing,
				Message: "LABEX_LINUX_BROWSER 包含非法控制字符",
			}
		}
		if resolved, ok := resolveExplicitBrowser(override, lookPath); ok {
			return BrowserCandidate{Name: filepath.Base(resolved), Path: resolved}, nil
		}
		return BrowserCandidate{}, &PreflightError{
			Code:    ErrCodeBrowserMissing,
			Message: fmt.Sprintf("指定的系统浏览器 %q 不存在或不可执行；%s", override, BrowserInstallHint()),
		}
	}
	for _, name := range SupportedBrowserNames {
		resolved, err := lookPath(name)
		if err == nil && strings.TrimSpace(resolved) != "" {
			return BrowserCandidate{Name: name, Path: resolved}, nil
		}
	}
	return BrowserCandidate{}, &PreflightError{
		Code:    ErrCodeBrowserMissing,
		Message: fmt.Sprintf("未在 PATH 中检测到受支持的 Chrome/Chromium（%s）；%s", strings.Join(SupportedBrowserNames, ", "), BrowserInstallHint()),
	}
}

func resolveExplicitBrowser(candidate string, lookPath func(string) (string, error)) (string, bool) {
	if strings.ContainsRune(candidate, '/') || strings.ContainsRune(candidate, os.PathSeparator) || filepath.IsAbs(candidate) {
		info, err := os.Stat(candidate)
		return candidate, err == nil && !info.IsDir()
	}
	resolved, err := lookPath(candidate)
	if err != nil || strings.TrimSpace(resolved) == "" {
		return "", false
	}
	return resolved, true
}

// BrowserInstallHint 返回常见发行版手动安装浏览器与重试指令（绝不自动运行包管理器）。
func BrowserInstallHint() string {
	return "请先按发行版安装系统浏览器（Ubuntu/Debian: sudo apt update && sudo apt install -y chromium 或安装官方 Google Chrome；Fedora: sudo dnf install -y chromium；Arch: sudo pacman -S chromium），完成后执行 `labex-daemon desktop` 重试"
}

// CheckSharedLibraries 对直接 ELF 浏览器二进制预检缺失动态库；shell wrapper 脚本会交由实际冷启动错误识别。
func CheckSharedLibraries(exePath string, isELF func(string) bool, runLdd func(string) ([]byte, error)) error {
	if isELF == nil {
		isELF = isELFFile
	}
	if runLdd == nil {
		runLdd = runSystemLdd
	}
	if !isELF(exePath) {
		return nil
	}
	out, err := runLdd(exePath)
	missing := ParseLddMissingLibs(string(out))
	if len(missing) > 0 {
		return &PreflightError{
			Code:    ErrCodeSharedLibraryMissing,
			Message: fmt.Sprintf("系统浏览器 %s 缺少共享运行库（%s）；请补齐浏览器依赖后重试 labex-daemon desktop", exePath, strings.Join(missing, ", ")),
			Cause:   err,
		}
	}
	return nil
}

// ParseLddMissingLibs 提取 ldd 输出中标记为 `=> not found` 的动态库名称。
func ParseLddMissingLibs(output string) []string {
	var missing []string
	seen := make(map[string]struct{})
	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if !strings.Contains(line, "not found") {
			continue
		}
		lib := strings.TrimSpace(strings.SplitN(line, "=>", 2)[0])
		if lib == "" {
			continue
		}
		if _, dup := seen[lib]; dup {
			continue
		}
		seen[lib] = struct{}{}
		missing = append(missing, lib)
	}
	return missing
}

func isELFFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return false
	}
	return magic == [4]byte{0x7f, 'E', 'L', 'F'}
}

func runSystemLdd(exePath string) ([]byte, error) {
	lddPath, err := exec.LookPath("ldd")
	if err != nil {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), lddCheckTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, lddPath, exePath)
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	return cmd.CombinedOutput()
}

// ClassifyLaunchFailure 将浏览器在 DevTools 就绪前退出的 stderr 映射为可诊断的 PreflightError。
func ClassifyLaunchFailure(waitErr error, stderrText string) *PreflightError {
	clean := compactStderr(stderrText)
	lower := strings.ToLower(clean)

	switch {
	case strings.Contains(lower, "error while loading shared libraries"),
		strings.Contains(lower, "cannot open shared object file"):
		return &PreflightError{
			Code:    ErrCodeSharedLibraryMissing,
			Message: fmt.Sprintf("启动系统浏览器缺少共享运行库：%s；请重新安装系统浏览器依赖后重试 labex-daemon desktop", clean),
			Cause:   waitErr,
		}
	case strings.Contains(lower, "missing x server"),
		strings.Contains(lower, "cannot open display"),
		strings.Contains(lower, "failed to open wayland display"),
		strings.Contains(lower, "the platform failed to initialize"):
		return &PreflightError{
			Code:    ErrCodeNoGraphicalSession,
			Message: fmt.Sprintf("图形会话不可用导致浏览器启动失败（%s）；请确认 DISPLAY/WAYLAND_DISPLAY 有效后重试", clean),
			Cause:   waitErr,
		}
	case strings.Contains(lower, "running as root without --no-sandbox"):
		return &PreflightError{
			Code:    ErrCodeRootUnsupported,
			Message: "Chrome/Chromium 禁止以 root 身份启动桌面窗口（产品出于安全不启用 --no-sandbox）；请使用普通桌面用户执行 labex-daemon desktop",
			Cause:   waitErr,
		}
	default:
		detail := clean
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		if detail == "" {
			detail = "浏览器提前退出"
		}
		return &PreflightError{
			Code:    ErrCodeBrowserLaunchFailed,
			Message: fmt.Sprintf("启动系统 Chrome/Chromium 窗口失败：%s", detail),
			Cause:   waitErr,
		}
	}
}

// BuildBrowserArgs 构造不经 shell、隔离 profile、仅开 loopback 调试口的浏览器启动参数（绝无 --no-sandbox 或 token）。
func BuildBrowserArgs(profileDir string) []string {
	return []string{
		"--app=about:blank",
		"--user-data-dir=" + profileDir,
		"--remote-debugging-port=0",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-extensions",
		"--disable-default-apps",
		"--disable-sync",
		"--new-window",
		"--class=LabexAgent",
	}
}

func compactStderr(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var kept []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line != "" {
			kept = append(kept, line)
		}
	}
	joined := strings.Join(kept, " | ")
	if len(joined) > 512 {
		joined = strings.ToValidUTF8(joined[:512], "") + "…"
	}
	return joined
}
