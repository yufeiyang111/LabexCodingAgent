package tray

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
)

type rootsFixture struct {
	*workspaceFixture
	configPath string
	localDir   string
	missingDir string
}

// newRootsFixture 起一个带真实 config.json 的工作台夹具：云端绑定 42 → cloudRoot。
// localDir 一定存在，missingDir 一定不存在；用例自己用 saveConfig 写要测的 localFolders。
func newRootsFixture(t *testing.T) *rootsFixture {
	t.Helper()
	base := t.TempDir()
	cloudRoot := filepath.Join(base, "cloud")
	localDir := filepath.Join(base, "local")
	missingDir := filepath.Join(base, "missing")
	for _, dir := range []string{cloudRoot, localDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("MkdirAll %s: %v", dir, err)
		}
	}
	configPath := filepath.Join(base, "config.json")

	f := newWorkspaceFixtureWithSources(t, cloudRoot, AuthoritativeSources{
		DaemonVersion: "v-test",
		ConfigPath:    configPath,
		ReadBindings: func() ([]BindingStatus, error) {
			return []BindingStatus{{ProjectID: 42, LocalPath: cloudRoot, Cursor: 7}}, nil
		},
	})
	fixture := &rootsFixture{
		workspaceFixture: f,
		configPath:       configPath,
		localDir:         localDir,
		missingDir:       missingDir,
	}
	fixture.saveConfig(t, device.Config{})
	return fixture
}

func (f *rootsFixture) saveConfig(t *testing.T, config device.Config) {
	t.Helper()
	if err := device.SaveConfig(f.configPath, config); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
}

func (f *rootsFixture) post(t *testing.T, path, body string, cookies ...*http.Cookie) (*http.Response, string) {
	t.Helper()
	return doJSONPost(t, f.srv.URL()+path, "", f.origin, "application/json", body, cookies...)
}

func jsonString(value string) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func TestWorkspaceListReturnsCloudAndLocalSortedByLastOpened(t *testing.T) {
	f := newRootsFixture(t)
	f.saveConfig(t, device.Config{
		LocalFolders: []device.LocalFolder{
			{ID: -1, Path: f.localDir, Name: "local", LastOpenedAt: 100},
			{ID: -2, Path: f.missingDir, Name: "gone", LastOpenedAt: 200},
		},
	})
	cookie := f.readCookie(t)

	resp, body := doJSONGet(t, f.srv.URL()+"api/workspaces", f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/workspaces 必须 200：%d %s", resp.StatusCode, body)
	}
	var list WorkspaceList
	if err := json.Unmarshal([]byte(body), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}

	if len(list.Cloud) != 1 || list.Cloud[0].ProjectID != 42 || !list.Cloud[0].Exists {
		t.Fatalf("云端条目不对：%+v", list.Cloud)
	}
	if len(list.Local) != 2 {
		t.Fatalf("本地条目数不对：%+v", list.Local)
	}
	// 按 lastOpenedAt 倒序：200 在前。
	if list.Local[0].ID != -2 || list.Local[1].ID != -1 {
		t.Fatalf("本地条目必须按最近打开倒序：%+v", list.Local)
	}
	if list.Local[0].Exists {
		t.Fatalf("不存在的目录必须 exists=false：%+v", list.Local[0])
	}
	if !list.Local[1].Exists {
		t.Fatalf("存在的目录必须 exists=true：%+v", list.Local[1])
	}
}

func TestWorkspaceLocalFolderAddValidatesAndReusesExistingID(t *testing.T) {
	f := newRootsFixture(t)
	cookie := f.writeCookie(t)

	resp, body := f.post(t, "api/workspaces/local/add", `{"path":`+jsonString(f.localDir)+`}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("登记本地目录必须 200：%d %s", resp.StatusCode, body)
	}
	var added WorkspaceLocalEntry
	if err := json.Unmarshal([]byte(body), &added); err != nil {
		t.Fatalf("decode added: %v", err)
	}
	if added.ID != -1 || added.Path != filepath.Clean(f.localDir) || added.Name != filepath.Base(f.localDir) {
		t.Fatalf("登记结果不对：%+v", added)
	}
	if added.LastOpenedAt <= 0 || !added.Exists {
		t.Fatalf("登记结果缺时间或存在标记：%+v", added)
	}

	// 同一目录换一种写法（Windows 上大小写与尾斜杠）：复用原 id。
	variant := f.localDir + string(os.PathSeparator)
	if runtime.GOOS == "windows" {
		variant = strings.ToUpper(f.localDir) + `\`
	}
	resp, body = f.post(t, "api/workspaces/local/add", `{"path":`+jsonString(variant)+`}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("同路径重复登记必须 200：%d %s", resp.StatusCode, body)
	}
	var again WorkspaceLocalEntry
	if err := json.Unmarshal([]byte(body), &again); err != nil {
		t.Fatalf("decode again: %v", err)
	}
	if again.ID != added.ID {
		t.Fatalf("同路径必须复用原 id：%d（期望 %d）", again.ID, added.ID)
	}

	// 第二个目录拿 -2：负数 id 之间也不冲突。
	resp, body = f.post(t, "api/workspaces/local/add", `{"path":`+jsonString(f.root)+`}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("第二个目录必须 200：%d %s", resp.StatusCode, body)
	}
	var second WorkspaceLocalEntry
	if err := json.Unmarshal([]byte(body), &second); err != nil {
		t.Fatalf("decode second: %v", err)
	}
	if second.ID != -2 {
		t.Fatalf("第二个本地文件夹必须是 -2：%+v", second)
	}

	// 拒绝路径：空、相对路径、不存在、不是目录。
	file := filepath.Join(f.localDir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	for _, tc := range []struct {
		name string
		path string
		code string
		want int
	}{
		{"空路径", "", "invalid_request", http.StatusBadRequest},
		{"相对路径", "relative/dir", "invalid_path", http.StatusBadRequest},
		{"不存在", f.missingDir, "not_found", http.StatusNotFound},
		{"不是目录", file, "not_a_directory", http.StatusBadRequest},
	} {
		resp, body = f.post(t, "api/workspaces/local/add", `{"path":`+jsonString(tc.path)+`}`, cookie)
		if resp.StatusCode != tc.want || !strings.Contains(body, tc.code) {
			t.Fatalf("%s 必须 %d %s：%d %s", tc.name, tc.want, tc.code, resp.StatusCode, body)
		}
	}

	// 被拒的请求不得写盘：config.json 里只有前面成功登记的两条。
	config, err := device.LoadConfig(f.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(config.LocalFolders) != 2 {
		t.Fatalf("被拒请求不得写配置：%+v", config.LocalFolders)
	}
}

func TestWorkspaceLocalFolderTouchAndRemoveKeepDiskContent(t *testing.T) {
	f := newRootsFixture(t)
	f.saveConfig(t, device.Config{
		LocalFolders: []device.LocalFolder{{ID: -1, Path: f.localDir, Name: "local", LastOpenedAt: 100}},
	})
	cookie := f.writeCookie(t)
	marker := filepath.Join(f.localDir, "keep.txt")
	if err := os.WriteFile(marker, []byte("keep\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	resp, body := f.post(t, "api/workspaces/local/touch", `{"id":-1}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("touch 必须 200：%d %s", resp.StatusCode, body)
	}
	var touched WorkspaceLocalEntry
	if err := json.Unmarshal([]byte(body), &touched); err != nil {
		t.Fatalf("decode touched: %v", err)
	}
	if touched.LastOpenedAt <= 100 {
		t.Fatalf("touch 必须刷新时间：%+v", touched)
	}

	resp, body = f.post(t, "api/workspaces/local/touch", `{"id":-99}`, cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("touch 未知 id 必须 404：%d %s", resp.StatusCode, body)
	}

	resp, body = f.post(t, "api/workspaces/local/remove", `{"id":-1}`, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("remove 必须 200：%d %s", resp.StatusCode, body)
	}
	config, err := device.LoadConfig(f.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(config.LocalFolders) != 0 {
		t.Fatalf("remove 之后列表必须为空：%+v", config.LocalFolders)
	}
	// 只从列表移除，不删磁盘内容。
	if _, statErr := os.Stat(marker); statErr != nil {
		t.Fatalf("remove 不得删磁盘内容：%v", statErr)
	}

	resp, body = f.post(t, "api/workspaces/local/remove", `{"id":-1}`, cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "not_found") {
		t.Fatalf("remove 未知 id 必须 404：%d %s", resp.StatusCode, body)
	}
}

func TestWorkspaceRootResolvesLocalFolderAndRejectsUnknownID(t *testing.T) {
	f := newRootsFixture(t)
	f.saveConfig(t, device.Config{
		LocalFolders: []device.LocalFolder{{ID: -1, Path: f.localDir, Name: "local", LastOpenedAt: 100}},
	})
	cookie := f.readCookie(t)
	if err := os.WriteFile(filepath.Join(f.localDir, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	resp, body := doJSONGet(t, f.treeURL(-1, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("负数 id 必须解析到本地文件夹：%d %s", resp.StatusCode, body)
	}
	var tree WorkspaceTree
	if err := json.Unmarshal([]byte(body), &tree); err != nil {
		t.Fatalf("decode tree: %v", err)
	}
	if len(tree.Entries) != 1 || tree.Entries[0].Name != "a.txt" {
		t.Fatalf("本地文件夹的树不对：%+v", tree.Entries)
	}

	// 路径安全仍然生效：本地文件夹的根同样受 SafeRelPath / ResolveTarget 保护。
	for _, unsafe := range unsafeWorkspacePaths() {
		resp, body = doJSONGet(t, f.treeURL(-1, unsafe, 0, 200), f.origin, cookie)
		if resp.StatusCode != http.StatusBadRequest || !strings.Contains(body, "unsafe_path") {
			t.Fatalf("本地文件夹的非法路径 %q 必须 400 unsafe_path：%d %s", unsafe, resp.StatusCode, body)
		}
	}

	resp, body = doJSONGet(t, f.treeURL(-99, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "workspace_not_bound") {
		t.Fatalf("未知负数 id 必须 404 workspace_not_bound：%d %s", resp.StatusCode, body)
	}
	resp, body = doJSONGet(t, f.treeURL(999, "", 0, 200), f.origin, cookie)
	if resp.StatusCode != http.StatusNotFound || !strings.Contains(body, "workspace_not_bound") {
		t.Fatalf("未知正数 id 必须 404 workspace_not_bound：%d %s", resp.StatusCode, body)
	}
}

func TestWorkspaceRootsEndpointsRequireCapabilityAndOrigin(t *testing.T) {
	f := newRootsFixture(t)
	readOnly := f.readCookie(t)
	write := f.writeCookie(t)

	// GET 只要 workspace-read：只有写权限的会话必须 403。
	writeOnly := f.session(t, CapabilityWorkspaceWrite)
	resp, body := doJSONGet(t, f.srv.URL()+"api/workspaces", f.origin, writeOnly)
	if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
		t.Fatalf("GET 只有写权限必须 403：%d %s", resp.StatusCode, body)
	}

	calls := []struct {
		path string
		body string
	}{
		{"api/workspaces/pick", `{}`},
		{"api/workspaces/local/add", `{"path":` + jsonString(f.localDir) + `}`},
		{"api/workspaces/local/touch", `{"id":-1}`},
		{"api/workspaces/local/remove", `{"id":-1}`},
	}
	for _, call := range calls {
		endpoint := f.srv.URL() + call.path

		resp, body := doJSONPost(t, endpoint, "", f.origin, "application/json", call.body, readOnly)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "insufficient_capability") {
			t.Fatalf("%s 只读会话必须 403：%d %s", call.path, resp.StatusCode, body)
		}

		resp, body = doJSONPost(t, endpoint, "", "", "application/json", call.body, write)
		if resp.StatusCode != http.StatusForbidden || !strings.Contains(body, "forbidden_origin") {
			t.Fatalf("%s 缺 Origin 必须 403：%d %s", call.path, resp.StatusCode, body)
		}

		resp, _ = doJSONPost(t, endpoint, "", f.origin, "application/json", call.body)
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s 匿名必须 401：%d", call.path, resp.StatusCode)
		}
	}

	// 被拒请求一条都不许写配置。
	config, err := device.LoadConfig(f.configPath)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(config.LocalFolders) != 0 {
		t.Fatalf("被拒请求不得写配置：%+v", config.LocalFolders)
	}
}

// TestSnapshotBindingsNeverIncludeLocalFolders：状态投影只服务同步与看板，
// 本地文件夹是工作台自己的概念，不得出现在 Snapshot.Bindings 里。
func TestSnapshotBindingsNeverIncludeLocalFolders(t *testing.T) {
	f := newRootsFixture(t)
	f.saveConfig(t, device.Config{
		LocalFolders: []device.LocalFolder{{ID: -1, Path: f.localDir, Name: "local", LastOpenedAt: 100}},
	})
	cookie := f.readCookie(t)
	resp, body := doJSONGet(t, f.srv.URL()+"api/status", f.origin, cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/status 必须 200：%d %s", resp.StatusCode, body)
	}
	var snap Snapshot
	if err := json.Unmarshal([]byte(body), &snap); err != nil {
		t.Fatalf("decode snapshot: %v", err)
	}
	for _, binding := range snap.Bindings {
		if binding.ProjectID < 0 {
			t.Fatalf("本地文件夹不得进 Snapshot.Bindings：%+v", snap.Bindings)
		}
	}
	if len(snap.Bindings) != 1 || snap.Bindings[0].ProjectID != 42 {
		t.Fatalf("Snapshot.Bindings 只该有云端绑定：%+v", snap.Bindings)
	}
}
