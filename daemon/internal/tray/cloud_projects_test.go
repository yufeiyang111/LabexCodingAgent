package tray

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/account"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

func buildTestZipBytes(t *testing.T, entries map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %q: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %q: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func setupLoggedInAccount(t *testing.T, serverURL, token string) (*account.Service, string, *fakeAccountBackend) {
	t.Helper()
	stateDir := t.TempDir()
	backend := &fakeAccountBackend{entries: map[string]string{}}
	store := &account.Store{Backend: backend, StateDir: stateDir}
	if err := store.Save(account.Session{
		Token:       token,
		ServerURL:   serverURL,
		UserID:      101,
		Username:    "student1",
		DisplayName: "张同学",
	}); err != nil {
		t.Fatalf("store.Save: %v", err)
	}
	svc := account.NewService(store, nil)
	return svc, stateDir, backend
}

func startCloudProjectUIServer(t *testing.T, mgr *CloudProjectManager, stateDir string) (*UIServer, string) {
	t.Helper()
	sessions := NewUISessionManager(UISessionConfig{})
	grant, err := sessions.IssueBootstrap("host-proj", CapabilitySettings, CapabilityWorkspaceRead, CapabilityWorkspaceWrite)
	if err != nil {
		t.Fatalf("IssueBootstrap: %v", err)
	}
	secret, _, err := sessions.ExchangeBootstrap(grant.BootstrapToken)
	if err != nil {
		t.Fatalf("ExchangeBootstrap: %v", err)
	}
	srv, err := StartUIServerWithOptions(NewStateHub(AuthoritativeSources{
		StateDir:   stateDir,
		ConfigPath: configPathForStateDir(stateDir),
	}), UIServerOptions{
		Sessions: sessions,
		Account: &AccountHandlers{
			Projects: func(ctx context.Context) (CloudProjectsResponse, *ActionError) {
				return mgr.List(ctx)
			},
			TransferProject: func(ctx context.Context, req CloudProjectTransferRequest) (CloudProjectTransferResult, *ActionError) {
				return mgr.Transfer(ctx, req.ProjectID)
			},
		},
	})
	if err != nil {
		t.Fatalf("StartUIServerWithOptions: %v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	})
	return srv, secret
}

func TestCloudProjectsDownloadIdempotentReconcileAndStorageChange(t *testing.T) {
	const testToken = "hdr.eyJleHAiOjE5OTk5OTk5OTl9.cloud_proj_secret"
	var exportCalls atomic.Int32
	zipBytes := buildTestZipBytes(t, map[string]string{
		"src/main.go":            "package main\nfunc main() {}\n",
		"README.md":              "# Demo\n",
		"node_modules/a/idx.js":  "skip me",
		".git/config":            "skip git",
	})

	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/api/auth/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0, "data": map[string]any{"userId": 101, "username": "student1"},
			})
		case "/api/student/projects":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"projectId": 42, "projectName": "我的 Demo!", "fileCount": 4, "totalSize": 1024, "status": 1, "createTime": "2026-12-10T12:00:00"},
					{"projectId": 43, "projectName": "第二个项目", "fileCount": 2, "totalSize": 512, "status": 1},
				},
			})
		case "/api/student/projects/archive-limits":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": map[string]any{
					"maxArchiveBytes": 10 << 20, "maxExtractedBytes": 20 << 20, "maxExtractedFiles": 1000,
					"skippedDirectoryNames": []string{"node_modules", ".git"},
				},
			})
		case "/api/student/projects/42/export", "/api/student/projects/43/export":
			exportCalls.Add(1)
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(zipBytes)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer cloud.Close()

	svc, stateDir, _ := setupLoggedInAccount(t, cloud.URL, testToken)
	mgr := NewCloudProjectManager(stateDir, svc, nil)
	srv, secret := startCloudProjectUIServer(t, mgr, stateDir)

	// 1. 初始列表：两个未下载
	code, body, _ := doUIRequest(t, srv, secret, http.MethodGet, "/api/account/projects", nil)
	if code != http.StatusOK || strings.Contains(body, testToken) {
		t.Fatalf("list failed or leaked token: %d %s", code, body)
	}
	var listRes CloudProjectsResponse
	_ = json.Unmarshal([]byte(body), &listRes)
	if len(listRes.Projects) != 2 || listRes.Projects[0].Downloaded || listRes.Projects[1].Downloaded {
		t.Fatalf("expected 2 undownloaded projects: %+v", listRes)
	}

	// 2. 首次下载 42：解压到 <stateDir>/projects/42-我的-Demo，跳过忽略目录，注册负数 localFolderId
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 42})
	if code != http.StatusOK {
		t.Fatalf("transfer 42 failed: %d %s", code, body)
	}
	var trRes CloudProjectTransferResult
	_ = json.Unmarshal([]byte(body), &trRes)
	if trRes.LocalFolderID >= 0 || trRes.AlreadyDownloaded {
		t.Fatalf("unexpected transfer result: %+v", trRes)
	}
	if _, err := os.Stat(filepath.Join(trRes.Dir, "src", "main.go")); err != nil {
		t.Fatalf("expected src/main.go extracted: %v", err)
	}
	if _, err := os.Stat(filepath.Join(trRes.Dir, "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("node_modules must be skipped")
	}

	// 验证可通过既有本地文件夹 workspace API 直接读取文件树
	code, treeBody, _ := doUIRequest(t, srv, secret, http.MethodGet, "/api/workspace/tree?projectId="+strconv.Itoa(trRes.LocalFolderID), nil)
	if code != http.StatusOK || !strings.Contains(treeBody, "README.md") {
		t.Fatalf("downloaded local folder not readable via workspace API: %d %s", code, treeBody)
	}
	// 确认 config.json 已持久化映射与 localFolders
	cfg, _ := device.LoadConfig(configPathForStateDir(stateDir))
	if rec, ok := cfg.CloudProjects["42"]; !ok || rec.LocalFolderID != trRes.LocalFolderID || len(cfg.LocalFolders) != 1 {
		t.Fatalf("config persistence unexpected: %+v", cfg)
	}

	// 3. 重复点击 42：幂等不重新请求 /export
	prevExports := exportCalls.Load()
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 42})
	if code != http.StatusOK || exportCalls.Load() != prevExports {
		t.Fatalf("repeat transfer should be idempotent: code=%d exports=%d->%d body=%s", code, prevExports, exportCalls.Load(), body)
	}

	// 4. 修改 projectStorageDir 后：已下载 42 保持旧位置不变，新下载 43 落入新目录
	fakeReg := &fakeSettingsRegistry{}
	useFakeSettingsRegistry(t, fakeReg)
	newStore := filepath.Join(t.TempDir(), "moved-projects")
	if _, err := ApplySettings(stateDir, SettingsUpdate{ProjectStorageDir: &newStore}); err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	code, body, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 43})
	if code != http.StatusOK {
		t.Fatalf("transfer 43 failed: %d %s", code, body)
	}
	var tr43 CloudProjectTransferResult
	_ = json.Unmarshal([]byte(body), &tr43)
	if !strings.HasPrefix(tr43.Dir, newStore) {
		t.Fatalf("project 43 should download into new storage dir %q, got %q", newStore, tr43.Dir)
	}
	if _, err := os.Stat(filepath.Join(trRes.Dir, "README.md")); err != nil {
		t.Fatalf("existing project 42 must stay in old dir: %v", err)
	}

	// 5. 若删除 43 的映射但目录仍在 -> 列表对账自动补登记不重下；若删除 42 的磁盘目录 -> 对账清理映射回到未下载
	cfg, _ = device.LoadConfig(configPathForStateDir(stateDir))
	delete(cfg.CloudProjects, "43")
	_ = device.SaveConfig(configPathForStateDir(stateDir), cfg)
	_ = os.RemoveAll(trRes.Dir)

	code, body, _ = doUIRequest(t, srv, secret, http.MethodGet, "/api/account/projects", nil)
	if code != http.StatusOK {
		t.Fatalf("reconcile list failed: %d %s", code, body)
	}
	_ = json.Unmarshal([]byte(body), &listRes)
	for _, p := range listRes.Projects {
		if p.ProjectID == 42 && p.Downloaded {
			t.Fatalf("deleted dir 42 should return to undownloaded")
		}
		if p.ProjectID == 43 && !p.Downloaded {
			t.Fatalf("existing dir 43 should backfill mapping automatically")
		}
	}
}

func TestCloudProjectsConcurrencyAndZipSecurityAndCleanup(t *testing.T) {
	const testToken = "hdr.eyJleHAiOjE5OTk5OTk5OTl9.concurrency_secret"
	started := make(chan struct{})
	release := make(chan struct{})
	validZip := buildTestZipBytes(t, map[string]string{"ok.txt": "hello"})
	evilZip := buildTestZipBytes(t, map[string]string{
		"good.txt":       "written-before-evil",
		"../../evil.txt": "escape",
	})

	var activeZip atomic.Value
	activeZip.Store(validZip)

	cloud := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/userinfo":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"userId": 1, "username": "u"}})
		case "/api/student/projects":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code": 0,
				"data": []map[string]any{
					{"projectId": 9, "projectName": "slow-proj"},
					{"projectId": 10, "projectName": "evil-proj"},
				},
			})
		case "/api/student/projects/9/export":
			select {
			case <-started:
			default:
				close(started)
			}
			<-release
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(activeZip.Load().([]byte))
		case "/api/student/projects/10/export":
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(evilZip)
		case "/api/student/projects/archive-limits":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
		}
	}))
	defer cloud.Close()

	svc, stateDir, _ := setupLoggedInAccount(t, cloud.URL, testToken)
	mgr := NewCloudProjectManager(stateDir, svc, nil)
	srv, secret := startCloudProjectUIServer(t, mgr, stateDir)

	// 1. 并发单飞测试
	var wg sync.WaitGroup
	wg.Add(1)
	var firstCode int
	go func() {
		defer wg.Done()
		firstCode, _, _ = doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 9})
	}()
	<-started

	secondCode, secondBody, _ := doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 9})
	if secondCode != http.StatusConflict || !strings.Contains(secondBody, "正在传输") {
		t.Fatalf("concurrent transfer must return 409 正在传输, got %d %s", secondCode, secondBody)
	}
	close(release)
	wg.Wait()
	if firstCode != http.StatusOK {
		t.Fatalf("first transfer expected 200, got %d", firstCode)
	}

	// 2. Zip slip 测试：拒绝解压并完全清理临时/半截文件
	evilCode, evilBody, _ := doUIRequest(t, srv, secret, http.MethodPost, "/api/account/projects/transfer", map[string]int{"projectId": 10})
	if evilCode != http.StatusBadGateway {
		t.Fatalf("zip-slip expected 502, got %d %s", evilCode, evilBody)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "projects", "10-evil-proj")); !os.IsNotExist(err) {
		t.Fatalf("aborted evil project dir must not exist")
	}
	if _, err := os.Stat(filepath.Join(stateDir, "evil.txt")); !os.IsNotExist(err) {
		t.Fatalf("zip slip escaped!")
	}

	// 3. 解压大小上限测试（zip bomb / total limit）
	oversizeDir := filepath.Join(t.TempDir(), "oversize")
	bigZipPath := filepath.Join(t.TempDir(), "big.zip")
	_ = os.WriteFile(bigZipPath, buildTestZipBytes(t, map[string]string{"a.txt": "0123456789012345"}), 0o600)
	tinyLimits := archiveLimitsSpec{MaxArchiveBytes: 1 << 20, MaxExtractedBytes: 8, MaxEntryBytes: 1 << 20, MaxExtractedFiles: 100}
	if err := extractProjectZipSafely(bigZipPath, oversizeDir, tinyLimits); err == nil {
		t.Fatalf("expected oversize extraction to fail")
	}
	if _, err := os.Stat(oversizeDir); !os.IsNotExist(err) {
		t.Fatalf("oversize target dir must be cleaned up")
	}

	// 4. 启动清理：删除残留 .download-*.zip.tmp 与 .extract-*，保留已完成 9-slow-proj
	projRoot := filepath.Join(stateDir, "projects")
	staleZip := filepath.Join(projRoot, cloudProjectTempZipPrefix+"stale"+cloudProjectTempZipSuffix)
	staleExt := filepath.Join(projRoot, cloudProjectTempExtractPrefix+"stale")
	_ = os.WriteFile(staleZip, []byte("tmp"), 0o600)
	_ = os.MkdirAll(staleExt, 0o755)
	_ = os.WriteFile(filepath.Join(staleExt, "partial.txt"), []byte("x"), 0o600)

	CleanupCloudProjectTemps(stateDir)
	if _, err := os.Stat(staleZip); !os.IsNotExist(err) {
		t.Fatalf("stale temp zip must be removed on startup")
	}
	if _, err := os.Stat(staleExt); !os.IsNotExist(err) {
		t.Fatalf("stale extract dir must be removed on startup")
	}
	if _, err := os.Stat(filepath.Join(projRoot, "9-slow-proj", "ok.txt")); err != nil {
		t.Fatalf("completed project must remain intact after temp cleanup: %v", err)
	}
}

// TestRenameDirWithRetryToleratesExistingTarget 固定 Windows 上改名被瞬时占用后的兜底语义：
// 目标目录已就绪时视为成功并清掉临时目录，而不是把已落盘的项目报成失败。
func TestRenameDirWithRetryToleratesExistingTarget(t *testing.T) {
	root := t.TempDir()
	tempDir := filepath.Join(root, "extract-temp")
	targetDir := filepath.Join(root, "42-demo")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		t.Fatalf("mkdir temp: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempDir, "partial.txt"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write temp file: %v", err)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	if err := renameDirWithRetry(tempDir, targetDir); err != nil {
		t.Fatalf("existing target must be treated as ready: %v", err)
	}
	if _, err := os.Stat(tempDir); !os.IsNotExist(err) {
		t.Fatalf("temp extract dir must be removed once target is ready")
	}
	if _, err := os.Stat(targetDir); err != nil {
		t.Fatalf("target dir must stay: %v", err)
	}
}
