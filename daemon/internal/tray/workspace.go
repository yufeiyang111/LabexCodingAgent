// 唯一职责：工作台共享类型、路由分发与文件树分页（GET /api/workspace/tree）。
//
// 单文件预览与保存在 workspace_file.go。路径安全全部复用 applier 原语，不另写一套：
// SafeRelPath 拒绝绝对路径/盘符/UNC/`..`/保留设备名，ResolveTarget 拒绝符号链接逃逸，
// 写入走 Applier.Write 的原子写（同目录临时文件 → fsync → rename）。
// 保存直接覆盖磁盘，不做冲突检测（设计 §5.6）。
package tray

import (
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
)

// WorkspaceTreeEntry 是文件树的一个条目；Path 是相对绑定根的路径，统一用正斜杠。
type WorkspaceTreeEntry struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
	MTime int64  `json:"mtime"`
}

// WorkspaceTree 是一页目录项；nextOffset 供前端续拉。
type WorkspaceTree struct {
	Entries    []WorkspaceTreeEntry `json:"entries"`
	NextOffset int                  `json:"nextOffset"`
	HasMore    bool                 `json:"hasMore"`
}

// WorkspaceFile 是文件预览或保存结果；mtime 是 unix 纳秒，客户端原样回传做 304 判定。
//
// 内容总是全量返回，没有截断字段：截断会让「打开 → 保存」丢掉文件尾部。
type WorkspaceFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Size    int64  `json:"size"`
	MTime   int64  `json:"mtime"`
}

// WorkspaceWriteRequest 是保存请求体。
//
// Create=true 表示「新建」而不是「保存」：目标已存在时返回 409 file_exists，
// 不静默覆盖。保存路径（Create=false）保持原有的直接覆盖语义。
type WorkspaceWriteRequest struct {
	ProjectID int    `json:"projectId"`
	Path      string `json:"path"`
	Content   string `json:"content"`
	Create    bool   `json:"create"`
}

// WorkspaceMkdirRequest 是新建文件夹请求体。
type WorkspaceMkdirRequest struct {
	ProjectID int    `json:"projectId"`
	Path      string `json:"path"`
}

// WorkspaceRenameRequest 是重命名请求体；两端都必须是绑定根内的相对路径。
type WorkspaceRenameRequest struct {
	ProjectID int    `json:"projectId"`
	From      string `json:"from"`
	To        string `json:"to"`
}

// WorkspaceDeleteRequest 是删除请求体。
type WorkspaceDeleteRequest struct {
	ProjectID int    `json:"projectId"`
	Path      string `json:"path"`
}

// WorkspacePathResult 是 mkdir / rename / delete 的成功响应：只回规范化后的相对路径。
type WorkspacePathResult struct {
	Path string `json:"path"`
}

// workspaceRoot 取 projectId 对应的本地目录。
//
// 先查状态快照的绑定列表（正数 id 的云端项目），查不到再查 config.json 的
// localFolders（负数 id 的本地文件夹）。两处都查不到才是 workspace_not_bound。
// 多绑定时由前端做项目切换器，后端不猜。
func workspaceRoot(hub *StateHub, projectID int) (string, *ActionError) {
	if hub == nil {
		return "", &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "workspace_unavailable", Message: "当前运行模式未启用工作台"}
	}
	for _, binding := range hub.Snapshot().Bindings {
		if binding.ProjectID != projectID {
			continue
		}
		if strings.TrimSpace(binding.LocalPath) == "" {
			return "", &ActionError{StatusCode: http.StatusNotFound, Code: "workspace_not_bound", Message: "该项目的绑定目录为空"}
		}
		return binding.LocalPath, nil
	}
	localRoot, actionErr := localFolderRoot(hub, projectID)
	if actionErr != nil {
		return "", actionErr
	}
	if localRoot != "" {
		return localRoot, nil
	}
	return "", &ActionError{StatusCode: http.StatusNotFound, Code: "workspace_not_bound", Message: "projectId 不在绑定列表里"}
}

// mapWorkspacePathError 把 applier 的路径/大小错误映射成稳定错误码。
func mapWorkspacePathError(err error) *ActionError {
	switch {
	case errors.Is(err, applier.ErrUnsafePath), errors.Is(err, applier.ErrSymlinkRejected):
		return &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "路径不合法或指向绑定目录之外"}
	case errors.Is(err, applier.ErrFileTooLarge):
		return &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "file_too_large", Message: "文件超过大小上限"}
	default:
		return nil
	}
}

func writeWorkspaceError(w http.ResponseWriter, actionErr *ActionError) {
	writeAPIError(w, actionErr.StatusCode, actionErr.Code, actionErr.Message)
}

// parseWorkspaceProjectID 解析并校验 projectId 查询参数。
func parseWorkspaceProjectID(raw string) (int, *ActionError) {
	projectID, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return 0, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "projectId 必须是整数"}
	}
	return projectID, nil
}

// routeWorkspace 分发 /api/workspace/ 下的全部接口。
//
// 写接口仍然要求请求带精确的本机 Origin：hasOrigin 由 ui_server 的统一校验给出，
// 这里不另开一条鉴权路径。
func routeWorkspace(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, hasOrigin bool) {
	switch {
	case r.URL.Path == "/api/workspace/tree":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveWorkspaceTree(w, r, hub, opts)
	case r.URL.Path == "/api/workspace/find":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveWorkspaceFind(w, r, hub, opts)
	case r.URL.Path == "/api/workspace/file" && r.Method == http.MethodGet:
		serveWorkspaceFile(w, r, hub, opts)
	case r.URL.Path == "/api/workspace/file" && r.Method == http.MethodPost:
		if !hasOrigin {
			writeAPIError(w, http.StatusForbidden, "forbidden_origin", "状态变更请求必须携带精确的本机 Origin")
			return
		}
		serveWorkspaceFileWrite(w, r, hub, opts)
	case r.URL.Path == "/api/workspace/mkdir",
		r.URL.Path == "/api/workspace/rename",
		r.URL.Path == "/api/workspace/move",
		r.URL.Path == "/api/workspace/delete":
		if !hasOrigin {
			writeAPIError(w, http.StatusForbidden, "forbidden_origin", "状态变更请求必须携带精确的本机 Origin")
			return
		}
		routeWorkspaceManage(w, r, hub, opts)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

// serveWorkspaceTree 处理 GET /api/workspace/tree。
func serveWorkspaceTree(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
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
	dir := root
	if relPath != "" {
		target, resolveErr := applier.ResolveTarget(root, relPath)
		if resolveErr != nil {
			mapped := mapWorkspacePathError(resolveErr)
			if mapped == nil {
				mapped = &ActionError{StatusCode: http.StatusBadRequest, Code: "unsafe_path", Message: "路径不合法或指向绑定目录之外"}
			}
			writeWorkspaceError(w, mapped)
			return
		}
		dir = target
	}

	info, statErr := os.Stat(dir)
	if statErr != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "目录不存在")
		return
	}
	if !info.IsDir() {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path 不是目录")
		return
	}

	entries, actionErr := listWorkspaceDir(dir, relPath)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	offset := parseNonNegativeInt(query.Get("offset"), 0)
	limit := parseNonNegativeInt(query.Get("limit"), workspaceTreePageLimit)
	if limit <= 0 || limit > workspaceTreePageLimit {
		limit = workspaceTreePageLimit
	}
	if offset > len(entries) {
		offset = len(entries)
	}
	// limit+1 探测：多取一条判断是否还有下一页，再把探测项去掉。
	probeEnd := offset + limit + 1
	hasMore := probeEnd <= len(entries)
	if probeEnd > len(entries) {
		probeEnd = len(entries)
	}
	page := entries[offset:probeEnd]
	if hasMore {
		page = page[:limit]
	}

	writeJSONResponse(w, http.StatusOK, WorkspaceTree{
		Entries:    page,
		NextOffset: offset + len(page),
		HasMore:    hasMore,
	}, false, false)
}

// listWorkspaceDir 读一个目录：过滤忽略目录，隐藏文件保留，目录在前、同类按名称不区分大小写。
func listWorkspaceDir(dir, relPath string) ([]WorkspaceTreeEntry, *ActionError) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("[workspace] 读取目录失败：%v", err)
		return nil, &ActionError{StatusCode: http.StatusInternalServerError, Code: "read_failed", Message: "读取目录失败"}
	}

	entries := make([]WorkspaceTreeEntry, 0, len(dirEntries))
	for _, dirEntry := range dirEntries {
		name := dirEntry.Name()
		if dirEntry.IsDir() {
			if _, ignored := workspaceIgnoredDirs[name]; ignored {
				continue
			}
		}
		info, infoErr := dirEntry.Info()
		if infoErr != nil {
			// 读不到元数据的条目跳过：不能让单个文件让整页失败。
			continue
		}
		entryPath := name
		if relPath != "" {
			entryPath = filepath.ToSlash(filepath.Join(filepath.FromSlash(relPath), name))
		}
		entries = append(entries, WorkspaceTreeEntry{
			Name:  name,
			Path:  entryPath,
			IsDir: info.IsDir(),
			Size:  info.Size(),
			MTime: info.ModTime().UnixNano(),
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	return entries, nil
}
