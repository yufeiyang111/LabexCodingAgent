// 唯一职责：工作区根列表（云端绑定 + 本地文件夹）与本地文件夹的登记。
//
// 路径安全的边界在这里：workspace 接口只认「有根的 id」——云端 binding 的正 projectId
// 或本地文件夹的负 id。根本身必须来自用户显式登记的列表（config.json），接口不接受
// 任意绝对路径，所以 SafeRelPath / ResolveTarget 的前提始终成立。
//
// 本地文件夹绝不进同步：cmd/labex-daemon 的 ReadBindings 只遍历 config.Bindings。
package tray

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// WorkspaceCloudEntry 是「打开文件夹」里的一个云端项目。
//
// Name 来自 config.json 的 binding；当前 schema 没有项目名字段，所以它通常是空串，
// 前端据此显示「项目 <projectId>」。
type WorkspaceCloudEntry struct {
	ProjectID int    `json:"projectId"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	Exists    bool   `json:"exists"`
}

// WorkspaceLocalEntry 是一个本地文件夹。
type WorkspaceLocalEntry struct {
	ID           int    `json:"id"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	Exists       bool   `json:"exists"`
	LastOpenedAt int64  `json:"lastOpenedAt"`
}

// WorkspaceList 是 GET /api/workspaces 的响应：云端在上、本地在下。
type WorkspaceList struct {
	Cloud []WorkspaceCloudEntry `json:"cloud"`
	Local []WorkspaceLocalEntry `json:"local"`
}

type localFolderAddRequest struct {
	Path string `json:"path"`
}

type localFolderIDRequest struct {
	ID int `json:"id"`
}

type localFolderRemovedResult struct {
	ID int `json:"id"`
}

// workspaceConfigPath 返回 config.json 的位置：优先用状态投影里的权威路径。
func workspaceConfigPath(hub *StateHub) string {
	if hub != nil {
		if path := strings.TrimSpace(hub.Snapshot().ConfigPath); path != "" {
			return path
		}
	}
	return device.DefaultConfigPath()
}

// loadWorkspaceConfig / saveWorkspaceConfig 复用 device 的原子读写，不另写一份。
func loadWorkspaceConfig(hub *StateHub) (device.Config, *ActionError) {
	config, err := device.LoadConfig(workspaceConfigPath(hub))
	if err != nil {
		log.Printf("[workspace] 读取配置失败：%v", err)
		return device.Config{}, &ActionError{
			StatusCode: http.StatusInternalServerError,
			Code:       "config_failed",
			Message:    "读取本机配置失败",
		}
	}
	return config, nil
}

func saveWorkspaceConfig(hub *StateHub, config device.Config) *ActionError {
	if err := device.SaveConfig(workspaceConfigPath(hub), config); err != nil {
		log.Printf("[workspace] 写入配置失败：%v", err)
		return &ActionError{
			StatusCode: http.StatusInternalServerError,
			Code:       "config_failed",
			Message:    "写入本机配置失败",
		}
	}
	return nil
}

// localFolderRoot 按负数 id 取本地文件夹的根；不是本地文件夹时返回空串与 nil 错误，
// 由 workspaceRoot 决定最终的 workspace_not_bound。
func localFolderRoot(hub *StateHub, projectID int) (string, *ActionError) {
	if projectID >= 0 {
		return "", nil
	}
	config, actionErr := loadWorkspaceConfig(hub)
	if actionErr != nil {
		return "", actionErr
	}
	for _, folder := range config.LocalFolders {
		if folder.ID != projectID {
			continue
		}
		if strings.TrimSpace(folder.Path) == "" {
			return "", &ActionError{
				StatusCode: http.StatusNotFound,
				Code:       "workspace_not_bound",
				Message:    "该本地文件夹的路径为空",
			}
		}
		return folder.Path, nil
	}
	return "", nil
}

func workspaceDirExists(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// sameWorkspacePath 判断两个路径是不是同一个目录；Windows 上大小写不敏感。
func sameWorkspacePath(a, b string) bool {
	cleanA, cleanB := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(cleanA, cleanB)
	}
	return cleanA == cleanB
}

func localFolderEntry(folder device.LocalFolder) WorkspaceLocalEntry {
	return WorkspaceLocalEntry{
		ID:           folder.ID,
		Name:         folder.Name,
		Path:         folder.Path,
		Exists:       workspaceDirExists(folder.Path),
		LastOpenedAt: folder.LastOpenedAt,
	}
}

// routeWorkspaces 分发 /api/workspaces 下的全部接口。
//
// 写接口仍然要求请求带精确的本机 Origin：hasOrigin 由 ui_server 的统一校验给出，
// 与 /api/workspace/ 那组接口保持一致。
func routeWorkspaces(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions, hasOrigin bool) {
	switch r.URL.Path {
	case "/api/workspaces":
		if !requireHTTPMethod(w, r, http.MethodGet) {
			return
		}
		serveWorkspaceList(w, r, hub, opts)
	case "/api/workspaces/pick":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		serveWorkspacePick(w, r, opts)
	case "/api/workspaces/local/add",
		"/api/workspaces/local/touch",
		"/api/workspaces/local/remove":
		if !requirePostWithOrigin(w, r, hasOrigin) {
			return
		}
		routeWorkspaceLocalFolder(w, r, hub, opts)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

// serveWorkspaceList 处理 GET /api/workspaces。
//
// 云端条目读状态投影（它由 ReadBindings 从 config.json 的 bindings 派生），
// 本地条目读 config.json 的 localFolders；两者都不写盘。
func serveWorkspaceList(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	if !requireAuthorizedSession(w, r, opts.Sessions, CapabilityWorkspaceRead) {
		return
	}
	config, actionErr := loadWorkspaceConfig(hub)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}

	list := WorkspaceList{Cloud: []WorkspaceCloudEntry{}, Local: []WorkspaceLocalEntry{}}
	if hub != nil {
		for _, binding := range hub.Snapshot().Bindings {
			list.Cloud = append(list.Cloud, WorkspaceCloudEntry{
				ProjectID: binding.ProjectID,
				Path:      binding.LocalPath,
				Exists:    workspaceDirExists(binding.LocalPath),
			})
		}
	}
	for _, folder := range config.LocalFolders {
		list.Local = append(list.Local, localFolderEntry(folder))
	}
	// 最近打开的排前面。
	sort.SliceStable(list.Local, func(i, j int) bool {
		return list.Local[i].LastOpenedAt > list.Local[j].LastOpenedAt
	})
	writeJSONResponse(w, http.StatusOK, list, false, false)
}

// serveWorkspacePick 处理 POST /api/workspaces/pick：弹系统目录选择器。
//
// 这个 handler 会阻塞到用户选完，HTTP 请求会一直挂着——这是预期行为：前端显示
// 「等待选择…」且不设客户端超时。用户取消不是错误，回 { cancelled: true }。
func serveWorkspacePick(w http.ResponseWriter, r *http.Request, opts UIServerOptions) {
	if !requireAuthorizedEmptyJSONAction(w, r, opts.Sessions, CapabilityWorkspaceWrite) {
		return
	}
	path, picked, actionErr := pickFolder()
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	if !picked {
		writeJSONResponse(w, http.StatusOK, struct {
			Cancelled bool `json:"cancelled"`
		}{Cancelled: true}, false, false)
		return
	}
	writeJSONResponse(w, http.StatusOK, struct {
		Path string `json:"path"`
	}{Path: path}, false, false)
}

func routeWorkspaceLocalFolder(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	switch r.URL.Path {
	case "/api/workspaces/local/add":
		serveLocalFolderAdd(w, r, hub, opts)
	case "/api/workspaces/local/touch":
		serveLocalFolderTouch(w, r, hub, opts)
	case "/api/workspaces/local/remove":
		serveLocalFolderRemove(w, r, hub, opts)
	default:
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	}
}

// serveLocalFolderAdd 处理 POST /api/workspaces/local/add。
//
// 路径必须绝对、必须存在、必须是目录；已登记过同路径则复用原 id 并刷新 lastOpenedAt。
func serveLocalFolderAdd(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req localFolderAddRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req) {
		return
	}
	raw := strings.TrimSpace(req.Path)
	if raw == "" {
		writeAPIError(w, http.StatusBadRequest, "invalid_request", "path 不能为空")
		return
	}
	if !filepath.IsAbs(raw) {
		writeAPIError(w, http.StatusBadRequest, "invalid_path", "路径必须是绝对路径")
		return
	}
	info, statErr := os.Stat(raw)
	if statErr != nil {
		writeAPIError(w, http.StatusNotFound, "not_found", "目录不存在")
		return
	}
	if !info.IsDir() {
		writeAPIError(w, http.StatusBadRequest, "not_a_directory", "path 不是目录")
		return
	}

	config, actionErr := loadWorkspaceConfig(hub)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	clean := filepath.Clean(raw)
	now := time.Now().Unix()
	for i := range config.LocalFolders {
		if !sameWorkspacePath(config.LocalFolders[i].Path, clean) {
			continue
		}
		config.LocalFolders[i].LastOpenedAt = now
		if actionErr := saveWorkspaceConfig(hub, config); actionErr != nil {
			writeWorkspaceError(w, actionErr)
			return
		}
		writeJSONResponse(w, http.StatusOK, localFolderEntry(config.LocalFolders[i]), false, false)
		return
	}

	// 新 id 取现有最小负数再减一：永远不与云端的正 projectId 冲突。
	nextID := -1
	for _, folder := range config.LocalFolders {
		if folder.ID <= nextID {
			nextID = folder.ID - 1
		}
	}
	added := device.LocalFolder{
		ID:           nextID,
		Path:         clean,
		Name:         filepath.Base(clean),
		LastOpenedAt: now,
	}
	config.LocalFolders = append(config.LocalFolders, added)
	if actionErr := saveWorkspaceConfig(hub, config); actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	writeJSONResponse(w, http.StatusOK, localFolderEntry(added), false, false)
}

// serveLocalFolderTouch 处理 POST /api/workspaces/local/touch：刷新 lastOpenedAt。
func serveLocalFolderTouch(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req localFolderIDRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req) {
		return
	}
	config, actionErr := loadWorkspaceConfig(hub)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	for i := range config.LocalFolders {
		if config.LocalFolders[i].ID != req.ID {
			continue
		}
		config.LocalFolders[i].LastOpenedAt = time.Now().Unix()
		if actionErr := saveWorkspaceConfig(hub, config); actionErr != nil {
			writeWorkspaceError(w, actionErr)
			return
		}
		writeJSONResponse(w, http.StatusOK, localFolderEntry(config.LocalFolders[i]), false, false)
		return
	}
	writeAPIError(w, http.StatusNotFound, "not_found", "本地文件夹不存在")
}

// serveLocalFolderRemove 处理 POST /api/workspaces/local/remove：只从列表移除，不删磁盘内容。
func serveLocalFolderRemove(w http.ResponseWriter, r *http.Request, hub *StateHub, opts UIServerOptions) {
	var req localFolderIDRequest
	if !requireAuthorizedJSONAction(w, r, opts.Sessions, CapabilityWorkspaceWrite, &req) {
		return
	}
	config, actionErr := loadWorkspaceConfig(hub)
	if actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	kept := make([]device.LocalFolder, 0, len(config.LocalFolders))
	found := false
	for _, folder := range config.LocalFolders {
		if folder.ID == req.ID {
			found = true
			continue
		}
		kept = append(kept, folder)
	}
	if !found {
		writeAPIError(w, http.StatusNotFound, "not_found", "本地文件夹不存在")
		return
	}
	config.LocalFolders = kept
	if actionErr := saveWorkspaceConfig(hub, config); actionErr != nil {
		writeWorkspaceError(w, actionErr)
		return
	}
	writeJSONResponse(w, http.StatusOK, localFolderRemovedResult{ID: req.ID}, false, false)
}
