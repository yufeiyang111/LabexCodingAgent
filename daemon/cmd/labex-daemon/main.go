// labex-daemon 是桌面端的常驻进程入口。
//
// 它把三件事串起来：证明自己是谁（配对 / 凭据）、保持在线（WSS 长连接）、
// 按需把云端变更落到本地（internal/sync）。三者之间只通过本文件组装，
// 各自不知道对方存在。
//
// 用法：
//
//	labex-daemon pair --server https://host --code ABCD-1234
//	labex-daemon run  --server https://host [--bind 42=D:\work\proj]
//	labex-daemon status
//	labex-daemon unpair
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/applier"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync/transport"
)

// version 由构建命令通过 -ldflags "-X main.version=<tag>" 注入；
// 未注入时的本地构建由 resolveVersion 退回模块构建元信息或 "dev"，不硬编码发布号。
var version string

func resolveVersion() string {
	if v := strings.TrimSpace(version); v != "" {
		return v
	}
	if info, ok := debug.ReadBuildInfo(); ok {
		if v := strings.TrimSpace(info.Main.Version); v != "" && v != "(devel)" {
			return v
		}
	}
	return "dev"
}

func main() {
	device.DaemonVersion = resolveVersion()
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "pair":
		err = runPair(os.Args[2:])
	case "run":
		err = runDaemon(os.Args[2:])
	case "status":
		err = runStatus(os.Args[2:])
	case "unpair":
		err = runUnpair(os.Args[2:])
	case "--version", "-version", "version":
		fmt.Printf("labex-daemon %s\n", device.EffectiveDaemonVersion())
		return
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "未知子命令：%s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误："+err.Error())
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `labex-daemon —— LabexAgent 桌面端常驻进程

子命令：
  pair       用网页生成的配对码注册本机
             labex-daemon pair --server <URL> --code <CODE>
  run        建立并保持与云端的连接（Ctrl+C 退出）
             labex-daemon run [--server <URL>]
  status     显示版本号、本机配对状态与配置文件位置
  unpair     删除本机凭据（服务端设备记录不会自动撤销）
  --version  显示当前构建版本号
`)
}

// runPair 用配对码注册本机并落盘凭据。
func runPair(args []string) error {
	flags := flag.NewFlagSet("pair", flag.ContinueOnError)
	server := flags.String("server", "", "云端根地址，例如 https://labex.example.com")
	code := flags.String("code", "", "网页生成的 8 位配对码")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *server == "" || *code == "" {
		return errors.New("--server 与 --code 都是必需的")
	}

	client := &device.PairingClient{BaseURL: *server}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	credentials, err := client.Pair(ctx, *code)
	if err != nil {
		return err
	}
	store := &device.CredentialStore{Path: device.DefaultCredentialPath()}
	if err := store.Save(credentials); err != nil {
		return err
	}
	fmt.Printf("配对成功。\n  设备 ID：%s\n  凭据：%s\n", credentials.DeviceID, store.Path)
	fmt.Println("下一步：打开网页「设备管理」点击「确认添加」，然后运行 labex-daemon run")
	return nil
}

// runDaemon 建立连接并保持，直到收到中断信号或被吊销。
func runDaemon(args []string) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	server := flags.String("server", "", "覆盖配置里的云端地址")
	verbose := flags.Bool("verbose", false, "打印每条收到的消息类型")
	bind := flags.String("bind", "", "临时绑定 workspace 到本地目录，格式 42=D:\\work\\proj（可重复）")
	if err := flags.Parse(args); err != nil {
		return err
	}

	store := &device.CredentialStore{}
	credentials, err := store.Load()
	if err != nil {
		if errors.Is(err, device.ErrNoCredentials) {
			return errors.New("本机尚未配对，请先运行 labex-daemon pair")
		}
		return err
	}
	serverURL := *server
	if serverURL == "" {
		serverURL = credentials.ServerURL
	}
	if serverURL == "" {
		return errors.New("没有云端地址：请用 --server 指定，或重新配对")
	}

	config, err := device.LoadConfig("")
	if err != nil {
		return err
	}
	bindings, err := resolveBindings(config, *bind)
	if err != nil {
		return err
	}
	stateDir, err := daemonStateDir()
	if err != nil {
		return err
	}
	syncClient := sync.NewClient(sync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		stateDir, bindings)
	syncClient.Downloader = &transport.Downloader{DeviceID: credentials.DeviceID}
	// FR-P-01：每页应用完输出一行固定格式的分段耗时，便于脚本解析与复盘瓶颈。
	syncClient.OnTimings = func(workspaceID string, timings sync.PhaseTimings, total time.Duration, files int) {
		fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"),
			sync.TimingsLine(workspaceID, files, timings, total))
	}

	channel, err := device.NewChannel(device.ChannelConfig{
		ServerURL:   serverURL,
		Credentials: credentials,
		OnStateChange: func(state, detail string) {
			fmt.Printf("[%s] %s %s\n", time.Now().Format("15:04:05"), state, detail)
			if state == device.StateConnected && len(bindings) > 0 {
				// 连上就主动对账一次：离线期间的 sync.notify 可能已经过期或被丢弃，
				// 而按游标拉取不依赖任何通知（FR-T-05 的兜底路径）。
				//
				// 这里不并发发起多个 Pull：同一 workspace 同时只有一个同步在跑，
				// 而连发会让云端把第一批判成「进行中」并丢弃后续请求。
				go reconcile(syncClient, bindings)
			}
		},
		OnMessage: func(messageType string, payload json.RawMessage) {
			if *verbose {
				fmt.Printf("[%s] ← %s %s\n", time.Now().Format("15:04:05"),
					messageType, truncate(string(payload), 200))
			}
		},
	})
	if err != nil {
		return err
	}
	channel.WithSyncRunner(syncRunner{syncClient})

	ctx, cancel := signal.NotifyContext(context.Background(),
		os.Interrupt, syscall.SIGTERM)
	defer cancel()

	fmt.Printf("连接 %s（设备 %s）…\n", serverURL, credentials.DeviceID)
	if len(bindings) == 0 {
		fmt.Println("提示：尚未绑定本地目录，收到同步通知时会被拒绝。用 --bind 42=D:\\work\\proj 绑定。")
	}
	runErr := channel.Run(ctx)

	// 吊销与协议不兼容是"需要用户动作"的终态，不能静默退出。
	if errors.Is(runErr, device.ErrDeviceRevoked) {
		if err := store.Clear(); err != nil {
			fmt.Fprintln(os.Stderr, "清除本地凭据失败："+err.Error())
		}
		return errors.New("设备已被吊销，本地凭据已清除。请重新配对")
	}
	if errors.Is(runErr, device.ErrProtocolOutOfRange) {
		return errors.New("协议版本不兼容，请升级 labex-daemon")
	}
	return runErr
}

// runStatus 显示版本与本机状态，不需要网络。
func runStatus(args []string) error {
	fmt.Printf("版本：%s\n", device.EffectiveDaemonVersion())
	store := &device.CredentialStore{Path: device.DefaultCredentialPath()}
	fmt.Printf("凭据文件：%s\n", store.Path)
	credentials, err := store.Load()
	if err != nil {
		if errors.Is(err, device.ErrNoCredentials) {
			fmt.Println("状态：未配对")
			return nil
		}
		return err
	}
	fmt.Println("状态：已配对")
	fmt.Printf("  设备 ID：%s\n", credentials.DeviceID)
	fmt.Printf("  云端：%s\n", credentials.ServerURL)
	fmt.Printf("  设备名：%s\n", credentials.DeviceName)

	config, err := device.LoadConfig("")
	if err != nil {
		return err
	}
	fmt.Printf("配置文件：%s\n", device.DefaultConfigPath())
	fmt.Printf("  自动同步：%v\n", config.AutoSync)
	fmt.Printf("  目录绑定：%d 条\n", len(config.Bindings))
	for _, binding := range config.Bindings {
		fmt.Printf("    project %d → %s\n", binding.ProjectID, binding.LocalPath)
	}
	return nil
}

// runUnpair 删除本地凭据。
//
// 不调用服务端：吊销是"这台设备不能再连"，而解绑本机只是"我不再连了"。
// 混在一起会让"临时换机"也必须去网页吊销一次。
func runUnpair(args []string) error {
	store := &device.CredentialStore{}
	if err := store.Clear(); err != nil {
		return err
	}
	fmt.Println("本地凭据已删除。服务端仍保留该设备记录，如需禁止其接入请在网页吊销。")
	return nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return strings.ToValidUTF8(value[:max], "") + "…"
}

// syncRunner 把 sync.Client 适配成 device.SyncRunner。
//
// 适配层存在的原因：sync.Client 的 HandleMessage 带 context，而通道回调没有；
// 让 sync 包反向依赖 device 的接口会把两个包绑在一起，加一个 context 参数
// 就足够解耦。
type syncRunner struct {
	client *sync.Client
}

func (s syncRunner) Attach(sender device.SyncSender) {
	s.client.Attach(sender)
}

func (s syncRunner) Detach() {
	s.client.Detach()
}

func (s syncRunner) Handle(messageType string, payload json.RawMessage) error {
	ctx, cancel := context.WithTimeout(context.Background(), sync.Timeout)
	defer cancel()
	return s.client.HandleMessage(ctx, messageType, payload)
}

// resolveBindings 合并配置文件与命令行绑定。
//
// 命令行优先：它用于"这次临时指到另一个目录"（排障、演示），
// 不该被写进配置，也不该在下次启动后还生效。
func resolveBindings(config device.Config, cliValue string) ([]sync.Binding, error) {
	byProject := make(map[int]sync.Binding, len(config.Bindings))
	for _, binding := range config.Bindings {
		byProject[binding.ProjectID] = sync.Binding{
			ProjectID: binding.ProjectID,
			LocalPath: binding.LocalPath,
		}
	}
	if cliValue != "" {
		projectID, localPath, err := parseBinding(cliValue)
		if err != nil {
			return nil, err
		}
		byProject[projectID] = sync.Binding{ProjectID: projectID, LocalPath: localPath}
	}
	bindings := make([]sync.Binding, 0, len(byProject))
	for _, binding := range byProject {
		bindings = append(bindings, binding)
	}
	return bindings, nil
}

// parseBinding 解析 "42=D:\work\proj"。
//
// 按第一个 '=' 切：Windows 路径里可能有 '='，而项目 id 一定在等号左边。
func parseBinding(value string) (int, string, error) {
	left, right, found := strings.Cut(value, "=")
	if !found {
		return 0, "", fmt.Errorf("绑定格式应为 <projectId>=<本地目录>，收到 %q", value)
	}
	projectID, err := strconv.Atoi(strings.TrimSpace(left))
	if err != nil || projectID <= 0 {
		return 0, "", fmt.Errorf("绑定里的 projectId 不合法：%q", left)
	}
	localPath := strings.TrimSpace(right)
	if localPath == "" {
		return 0, "", fmt.Errorf("绑定里缺少本地目录")
	}
	return projectID, localPath, nil
}

// reconcile 连上后按游标主动拉一次。
//
// 每个 workspace 串行，且相邻两次之间留间隔：云端对同一 workspace
// 只接受一个进行中的同步，连发会让后面的被判成「进行中」而丢弃。
func reconcile(client *sync.Client, bindings []sync.Binding) {
	ctx := context.Background()
	for index, binding := range bindings {
		if index > 0 {
			time.Sleep(500 * time.Millisecond)
		}
		if err := client.Pull(ctx, fmt.Sprint(binding.ProjectID)); err != nil {
			fmt.Fprintf(os.Stderr, "[sync] workspace %d 拉取失败：%v\n", binding.ProjectID, err)
		}
	}
}

// daemonStateDir 是 journal 与下载缓存的根目录。
func daemonStateDir() (string, error) {
	base := filepath.Dir(device.DefaultCredentialPath())
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", fmt.Errorf("create state dir: %w", err)
	}
	return base, nil
}
