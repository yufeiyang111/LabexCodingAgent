# labex-daemon

LabexAgent 桌面端常驻进程（Go 独立 module，`go 1.24`）。所有 Go 命令都在 `daemon/` 目录下运行。

```bash
cd daemon
go vet ./...
go test ./internal/... ./cmd/labex-daemon/... -count=1
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=<tag>" ./cmd/labex-daemon
```

## 子命令

| 子命令 | 作用 | 是否持有 runtime 锁 |
|---|---|---|
| `pair --server <URL> --code <CODE>` | 用网页生成的配对码注册本机，凭据写入系统凭据库 | 否 |
| `run [--server <URL>] [--tray] [--bind 42=D:\work\proj]` | 建立并保持与云端的连接，`--tray` 启用托盘/本地面板 | 是 |
| `tray [--server <URL>] [--open]` | 启动托盘（Windows）与本地只读状态面板并保持连接 | 是 |
| `status` | 显示版本号、本机配对状态与配置文件位置 | 否 |
| `unpair` | 删除本机凭据（服务端设备记录不会自动撤销） | 否 |
| `desktop` | 连接或启动本机 `desktop-service` 并请求打开窗口 | 否（短命 launcher） |
| `desktop-service` | 以单实例后台服务方式提供本机 IPC | 是 |

`pair`、`run`、`run --tray`、`tray`、`status`、`unpair` 的参数与语义保持不变。

## daemon-wide runtime 单实例锁

`dirlock.AcquireRuntime(stateDir)` 提供一把与设备、工作区无关的 daemon-wide 锁，锁文件固定为
`<stateDir>/locks/runtime.lock`。

- 它与按 `{device_id, canonicalPath}` 的目录锁（`dirlock.Acquire` / `AcquireAll`）是两把独立的锁：
  前者回答「这台机器上有没有已经在跑的 daemon」，后者回答「这条 workspace 绑定目录有没有别人在同步」。
- 两者复用同一个 OS 原语（Unix `flock(LOCK_EX|LOCK_NB)`、Windows `CreateFile` + `dwShareMode=0`），
  没有第二套平台实现。
- 进程正常退出时显式 `Unlock`；进程崩溃时由内核关闭句柄自动释放，因此不把 PID 文件当成存活证据。
- 锁不可用时 fail closed：`run`、`run --tray`、`tray`、`desktop-service` 返回
  「已有另一个 labex-daemon 实例在运行」，不建立第二条连接。
- `pair` / `status` / `unpair` 是一次性命令，不申请该锁。

## 本机 IPC（launcher ↔ desktop-service）

`internal/desktop` 实现版本化、长度前缀的 JSON 协议，帧格式为「4 字节大端长度前缀 + JSON 负载」。

- **命令枚举只有三个**：`open_window`、`shutdown`、`service_status`。其他命令返回 `unknown_command`。
- **请求帧不携带任何参数**：payload 必须为空，也不允许带 error 字段，否则返回 `unexpected_payload`。
  token、URL、命令、路径都不能经由 IPC 传递。
- **协议版本**：`v` 必须等于 `ProtocolVersion`（当前为 1），否则返回 `version_mismatch`。
- **请求 ID**：非空、不超过 64 字节、不含空白与控制字符，否则返回 `invalid_request_id`；
  响应回显请求 ID 与命令，非法值不回显。
- **帧大小上限**：单个帧不超过 16 KiB。超过上限时服务端只读帧头、不读 body，返回 `frame_too_large`
  后关闭连接。
- **稳定错误码**：`bad_frame`、`frame_too_large`、`version_mismatch`、`invalid_request_id`、
  `unknown_command`、`unexpected_payload`、`window_host_unavailable`、`protocol_error`、
  `service_unavailable`、`service_access_denied`、`service_not_responding`、`connect_failed`、
  `internal_error`。
- **连接阶段三个结果互不等价**，launcher 只在 `service_unavailable` 时才允许启动新的 service：
  - `service_unavailable`：端点上没有任何监听者。
  - `service_access_denied`：端点拒绝当前用户访问（已有 service，不可另起）。
  - `service_not_responding`：端点存在但没有应答（已有 service，不可另起）。
- 对端中途断开或帧结构已无法同步时，服务端直接回收该连接，不影响其他连接。

### 端点

| 平台 | 端点 | 权限 |
|---|---|---|
| Windows | 命名管道 `\\.\pipe\labex-agent-desktop-<stateDir 摘要>` | SDDL `D:P(A;;GA;;;<当前用户 SID>)`：仅当前交互用户，无 Everyone/Users/Network |
| Linux | `<XDG_RUNTIME_DIR>/labex-agent/<摘要>/desktop.sock`；无该变量时 `<stateDir>/ipc/desktop.sock` | 目录 `0700`、socket `0600` |

依赖：Windows 命名管道使用 `github.com/Microsoft/go-winio v0.6.2`（MIT）；
Linux Unix domain socket 只用标准库。`golang.org/x/sys` 保持 `v0.27.0`。

## 当前限制

- **没有窗口宿主。** G1 只交付 IPC 骨架：`desktop-service` 的 `open_window` 返回
  `window_host_unavailable`，不会假报窗口已打开，也不会回退到系统浏览器。
  Windows WebView2 host 属于后续阶段，Linux app-mode host 同样尚未实现。
- **`desktop-service` 不包含**设备通道（WSS）、HTTP UI、StateHub 或同步逻辑；
  它只持有 runtime 锁并提供本机 IPC。
- **没有 Windows GUI launcher，也没有 `desktop-ui`。** `desktop` 是纯 CLI 启动器。
- **`desktop` 启动新 service 时**，若收到 `window_host_unavailable`，会关闭本次新建的 stub service
  并等待其退出、锁释放；若连接的是调用前已存在的 service，则不会关闭它。
- **`desktop` 等待 service 就绪以一次成功的 `service_status` 往返为准**（上限 10 秒），
  不使用固定 sleep。
- **旧二进制不识别 runtime 锁。** 若旧实例没有绑定任何目录，无法靠目录锁发现它；
  安装/升级必须要求用户先正常退出旧 daemon。
- **Windows 命名管道跨用户实际拒绝尚未在第二个本地标准用户或干净 VM 上验收。**
  当前只验证了 SDDL 本身：Windows 能将其解析为合法安全描述符、恰好一条 allow ACE、
  只授予当前用户、且带该 SDDL 的管道可正常创建并服务连接。管道上实际生效的 ACL
  无法在单元测试读取——go-winio 的 listenerRoutine 会让实例持续处于
  `ConnectNamedPipe` 等待态，按名或按句柄打开都会得到 `ERROR_PIPE_BUSY`。
- **Linux 端点与权限只在开发环境验证过**，目标发行版与 snap 形态尚未验证。

## 目录

| 路径 | 职责 |
|---|---|
| `cmd/labex-daemon/` | CLI 入口：子命令解析、runtime 生命周期组装 |
| `internal/desktop/` | 本机 IPC 协议、命名管道 / Unix socket 适配、客户端与服务端 |
| `internal/dirlock/` | 目录锁与 daemon-wide runtime 锁（共用 OS 文件锁原语） |
| `internal/device/` | 设备配对、凭据存储、设备通道 |
| `internal/sync/` | 云端变更到本地目录的同步执行 |
| `internal/tray/` | 托盘与本地只读状态面板 |
