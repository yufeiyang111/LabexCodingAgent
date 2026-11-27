package applier

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsafePath 表示相对路径不满足写入前提。
var ErrUnsafePath = errors.New("unsafe relative path")

// windowsReservedNames 是 Windows 保留设备名。
//
// 这些名字在 Windows 上不能作为文件名使用：`CON`、`PRN`、`AUX`、`NUL`、
// `COM1..9`、`LPT1..9`（大小写无关，且带扩展名同样被拒绝，如 `NUL.txt`）。
// 它们不是"罕见输入"——用户从 Linux 仓库同步过来的文件里确实可能出现，
// 而写入失败会表现为一个无法解释的 IO 错误，所以必须在路径校验阶段拒绝。
var windowsReservedNames = func() map[string]struct{} {
	names := map[string]struct{}{
		"con": {}, "prn": {}, "aux": {}, "nul": {},
	}
	for i := 1; i <= 9; i++ {
		names[fmt.Sprintf("com%d", i)] = struct{}{}
		names[fmt.Sprintf("lpt%d", i)] = struct{}{}
	}
	return names
}()

// sensitiveSegments 是默认拒绝写入的敏感目录段（FR-W-06 规则 4）。
//
// 判据是「路径段」而不是「绝对路径」：无论用户把 workspace 绑到哪里，
// `.ssh`、`.aws` 这类目录都不该被云端内容覆盖。
var sensitiveSegments = map[string]struct{}{
	".ssh":    {},
	".aws":    {},
	".gnupg":  {},
	".config": {},
	".kube":   {},
}

// SafeRelPath 把外部传入的相对路径规整成可安全拼接到根目录下的形式。
//
// 覆盖 FR-W-06 的规则 1、2、5：拒绝绝对路径/盘符/UNC、拒绝 `..` 段、
// 拒绝 NTFS 备用数据流与保留设备名。规则 3（symlink 逃逸）需要真实文件系统，
// 由 ResolveTarget 完成。
//
// 返回的是 filepath.Clean 之后的结果，调用方不得再用原始字符串拼接路径。
func SafeRelPath(relPath string) (string, error) {
	if relPath == "" {
		return "", fmt.Errorf("%w: empty", ErrUnsafePath)
	}
	// UNC：\\server\share 与 \\?\ 长路径前缀都会被 filepath.IsAbs 漏掉。
	if strings.HasPrefix(relPath, `\\`) || strings.HasPrefix(relPath, "//") {
		return "", fmt.Errorf("%w: UNC prefix in %q", ErrUnsafePath, relPath)
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, `\`) {
		return "", fmt.Errorf("%w: absolute %q", ErrUnsafePath, relPath)
	}
	// 盘符（C:foo）与 NTFS 备用数据流（file.txt:stream）共用冒号，一律拒绝。
	if strings.ContainsRune(relPath, ':') {
		return "", fmt.Errorf("%w: colon in %q", ErrUnsafePath, relPath)
	}

	clean := filepath.Clean(relPath)
	if clean == "." || clean == string(filepath.Separator) {
		return "", fmt.Errorf("%w: resolves to root %q", ErrUnsafePath, relPath)
	}

	segments := strings.Split(clean, string(filepath.Separator))
	for _, segment := range segments {
		if segment == ".." {
			return "", fmt.Errorf("%w: parent segment in %q", ErrUnsafePath, relPath)
		}
		if isSensitiveSegment(segment) {
			return "", fmt.Errorf("%w: sensitive segment %q", ErrUnsafePath, segment)
		}
		if err := checkReservedName(segment); err != nil {
			return "", err
		}
	}
	return clean, nil
}

// isSensitiveSegment 判断路径段是否落在 deny-list 内。
// 匹配的是完整段名，不做子串匹配——否则 `my.ssh-notes` 这类正常目录会被误拒。
func isSensitiveSegment(segment string) bool {
	_, hit := sensitiveSegments[strings.ToLower(segment)]
	return hit
}

// checkReservedName 拒绝 Windows 保留设备名。
// 带扩展名的形式（`NUL.txt`）在 Windows 上同样指向设备，所以比较的是去掉扩展名的主名。
func checkReservedName(segment string) error {
	base := segment
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	// Windows 会忽略设备名末尾的空格，`NUL ` 与 `NUL` 等价。
	base = strings.TrimRight(base, " ")
	if _, hit := windowsReservedNames[strings.ToLower(base)]; hit {
		return fmt.Errorf("%w: reserved device name %q", ErrUnsafePath, segment)
	}
	return nil
}

// ErrSymlinkRejected 表示目标路径经过符号链接（FR-W-07）。
var ErrSymlinkRejected = errors.New("symlink rejected")

// ResolveTarget 校验 relPath 并返回它在 root 下的最终绝对路径。
//
// 覆盖 FR-W-06 规则 3 与 FR-W-07：解析符号链接后必须仍落在 root 内，
// 且路径中不得出现符号链接（默认拒绝跟随，不跟随就无法逃逸）。
//
// 为什么不跟随：跟随会把写入引到绑定目录之外，与「只能写用户绑定目录」直接冲突。
// 拒绝的代价是用户不能用 symlink 组织 workspace，这远小于写穿目录的风险。
func ResolveTarget(root, relPath string) (string, error) {
	clean, err := SafeRelPath(relPath)
	if err != nil {
		return "", err
	}
	target := filepath.Join(root, clean)

	// 逐段检查已存在的部分是否含符号链接。
	// 不存在的尾部（待创建的新文件）无法是 symlink，不需要检查。
	if err := rejectSymlinkSegments(root, clean); err != nil {
		return "", err
	}

	// 再用 EvalSymlinks 复核一次父目录：逐段检查只能发现已存在段，
	// 若某段在检查与创建之间变成 symlink（或大小写不敏感文件系统上有别名），
	// 这里会兜住。父目录不存在时跳过（MkdirAll 会创建它）。
	parent := filepath.Dir(target)
	if resolved, err := filepath.EvalSymlinks(parent); err == nil {
		if !withinRoot(root, resolved) {
			return "", fmt.Errorf("%w: %q resolves outside root", ErrSymlinkRejected, relPath)
		}
	}
	return target, nil
}

// rejectSymlinkSegments 逐段检查 clean 路径中已存在的部分。
func rejectSymlinkSegments(root, clean string) error {
	segments := strings.Split(clean, string(filepath.Separator))
	current := root
	for _, segment := range segments {
		current = filepath.Join(current, segment)
		info, err := os.Lstat(current)
		if err != nil {
			// 不存在：后面的段都不可能已存在，停止检查。
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %q contains symlink segment %q", ErrSymlinkRejected, clean, segment)
		}
	}
	return nil
}

// withinRoot 判断 resolved 是否在 root 之内（含 root 自身）。
// 两者都先 EvalSymlinks 再比较，避免用未解析的 root 去比对已解析的路径。
func withinRoot(root, resolved string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}
	absResolved, err := filepath.Abs(resolved)
	if err != nil {
		return false
	}
	// Windows 路径大小写不敏感，比较前统一小写；用分隔符边界判断避免
	// `C:\work-evil` 被当成 `C:\work` 的子目录。
	rel, err := filepath.Rel(absRoot, absResolved)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}
