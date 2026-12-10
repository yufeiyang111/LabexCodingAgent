// Package sync 把云端下发的变更落到本地工作目录。
//
// 本文件只负责单文件原语：原子写入（FR-W-02）、按需建目录（FR-W-04）、
// 删除（FR-I-04）、读取（探针）。冲突判定在 verdict.go，
// 路径安全在 pathsafe.go，批次编排在 applier_batch.go。
package applier

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrFileTooLarge 表示单文件超过 MaxFileBytes。
var ErrFileTooLarge = errors.New("file too large")

// Applier 把内容原子写入绑定根目录下的相对路径。
type Applier struct {
	// Root 是用户绑定的工作目录，所有写入都落在此目录之下。
	Root string
	// MaxFileBytes 单文件上限；0 表示使用 DefaultLimits。
	MaxFileBytes int64
}

func (a *Applier) maxFileBytes() int64 {
	if a.MaxFileBytes > 0 {
		return a.MaxFileBytes
	}
	return DefaultLimits().MaxFileBytes
}

// Write 按 FR-W-02 落盘：同目录临时文件 → fsync → rename 覆盖。
//
// 临时文件必须与目标同目录，否则 rename 可能跨卷而退化成「复制 + 删除」，
// 既失去原子性，也会把 10 MB 项目的写盘成本抬高一个数量级。
func (a *Applier) Write(relPath string, content []byte) error {
	if int64(len(content)) > a.maxFileBytes() {
		return fmt.Errorf("%w: %s is %d bytes, limit %d", ErrFileTooLarge, relPath, len(content), a.maxFileBytes())
	}
	target, err := ResolveTarget(a.Root, relPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", filepath.Dir(relPath), err)
	}

	tmp, err := os.CreateTemp(dir, ".labex-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp for %s: %w", relPath, err)
	}
	tmpName := tmp.Name()
	discard := func() {
		tmp.Close()
		os.Remove(tmpName)
	}

	if _, err := tmp.Write(content); err != nil {
		discard()
		return fmt.Errorf("write temp for %s: %w", relPath, err)
	}
	if err := tmp.Chmod(0o644); err != nil {
		discard()
		return fmt.Errorf("chmod temp for %s: %w", relPath, err)
	}
	if err := tmp.Sync(); err != nil {
		discard()
		return fmt.Errorf("fsync temp for %s: %w", relPath, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("close temp for %s: %w", relPath, err)
	}
	if err := os.Rename(tmpName, target); err != nil {
		os.Remove(tmpName)
		return fmt.Errorf("rename %s: %w", relPath, err)
	}
	return nil
}

// Delete 删除目标文件（FR-I-04）。
//
// 文件已不存在视为成功：删除是幂等操作，重复投递同一 change-set 时
// 第二次删除必须返回成功，否则重试永远失败。
func (a *Applier) Delete(relPath string) error {
	target, err := ResolveTarget(a.Root, relPath)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil {
		if isAbsentTargetError(a.Root, relPath, err) {
			return nil
		}
		return fmt.Errorf("delete %s: %w", relPath, err)
	}
	return nil
}

// Read 读取目标文件内容，用于探针与回退预检。
//
// 返回 (content, exists, error)：
//   - 文件存在且可读 → (content, true, nil)
//   - 文件确认不存在 → (nil, false, nil)
//   - 无法判断（权限/IO） → (nil, false, error)
//
// 「不存在」与「读不到」必须分开：折叠成一个信号会让权限问题变成
// 静默的 missing-local 冲突，用户看到的是一堆无法解释的冲突而不是一个明确的错误。
func (a *Applier) Read(relPath string) ([]byte, bool, error) {
	target, err := ResolveTarget(a.Root, relPath)
	if err != nil {
		return nil, false, err
	}
	content, err := os.ReadFile(target)
	if err != nil {
		if isAbsentTargetError(a.Root, relPath, err) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("read %s: %w", relPath, err)
	}
	if int64(len(content)) > a.maxFileBytes() {
		return nil, true, fmt.Errorf("%w: local %s is %d bytes, limit %d",
			ErrFileTooLarge, relPath, len(content), a.maxFileBytes())
	}
	return content, true, nil
}

// Exists 判断路径是否存在，用于删除前的幂等判定。
// 与 Read 的区别是不读内容，删除场景不需要内容。
func (a *Applier) Exists(relPath string) (bool, error) {
	target, err := ResolveTarget(a.Root, relPath)
	if err != nil {
		return false, err
	}
	_, err = os.Lstat(target)
	if err == nil {
		return true, nil
	}
	if isAbsentTargetError(a.Root, relPath, err) {
		return false, nil
	}
	return false, fmt.Errorf("stat %s: %w", relPath, err)
}

// isAbsentTargetError 统一归类「目标路径确定不存在」的系统错误。
//
// Windows 对「父目录缺失」和「祖先路径段为普通文件」均返回 ERROR_PATH_NOT_FOUND
// （已由标准库归类为 os.ErrNotExist），Linux 对祖先路径段为普通文件则返回 ENOTDIR。
// 统一按目标不存在处理后：写入链路会继续走 Write/MkdirAll 并上报明确 ApplyFailure，
// 删除链路会按幂等跳过，避免不同平台走入 probe-unknown 静默阻塞与 Write 失败两条岔路。
func isAbsentTargetError(root, relPath string, err error) bool {
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	clean, safeErr := SafeRelPath(relPath)
	if safeErr != nil {
		return false
	}
	segments := strings.Split(clean, string(filepath.Separator))
	if len(segments) <= 1 {
		return false
	}
	current := root
	for _, segment := range segments[:len(segments)-1] {
		current = filepath.Join(current, segment)
		info, statErr := os.Lstat(current)
		if statErr != nil {
			// 权限不足等真实探测错误保留原始报错，不能吞成不存在。
			return false
		}
		if !info.IsDir() {
			return true
		}
	}
	return false
}

// CleanTempFiles 清理目录下残留的临时文件（FR-C-06 中断恢复）。
//
// 只删 `.labex-*.tmp` 前缀：写入中断会留下这些文件，而它们绝不可能是用户内容。
// 不清理整个目录，也不碰其它文件。
func (a *Applier) CleanTempFiles() (int, error) {
	removed := 0
	err := filepath.Walk(a.Root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return nil // 无法访问的目录跳过，不影响其它清理
		}
		if info.IsDir() {
			return nil
		}
		name := info.Name()
		if len(name) > 7 && name[:7] == ".labex-" && filepath.Ext(name) == ".tmp" {
			if os.Remove(path) == nil {
				removed++
			}
		}
		return nil
	})
	return removed, err
}
