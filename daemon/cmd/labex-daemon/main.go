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
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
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
	case "tray":
		err = runTray(os.Args[2:])
	case "desktop":
		err = runDesktop(os.Args[2:])
	case "desktop-service":
		err = runDesktopService(os.Args[2:])
	case "desktop-ui":
		err = runDesktopUI(os.Args[2:])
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
  run        建立并保持与云端的连接（Ctrl+C 退出，加 --tray 启用托盘/本地面板）
             labex-daemon run [--server <URL>] [--tray]
  tray       启动托盘（Windows）与本地只读状态面板并保持连接
             labex-daemon tray [--server <URL>] [--open]
  desktop    连接或启动本机 desktop-service 并请求打开桌面状态窗口
             labex-daemon desktop
  desktop-service  以单实例后台服务方式提供本机 IPC、状态 UI 与窗口宿主管理
             labex-daemon desktop-service
  desktop-ui Linux 内部子进程窗口宿主（仅由 desktop-service 监督启动）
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
	opts, err := parseRunFlags("run", args, false)
	if err != nil {
		return err
	}
	return executeDaemonRuntime(parentCtx, opts)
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
