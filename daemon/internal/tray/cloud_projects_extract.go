package tray

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

type archiveLimitsSpec struct {
	MaxArchiveBytes   int64
	MaxExtractedBytes int64
	MaxEntryBytes     int64
	MaxExtractedFiles int
	SkippedDirs       map[string]struct{}
}

func defaultArchiveLimitsSpec() archiveLimitsSpec {
	skipped := make(map[string]struct{}, len(workspaceIgnoredDirs))
	for dir := range workspaceIgnoredDirs {
		skipped[dir] = struct{}{}
	}
	return archiveLimitsSpec{
		MaxArchiveBytes:   cloudProjectMaxArchiveBytes,
		MaxExtractedBytes: cloudProjectMaxExtractedBytes,
		MaxEntryBytes:     cloudProjectMaxEntryBytes,
		MaxExtractedFiles: cloudProjectMaxExtractedFiles,
		SkippedDirs:       skipped,
	}
}

// projectDirSlug 把云端项目名清洗为单段跨平台安全目录名，绝不包含路径分隔符或特殊保留名。
func projectDirSlug(name string) string {
	var b strings.Builder
	prevDash := false
	count := 0
	for _, r := range strings.TrimSpace(name) {
		if r < 32 || r == 127 || strings.ContainsRune(`<>:"/\|?*`, r) {
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
				count++
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevDash && b.Len() > 0 {
				b.WriteByte('-')
				prevDash = true
				count++
			}
			continue
		}
		b.WriteRune(r)
		prevDash = r == '-'
		count++
		if count >= cloudProjectSlugMaxRunes {
			break
		}
	}
	slug := strings.Trim(b.String(), ".- ")
	if slug == "" || slug == "." || slug == ".." {
		return "project"
	}
	return slug
}

func projectTargetDir(storageDir string, projectID int, projectName string) string {
	return filepath.Join(storageDir, fmt.Sprintf("%d-%s", projectID, projectDirSlug(projectName)))
}

// extractProjectZipSafely 将已下载的 zip 流式解压到临时目录并原子重命名到 targetDir。
//
// 遇到任何 zip-slip 路径逃逸、符号链接、超限文件或 IO 失败时立即中止并清理所有临时解压文件，
// 保证目标目录「要么完整就绪、要么完全不出现」。
func extractProjectZipSafely(zipPath, targetDir string, limits archiveLimitsSpec) error {
	parentDir := filepath.Dir(targetDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "无法创建项目存储根目录"}
	}

	tempDir, err := os.MkdirTemp(parentDir, cloudProjectTempExtractPrefix+"*")
	if err != nil {
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "无法创建临时解压目录"}
	}
	cleanupTemp := true
	defer func() {
		if cleanupTemp {
			_ = os.RemoveAll(tempDir)
		}
	}()

	absRoot, err := filepath.Abs(tempDir)
	if err != nil {
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "无法解析临时解压目录"}
	}

	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return &ActionError{StatusCode: http.StatusBadGateway, Code: "invalid_archive", Message: "下载的项目压缩包已损坏或格式无效"}
	}

	var totalBytes int64
	var totalFiles int
	extractErr := func() error {
		defer reader.Close()
		for _, entry := range reader.File {
			if entry.Mode()&os.ModeSymlink != 0 {
				return &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包包含不受支持的符号链接，已中止解压"}
			}
			cleanRel, skip, relErr := sanitizeZipEntryPath(entry.Name, limits.SkippedDirs)
			if relErr != nil {
				return relErr
			}
			if skip || cleanRel == "" || cleanRel == "." {
				continue
			}

			destPath, pathErr := resolveContainedPath(absRoot, cleanRel)
			if pathErr != nil {
				return pathErr
			}

			if entry.FileInfo().IsDir() {
				if err := os.MkdirAll(destPath, 0o755); err != nil {
					return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "解压目录写入失败"}
				}
				continue
			}

			totalFiles++
			if limits.MaxExtractedFiles > 0 && totalFiles > limits.MaxExtractedFiles {
				return &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "archive_too_many_files", Message: "项目文件数量超过安全上限，已中止下载"}
			}
			if entry.UncompressedSize64 > uint64(limits.MaxEntryBytes) {
				return &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "archive_entry_too_large", Message: "项目内存在超过单文件大小上限的文件，已中止下载"}
			}
			if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
				return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "解压父目录创建失败"}
			}
			written, copyErr := writeZipEntryFile(entry, destPath, limits.MaxEntryBytes, limits.MaxExtractedBytes-totalBytes)
			if copyErr != nil {
				return copyErr
			}
			totalBytes += written
		}
		return nil
	}()
	if extractErr != nil {
		return extractErr
	}

	// 目标目录在下载完成前若已意外出现且非空，不强行覆盖，交给调用方再对账；不存在则原子挪到位。
	if info, statErr := os.Stat(targetDir); statErr == nil && info.IsDir() {
		return nil
	} else if statErr == nil {
		return &ActionError{StatusCode: http.StatusConflict, Code: "target_exists", Message: "目标路径已存在同名文件，无法放置项目目录"}
	}
	if err := renameDirWithRetry(tempDir, targetDir); err != nil {
		log.Printf("[cloud-projects] 解压目录改名失败（%s -> %s）：%v", tempDir, targetDir, err)
		return &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "项目目录写入落盘失败"}
	}
	cleanupTemp = false
	return nil
}

func sanitizeZipEntryPath(rawName string, skippedDirs map[string]struct{}) (string, bool, error) {
	if strings.ContainsRune(rawName, 0) {
		return "", false, &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包条目名称包含非法空字符"}
	}
	normalized := strings.ReplaceAll(rawName, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", false, &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包包含绝对路径条目，存在路径穿越风险"}
	}
	if len(normalized) >= 2 && normalized[1] == ':' {
		return "", false, &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包包含带盘符的路径条目，存在安全风险"}
	}
	trimmed := strings.TrimSuffix(normalized, "/")
	if trimmed == "" || trimmed == "." {
		return "", true, nil
	}
	rawSegs := strings.Split(trimmed, "/")
	for _, seg := range rawSegs {
		if seg == ".." {
			return "", false, &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包包含越界路径 ..，已拒绝解压"}
		}
		if _, skipped := skippedDirs[seg]; skipped {
			return "", true, nil
		}
	}
	cleanSlash := path.Clean(trimmed)
	if cleanSlash == "." || cleanSlash == "" {
		return "", true, nil
	}
	if cleanSlash == ".." || strings.HasPrefix(cleanSlash, "../") {
		return "", false, &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包包含越界路径 ..，已拒绝解压"}
	}
	return cleanSlash, false, nil
}

func resolveContainedPath(absRoot, cleanSlash string) (string, error) {
	joined := filepath.Join(absRoot, filepath.FromSlash(cleanSlash))
	absTarget, err := filepath.Abs(joined)
	if err != nil {
		return "", &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "压缩包路径解析失败"}
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", &ActionError{StatusCode: http.StatusBadGateway, Code: "unsafe_archive", Message: "检测到压缩包路径穿越，已中止解压"}
	}
	return absTarget, nil
}

func writeZipEntryFile(entry *zip.File, destPath string, maxEntry, remainingTotal int64) (int64, error) {
	if remainingTotal < 0 {
		remainingTotal = 0
	}
	capBytes := maxEntry
	if remainingTotal < capBytes {
		capBytes = remainingTotal
	}

	rc, err := entry.Open()
	if err != nil {
		return 0, &ActionError{StatusCode: http.StatusBadGateway, Code: "invalid_archive", Message: "读取压缩包文件内容失败"}
	}
	defer rc.Close()

	out, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return 0, &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "写入解压文件失败"}
	}

	written, copyErr := io.Copy(out, io.LimitReader(rc, capBytes+1))
	closeErr := out.Close()
	if copyErr != nil {
		return 0, &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "写入解压文件内容失败"}
	}
	if closeErr != nil {
		return 0, &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "关闭解压文件失败"}
	}
	if written > maxEntry {
		return 0, &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "archive_entry_too_large", Message: "项目内单个文件解压后超过上限，已中止"}
	}
	if written > remainingTotal {
		return 0, &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "archive_too_large", Message: "项目解压总大小超过上限，已中止下载"}
	}
	return written, nil
}

func isActionError(err error) (*ActionError, bool) {
	var ae *ActionError
	if errors.As(err, &ae) {
		return ae, true
	}
	return nil, false
}

// renameDirWithRetry 把刚写完的临时解压目录挪到目标位置。
//
// Windows 上目录改名会在目标名被安全软件、索引服务或资源管理器瞬时持有句柄时
// 返回 ACCESS_DENIED，通常几十毫秒后自行消失。这里做有限次重试；若目标目录在
// 重试期间已被别处创建，按「已存在即视为就绪」处理，与调用方的对账语义一致。
func renameDirWithRetry(tempDir, targetDir string) error {
	var lastErr error
	for attempt := 0; attempt < cloudProjectRenameAttempts; attempt++ {
		if attempt > 0 {
			time.Sleep(cloudProjectRenameBackoff * time.Duration(attempt))
		}
		if err := os.Rename(tempDir, targetDir); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if info, statErr := os.Stat(targetDir); statErr == nil && info.IsDir() {
			_ = os.RemoveAll(tempDir)
			return nil
		}
	}
	return lastErr
}
