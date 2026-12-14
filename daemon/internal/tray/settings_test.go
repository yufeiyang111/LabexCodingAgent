package tray

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeSettingsRegistry struct {
	autoStart      bool
	stateDir       string
	autoStartWrite []bool
	stateDirWrite  []string
	err            error
}

func (f *fakeSettingsRegistry) readAutoStart() (bool, error) { return f.autoStart, f.err }

func (f *fakeSettingsRegistry) writeAutoStart(enabled bool) error {
	if f.err != nil {
		return f.err
	}
	f.autoStart = enabled
	f.autoStartWrite = append(f.autoStartWrite, enabled)
	return nil
}

func (f *fakeSettingsRegistry) writeStateDir(dir string) error {
	if f.err != nil {
		return f.err
	}
	f.stateDir = dir
	f.stateDirWrite = append(f.stateDirWrite, dir)
	return nil
}

func useFakeSettingsRegistry(t *testing.T, fake *fakeSettingsRegistry) {
	t.Helper()
	prev := settingsRegistry
	settingsRegistry = fake
	t.Cleanup(func() { settingsRegistry = prev })
}

func writeFileWithSize(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll %s: %v", path, err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
		t.Fatalf("WriteFile %s: %v", path, err)
	}
}

func newStateDirWithUsage(t *testing.T) string {
	t.Helper()
	stateDir := newStateDirWithoutStats(t)
	writeFileWithSize(t, filepath.Join(stateDir, StatsDBFileName), 200)
	writeFileWithSize(t, filepath.Join(stateDir, StatsDBFileName+"-wal"), 30)
	return stateDir
}

// newStateDirWithoutStats 不预置统计库：需要真实打开统计库的用例自己创建。
func newStateDirWithoutStats(t *testing.T) string {
	t.Helper()
	stateDir := t.TempDir()
	writeFileWithSize(t, filepath.Join(stateDir, "journal", "42.jsonl"), 100)
	writeFileWithSize(t, filepath.Join(stateDir, "journal", "43.jsonl"), 40)
	writeFileWithSize(t, filepath.Join(stateDir, "ui-profile", "EBWebView", "cache.bin"), 500)
	writeFileWithSize(t, filepath.Join(stateDir, "locks", "daemon.lock"), 10)
	// 保持精确 60 字节（满足 940 totalBytes 统计断言）同时作为合法 JSON。
	configPadding := `{"autoSync":false}` + strings.Repeat(" ", 60-len(`{"autoSync":false}`))
	if err := os.WriteFile(filepath.Join(stateDir, "config.json"), []byte(configPadding), 0o600); err != nil {
		t.Fatalf("WriteFile config.json: %v", err)
	}
	return stateDir
}

func TestMeasureStorageUsageCountsFourEntriesAndTotal(t *testing.T) {
	stateDir := newStateDirWithUsage(t)

	usage, err := MeasureStorageUsage(stateDir)
	if err != nil {
		t.Fatalf("MeasureStorageUsage: %v", err)
	}
	if usage.Journal.Bytes != 140 || usage.Journal.Files != 2 {
		t.Fatalf("journal 占用不对：%+v", usage.Journal)
	}
	if usage.Stats.Bytes != 230 || usage.Stats.Files != 2 {
		t.Fatalf("统计库占用必须含 -wal：%+v", usage.Stats)
	}
	if usage.UIProfile.Bytes != 500 || usage.UIProfile.Files != 1 {
		t.Fatalf("UI 缓存占用不对：%+v", usage.UIProfile)
	}
	if usage.Locks.Bytes != 10 || usage.Locks.Files != 1 {
		t.Fatalf("锁文件占用不对：%+v", usage.Locks)
	}
	if usage.TotalBytes != 940 || usage.TotalFiles != 7 {
		t.Fatalf("总占用必须覆盖整个状态目录：%+v", usage)
	}
}

func TestMeasureStorageUsageTreatsMissingEntriesAsEmpty(t *testing.T) {
	usage, err := MeasureStorageUsage(t.TempDir())
	if err != nil {
		t.Fatalf("MeasureStorageUsage: %v", err)
	}
	if usage.TotalBytes != 0 || usage.TotalFiles != 0 || usage.Journal.Files != 0 {
		t.Fatalf("空状态目录必须如实返回 0：%+v", usage)
	}
}

func TestReadSettingsReportsStateDirAutoStartAndUsage(t *testing.T) {
	stateDir := newStateDirWithUsage(t)
	useFakeSettingsRegistry(t, &fakeSettingsRegistry{autoStart: true})

	snapshot, err := ReadSettings(stateDir)
	if err != nil {
		t.Fatalf("ReadSettings: %v", err)
	}
	if snapshot.StateDir != stateDir {
		t.Fatalf("必须如实返回当前状态目录：%+v", snapshot)
	}
	if !snapshot.AutoStart {
		t.Fatalf("自启状态必须来自注册表：%+v", snapshot)
	}
	if snapshot.AutoStartSupported != autoStartSupported || snapshot.StateDirSupported != stateDirSupported {
		t.Fatalf("平台能力标记不对：%+v", snapshot)
	}
	if snapshot.Usage.TotalBytes != 940 {
		t.Fatalf("设置快照必须带占用：%+v", snapshot.Usage)
	}
}

func TestApplySettingsWritesAutoStartWithoutRestart(t *testing.T) {
	fake := &fakeSettingsRegistry{}
	useFakeSettingsRegistry(t, fake)
	enabled := true

	result, err := ApplySettings(t.TempDir(), SettingsUpdate{AutoStart: &enabled})
	if !autoStartSupported {
		var actionErr *ActionError
		if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 || actionErr.Code != "unsupported_platform" {
			t.Fatalf("非支持平台必须 400 unsupported_platform，实际 %v", err)
		}
		if len(fake.autoStartWrite) != 0 {
			t.Fatalf("不支持开机自启时不得写注册表：%+v", fake.autoStartWrite)
		}
		return
	}
	if err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	if len(fake.autoStartWrite) != 1 || !fake.autoStartWrite[0] {
		t.Fatalf("自启必须写注册表：%+v", fake.autoStartWrite)
	}
	if len(fake.stateDirWrite) != 0 {
		t.Fatalf("只改自启时不得写存储位置：%+v", fake.stateDirWrite)
	}
	if result.RestartRequired {
		t.Fatalf("自启不需要重启：%+v", result)
	}
}

func TestApplySettingsWritesStateDirAndRequiresRestart(t *testing.T) {
	fake := &fakeSettingsRegistry{}
	useFakeSettingsRegistry(t, fake)
	newDir := filepath.Join(t.TempDir(), "moved")

	result, err := ApplySettings(t.TempDir(), SettingsUpdate{StateDir: &newDir})
	if !stateDirSupported {
		var actionErr *ActionError
		if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 || actionErr.Code != "unsupported_platform" {
			t.Fatalf("非支持平台必须 400 unsupported_platform，实际 %v", err)
		}
		if len(fake.stateDirWrite) != 0 {
			t.Fatalf("不支持修改存储位置时不得写注册表：%+v", fake.stateDirWrite)
		}
		return
	}
	if err != nil {
		t.Fatalf("ApplySettings: %v", err)
	}
	if len(fake.stateDirWrite) != 1 || fake.stateDirWrite[0] != newDir {
		t.Fatalf("存储位置必须写注册表：%+v", fake.stateDirWrite)
	}
	if !result.RestartRequired || !strings.Contains(result.Message, "重启") {
		t.Fatalf("改存储位置必须提示重启：%+v", result)
	}
}

func TestApplySettingsRejectsRelativeStateDirAndEmptyUpdate(t *testing.T) {
	fake := &fakeSettingsRegistry{}
	useFakeSettingsRegistry(t, fake)
	relative := "relative\\path"

	_, err := ApplySettings(t.TempDir(), SettingsUpdate{StateDir: &relative})
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 || actionErr.Code != "invalid_request" {
		t.Fatalf("相对路径必须 400 invalid_request，实际 %v", err)
	}
	if len(fake.stateDirWrite) != 0 {
		t.Fatalf("非法路径不得写注册表：%+v", fake.stateDirWrite)
	}

	if _, err := ApplySettings(t.TempDir(), SettingsUpdate{}); !errors.As(err, &actionErr) {
		t.Fatalf("空更新必须报错，实际 %v", err)
	}
}

func TestApplySettingsMapsRegistryFailure(t *testing.T) {
	useFakeSettingsRegistry(t, &fakeSettingsRegistry{err: errors.New("registry locked")})
	enabled := true

	_, err := ApplySettings(t.TempDir(), SettingsUpdate{AutoStart: &enabled})
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.StatusCode != 500 {
		t.Fatalf("注册表失败必须映射成稳定错误，实际 %v", err)
	}
	if strings.Contains(actionErr.Message, "registry locked") {
		t.Fatalf("错误消息不得回显底层细节：%q", actionErr.Message)
	}
}

func TestCleanStorageDeletesStatsHistoryByScope(t *testing.T) {
	stateDir := newStateDirWithoutStats(t)
	store, err := OpenStatsStore(filepath.Join(stateDir, StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	now := time.Now()
	for _, startedAt := range []time.Time{now.Add(-100 * 24 * time.Hour), now.Add(-40 * 24 * time.Hour), now} {
		if err := store.Record(okStatsRow(startedAt, 1, time.Millisecond)); err != nil {
			t.Fatalf("Record: %v", err)
		}
	}

	result, err := CleanStorage(stateDir, store, StorageCleanRequest{Target: "stats", Scope: "90d"})
	if err != nil {
		t.Fatalf("CleanStorage(90d): %v", err)
	}
	if result.RemovedRows != 1 {
		t.Fatalf("90 天前应删除 1 行：%+v", result)
	}

	result, err = CleanStorage(stateDir, store, StorageCleanRequest{Target: "stats", Scope: "all"})
	if err != nil {
		t.Fatalf("CleanStorage(all): %v", err)
	}
	if result.RemovedRows != 2 {
		t.Fatalf("全部清理应删除剩余 2 行：%+v", result)
	}
	summary, err := store.Summary()
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if summary.Total != 0 {
		t.Fatalf("清理后统计必须归零：%+v", summary)
	}
	if result.Usage.TotalBytes == 0 {
		t.Fatalf("清理结果必须带重新统计的占用：%+v", result.Usage)
	}
}

func TestCleanStorageRejectsUnknownScopeAndTarget(t *testing.T) {
	stateDir := newStateDirWithoutStats(t)
	store, err := OpenStatsStore(filepath.Join(stateDir, StatsDBFileName))
	if err != nil {
		t.Fatalf("OpenStatsStore: %v", err)
	}
	defer func() { _ = store.Close() }()

	for _, req := range []StorageCleanRequest{
		{Target: "stats"},
		{Target: "stats", Scope: "7d"},
		{Target: "unknown"},
	} {
		_, err := CleanStorage(stateDir, store, req)
		var actionErr *ActionError
		if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 {
			t.Fatalf("非法清理请求必须 400：%+v -> %v", req, err)
		}
	}
}

func TestCleanStorageRefusesUICacheWhileWindowIsOpen(t *testing.T) {
	stateDir := newStateDirWithUsage(t)
	lockfile := filepath.Join(stateDir, "ui-profile", "EBWebView", "lockfile")
	writeFileWithSize(t, lockfile, 8)

	_, err := CleanStorage(stateDir, nil, StorageCleanRequest{Target: "ui-cache"})
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.StatusCode != 409 || actionErr.Code != "ui_cache_busy" {
		t.Fatalf("窗口开着时必须 409 ui_cache_busy，实际 %v", err)
	}
	if !strings.Contains(actionErr.Message, "关闭") {
		t.Fatalf("必须提示先关闭所有窗口：%q", actionErr.Message)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, "ui-profile")); statErr != nil {
		t.Fatalf("被占用时不得删除 ui-profile：%v", statErr)
	}
}

func TestCleanStorageRemovesUICacheWhenNoWindowIsOpen(t *testing.T) {
	stateDir := newStateDirWithUsage(t)

	result, err := CleanStorage(stateDir, nil, StorageCleanRequest{Target: "ui-cache"})
	if err != nil {
		t.Fatalf("CleanStorage: %v", err)
	}
	if result.RemovedBytes != 500 {
		t.Fatalf("必须报告删除的字节数：%+v", result)
	}
	if result.Usage.UIProfile.Files != 0 {
		t.Fatalf("清理后 UI 缓存占用必须归零：%+v", result.Usage)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, "ui-profile")); !os.IsNotExist(statErr) {
		t.Fatalf("ui-profile 必须被删除：%v", statErr)
	}
}

func TestCleanStorageNeverDeletesJournal(t *testing.T) {
	stateDir := newStateDirWithUsage(t)

	_, err := CleanStorage(stateDir, nil, StorageCleanRequest{Target: "journal"})
	var actionErr *ActionError
	if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 || actionErr.Code != "unsupported_target" {
		t.Fatalf("journal 不提供清理，必须 400 unsupported_target，实际 %v", err)
	}
	if !strings.Contains(actionErr.Message, "回滚") {
		t.Fatalf("必须说明 journal 是回滚依据：%q", actionErr.Message)
	}
	if _, statErr := os.Stat(filepath.Join(stateDir, "journal", "42.jsonl")); statErr != nil {
		t.Fatalf("journal 必须原样保留：%v", statErr)
	}
}

func TestSettingsProjectStorageDirValidationAndConfigOnly(t *testing.T) {
	fake := &fakeSettingsRegistry{}
	useFakeSettingsRegistry(t, fake)
	stateDir := newStateDirWithoutStats(t)

	// 初始读取应给出默认 <stateDir>/projects 且标记 isDefault=true
	snap, err := ReadSettings(stateDir)
	if err != nil {
		t.Fatalf("ReadSettings: %v", err)
	}
	if !snap.ProjectStorageIsDefault || snap.ProjectStorageDir != filepath.Join(stateDir, "projects") {
		t.Fatalf("默认项目目录不符合预期：%+v", snap)
	}

	// 含 .. 或相对路径必须拒绝，且不写注册表也不写 config
	for _, bad := range []string{"relative\\projects", stateDir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "escape"} {
		_, err := ApplySettings(stateDir, SettingsUpdate{ProjectStorageDir: &bad})
		var actionErr *ActionError
		if !errors.As(err, &actionErr) || actionErr.StatusCode != 400 {
			t.Fatalf("非法项目路径 %q 必须返回 400，实际 %v", bad, err)
		}
	}

	// 合法绝对路径写 config.json、绝不写注册表、也不要求重启
	custom := filepath.Join(t.TempDir(), "cloud-work")
	res, err := ApplySettings(stateDir, SettingsUpdate{ProjectStorageDir: &custom})
	if err != nil {
		t.Fatalf("ApplySettings valid ProjectStorageDir: %v", err)
	}
	if res.ProjectStorageIsDefault || res.ProjectStorageDir != custom || res.RestartRequired {
		t.Fatalf("更新后状态不对：%+v", res)
	}
	if len(fake.stateDirWrite) != 0 {
		t.Fatalf("projectStorageDir 不得写注册表：%+v", fake.stateDirWrite)
	}
	snapAfter, err := ReadSettings(stateDir)
	if err != nil || snapAfter.ProjectStorageIsDefault || snapAfter.ProjectStorageDir != custom {
		t.Fatalf("ReadSettings 未反映新目录：err=%v snap=%+v", err, snapAfter)
	}
}
