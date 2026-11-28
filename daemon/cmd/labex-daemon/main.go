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
	"runtime/debug"
	"strings"
	stdsync "sync"
	"syscall"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/dirlock"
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

// openCredentialStore 是本机凭据存储的唯一入口；测试可替换为注入替身后端的 Store。
var openCredentialStore = func() *device.CredentialStore {
	return &device.CredentialStore{}
}

// runPair 用配对码注册本机并将凭据写入操作系统凭据库。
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

	store := openCredentialStore()
	client := &device.PairingClient{BaseURL: *server}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	credentials, err := client.PairAndStore(ctx, *code, store)
	if err != nil {
		return err
	}
	fmt.Printf("配对成功。\n  设备 ID：%s\n  凭据存储：%s\n", credentials.DeviceID, store.Location())
	fmt.Println("下一步：打开网页「设备管理」点击「确认添加」，然后运行 labex-daemon run")
	return nil
}

// runDaemon 建立连接并保持，直到收到中断信号或被吊销。
func runDaemon(args []string) error {
	return runDaemonWithContext(context.Background(), args)
}

func runDaemonWithContext(parentCtx context.Context, args []string) error {
	flags := flag.NewFlagSet("run", flag.ContinueOnError)
	server := flags.String("server", "", "覆盖配置里的云端地址")
	verbose := flags.Bool("verbose", false, "打印每条收到的消息类型")
	var bindFlags stringSliceFlag
	flags.Var(&bindFlags, "bind", "临时绑定 workspace 到本地目录，格式 42=D:\\work\\proj（可重复）")
	if err := flags.Parse(args); err != nil {
		return err
	}

	store := openCredentialStore()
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
	bindings, err := resolveBindings(config, bindFlags)
	if err != nil {
		return err
	}
	stateDir, err := daemonStateDir()
	if err != nil {
		return err
	}
	dirLocks, err := dirlock.AcquireAll(stateDir, credentials.DeviceID, toBindingRefs(bindings))
	if err != nil {
		return fmt.Errorf("目录加锁失败：%w", err)
	}
	defer func() {
		_ = dirLocks.Unlock()
	}()
	syncClient := sync.NewClient(sync.NewEngine(applier.DefaultLimits(), transport.DefaultTransportLimits()),
		stateDir, bindings)
	syncClient.Downloader = &transport.Downloader{DeviceID: credentials.DeviceID}
	// FR-P-01：每页应用完输出一行固定格式的分段耗时，便于脚本解析与复盘瓶颈。
	syncClient.OnTimings = func(workspaceID string, timings sync.PhaseTimings, total time.Duration, files int) {
		fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"),
			sync.TimingsLine(workspaceID, files, timings, total))
	}

	if parentCtx == nil {
		parentCtx = context.Background()
	}
	ctx, cancel := signal.NotifyContext(parentCtx,
		os.Interrupt, syscall.SIGTERM)
	defer cancel()

	var reconcileWg stdsync.WaitGroup
	var channel *device.Channel
	channel, err = device.NewChannel(device.ChannelConfig{
		ServerURL:   serverURL,
		Credentials: credentials,
		OnStateChange: func(state, detail string) {
			fmt.Printf("[%s] %s %s\n", time.Now().Format("15:04:05"), state, detail)
			if state == device.StateConnected && len(bindings) > 0 && channel != nil {
				pendingCount, pendingWS := channel.PendingWorkspaces()
				reconcileWg.Add(1)
				go func() {
					defer reconcileWg.Done()
					reconcilePending(ctx, syncClient, bindings, pendingCount, pendingWS)
				}()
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
	channel.WithSyncRunner(&syncRunner{client: syncClient})

	fmt.Printf("连接 %s（设备 %s）…\n", serverURL, credentials.DeviceID)
	if len(bindings) == 0 {
		fmt.Println("提示：尚未绑定本地目录，收到同步通知时会被拒绝。用 --bind 42=D:\\work\\proj 绑定。")
	}
	runErr := channel.Run(ctx)
	// 先中止并等待兜底对账协程收尾，再执行 defer dirLocks.Unlock()，避免锁释放后仍在写盘。
	cancel()
	reconcileWg.Wait()

	// 吊销与协议不兼容是"需要用户动作"的终态，不能静默退出。
	if errors.Is(runErr, device.ErrDeviceRevoked) {
		if err := store.Clear(); err != nil {
			return fmt.Errorf("设备已被吊销，但清除本地凭据失败：%w。请检查系统凭据库，并在凭据管理器中手动删除该设备条目", err)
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
	store := openCredentialStore()
	fmt.Printf("凭据存储：%s\n", store.Location())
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
	store := openCredentialStore()
	if err := store.Clear(); err != nil {
		return err
	}
	fmt.Printf("本地凭据已从 %s 删除。服务端仍保留该设备记录，如需禁止其接入请在网页吊销。\n", store.Location())
	return nil
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return strings.ToValidUTF8(value[:max], "") + "…"
}
