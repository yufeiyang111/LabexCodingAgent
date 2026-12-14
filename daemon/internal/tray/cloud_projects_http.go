// 唯一职责：云端项目列表/限制/导出流式下载客户端与启动残留临时文件清理。
package tray

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

// CleanupCloudProjectTemps 在进程启动时清理残留的临时下载 zip 与未完成的解压目录，
// 绝不触碰任何已完成的本地项目工作区。
func CleanupCloudProjectTemps(stateDir string) {
	cfgPath := configPathForStateDir(stateDir)
	cfg, _ := device.LoadConfig(cfgPath)
	dirs := []string{device.DefaultProjectStorageDir(stateDir)}
	if resolved := device.ResolveProjectStorageDir(stateDir, cfg); resolved != "" && resolved != dirs[0] {
		dirs = append(dirs, resolved)
	}
	for _, dir := range dirs {
		cleanupTempEntriesInDir(dir)
	}
}

func cleanupTempEntriesInDir(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() && strings.HasPrefix(name, cloudProjectTempZipPrefix) && strings.HasSuffix(name, cloudProjectTempZipSuffix) {
			_ = os.Remove(filepath.Join(dir, name))
			continue
		}
		if entry.IsDir() && strings.HasPrefix(name, cloudProjectTempExtractPrefix) {
			_ = os.RemoveAll(filepath.Join(dir, name))
		}
	}
}

func (m *CloudProjectManager) fetchStudentProjects(ctx context.Context, sess account.Session) ([]studentProjectWire, *ActionError) {
	endpoint := strings.TrimRight(sess.ServerURL, "/") + "/api/student/projects"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "projects_unavailable", Message: "构造项目列表请求失败"}
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return nil, &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "projects_unavailable", Message: "无法连接云端获取项目列表"}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		m.account.InvalidateIfUnauthorized()
		return nil, &ActionError{StatusCode: http.StatusBadRequest, Code: "account_session_expired", Message: "登录已失效，请重新登录"}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &ActionError{StatusCode: http.StatusBadGateway, Code: "projects_unavailable", Message: "云端项目列表接口返回异常"}
	}
	var env struct {
		Code    int                  `json:"code"`
		Message string               `json:"message"`
		Data    []studentProjectWire `json:"data"`
	}
	if decErr := json.NewDecoder(io.LimitReader(resp.Body, cloudProjectMaxMetaBytes)).Decode(&env); decErr != nil {
		return nil, &ActionError{StatusCode: http.StatusBadGateway, Code: "projects_unavailable", Message: "无法解析云端项目列表"}
	}
	if env.Code != 0 {
		return nil, &ActionError{StatusCode: http.StatusBadGateway, Code: "projects_unavailable", Message: "获取云端项目失败"}
	}
	return env.Data, nil
}

func (m *CloudProjectManager) lookupProjectName(ctx context.Context, sess account.Session, projectID int) (string, *ActionError) {
	list, actionErr := m.fetchStudentProjects(ctx, sess)
	if actionErr != nil {
		return "", actionErr
	}
	for _, p := range list {
		if p.ProjectID == projectID {
			return p.ProjectName, nil
		}
	}
	return "", &ActionError{StatusCode: http.StatusNotFound, Code: "project_not_found", Message: "云端不存在该项目"}
}

func (m *CloudProjectManager) fetchLimits(ctx context.Context, sess account.Session) archiveLimitsSpec {
	spec := defaultArchiveLimitsSpec()
	endpoint := strings.TrimRight(sess.ServerURL, "/") + "/api/student/projects/archive-limits"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return spec
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return spec
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return spec
	}
	var env struct {
		Code int `json:"code"`
		Data struct {
			MaxArchiveBytes       int64    `json:"maxArchiveBytes"`
			MaxExtractedBytes     int64    `json:"maxExtractedBytes"`
			MaxExtractedFiles     int      `json:"maxExtractedFiles"`
			SkippedDirectoryNames []string `json:"skippedDirectoryNames"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, cloudProjectMaxMetaBytes)).Decode(&env) != nil || env.Code != 0 {
		return spec
	}
	if env.Data.MaxArchiveBytes > 0 && env.Data.MaxArchiveBytes < spec.MaxArchiveBytes {
		spec.MaxArchiveBytes = env.Data.MaxArchiveBytes
	}
	if env.Data.MaxExtractedBytes > 0 && env.Data.MaxExtractedBytes < spec.MaxExtractedBytes {
		spec.MaxExtractedBytes = env.Data.MaxExtractedBytes
	}
	if env.Data.MaxExtractedFiles > 0 && env.Data.MaxExtractedFiles < spec.MaxExtractedFiles {
		spec.MaxExtractedFiles = env.Data.MaxExtractedFiles
	}
	for _, dir := range env.Data.SkippedDirectoryNames {
		if trimmed := strings.TrimSpace(dir); trimmed != "" {
			spec.SkippedDirs[trimmed] = struct{}{}
		}
	}
	return spec
}

func (m *CloudProjectManager) downloadExportZip(ctx context.Context, sess account.Session, projectID int, storageDir string, maxBytes int64) (string, *ActionError) {
	endpoint := fmt.Sprintf("%s/api/student/projects/%d/export", strings.TrimRight(sess.ServerURL, "/"), projectID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "download_failed", Message: "构造导出下载请求失败"}
	}
	req.Header.Set("Authorization", "Bearer "+sess.Token)
	resp, err := m.httpClient.Do(req)
	if err != nil {
		return "", &ActionError{StatusCode: http.StatusServiceUnavailable, Code: "download_failed", Message: "下载云端项目失败，请检查网络连接"}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		m.account.InvalidateIfUnauthorized()
		return "", &ActionError{StatusCode: http.StatusBadRequest, Code: "account_session_expired", Message: "登录已失效，请重新登录"}
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", &ActionError{StatusCode: http.StatusNotFound, Code: "project_not_found", Message: "云端项目不存在或无权访问"}
	}
	if resp.StatusCode != http.StatusOK {
		return "", &ActionError{StatusCode: http.StatusBadGateway, Code: "download_failed", Message: "云端项目导出失败"}
	}

	tmpFile, err := os.CreateTemp(storageDir, cloudProjectTempZipPrefix+"*"+cloudProjectTempZipSuffix)
	if err != nil {
		return "", &ActionError{StatusCode: http.StatusInternalServerError, Code: "storage_unavailable", Message: "创建临时下载文件失败"}
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	written, copyErr := io.Copy(tmpFile, io.LimitReader(resp.Body, maxBytes+1))
	closeErr := tmpFile.Close()
	if copyErr != nil || closeErr != nil {
		return "", &ActionError{StatusCode: http.StatusBadGateway, Code: "download_failed", Message: "下载项目压缩包时连接中断或写盘失败"}
	}
	if written > maxBytes {
		return "", &ActionError{StatusCode: http.StatusRequestEntityTooLarge, Code: "archive_too_large", Message: "云端项目压缩包超过安全下载上限，已中止"}
	}
	cleanup = false
	return tmpPath, nil
}

func parseRawTimeString(raw json.RawMessage) string {
	var s string
	if len(raw) > 0 && json.Unmarshal(raw, &s) == nil {
		return s
	}
	return ""
}
