package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// TestHelperHoldCliLock 在独立子进程里持有一个绑定目录锁，配合 TestRunDaemonRefusesSecondProcessOnSameDirectory 验证真实跨进程互斥。
func TestHelperHoldCliLock(t *testing.T) {
	if os.Getenv("LABEX_CLI_LOCK_HELPER") != "1" {
		return
	}
	stateDir := os.Getenv("LABEX_CLI_LOCK_STATE")
	deviceID := os.Getenv("LABEX_CLI_LOCK_DEVICE")
	dirPath := os.Getenv("LABEX_CLI_LOCK_DIR")
	lock, err := dirlock.Acquire(stateDir, deviceID, dirPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ERR:%v\n", err)
		os.Exit(2)
	}
	fmt.Println("LOCKED")
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
	}
	_ = lock.Unlock()
}

func TestResolveBindingsSupportsRepeatableFlagsAndRejectsDuplicateDirectory(t *testing.T) {
	base := t.TempDir()
	dirA := filepath.Join(base, "proj-a")
	dirB := filepath.Join(base, "proj-b")
	if err := os.MkdirAll(dirA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dirB, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. 多个不同目录正常共存
	bindings, err := resolveBindings(device.Config{}, []string{
		fmt.Sprintf("42=%s", dirA),
		fmt.Sprintf("43=%s", dirB),
	})
	if err != nil {
		t.Fatalf("不同目录多个 --bind 应正常解析，实际失败：%v", err)
	}
	if len(bindings) != 2 {
		t.Fatalf("期望 2 条绑定，实际 %d", len(bindings))
	}

	// 2. 两条绑定指向同一规范路径（含大小写与尾斜杠变化）→ 启动前拒斥并点名两个 projectId
	dupDir := dirA + string(os.PathSeparator) + "."
	if runtime.GOOS == "windows" {
		dupDir = strings.ToUpper(dirA) + "\\"
	}
	_, dupErr := resolveBindings(device.Config{}, []string{
		fmt.Sprintf("42=%s", dirA),
		fmt.Sprintf("43=%s", dupDir),
	})
	if dupErr == nil {
		t.Fatal("同目录重复绑定必须在 resolveBindings 后被拒绝")
	}
	if !strings.Contains(dupErr.Error(), "42") || !strings.Contains(dupErr.Error(), "43") {
		t.Fatalf("错误信息必须明确指出两个冲突 projectId，实际：%v", dupErr)
	}
}

// TestResolveBindingsIgnoresLocalFolders：同步只遍历 config.Bindings。
// config.LocalFolders 是工作台自己的本地文件夹（负数 id），绝不能进同步路径。
func TestResolveBindingsIgnoresLocalFolders(t *testing.T) {
	base := t.TempDir()
	cloudDir := filepath.Join(base, "cloud")
	localDir := filepath.Join(base, "local")
	for _, dir := range []string{cloudDir, localDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	bindings, err := resolveBindings(device.Config{
		Bindings:     []device.Binding{{ProjectID: 42, LocalPath: cloudDir}},
		LocalFolders: []device.LocalFolder{{ID: -1, Path: localDir, Name: "local", LastOpenedAt: 1}},
	}, nil)
	if err != nil {
		t.Fatalf("resolveBindings: %v", err)
	}
	if len(bindings) != 1 || bindings[0].ProjectID != 42 || bindings[0].LocalPath != cloudDir {
		t.Fatalf("同步绑定里只该有云端项目：%+v", bindings)
	}
}

func TestRunDaemonRefusesSecondProcessOnSameDirectoryWithExplicitError(t *testing.T) {
	cfgRoot := t.TempDir()
	t.Setenv("LOCALAPPDATA", cfgRoot)
	t.Setenv("XDG_CONFIG_HOME", cfgRoot)

	workDir := filepath.Join(cfgRoot, "workspace")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	store, _ := useTestKeyringStore(t)
	if err := store.Save(device.Credentials{
		DeviceID:     "dev-cli-lock-1",
		RefreshToken: "tok-1",
		ServerURL:    "http://127.0.0.1:18080",
		DeviceName:   "HOST-LOCK",
	}); err != nil {
		t.Fatal(err)
	}
	stateDir := device.DefaultStateDir()
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestHelperHoldCliLock")
	cmd.Env = append(os.Environ(),
		"LABEX_CLI_LOCK_HELPER=1",
		"LABEX_CLI_LOCK_STATE="+stateDir,
		"LABEX_CLI_LOCK_DEVICE=dev-cli-lock-1",
		"LABEX_CLI_LOCK_DIR="+workDir,
	)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("启动子进程失败：%v", err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()

	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.Contains(line, "LOCKED") {
		t.Fatalf("子进程未成功持锁：%q, err=%v", line, err)
	}

	// 启动第二个 daemon（使用等价路径写法）：必须在进入网络同步前显式报错退出
	variant := workDir + string(os.PathSeparator) + "."
	if runtime.GOOS == "windows" {
		variant = strings.ToUpper(workDir) + "\\"
	}
	runErr := runDaemon([]string{"--bind", fmt.Sprintf("42=%s", variant)})
	if runErr == nil || !strings.Contains(runErr.Error(), "已被另一个 daemon 进程锁定") {
		t.Fatalf("第二个 daemon 指向相同 {device_id, dir} 必须明确报错退出，实际：%v", runErr)
	}
}

type recordedSentMsg struct {
	msgType string
	payload map[string]any
}

type spySyncSender struct {
	msgs []recordedSentMsg
}

func (s *spySyncSender) Send(messageType string, payload any) error {
	raw, _ := json.Marshal(payload)
	var body map[string]any
	_ = json.Unmarshal(raw, &body)
	s.msgs = append(s.msgs, recordedSentMsg{msgType: messageType, payload: body})
	return nil
}

// 验证 syncRunner 遇到错误（如未绑定或目录冲突失败）时向云端上行回报 sync.failed 且透传 trigger 标记。
func TestSyncRunnerReportsFailureViaSyncFailedWithTrigger(t *testing.T) {
	stateDir := t.TempDir()
	client := sync.NewClient(sync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		stateDir, nil)
	sender := &spySyncSender{}
	runner := &syncRunner{client: client}
	runner.Attach(sender)

	payload, _ := json.Marshal(map[string]any{
		"workspace_id":  "42",
		"latest_cursor": 1,
		"trigger":       "auto",
	})
	err := runner.Handle("sync.notify", payload)
	if err == nil {
		t.Fatal("未绑定 workspace 应返回错误")
	}
	found := false
	for _, msg := range sender.msgs {
		if msg.msgType == "sync.failed" && msg.payload["workspace_id"] == "42" && msg.payload["trigger"] == "auto" {
			found = true
			if !strings.Contains(fmt.Sprint(msg.payload["reason"]), "未绑定") {
				t.Fatalf("sync.failed reason 不明确：%v", msg.payload)
			}
		}
	}
	if !found {
		t.Fatalf("未向云端上报 sync.failed（含 trigger=auto），实际消息：%v", sender.msgs)
	}
	_ = base64.StdEncoding
}
