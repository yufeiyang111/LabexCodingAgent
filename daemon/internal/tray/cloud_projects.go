// 唯一职责：云端项目列表查询、本地存在性对账、单飞并发控制与流式导出下载。
package tray

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// CloudProjectSummary 是返回给 UI 的单个云端项目及其本地物化状态。
type CloudProjectSummary struct {
	ProjectID     int    `json:"projectId"`
	ProjectName   string `json:"projectName"`
	FileCount     int    `json:"fileCount"`
	TotalSize     int64  `json:"totalSize"`
	CreateTime    string `json:"createTime,omitempty"`
	Status        int    `json:"status"`
	Downloaded    bool   `json:"downloaded"`
	Transferring  bool   `json:"transferring"`
	LocalFolderID int    `json:"localFolderId,omitempty"`
	LocalPath     string `json:"localPath,omitempty"`
}

// CloudProjectsResponse 是 GET /api/account/projects 的响应体。
type CloudProjectsResponse struct {
	LoggedIn   bool                  `json:"loggedIn"`
	StorageDir string                `json:"storageDir,omitempty"`
	Projects   []CloudProjectSummary `json:"projects"`
}

// CloudProjectTransferRequest 对应 POST /api/account/projects/transfer 的请求体。
type CloudProjectTransferRequest struct {
	ProjectID int `json:"projectId"`
}

// CloudProjectTransferResult 是下载或直接打开云端项目的结果（含本地负 ID）。
type CloudProjectTransferResult struct {
	ProjectID         int    `json:"projectId"`
	ProjectName       string `json:"projectName"`
	LocalFolderID     int    `json:"localFolderId"`
	Dir               string `json:"dir"`
	AlreadyDownloaded bool   `json:"alreadyDownloaded"`
}

type studentProjectWire struct {
	ProjectID   int             `json:"projectId"`
	ProjectName string          `json:"projectName"`
	FileCount   int             `json:"fileCount"`
	TotalSize   int64           `json:"totalSize"`
	Status      int             `json:"status"`
	CreateTime  json.RawMessage `json:"createTime"`
}

// CloudProjectManager 协调云端项目列表与首次流式传输，并维护进程内单飞状态。
type CloudProjectManager struct {
	stateDir   string
	configPath string
	account    *account.Service
	httpClient *http.Client

	configMu   sync.Mutex
	inFlightMu sync.Mutex
	inFlight   map[int]struct{}
}

// NewCloudProjectManager 构造绑定到唯一状态目录与账号服务的云端项目管理器。
func NewCloudProjectManager(stateDir string, accountSvc *account.Service, client *http.Client) *CloudProjectManager {
	if client == nil {
		client = &http.Client{Timeout: DefaultCloudProjectTimeout}
	}
	return &CloudProjectManager{
		stateDir:   stateDir,
		configPath: configPathForStateDir(stateDir),
		account:    accountSvc,
		httpClient: client,
		inFlight:   map[int]struct{}{},
	}
}

// List 拉取云端项目列表并对账 config.json 中的本地物化状态。
func (m *CloudProjectManager) List(ctx context.Context) (CloudProjectsResponse, *ActionError) {
	sess, actionErr := m.requireActiveSession(ctx)
	if actionErr != nil {
		return CloudProjectsResponse{}, actionErr
	}
	rawProjects, actionErr := m.fetchStudentProjects(ctx, sess)
	if actionErr != nil {
		return CloudProjectsResponse{}, actionErr
	}

	m.configMu.Lock()
	defer m.configMu.Unlock()
	cfg, loadErr := device.LoadConfig(m.configPath)
	if loadErr != nil {
		log.Printf("[cloud-projects] 读取配置失败：%v", loadErr)
		return CloudProjectsResponse{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "读取本地配置失败"}
	}
	storageDir := device.ResolveProjectStorageDir(m.stateDir, cfg)
	dirty := false
	out := make([]CloudProjectSummary, 0, len(rawProjects))
	for _, p := range rawProjects {
		rec, exists, changed := reconcileSingleProject(&cfg, storageDir, p.ProjectID, p.ProjectName)
		if changed {
			dirty = true
		}
		out = append(out, CloudProjectSummary{
			ProjectID:     p.ProjectID,
			ProjectName:   p.ProjectName,
			FileCount:     p.FileCount,
			TotalSize:     p.TotalSize,
			CreateTime:    parseRawTimeString(p.CreateTime),
			Status:        p.Status,
			Downloaded:    exists,
			Transferring:  m.isTransferring(p.ProjectID),
			LocalFolderID: rec.LocalFolderID,
			LocalPath:     rec.Dir,
		})
	}
	if dirty {
		if saveErr := device.SaveConfig(m.configPath, cfg); saveErr != nil {
			log.Printf("[cloud-projects] 对账回写配置失败：%v", saveErr)
			return CloudProjectsResponse{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "保存项目对账状态失败"}
		}
	}
	return CloudProjectsResponse{LoggedIn: true, StorageDir: storageDir, Projects: out}, nil
}

// Transfer 幂等确保云端项目已下载到本地；已存在则直接返回，正在传输则拒绝并发。
func (m *CloudProjectManager) Transfer(ctx context.Context, projectID int) (CloudProjectTransferResult, *ActionError) {
	if projectID <= 0 {
		return CloudProjectTransferResult{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "invalid_request", Message: "projectId 必须是正整数"}
	}
	sess, actionErr := m.requireActiveSession(ctx)
	if actionErr != nil {
		return CloudProjectTransferResult{}, actionErr
	}
	projectName, actionErr := m.lookupProjectName(ctx, sess, projectID)
	if actionErr != nil {
		return CloudProjectTransferResult{}, actionErr
	}

	if !m.tryStartTransfer(projectID) {
		return CloudProjectTransferResult{}, &ActionError{StatusCode: http.StatusConflict, Code: "transfer_in_progress", Message: "该项目正在传输"}
	}
	defer m.finishTransfer(projectID)

	// 二次对账：已物化或磁盘目录已存在时不重复下载，补登记后直接返回。
	storageDir, existing, ok, checkErr := m.reconcileAndCheckExisting(projectID, projectName)
	if checkErr != nil {
		return CloudProjectTransferResult{}, checkErr
	}
	if ok {
		return CloudProjectTransferResult{
			ProjectID:         projectID,
			ProjectName:       projectName,
			LocalFolderID:     existing.LocalFolderID,
			Dir:               existing.Dir,
			AlreadyDownloaded: true,
		}, nil
	}

	limits := m.fetchLimits(ctx, sess)
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		return CloudProjectTransferResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "storage_unavailable", Message: "无法创建云端项目存储目录"}
	}
	tempZip, dlErr := m.downloadExportZip(ctx, sess, projectID, storageDir, limits.MaxArchiveBytes)
	if dlErr != nil {
		return CloudProjectTransferResult{}, dlErr
	}
	defer func() { _ = os.Remove(tempZip) }()

	targetDir := projectTargetDir(storageDir, projectID, projectName)
	if extErr := extractProjectZipSafely(tempZip, targetDir, limits); extErr != nil {
		if ae, isAE := isActionError(extErr); isAE {
			return CloudProjectTransferResult{}, ae
		}
		return CloudProjectTransferResult{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "extract_failed", Message: "解压项目失败"}
	}

	rec, regErr := m.recordMaterializedProject(projectID, projectName, targetDir)
	if regErr != nil {
		return CloudProjectTransferResult{}, regErr
	}
	return CloudProjectTransferResult{
		ProjectID:     projectID,
		ProjectName:   projectName,
		LocalFolderID: rec.LocalFolderID,
		Dir:           rec.Dir,
	}, nil
}

func (m *CloudProjectManager) requireActiveSession(ctx context.Context) (account.Session, *ActionError) {
	if m == nil || m.account == nil {
		return account.Session{}, &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "account_unavailable", Message: "账号服务未启用"}
	}
	sess, err := m.account.ActiveSession(ctx)
	if err == nil {
		return sess, nil
	}
	if errors.Is(err, account.ErrSessionExpired) {
		return account.Session{}, &ActionError{StatusCode: http.StatusBadRequest, Code: "account_session_expired", Message: "账号登录已失效，请重新登录"}
	}
	return account.Session{}, &ActionError{StatusCode: http.StatusConflict, Code: "account_not_logged_in", Message: "请先登录云端账号"}
}

func (m *CloudProjectManager) tryStartTransfer(projectID int) bool {
	m.inFlightMu.Lock()
	defer m.inFlightMu.Unlock()
	if _, busy := m.inFlight[projectID]; busy {
		return false
	}
	m.inFlight[projectID] = struct{}{}
	return true
}

func (m *CloudProjectManager) finishTransfer(projectID int) {
	m.inFlightMu.Lock()
	delete(m.inFlight, projectID)
	m.inFlightMu.Unlock()
}

func (m *CloudProjectManager) isTransferring(projectID int) bool {
	m.inFlightMu.Lock()
	_, busy := m.inFlight[projectID]
	m.inFlightMu.Unlock()
	return busy
}

func (m *CloudProjectManager) reconcileAndCheckExisting(projectID int, projectName string) (string, device.CloudProjectRecord, bool, *ActionError) {
	m.configMu.Lock()
	defer m.configMu.Unlock()
	cfg, err := device.LoadConfig(m.configPath)
	if err != nil {
		return "", device.CloudProjectRecord{}, false, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "读取本地配置失败"}
	}
	storageDir := device.ResolveProjectStorageDir(m.stateDir, cfg)
	rec, exists, changed := reconcileSingleProject(&cfg, storageDir, projectID, projectName)
	if changed {
		if saveErr := device.SaveConfig(m.configPath, cfg); saveErr != nil {
			return "", device.CloudProjectRecord{}, false, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "保存项目配置失败"}
		}
	}
	return storageDir, rec, exists, nil
}

func (m *CloudProjectManager) recordMaterializedProject(projectID int, projectName, targetDir string) (device.CloudProjectRecord, *ActionError) {
	m.configMu.Lock()
	defer m.configMu.Unlock()
	cfg, err := device.LoadConfig(m.configPath)
	if err != nil {
		return device.CloudProjectRecord{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "读取配置失败"}
	}
	folderID := ensureLocalFolderEntry(&cfg, targetDir, projectName)
	if cfg.CloudProjects == nil {
		cfg.CloudProjects = map[string]device.CloudProjectRecord{}
	}
	rec := device.CloudProjectRecord{
		Dir:            filepath.Clean(targetDir),
		LocalFolderID:  folderID,
		MaterializedAt: time.Now().UTC().Format(time.RFC3339),
	}
	cfg.CloudProjects[strconv.Itoa(projectID)] = rec
	if saveErr := device.SaveConfig(m.configPath, cfg); saveErr != nil {
		return device.CloudProjectRecord{}, &ActionError{StatusCode: http.StatusInternalServerError, Code: "config_failed", Message: "保存云端项目映射失败"}
	}
	return rec, nil
}

// reconcileSingleProject 按规则对账：
//   - 映射存在但目录不在 -> 删映射（并清理匹配路径的失效 localFolder），回到可下载态；
//   - 映射存在且目录在 -> 确认 localFolders 存在，缺失则补登记；
//   - 映射缺失但预期目录已存在 -> 视为已传输，补登记映射与 localFolders，不重复下载。
func reconcileSingleProject(cfg *device.Config, storageDir string, projectID int, projectName string) (device.CloudProjectRecord, bool, bool) {
	pidKey := strconv.Itoa(projectID)
	if rec, ok := cfg.CloudProjects[pidKey]; ok {
		if workspaceDirExists(rec.Dir) {
			prevID := rec.LocalFolderID
			folderID := ensureLocalFolderEntry(cfg, rec.Dir, projectName)
			if folderID != prevID {
				rec.LocalFolderID = folderID
				cfg.CloudProjects[pidKey] = rec
				return rec, true, true
			}
			return rec, true, false
		}
		delete(cfg.CloudProjects, pidKey)
		removeLocalFolderIfMatching(cfg, rec.LocalFolderID, rec.Dir)
		return device.CloudProjectRecord{}, false, true
	}

	expectedDir := projectTargetDir(storageDir, projectID, projectName)
	if workspaceDirExists(expectedDir) {
		folderID := ensureLocalFolderEntry(cfg, expectedDir, projectName)
		if cfg.CloudProjects == nil {
			cfg.CloudProjects = map[string]device.CloudProjectRecord{}
		}
		rec := device.CloudProjectRecord{
			Dir:            filepath.Clean(expectedDir),
			LocalFolderID:  folderID,
			MaterializedAt: time.Now().UTC().Format(time.RFC3339),
		}
		cfg.CloudProjects[pidKey] = rec
		return rec, true, true
	}
	return device.CloudProjectRecord{}, false, false
}

func ensureLocalFolderEntry(cfg *device.Config, dir, preferredName string) int {
	clean := filepath.Clean(dir)
	now := time.Now().Unix()
	name := strings.TrimSpace(preferredName)
	if name == "" {
		name = filepath.Base(clean)
	}
	for i := range cfg.LocalFolders {
		if sameWorkspacePath(cfg.LocalFolders[i].Path, clean) {
			if cfg.LocalFolders[i].Name == "" {
				cfg.LocalFolders[i].Name = name
			}
			return cfg.LocalFolders[i].ID
		}
	}
	nextID := -1
	for _, folder := range cfg.LocalFolders {
		if folder.ID <= nextID {
			nextID = folder.ID - 1
		}
	}
	cfg.LocalFolders = append(cfg.LocalFolders, device.LocalFolder{
		ID:           nextID,
		Path:         clean,
		Name:         name,
		LastOpenedAt: now,
	})
	return nextID
}

func removeLocalFolderIfMatching(cfg *device.Config, id int, dir string) {
	kept := make([]device.LocalFolder, 0, len(cfg.LocalFolders))
	for _, f := range cfg.LocalFolders {
		if f.ID == id && sameWorkspacePath(f.Path, dir) {
			continue
		}
		kept = append(kept, f)
	}
	cfg.LocalFolders = kept
}
