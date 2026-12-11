// 唯一职责：工作台单文件预览与保存（GET / POST /api/workspace/file）。
//
// 路径安全与原子写全部复用 applier 原语（SafeRelPath / ResolveTarget / Applier.Write），
// 与文件树共用 workspace.go 里的根目录解析与错误映射。
package tray

import (
	"bytes"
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
	if info.Size() > workspaceHardMaxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "file_too_large", "文件超过大小上限")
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
	if int64(len(content)) > workspaceHardMaxBytes {
		writeAPIError(w, http.StatusRequestEntityTooLarge, "file_too_large", "文件超过大小上限")
		return
	}
	if hasBinaryNul(content) {
		writeAPIError(w, http.StatusUnsupportedMediaType, "binary_file", "二进制文件，不支持预览")
		return
	}

	truncated := false
	if int64(len(content)) > workspacePreviewMaxBytes {
		truncated = true
		content = firstLines(content, workspacePreviewMaxLines)
	}

	// 非 UTF-8 文本按 UTF-8 解码：json 编码会把非法序列写成替换字符，不做编码嗅探。
	writeJSONResponse(w, http.StatusOK, WorkspaceFile{
		Path:      cleanRel,
		Content:   string(content),
		Size:      info.Size(),
		MTime:     mtime,
		Truncated: truncated,
	}, false, false)
}

// serveWorkspaceFileWrite 处理 POST /api/workspace/file：直接覆盖磁盘。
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

	writer := &applier.Applier{Root: root, MaxFileBytes: workspaceWriteMaxBytes}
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

// hasBinaryNul 按设计 §5.5 判定二进制：前 8000 字节含 NUL。
func hasBinaryNul(content []byte) bool {
	probe := content
	if len(probe) > workspaceBinaryProbeBytes {
		probe = probe[:workspaceBinaryProbeBytes]
	}
	return bytes.IndexByte(probe, 0) >= 0
}

// firstLines 取前 maxLines 行（含结尾换行）。
func firstLines(content []byte, maxLines int) []byte {
	if maxLines <= 0 {
		return nil
	}
	lines := 0
	for i, b := range content {
		if b != '\n' {
			continue
		}
		lines++
		if lines == maxLines {
			return content[:i+1]
		}
	}
	return content
}

func parseNonNegativeInt(raw string, fallback int) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 0 {
		return fallback
	}
	return value
}
