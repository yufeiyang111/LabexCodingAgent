package device

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestConfigLocalFoldersRoundTrip：localFolders 必须原样落盘再读回。
func TestConfigLocalFoldersRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	want := Config{
		ServerURL: "https://labex.example.com",
		Bindings:  []Binding{{ProjectID: 42, LocalPath: `D:\work\proj`, DeviceName: "HOST"}},
		LocalFolders: []LocalFolder{
			{ID: -1, Path: `D:\scratch`, Name: "scratch", LastOpenedAt: 1700000000},
			{ID: -2, Path: `C:\Users\me\Desktop`, LastOpenedAt: 1600000000},
		},
		AutoSync: true,
	}
	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("往返后配置不一致：\n got=%+v\nwant=%+v", got, want)
	}
}

// TestConfigWithoutLocalFoldersStillLoads：旧 config.json 没有 localFolders 字段，
// 必须正常读出来（LocalFolders 为空），不能报错。
func TestConfigWithoutLocalFoldersStillLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	legacy := `{"serverUrl":"https://labex.example.com","bindings":[{"projectId":42,"localPath":"D:\\work"}],"autoSync":false}`
	if err := os.WriteFile(path, []byte(legacy), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("旧配置必须能读：%v", err)
	}
	if len(got.LocalFolders) != 0 {
		t.Fatalf("旧配置不该凭空多出本地文件夹：%+v", got.LocalFolders)
	}
	if len(got.Bindings) != 1 || got.Bindings[0].ProjectID != 42 {
		t.Fatalf("既有绑定必须保留：%+v", got.Bindings)
	}
}

// TestConfigLocalFolderIDsStayNegative：本地文件夹用负数 id，与云端的正 projectId
// 互不冲突——同一个文件里两者并存时不会互相覆盖。
func TestConfigLocalFolderIDsStayNegative(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := SaveConfig(path, Config{
		Bindings:     []Binding{{ProjectID: 1, LocalPath: `D:\one`}},
		LocalFolders: []LocalFolder{{ID: -1, Path: `D:\scratch`}},
	}); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if len(got.Bindings) != 1 || got.Bindings[0].ProjectID != 1 {
		t.Fatalf("云端绑定必须保留：%+v", got.Bindings)
	}
	if len(got.LocalFolders) != 1 || got.LocalFolders[0].ID != -1 {
		t.Fatalf("本地文件夹必须保留且 id 为负：%+v", got.LocalFolders)
	}
	for _, folder := range got.LocalFolders {
		if folder.ID >= 0 {
			t.Fatalf("本地文件夹 id 必须是负数：%+v", folder)
		}
	}
}

func TestConfigProjectStorageAndCloudProjectsRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	want := Config{
		ProjectStorageDir: filepath.Join(dir, "custom-projects"),
		CloudProjects: map[string]CloudProjectRecord{
			"42": {
				Dir:            filepath.Join(dir, "custom-projects", "42-demo"),
				LocalFolderID:  -3,
				MaterializedAt: "2026-12-14T00:00:00Z",
			},
		},
	}
	if err := SaveConfig(path, want); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	got, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("cloudProjects 往返不一致：got=%+v want=%+v", got, want)
	}
	if def := ResolveProjectStorageDir(dir, Config{}); def != DefaultProjectStorageDir(dir) {
		t.Fatalf("空配置应回落默认存储目录，得到 %q", def)
	}
	if custom := ResolveProjectStorageDir(dir, got); custom != want.ProjectStorageDir {
		t.Fatalf("自定义配置未生效：got=%q want=%q", custom, want.ProjectStorageDir)
	}
}
