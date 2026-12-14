// 唯一职责：POST /api/workspace/reveal —— 在系统文件管理器里打开工作区里的某个路径。
//
// 路径解析与存在性判定全部复用 workspace_manage.go 的 resolveWorkspaceTarget /
// statWorkspaceTarget，打开动作复用 actions.go 的 OSLauncher.OpenDirectory，
// 这里不另写一套安全判断，也不新增 capability 字符串。
package tray

import (
	"net/http"
	"path/filepath"
	"strings"
)

// WorkspaceRevealRequest 是「在资源管理器中显示」的请求体；path 为空串表示工作区根。
type WorkspaceRevealRequest struct {
	ProjectID int    `json:"projectId"`
	Path      string `json:"path"`
}

// workspaceRevealLauncher 是打开资源管理器用的启动器。
//
// 生产固定是 OSLauncher；测试换成替身，避免真的弹出 explorer.exe。
var workspaceRevealLauncher Launcher = OSLauncher{}

// resolveRevealTarget 把 (projectId, 相对路径) 解析成要打开的绝对路径。
//
// 空路径是工作区根本身：SafeRelPath 会拒绝空串，所以根目录在这里单独取，
// 不走 resolveWorkspaceTarget。
func resolveRevealTarget(hub *StateHub, projectID int, relPath string) (string, *ActionError) {
	if strings.TrimSpace(relPath) == "" {
		root, actionErr := workspaceRoot(hub, projectID)
		if actionErr != nil {
			return "", actionErr
		}
		return filepath.Clean(root), nil
	}
	_, target, actionErr := resolveWorkspaceTarget(hub, projectID, relPath)
	if actionErr != nil {
		return "", actionErr
	}
	return target, nil
}

// serveWorkspaceReveal 处理 POST /api/workspace/reveal。
//
// 目标不存在一律 404，不静默退到父目录——用户点的是一个具体路径，打开别处等于骗人。
// 目标是文件时打开它所在的目录：OpenDirectory 只接受目录，而「在资源管理器中显示
// 一个文件」的语义就是打开它所在的那一层（与 VS Code 一致）。
func serveWorkspaceReveal(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, hasOrigin bool) {
	if !requirePostWithOrigin(w, r, hasOrigin) {
		return
	}
	var req WorkspaceRevealRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilityWorkspaceRead, &req) {
		return
	}
	target, actionErr := resolveRevealTarget(hub, req.ProjectID, req.Path)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	info, statErr := statWorkspaceTarget(target)
	if statErr != nil {
		writeWorkspaceError(w, statErr)
		return
	}
	dir := target
	if !info.IsDir() {
		dir = filepath.Dir(target)
	}

	if err := workspaceRevealLauncher.OpenDirectory(dir); err != nil {
		writeAPIError(w, http.StatusInternalServerError, "reveal_failed", "打开资源管理器失败："+err.Error())
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspacePathResult{Path: req.Path}, false, false)
}
