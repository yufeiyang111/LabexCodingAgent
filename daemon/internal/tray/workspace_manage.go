// 唯一职责：工作台目录与路径管理（POST /api/workspace/mkdir、rename、delete）。
//
// 路径安全全部复用 applier 原语（SafeRelPath / ResolveTarget），与文件树、
// 单文件读写共用 workspace.go 里的根目录解析与错误映射，不另写一套判断。
package tray

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// routeWorkspaceManage 分发三个管理动作；全部要求 POST。
//
// Origin 与 capability 由调用方（routeWorkspace）与 requireAuthorizedJSONActionAs 负责，
// 这里只管方法与业务。
func routeWorkspaceManage(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireHTTPMethod(w, r, http.MethodPost) {
		return
	}
	switch r.URL.Path {
	case "/api/workspace/mkdir":
		serveWorkspaceMkdir(w, r, hub, opts)
	case "/api/workspace/rename":
		serveWorkspaceRename(w, r, hub, opts)
	case "/api/workspace/move":
		serveWorkspaceMove(w, r, hub, opts)
	case "/api/workspace/delete":
		serveWorkspaceDelete(w, r, hub, opts)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

// resolveWorkspaceTarget 把 (projectId, 相对路径) 解析成规范化相对路径与绝对目标。
//
// 顺序固定：先取绑定根 → SafeRelPath 拒绝空路径/根/绝对路径/盘符/UNC/`..`/保留设备名
// → ResolveTarget 拒绝符号链接逃逸。三步缺一不可，也不各写一遍。
func resolveWorkspaceTarget(hub *StateHub, projectID int, relPath string) (string, string, *ActionError) {
	root, actionErr := workspaceRoot(hub, projectID)
	if actionErr != nil {
		return "", "", actionErr
	}
	cleanRel, safeErr := applier.SafeRelPath(relPath)
	if safeErr != nil {
		return "", "", workspacePathActionError(safeErr)
	}
	target, resolveErr := applier.ResolveTarget(root, cleanRel)
	if resolveErr != nil {
		return "", "", workspacePathActionError(resolveErr)
	}
	return filepath.ToSlash(cleanRel), target, nil
}

// workspacePathActionError 把 applier 的路径错误映射成稳定错误码；
// 未识别的错误一律按 unsafe_path 拒绝，不放行未知来源的路径问题。
func workspacePathActionError(err error) *ActionError {
	if mapped := mapWorkspacePathError(err); mapped != nil {
		return mapped
	}
	return &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "路径不合法或指向绑定目录之外"}
}

// statWorkspaceTarget 读目标元数据，把「不存在」与「读不到」分开。
func statWorkspaceTarget(target string) (os.FileInfo, *ActionError) {
	info, err := os.Lstat(target)
	if err == nil {
		return info, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil, &ActionError{StatusCode: http.StatusNotFound, Code: "not_found", Message: "路径不存在"}
	}
	log.Printf("[workspace] 读取路径元数据失败：%v", err)
	return nil, &ActionError{StatusCode: http.StatusInternalServerError, Code: "stat_failed", Message: "读取路径信息失败"}
}

// serveWorkspaceMkdir 处理 POST /api/workspace/mkdir。
//
// 不拒绝 workspaceIgnoredDirs 里的目录名：忽略列表只影响文件树的显示，
// 用户确实可能想在工作区里建一个 build 目录。
func serveWorkspaceMkdir(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req WorkspaceMkdirRequest
	if !requireAuthorizedJSONActionAs(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req, nil) {
		return
	}
	cleanRel, target, actionErr := resolveWorkspaceTarget(hub, req.ProjectID, req.Path)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	if _, statErr := statWorkspaceTarget(target); statErr == nil {
		writeAPIError(w, http.StatusConflict, "already_exists", "同名文件或目录已存在")
		return
	} else if statErr.Code != "not_found" {
		writeWorkspaceError(w, statErr)
		return
	}

	if err := os.MkdirAll(target, 0o755); err != nil {
		log.Printf("[workspace] 创建目录失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "mkdir_failed", "创建目录失败")
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspacePathResult{Path: cleanRel}, false, false)
}

// serveWorkspaceRename 处理 POST /api/workspace/rename。
//
// 目标已存在一律 409，不覆盖：重命名是用户显式动作，静默覆盖会吃掉一个文件。
func serveWorkspaceRename(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req WorkspaceRenameRequest
	if !requireAuthorizedJSONActionAs(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req, nil) {
		return
	}
	// 两端都先过路径安全，再谈存在性：非法路径必须报 unsafe_path，
	// 不能因为源恰好存在就退化成 409 或 404。
	_, fromTarget, actionErr := resolveWorkspaceTarget(hub, req.ProjectID, req.From)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	toRel, toTarget, actionErr := resolveWorkspaceTarget(hub, req.ProjectID, req.To)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	if _, statErr := statWorkspaceTarget(fromTarget); statErr != nil {
		writeWorkspaceError(w, statErr)
		return
	}
	if _, statErr := statWorkspaceTarget(toTarget); statErr == nil {
		writeAPIError(w, http.StatusConflict, "already_exists", "目标路径已存在")
		return
	} else if statErr.Code != "not_found" {
		writeWorkspaceError(w, statErr)
		return
	}

	if err := os.Rename(fromTarget, toTarget); err != nil {
		// 跨卷移动会在这里失败；把原始错误给用户，便于判断是卷不同还是被占用。
		writeAPIError(w, http.StatusBadRequest, "rename_failed", "重命名失败："+err.Error())
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspacePathResult{Path: toRel}, false, false)
}

// serveWorkspaceDelete 处理 POST /api/workspace/delete。
//
// 用 os.Remove 而不是 os.RemoveAll：删整个目录树不可撤销，本项目没有回收站，
// RemoveAll 一个手滑就是灾难。非空目录返回 409 dir_not_empty，让用户进去逐个删；
// 真要「删除并确认」以后单独做。
func serveWorkspaceDelete(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req WorkspaceDeleteRequest
	if !requireAuthorizedJSONActionAs(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req, nil) {
		return
	}
	// SafeRelPath 拒绝空路径与根目录：删根等于删掉整个绑定目录。
	cleanRel, target, actionErr := resolveWorkspaceTarget(hub, req.ProjectID, req.Path)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	info, statErr := statWorkspaceTarget(target)
	if statErr != nil {
		writeWorkspaceError(w, statErr)
		return
	}
	if info.IsDir() {
		entries, readErr := os.ReadDir(target)
		if readErr != nil {
			log.Printf("[workspace] 读取待删目录失败：%v", readErr)
			writeAPIError(w, http.StatusInternalServerError, "delete_failed", "读取目录失败")
			return
		}
		if len(entries) > 0 {
			writeAPIError(w, http.StatusConflict, "dir_not_empty", "目录非空，请先删除其中的内容")
			return
		}
	}

	if err := os.Remove(target); err != nil {
		log.Printf("[workspace] 删除失败：%v", err)
		writeAPIError(w, http.StatusInternalServerError, "delete_failed", "删除失败")
		return
	}
	writeJSONResponse(w, http.StatusOK, WorkspacePathResult{Path: cleanRel}, false, false)
}
