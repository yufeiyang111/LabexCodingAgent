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
  `unknown_command`、`unexpected_payload`、`window_host_unavailable`、`service_stopping`、`protocol_error`、
  `service_unavailable`、`service_access_denied`、`service_not_responding`、`connect_failed`、
  `internal_error`。
- **连接阶段四个结果互不等价**，launcher 只在 `service_unavailable` 时才允许启动新的 service：
  - `service_unavailable`：端点上没有任何监听者。
  - `service_access_denied`：端点拒绝当前用户访问（已有 service，不可另起）。
  - `service_not_responding`：端点存在但没有应答（已有 service，不可另起）。
  - `connect_failed`：无法归类的连接失败（同样不可另起）。
- 版本不兼容、帧格式错误等协议错误同样表示端点上已有 service：launcher 报错退出，
  不会启动第二个实例。
- **`service_status` 返回 `pid`**：service 进程的 OS 进程 ID。launcher 用它确认端点上的
  service 就是自己刚启动的子进程；两个 launcher 可能同时判定「无 service」并各自启动一个，
  只有一个能取得 runtime 锁，另一个靠 `pid` 认出响应者不是自己的子进程，因此不得关闭它。
- **`service_status` 还返回运行态投影**：`paired`、`paired_known`、`connection_state`
  （`unknown` / `unpaired` / `connecting` / `connected` / `retry` / `pending` / `revoked` /
  `protocol` / `error`），以及可恢复错误的 `error_code` / `error_message`。
  投影只含这些脱敏字段：不含 refresh token、session ticket、凭据内容、任何本机路径或
  UI capability。
- **`paired_known` 区分「未配对」与「暂时无法确认」**：
  - `paired_known=false` 表示读凭据库从未成功过，`paired=false` 不代表未配对，
    调用方不得据此提示重新配对；
  - `paired_known=true` + `paired=false` 才是已确认未配对；
  - `credential_refresh_failed=true` 表示已配对但最近一次刷新凭据失败，
    `paired` 保持最近已知值。
- **重复 `shutdown` 幂等**：短时间内多条连接（含并发）发 `shutdown` 只触发一次退出 handler。
- 对端中途断开或帧结构已无法同步时，服务端直接回收该连接，不影响其他连接。

### 端点

| 平台 | 端点 | 权限 |
|---|---|---|
| Windows | 命名管道 `\\.\pipe\labex-agent-desktop-<stateDir 摘要>` | SDDL `D:P(A;;GA;;;<当前用户 SID>)`：仅当前交互用户，无 Everyone/Users/Network |
| Linux | `<XDG_RUNTIME_DIR>/labex-agent/<摘要>/desktop.sock`；无该变量时 `<stateDir>/ipc/desktop.sock` | 目录 `0700`、socket `0600` |

依赖：Windows 命名管道使用 `github.com/Microsoft/go-winio v0.6.2`（MIT）；
Linux Unix domain socket 只用标准库。`golang.org/x/sys` 保持 `v0.27.0`。

## desktop-service 生命周期（G2）

`desktop-service` 是唯一后台 owner：它先取得 daemon-wide runtime 锁，再启动本机 IPC 与
只读状态页，然后才进入凭据 supervisor。

### 凭据 supervisor

- `pair` 仍是唯一凭据写入口，没有 UI 配对表单，也没有 HTTP 写凭据接口。
- service 每 `credentialPollInterval`（2 秒）重新读取同一个 `CredentialStore`，
  因此 `pair` / `unpair` 无需重启 service。
- **只有 `ErrNoCredentials` 表示未配对。** keyring 真实错误投影为 `error` +
  `credential_store_unavailable`，service 保持在线；它不会清除凭据，也不会伪装成未配对。
- **已配对后读凭据失败不改变配对事实。** `paired` 保持最近已知值，并置
  `credential_refresh_failed=true`；启动时首次读取就失败则保持 `paired_known=false`（未知）。
- **凭据未变化时不重建运行时**：身份字段（设备 ID、云端地址）相同且运行时健康时，
  不新建 Channel、不重复申请目录锁、不重启同步运行时。

### 已配对运行时的装配与收尾

凭据、config、bindings、目录锁、`sync.Client`、`device.Channel` 与兜底对账 goroutine
由一个 `pairedRuntime` 统一持有。装配顺序固定，任一失败即反序释放已取得的资源：

```
config → bindings → 目录锁（全有或全无）→ sync.Client → device.Channel
```

`run` / `run --tray` / `tray` 与 `desktop-service` 复用同一套装配与收尾原语
（`materialize` / `pairedRuntime.close`）；旧入口的参数与语义不变。

清理顺序（不能颠倒）：

```
停止接纳新工作 → 取消并 join supervisor（含首轮与 ticker）
  → 停 Channel，等消息处理与 Detach 完成
  → 等在途对账/写盘 → 释放目录锁
```

先放目录锁再等写盘，会让另一个进程在文件仍被写时拿到同一个目录。

**supervisor 生命周期有明确的 join**：`superviseDone` 覆盖首轮同步检查与后续 ticker 轮询；
shutdown 取消后必须等它关闭才继续收尾。这样一轮已经在跑的 supervisor 不可能在 runtime
锁释放后再 materialize 或取得/释放目录锁。shutdown 已完成后不会再启动新的一轮。

**在途同步也计入 shutdown 等待**：每条 `sync.*` 消息处理都通过 `trackWork` 登记到
`workWg`，拒绝发生在 shutdown 开始之后。清理顺序因此是「停 Channel / 等 Detach →
等所有在途同步与写盘 → 放目录锁」，而不是只等一个空 WaitGroup。

**`SyncRunner.Detach` 由 `Channel.Run` 在退出时统一执行**，覆盖正常 `Stop`、上下文取消、
不可恢复关闭与重连断开四种路径；只依赖连接状态回调会让 `Stop` 之后 runner 仍持有 sender。

**fatal 回调绑定其所属运行时**：只有回调对应的 `pairedRuntime` 仍是当前运行时，才允许改写
状态与释放资源。旧运行时的迟到回调在 re-pair / unpair 之后会被丢弃，不会误清理新运行时，
也不会把已回到 `unpaired` 的状态覆盖成 `error`。`pairedRuntime.close` 还会等 fatal 回调
执行完毕，因此「回调完成后」旧运行时才算完全退出。

### 状态转换

| 触发 | 结果 |
|---|---|
| 启动且无凭据 | `unpaired`（`paired_known=true`），IPC 与只读状态可用，不建 Channel、不申请目录锁 |
| 启动首次读凭据就失败 | `unknown`，`paired_known=false`（未知，不是未配对，也不是可操作的凭据库错误） |
| 外部 `pair` 写入凭据 | 下一个轮询周期内建立一次 Channel，取得目录锁，进入 `connecting` → `connected` |
| 外部 `unpair` / 凭据被清除 | 停止 Channel、等 Detach 与在途工作收尾、释放目录锁，投影回 `unpaired` |
| 已配对后读凭据失败 | `error` + `credential_store_unavailable`，`paired` 保持已知值，`credential_refresh_failed=true` |
| 配置/绑定/目录锁/Channel 初始化失败 | `error` + 对应稳定错误码，不残留部分锁，下一周期可重试 |
| 设备被吊销（4401） | 终态 `error` + `device_revoked`；清除被吊销的那份凭据（compare-and-clear），同一凭据不再握手 |
| 协议不兼容（4426） | 终态 `error` + `protocol_incompatible`；保留凭据，同一凭据不再握手 |

**revoked / protocol 是终态**：`supervisor` 不会对同一份凭据重建 Channel。只有凭据身份真的
改变（CLI 重新配对）或 service 重启（例如升级后）才允许再次尝试，这与
`daemon/internal/device/closecodes.go` 的关闭码契约一致。

**revoked 的凭据清除是原子的**：`CredentialStore.ClearIfMatches` 在同一把凭据库锁内比较并
删除，避免「读到旧凭据 → CLI 写入新凭据 → 删掉新凭据」的窗口。清除失败时保持准确的
`paired=true` 事实并显示终态错误，既不谎报未配对，也不再连接这份已吊销凭据。

**终态会锁定只读投影**：`revoked` / `protocol` 之后 `StateHub` 不会因「凭据仍可读」被刷新
回 `connected`，页面不会继续显示旧的在线状态。

**只读页面区分「未知」与「未配对」**：设备 ID 为空时，`paired_known=false` 显示「状态未知」，
只有 `paired_known=true` 且 `paired=false` 才显示「未配对」。`unknown` 使用中性状态色，
不套用错误红。

### service shutdown 顺序

```
同步禁止新同步工作 / IPC 拒绝 open_window（service_stopping） / 只读 HTTP 切为 503
  →（若由 IPC shutdown 触发）将完整成功响应写回客户端后再唤醒主退出循环
  → 取消并 join supervisor（含首轮与 ticker）
  → 停 Channel，等待 Channel.Run、在途 fatal 回调、SyncRunner.Detach 与兜底对账完成
  → 等在途 sync apply 与写盘收尾
  → 关闭本地 HTTP（等 Serve 退出）与本机 IPC（关闭 listener 与活动连接并等 handler 退出）
  → 释放 workspace 目录锁
  → 最后释放 daemon-wide runtime 锁
```

- `desktop.Server` 在写回 `shutdown` 成功响应前同步触发 `StopAccepting`（不关闭 listener），
  写回完整响应后才通过 `Shutdown` 回调通知服务主循环开始排空与收尾。在排空完成之前，
  IPC listener 与既有连接保持不提前关闭；`service_status` 仍可只读返回当前状态，
  而 `open_window` 会返回 `service_stopping` 且不再启动新工作。
- 父 context/系统信号取消以及 `Serve` 异常返回退出同样走同一条有序收尾路径：绝不因
  `Serve` 已退出就跳过排空或 HTTP 关闭而提前放锁。
- `stopAccepting` / `drain` / `releaseLocks` 与 `Server.Close` / `UIServer.Shutdown`
  全部幂等，并发或重复 `shutdown` 不截断响应、不 panic、不重复放锁。

## 当前限制

- **没有窗口宿主。** `desktop-service` 的 `open_window` 返回 `window_host_unavailable`，
  不会假报窗口已打开，也不会回退到系统浏览器。Windows WebView2 host 属于后续阶段，
  Linux app-mode host 同样尚未实现。
- **`desktop-service` 不包含** HTTP 写动作、bootstrap/session、CSRF 防护或前端页面重设计；
  只提供只读状态页与 IPC。
- **没有 Windows GUI launcher，也没有 `desktop-ui`。** `desktop` 是纯 CLI 启动器。
- **`desktop` 启动新 service 时**，若收到 `window_host_unavailable`，会关闭本次新建的 stub service
  并在返回前等到子进程真正退出、runtime 锁可重新取得；若连接的是调用前已存在的 service，
  则不会关闭它。
- **`desktop` 只在探测结果为 `service_unavailable` 时启动新 service**。端点拒绝访问、存在但
  未响应、协议版本不兼容等情况下直接报错退出；启动等待阶段的失败也保留原始错误分类，
  不会统一折算成 `service_unavailable`。
- **服务所有权用 `service_status.pid` 确认**：只有 PID 与自己启动的子进程一致时才允许发送
  `shutdown` 或终止该进程。两个 launcher 并发启动时，未取得 runtime 锁的一方只等自己的
  子进程退出，不会关闭对方的 service。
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
- **Windows/Linux GUI 实机验收未完成。** WebView2 Runtime 缺失安装路径、
  Linux `Target.activateTarget` 前台激活、Ubuntu 24.04 amd64/arm64 与 snap 形态
  都属于 G6/G7 的门槛，当前未执行。

## 目录

| 路径 | 职责 |
|---|---|
| `cmd/labex-daemon/` | CLI 入口：子命令解析、runtime 生命周期组装 |
| `cmd/labex-daemon/desktop_cmd.go` | desktop-service 入口：runtime 锁、IPC、状态页与 cleanup 顺序 |
| `cmd/labex-daemon/desktop_supervisor.go` | 凭据 supervisor：轮询与未配对/运行/错误三态切换 |
| `cmd/labex-daemon/desktop_state.go` | 状态投影切换与分阶段退出（`stopAccepting` / `drain` / `releaseLocks`） |
| `cmd/labex-daemon/desktop_runtime.go` | 已配对运行时的唯一 owner：装配与对称收尾 |
| `cmd/labex-daemon/desktop_launcher.go` | `desktop` 启动器：探测、所有权确认、子进程清理 |
| `cmd/labex-daemon/desktop_status.go` | service 的只读状态投影（身份与绑定来自权威来源） |
| `internal/desktop/` | 本机 IPC 协议、命名管道 / Unix socket 适配、客户端与服务端 |
| `internal/dirlock/` | 目录锁与 daemon-wide runtime 锁（共用 OS 文件锁原语） |
| `internal/device/` | 设备配对、凭据存储、设备通道 |
| `internal/sync/` | 云端变更到本地目录的同步执行 |
| `internal/tray/` | 托盘与本地只读状态面板 |
