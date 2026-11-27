// live-multi-device-check 用真实后端与多条真实 WSS 连接验证多设备目标选择（FR-T-09）：
//
//	b) 两台都在线且均无该项目游标行 → 投给最近绑定的那台，且日志出现明确的隐式选择记录；
//	a) 两台都在线、其中一台有该项目游标行 → 投给有游标行那台（即使另一台绑定更新）；
//	c) 有游标行那台掉线、另一台在线 → 不投给掉线那台（不进离线队列，投给另一台在线设备）。
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	daemonsync "github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

func main() {
	baseURL := flag.String("base", "http://127.0.0.1:8099", "后端根地址")
	token := flag.String("token", "", "用户 JWT")
	projectID := flag.Int("project", 0, "要同步的 project id")
	logPath := flag.String("log", "", "可选：后端日志文件路径，用于自动校验隐式选择日志")
	flag.Parse()
	if *token == "" || *projectID == 0 {
		fail("-token 与 -project 都是必需的")
	}

	workDir, err := os.MkdirTemp("", "labex-live-multi-")
	if err != nil {
		fail(err.Error())
	}
	defer os.RemoveAll(workDir)
	stateDir := filepath.Join(workDir, "state")
	target := filepath.Join(workDir, "project")
	for _, dir := range []string{stateDir, target} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fail(err.Error())
		}
	}

	api := &apiClient{base: *baseURL, token: *token}

	// 注册并连接设备 A、设备 B（B 晚于 A 绑定；测试同秒绑定时 id DESC tie-breaker 也一并覆盖）。
	devA, tokA, err := api.registerAndConfirm("A")
	if err != nil {
		fail(err.Error())
	}
	defer func() { _ = api.revoke(devA) }()

	devB, tokB, err := api.registerAndConfirm("B")
	if err != nil {
		fail(err.Error())
	}
	defer func() { _ = api.revoke(devB) }()

	connA, _, err := dialDevice(*baseURL, devA, tokA, "dev-A")
	if err != nil {
		fail("设备 A WSS 握手：" + err.Error())
	}
	defer connA.Close()
	readerA := startReader(connA)

	connB, _, err := dialDevice(*baseURL, devB, tokB, "dev-B")
	if err != nil {
		fail("设备 B WSS 握手：" + err.Error())
	}
	readerB := startReader(connB)
	fmt.Printf("0. 已建立双设备真实 WSS 连接：devA=%s, devB=%s（devB 最近绑定）\n", devA, devB)

	// 场景 (b)：两台都在线、都无游标行 → 投给最近绑定的 devB。
	logOffset := fileSize(*logPath)
	outB, err := api.trigger(*projectID)
	if err != nil {
		fail("场景 b 触发失败：" + err.Error())
	}
	if outB.Queued || outB.DeviceID != devB {
		fail(fmt.Sprintf("场景 b 应投给最近绑定且在线的 %s（queued=false），实际 %+v", devB, outB))
	}
	if _, err := readerB.waitFor("sync.notify", 5*time.Second); err != nil {
		fail("场景 b 设备 B 未收到 sync.notify：" + err.Error())
	}
	if err := readerA.expectNoNotify(600 * time.Millisecond); err != nil {
		fail("场景 b 设备 A 不应收到通知：" + err.Error())
	}
	if *logPath != "" {
		if err := assertImplicitChoiceLog(*logPath, logOffset, *projectID, devB); err != nil {
			fail("场景 b 日志校验失败：" + err.Error())
		}
	}
	fmt.Printf("b) 通过：双在线无游标 → 投给最近绑定设备 devB=%s（devA 未收到通知）\n", devB)

	// 清理 devB，避免它的 NOTIFIED 会话占用后续测试，并换入更新绑定的 devC 作为“无游标的新机器”。
	_ = connB.Close()
	if err := api.revoke(devB); err != nil {
		fail("撤销 devB：" + err.Error())
	}

	devC, tokC, err := api.registerAndConfirm("C")
	if err != nil {
		fail(err.Error())
	}
	defer func() { _ = api.revoke(devC) }()
	connC, _, err := dialDevice(*baseURL, devC, tokC, "dev-C")
	if err != nil {
		fail("设备 C WSS 握手：" + err.Error())
	}
	defer connC.Close()
	readerC := startReader(connC)

	// 让 devA 完成一次真实同步，写入 (devA, projectID) 游标行并使会话到达 APPLIED 终态。
	clientA := daemonsync.NewClient(
		daemonsync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		stateDir,
		[]daemonsync.Binding{{ProjectID: *projectID, LocalPath: target}})
	senderA := &wsSender{conn: connA}
	clientA.Attach(senderA)
	clientA.Downloader = &transport.Downloader{DeviceID: devA}
	if err := clientA.Pull(nil, fmt.Sprint(*projectID)); err != nil {
		fail("设备 A 发起初始同步失败：" + err.Error())
	}
	if err := pumpIdle(readerA, clientA, 1200*time.Millisecond, 60*time.Second); err != nil {
		fail("设备 A 初始同步失败：" + err.Error())
	}
	if senderA.count("sync.batch.complete") == 0 || senderA.count("sync.applied") == 0 {
		fail("设备 A 初始同步未发出 sync.batch.complete 与 sync.applied")
	}
	if err := waitSessionTerminal(api, *projectID, 10*time.Second); err != nil {
		fail("等待设备 A 会话进入终态：" + err.Error())
	}

	// 场景 (a)：devA（有游标）与 devC（更新绑定但无游标）同时在线 → 投给有游标的 devA。
	outA, err := api.trigger(*projectID)
	if err != nil {
		fail("场景 a 触发失败：" + err.Error())
	}
	if outA.Queued || outA.DeviceID != devA {
		fail(fmt.Sprintf("场景 a 应粘住有游标的 %s，实际 %+v", devA, outA))
	}
	if _, err := readerA.waitFor("sync.notify", 5*time.Second); err != nil {
		fail("场景 a 设备 A 未收到 sync.notify：" + err.Error())
	}
	if err := readerC.expectNoNotify(600 * time.Millisecond); err != nil {
		fail("场景 a 设备 C 不应收到通知：" + err.Error())
	}
	fmt.Printf("a) 通过：双在线且 devA 有游标 → 投给 devA=%s（即使 devC=%s 绑定更新）\n", devA, devC)

	// 场景 (c)：有游标的 devA 掉线、devC 在线 → 不投给掉线 devA（不进离线队列），投给 devC。
	_ = connA.Close()
	if err := waitDeviceOnline(api, devA, false, 5*time.Second); err != nil {
		fail(err.Error())
	}
	if err := waitDeviceOnline(api, devC, true, 5*time.Second); err != nil {
		fail(err.Error())
	}
	outC, err := api.trigger(*projectID)
	if err != nil {
		fail("场景 c 触发失败：" + err.Error())
	}
	if outC.Queued || outC.DeviceID != devC {
		fail(fmt.Sprintf("场景 c 应投给在线 devC=%s 且 queued=false，实际 %+v", devC, outC))
	}
	if _, err := readerC.waitFor("sync.notify", 5*time.Second); err != nil {
		fail("场景 c 设备 C 未收到 sync.notify：" + err.Error())
	}
	// 复连 devA 确认通知没有进入 devA 的离线队列。
	connA2, pendingA, err := dialDevice(*baseURL, devA, tokA, "dev-A")
	if err != nil {
		fail("场景 c 设备 A 复连失败：" + err.Error())
	}
	defer connA2.Close()
	if pendingA != 0 {
		fail(fmt.Sprintf("场景 c 通知不应进入离线 devA 队列，pending_counts=%d", pendingA))
	}
	readerA2 := startReader(connA2)
	if err := readerA2.expectNoNotify(600 * time.Millisecond); err != nil {
		fail("场景 c 复连后的 devA 不应收到补发 sync.notify：" + err.Error())
	}
	fmt.Printf("c) 通过：有游标 devA 掉线 → 改投在线 devC=%s，queued=false，devA 离线队列为 0\n", devC)
	fmt.Println("全部通过：多设备在线目标选择（a/b/c）在真实后端 + 双 WSS 连接下验证一致。")
}

func waitSessionTerminal(api *apiClient, projectID int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		st, err := api.status(projectID)
		if err != nil {
			return err
		}
		if phase, _ := st["phase"].(string); phase == "applied" {
			return nil
		}
		time.Sleep(150 * time.Millisecond)
	}
	return fmt.Errorf("status 未进入 applied")
}

func fileSize(path string) int64 {
	if path == "" {
		return 0
	}
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func assertImplicitChoiceLog(path string, offset int64, projectID int, deviceID string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if int64(len(raw)) > offset {
		raw = raw[offset:]
	}
	chunk := string(raw)
	needle := fmt.Sprintf("SYNC_TARGET_DEVICE_ONLINE_UNBOUND projectId=%d deviceId=%s onlineCount=2 selection=implicit_newest_bound",
		projectID, deviceID)
	if !strings.Contains(chunk, needle) {
		return fmt.Errorf("未在日志增量中找到 %q", needle)
	}
	return nil
}
