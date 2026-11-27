package dirlock

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

// BindingRef 是目录规范化与冲突检查的最小绑定视图，避免 dirlock 反向依赖 sync/device 包。
type BindingRef struct {
	ProjectID int
	LocalPath string
}

// Canonicalize 把目录路径规范成统一绝对路径，用于目录锁键与重绑检测（FR-T-08）。
//
// Windows 下 D:\a、d:\A\ 与 D:\a\.\ 必须落到同一个规范路径；若路径前缀已存在，
// 解析符号链接后再归一化，避免通过 junction/symlink 指向同一目录却绕过冲突检查。
func Canonicalize(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("本地目录路径不能为空")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", fmt.Errorf("解析目录绝对路径 %q 失败：%w", raw, err)
	}
	resolved := resolveExistingSymlinks(filepath.Clean(abs))
	cleaned := filepath.Clean(resolved)
	if runtime.GOOS == "windows" {
		cleaned = strings.ToLower(filepath.FromSlash(cleaned))
	}
	return cleaned, nil
}

// LockFileName 按 {device_id, canonicalPath} 唯一确定锁文件名。
func LockFileName(deviceID, canonicalPath string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(deviceID) + "\x00" + canonicalPath))
	return hex.EncodeToString(sum[:])[:32] + ".lock"
}

// DetectDuplicates 检查是否存在两条指向同一真实目录的不同 workspace 绑定（FR-T-08 进程内检查）。
func DetectDuplicates(bindings []BindingRef) error {
	if len(bindings) <= 1 {
		return nil
	}
	sorted := make([]BindingRef, len(bindings))
	copy(sorted, bindings)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ProjectID < sorted[j].ProjectID
	})

	seen := make(map[string]BindingRef, len(sorted))
	for _, binding := range sorted {
		canonical, err := Canonicalize(binding.LocalPath)
		if err != nil {
			return fmt.Errorf("project %d 目录配置不合法：%w", binding.ProjectID, err)
		}
		if existing, duplicate := seen[canonical]; duplicate {
			return fmt.Errorf(
				"目录冲突：project %d（%s）与 project %d（%s）指向同一本地目录（规范路径 %s），禁止同时绑定同一目录",
				existing.ProjectID, existing.LocalPath, binding.ProjectID, binding.LocalPath, canonical,
			)
		}
		seen[canonical] = binding
	}
	return nil
}

func resolveExistingSymlinks(target string) string {
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		return resolved
	}
	var tail []string
	cur := target
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return target
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			parts := []string{resolved}
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
	}
}
