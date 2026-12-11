// 唯一职责：工作台单文件预览与保存（GET / POST /api/workspace/file）。
//
// 路径安全与原子写全部复用 applier 原语（SafeRelPath / ResolveTarget / Applier.Write），
// 与文件树共用 workspace.go 里的根目录解析与错误映射。
package tray

import (
	"bytes"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// serveWorkspaceFile 处理 GET /api/workspace/file。
func serveWorkspaceFile(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilityWorkspaceRead) {
		return
	}
	query := r.URL.Query()
	projectID, actionErr := parseWorkspaceProjectID(query.Get("projectId"))
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	root, actionErr := workspaceRoot(hub, projectID)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	relPath := query.Get("path")
	if strings.TrimSpace(relPath) == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path 不能为空")
		return
	}
	target, resolveErr := applier.ResolveTarget(root, relPath)
	if resolveErr != nil {
		mapped := mapWorkspacePathError(resolveErr)
		if mapped == nil {
			mapped = &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "路径不合法或指向绑定目录之外"}
		}
		writeWorkspaceError(w, mapped)
		return
	}
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(relPath)))

	info, statErr := os.Stat(target)
	if statErr != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "文件不存在")
		return
	}
	if info.IsDir() {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path 不是文件")
		return
	}
	if info.Size() > workspaceMaxFileBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "file_too_large",
			"文件超过 "+formatByteLimit(workspaceMaxFileBytes)+" 上限，无法打开")
		return
	}

	mtime := info.ModTime().UnixNano()
	if raw := query.Get("mtime"); raw != "" {
		if clientMTime, convErr := strconv.ParseInt(raw, 10, 64); convErr == nil && clientMTime == mtime {
			// mtime 未变：304，不回内容，前端不重绘。
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}

	content, readErr := os.ReadFile(target)
	if readErr != nil {
		log.Printf("[workspace] 读取文件失败：%v", readErr)
		writeAPIError(w, http.StatusInternalServerError, "read_failed", "读取文件失败")
		return
	}
	// 大小在 Stat 与 ReadFile 之间可能变化，再判一次；这是唯一的内容限制。
	if int64(len(content)) > workspaceMaxFileBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "file_too_large",
			"文件超过 "+formatByteLimit(workspaceMaxFileBytes)+" 上限，无法打开")
		return
	}
	if hasBinaryNul(content) {
		writeAPIError(w, http.StatusUnsupportedMediaType, "binary_file", "二进制文件，不支持预览")
		return
	}

	// 全量返回，不截断：截断会让「打开 → 保存」静默丢掉尾部内容。
	writeJSONResponse(w, http.StatusOK, WorkspaceFile{
		Path:    cleanRel,
		Content: string(content),
		Size:    info.Size(),
		MTime:   mtime,
	}, false, false)
}

// serveWorkspaceFileWrite 处理 POST /api/workspace/file：保存直接覆盖磁盘。
//
// Create=true 是「新建」语义：目标已存在返回 409 file_exists，绝不静默覆盖。
// 取舍：这里先 os.Lstat 再走 Applier.Write，而不是用 O_CREATE|O_EXCL 自己写盘。
// 两者之间存在竞态窗口（检查后、写入前被别处创建），但本项目是单用户本机工具，
// 工作台是唯一的并发写入方，代价换来的是保存与新建共用同一条原子写路径
// （临时文件 → fsync → rename），不会出现「新建成功但写到一半」的半个文件。
func serveWorkspaceFileWrite(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req WorkspaceWriteRequest
	if !requireAuthorizedJSONActionAs(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req, func() {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "file_too_large", "写入内容超过大小上限")
	}) {
		return
	}
	root, actionErr := workspaceRoot(hub, req.ProjectID)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	if strings.TrimSpace(req.Path) == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path 不能为空")
		return
	}
	cleanRel, safeErr := applier.SafeRelPath(req.Path)
	if safeErr != nil {
		writeWorkspaceError(w, mapWorkspacePathError(safeErr))
		return
	}

	if req.Create {
		existing, resolveErr := applier.ResolveTarget(root, cleanRel)
		if resolveErr != nil {
			writeWorkspaceError(w, workspacePathActionError(resolveErr))
			return
		}
		if _, statErr := os.Lstat(existing); statErr == nil {
			writeAPIError(w, http.StatusConflict, "file_exists", "同名文件已存在")
			return
		} else if !errors.Is(statErr, os.ErrNotExist) {
			log.Printf("[workspace] 新建前读取目标失败：%v", statErr)
			writeAPIError(w, http.StatusInternalServerError, "write_failed", "读取目标路径失败")
			return
		}
	}

	writer := &applier.Applier{Root: root, MaxFileBytes: workspaceMaxFileBytes}
	if err := writer.Write(cleanRel, []byte(req.Content)); err != nil {
		mapped := mapWorkspacePathError(err)
		if mapped == nil {
			log.Printf("[workspace] 写入文件失败：%v", err)
			mapped = &ActionError{StatusCode: http.StatusInternalServerError, Code: "write_failed", Message: "写入文件失败"}
		}
		writeWorkspaceError(w, mapped)
		return
	}

	target, resolveErr := applier.ResolveTarget(root, cleanRel)
	if resolveErr != nil {
		writeWorkspaceError(w, mapWorkspacePathError(resolveErr))
		return
	}
	info, statErr := os.Stat(target)
	if statErr != nil {
		log.Printf("[workspace] 写入后读取元数据失败：%v", statErr)
		writeAPIError(w, http.StatusInternalServerError, "write_failed", "写入后读取文件信息失败")
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspaceFile{
		Path:  filepath.ToSlash(cleanRel),
		Size:  info.Size(),
		MTime: info.ModTime().UnixNano(),
	}, false, false)
}

// hasBinaryNul 按前 8000 字节是否含 NUL 判定二进制。
func hasBinaryNul(content []byte) bool {
	probe := content
	if len(probe) > workspaceBinaryProbeBytes {
		probe = probe[:workspaceBinaryProbeBytes]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

// formatByteLimit 把字节上限写成人类可读形式，用在错误信息里。
func formatByteLimit(limit int64) string {
	if limit%(1<<20) == 0 {
		return strconv.FormatInt(limit>>20, 10) + " MB"
	}
	return strconv.FormatInt(limit, 10) + " 字节"
}

func parseNonNegativeInt(raw string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 0 {
		return fallback
	}
	return value
}
