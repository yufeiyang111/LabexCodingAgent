package main

import (
	"errors"
	"os"
	stdsync "sync"

	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/device"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/sync"
	"github.com/yufeiyang111/LabexCodingAgent/daemon/internal/tray"
)

// isNoCredentials 报告凭据库是否明确回答「尚未配对」。
//
// 只有 ErrNoCredentials 是未配对；其它错误都是凭据库不可用。
func isNoCredentials(err error) bool {
	return errors.Is(err, device.ErrNoCredentials)
}

// buildServiceStateHub 构造 desktop-service 的只读状态投影。
//
// 身份从同一个 CredentialStore 读取：未配对、凭据库错误与已配对都来自
// 权威来源，不构造假凭据、假项目或假连接。绑定从当前配置读取，游标来自
// 各 workspace 的真实 journal。
//
// 首次读取失败时投影为 unknown（PairedKnown=false），不显示成「未配对」；
// 已确认配对后再读取失败则保留最近已知的 paired 事实。
func buildServiceStateHub(store *device.CredentialStore, stateDir string) *tray.StateHub {
	credLocation := store.Location()
	var known struct {
		stdsync.Mutex
		paired      bool
		pairedKnown bool
	}
	hub := tray.NewStateHub(tray.AuthoritativeSources{
		DaemonVersion: device.EffectiveDaemonVersion(),
		StateDir:      stateDir,
		ConfigPath:    device.DefaultConfigPath(),
		TraySupported: tray.PlatformSupportsNativeTray(),
		ReadIdentity: func() tray.IdentitySnapshot {
			credentials, err := store.Load()
			switch {
			case err == nil:
				known.Lock()
				known.paired = true
				known.pairedKnown = true
				known.Unlock()
				return tray.IdentitySnapshot{
					Paired:             true,
					PairedKnown:        true,
					CredentialLocation: credLocation,
					DeviceID:           credentials.DeviceID,
					DeviceName:         credentials.DeviceName,
					ServerURL:          credentials.ServerURL,
				}
			case isNoCredentials(err):
				known.Lock()
				known.paired = false
				known.pairedKnown = true
				known.Unlock()
				return tray.IdentitySnapshot{Paired: false, PairedKnown: true, CredentialLocation: credLocation}
			default:
				// 凭据库真实错误。
				known.Lock()
				defer known.Unlock()
				return tray.IdentitySnapshot{
					Paired:                  known.paired,
					PairedKnown:             known.pairedKnown,
					NeverRead:               !known.pairedKnown,
					CredentialRefreshFailed: known.pairedKnown,
					CredentialError:         err.Error(),
					CredentialLocation:      credLocation,
				}
			}
		},
		ReadBindings: func() ([]tray.BindingStatus, error) {
			// 只取 config.Bindings：config.LocalFolders 是工作台自己的本地文件夹，
			// 绝不能进同步路径（workspace_roots.go 里的负数 id 只给工作台用）。
			config, err := device.LoadConfig("")
			if err != nil {
				return nil, err
			}
			bindings, err := resolveBindings(config, nil)
			if err != nil {
				return nil, err
			}
			return bindingStatuses(stateDir, bindings), nil
		},
	})
	hub.RefreshFromSources()
	return hub
}

// bindingStatuses 把绑定与真实 journal 游标转成只读视图。
func bindingStatuses(stateDir string, bindings []sync.Binding) []tray.BindingStatus {
	out := make([]tray.BindingStatus, 0, len(bindings))
	for _, binding := range bindings {
		cursor, err := sync.ReadWorkspaceCursor(stateDir, binding.ProjectID)
		item := tray.BindingStatus{
			ProjectID: binding.ProjectID,
			LocalPath: binding.LocalPath,
			Cursor:    cursor,
		}
		if err != nil {
			item.CursorError = err.Error()
		}
		out = append(out, item)
	}
	return out
}

// osGetpid 返回当前进程 ID，供状态投影使用。
func osGetpid() int { return os.Getpid() }
