# labex-daemon

LabexAgent 桌面端常驻进程（Go 独立 module，`go 1.25.0`）。所有 Go 命令都在 `daemon/` 目录下运行。

go 指令 1.25.0 起：统计落库依赖 modernc.org/sqlite，纯 Go，不破坏 CGO_ENABLED=0 与 linux/arm64 交叉编译。

```bash
cd daemon
go vet ./...
go test ./internal/... ./cmd/labex-daemon ./cmd/labex-gui -count=1
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=<tag>" ./cmd/labex-daemon
# Windows GUI 宿主/启动器（无控制台窗口）：
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "-H=windowsgui -s -w" ./cmd/labex-gui
```

## 子命令与桌面入口

| 入口 | 作用 | 是否持有 runtime 锁 |
|---|---|---|
| `pair --server <URL> --code <CODE>` | 用网页生成的配对码注册本机，凭据写入系统凭据库 | 否 |
| `run [--server <URL>] [--tray] [--bind 42=D:\work\proj]` | 建立并保持与云端的连接，`--tray` 启用托盘/本地面板 | 是 |
| `tray [--server <URL>] [--open]` | 启动托盘（Windows）与本地面板并保持连接；Windows 接通 UI 窗口宿主 | 是 |
| `status` | 显示版本号、本机配对状态与配置文件位置 | 否 |
| `unpair` | 删除本机凭据（服务端设备记录不会自动撤销） | 否 |
| `desktop` | 连接或启动本机 `desktop-service` 并请求打开窗口 | 否（短命 launcher） |
| `desktop-service` | 以单实例后台服务方式提供本机 IPC、HTTP 与双平台 UI 宿主（Windows 原生托盘） | 是 |
| `desktop-ui`（Linux 内部子进程） | 由 Linux `desktop-service` 创建与监督的 Chrome/Chromium app-mode + CDP 窗口宿主 | 否（归属 owner） |
| `labex-gui`（Windows GUI 子系统） | 桌面/开始菜单快捷方式入口：先预检 WebView2 Runtime，再连接/启动 `desktop-service` 并发起 `OpenWindow` | 否（短命 launcher） |
| `labex-gui --host`（Windows 内部子进程） | 由 `desktop-service` 或 Windows `tray` 创建与监督的唯一 WebView2 窗口宿主（不作为快捷方式） | 否（归属 owner） |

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
| 外部 `unpair` / 凭据被清除 | 停止 Channel、等 Detach 与在途工作收尾、释放目录锁，投影回 `unpaired`（**吊销终态期间除外**：此时 `unpair` 仍保持 `device_revoked`，直到重新配对写入新身份或重启 service，见下） |
| 已配对后读凭据失败 | `error` + `credential_store_unavailable`，`paired` 保持已知值，`credential_refresh_failed=true` |
| 配置/绑定/目录锁/Channel 初始化失败 | `error` + 对应稳定错误码，不残留部分锁，下一周期可重试 |
| 设备被吊销（4401） | 终态 `error` + `device_revoked`；清除被吊销的那份凭据（compare-and-clear），同一凭据不再握手；清除成功后 service 仍停在该终态，不回落 `unpaired` |
| 协议不兼容（4426） | 终态 `error` + `protocol_incompatible`；保留凭据，同一凭据不再握手 |

**revoked / protocol 是终态**：`supervisor` 不会对同一份凭据重建 Channel。只有凭据身份真的
改变（CLI 重新配对）或 service 重启（例如升级后）才允许再次尝试，这与
`daemon/internal/device/closecodes.go` 的关闭码契约一致。

**吊销终态期间执行 `unpair` 不会回到 `unpaired`**：revoked 的凭据由服务自动清除后，
supervisor 下一轮读到 `ErrNoCredentials` 也不会把状态改成 `unpaired`——只要当前错误码仍是
`device_revoked`，终态与错误说明就保持到写入新身份或重启 service
（`keepRevokedTerminalLocked`）。所以状态表里「外部 `unpair` → `unpaired`」只适用于非终态；
protocol 终态保留凭据，`unpair` 清除后仍会正常回到 `unpaired`。

**revoked 的凭据清除是原子的**：`CredentialStore.ClearIfMatches` 在同一把凭据库锁内比较并
删除，避免「读到旧凭据 → CLI 写入新凭据 → 删掉新凭据」的窗口。清除失败时保持准确的
`paired=true` 事实并显示终态错误，既不谎报未配对，也不再连接这份已吊销凭据。

**终态不会被刷新回在线**：`revoked` / `protocol` 之后 `StateHub` 不会因「凭据仍可读」把页面
改回 `connected`。两者在只读页面的落点不同：`protocol` 保留凭据，页面停在 `error` 并显示
协议不兼容；`revoked` 清除凭据后页面推进到 `unpaired`，保留「设备已被吊销，请重新配对」
的说明与配对指引，而 IPC `service_status` 仍报 `error` + `device_revoked`（清除凭据失败时
改为 `credential_store_unavailable` 并保持 `paired=true`）。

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

## 本机 UI HTTP 动作接口与临时 session（G4）

`tray.UIServer` 与 `tray.UISessionManager` 为本地窗口提供受保护的 HTTP 动作接口与进程内临时会话；不新增第二套同步或退出状态，底层复用 `sync.Client` 与 `desktopService` 的 G2/G3 路径。

### 安全与中间件边界

- **监听地址**：仅绑定 `127.0.0.1` 随机端口，静态资源由 Go `embed` 提供。
- **响应头**：统一设置 `Cache-Control: no-store`、`X-Content-Type-Options: nosniff`、`Content-Security-Policy: default-src 'self'; style-src 'self' 'unsafe-inline'`；绝不输出任何 `Access-Control-Allow-*` CORS 授权头。
  - `style-src` 放行 `'unsafe-inline'` 只为 Monaco：它的主题服务在运行时创建 `<style>` 元素写入 token 颜色，拦掉就没有语法高亮（实机验证过）。脚本仍锁在 `'self'`，没有内联脚本、没有 eval、没有外联主机。
- **Host 与 Origin 严格校验**：
  - 全部路由（包含静态资源与 `/api/status`）要求单一且精确匹配的 `Host: 127.0.0.1:<port>`，拒绝空 `Host`、`localhost:<port>` 别名、错误端口和 IPv6 地址。
  - 若请求携带 `Origin`，仅允许唯一值 `http://127.0.0.1:<port>`；所有 `POST /api/*` 写动作强制要求携带该精确 `Origin` 且不接受 `Sec-Fetch-Site` 为 `cross-site` / `same-site` / `none`。
  - 全部路由拒绝 `OPTIONS` 预检请求（返回 `405` 或非法来源 `403`）。
  - 未知 `/api/*` 路径一律返回 `404`，不透传到静态文件服务。
- **匿名只读接口**：静态 `GET`/`HEAD` 与 `GET`/`HEAD /api/status` 保持匿名可用；`/api/status` 只返回脱敏 `Snapshot`，绝不包含 `RefreshToken`、`SessionTicket`、bootstrap token 或 session secret。

### 接口行为与授权

| 接口 | 鉴权与请求约束 | 语义与响应 |
|---|---|---|
| `POST /api/session` | 精确 Host + Origin、`Content-Type: application/json`、无 query 参数、限 4 KiB、仅接受 `{"bootstrap":"<token>"}` | 原子校验并一次性消费进程内短时 bootstrap（默认 TTL 30s）；成功后设置 `HttpOnly; SameSite=Strict; Path=/api`、无 `Domain`/`Secure`/持久 `Max-Age` 的随机 session cookie（`labex_ui_session`，默认 12h）。 |
| `POST /api/sync` | 需持有含 `sync` 权限的有效 session cookie、精确 Host + Origin、`Content-Type: application/json`、无 query 参数、仅允许空 body 或 `{}`（拒绝 `projectId`/`path`/`deviceId`/`command` 等参数） | 调用 G3 全绑定同步入口（`pullAllBindings` → `sync.Client.PullAll`）。请求发出后返回 `202 Accepted`（`{"accepted":true,"completed":false,"status":"accepted"}`），不代表云端下发或写盘完成。 |
| `POST /api/shutdown` | 需持有含 `shutdown` 权限的有效 session cookie、同样的安全与空请求体约束 | 复用 G2 同一 `stopAccepting` / `shutdown` 路径：先同步停止受理新工作并撤销全部 UI session，写回并 flush 完整 `202 Accepted` 响应后，再异步触发主循环排空与关闭，不在 handler 内等待 `UIServer.Shutdown`。 |

### `/api/sync` 错误映射

| 条件 | HTTP 状态码 | 稳定 JSON 错误码 (`code`) |
|---|---|---|
| 正在退出 | `503` | `service_stopping` |
| 凭据状态尚未确认 | `503` | `status_unknown` |
| 系统凭据库不可用 | `503` | `credential_store_unavailable` |
| 尚未配对 | `409` | `not_paired` |
| 设备已吊销 / 协议不兼容 / 目录锁或配置冲突 | `409`（通道初始化失败为 `503`） | 沿用 `desktop.StatusError*` |
| 尚未绑定任何本地目录 | `409` | `no_bindings` |
| 同步忙（含单飞占用、目录冲突、timeout 尚未 Detach、Detach 等待旧 apply 收尾） | `409` | `sync_busy` |
| 设备离线或待网页端确认 | `503` | `device_offline` |

### 进程内 session 生命周期

- bootstrap token 与 session secret 只保存密码学随机值的 SHA-256 摘要作为内存查找键；绝不落盘、不写入配置或日志、不进入 URL query/fragment。
- session 权限仅枚举 `sync` 与 `shutdown`，拒绝未知 capability。
- `desktopService` 为未来的 service-owned UI host 提供内部内存入口（`beginUIHostSession` / `endUIHostSession` 及 `HostSessionGrant.Revoke()`），不通过 launcher IPC 或公开 HTTP 暴露 bootstrap；host 正常关闭、崩溃或 service 开始退出时立即撤销对应未兑换 bootstrap 与活跃 session。

## 本地窗口 UI 状态页与动作交互（G5）

内嵌页面（`internal/tray/ui/`）由 Vue 3 + Vite 构建：源码在 `ui/src/`，产物 `ui/dist/` 经 `//go:embed all:ui/dist` 打进二进制。改页面必须先 `npm run build` 再 `go build`。页面复用 127.0.0.1 状态接口提供实时状态展示与受保护操作，不新增第二套状态源。

### Bootstrap 注入约定（面向 G6 / G7）

未来由 G6（Windows WebView2 pre-document 脚本）与 G7（Linux Chrome/Chromium app-mode CDP pre-document 脚本）在导航至 UI 页面前，先严格核对 `location.origin` 再注入全局一次性对象：

```js
window.__LABEX_UI_BOOTSTRAP__ = {
  origin: "http://127.0.0.1:<port>",
  token: "<one-time bootstrap token>"
};
```

- 页面启动时仅消费一次：先检查当前页面处于 `http://127.0.0.1:<port>` 且 `injected.origin === window.location.origin`，随后立即删除 `window.__LABEX_UI_BOOTSTRAP__` 与内存中对象字段，发起唯一一次 `POST /api/session`。
- 若 Origin 不匹配、token 格式非法或缺少全局注入（例如在普通浏览器直接访问），页面不发送 `/api/session`（非法注入直接丢弃凭证），所有写入动作按钮保持禁用，仅保留匿名只读状态查看与手动刷新。
- 兑换成功建立 `HttpOnly` session cookie 后不保留 bootstrap；若后续动作返回 `401`（过期或被撤销），页面立即清空本地能力并提示重新从桌面窗口打开，绝不重试旧 bootstrap。
- 除现有主题偏好键 `localStorage["labex-tray-ui-theme"]` 外，页面不写任何浏览器持久存储（禁止写 `sessionStorage`、`IndexedDB`、`document.cookie` 或把状态/token 写入 URL 与控制台）。

### 状态刷新与动作行为

- **实时状态与防重入刷新**：页面每 2 秒匿名请求 `GET /api/status`；“刷新状态”按钮可随时立即读取最新快照。通过单飞防重入与请求序号递增校验，确保慢返回的旧响应绝不会覆盖较新的页面状态。状态列表直接消费 `activeSyncs` 真实阶段与 `recentSyncs` 终态记录（区分 `completed`/`failed`/`timed_out` 及包内/实写盘文件数），精确区分 `unknown`、`unpaired`（展示 `labex-daemon pair` 命令指引）、`connecting`、`pending`、`retry`、`revoked`、`protocol` 与 `error`。
- **立即同步此电脑的全部项目**：仅在具备 `sync` 权限、已确认配对、在线（`connected`）、存在绑定目录且无同步活动/请求提交流程时可用；提交 `POST /api/sync`（`{}`）期间防重复点击且不伪造 `activeSyncs`。收到 `202` 只展示“已接受，等待同步状态”，由后续 `/api/status` 投影决定进行态与终态，不把 `202` 误报为同步完成；如实展示 `sync_busy`、`no_bindings`、`not_paired`、`device_offline` 等错误。
- **退出后台（仅 Linux 显示）**：仅在 `status.os === "linux"` 时显示（Windows 仍由系统托盘负责退出）；仅限具备 `shutdown` 权限的会话。点击先展示页面内确认提示明确告知会停止后台连接与同步；确认后调用 `POST /api/shutdown`，一旦受理即停止轮询并显示“正在退出”，防止后续挂起请求被关停连接误报为网络故障。
- 页面遵守 `default-src 'self'; style-src 'self' 'unsafe-inline'` CSP（脚本锁在 `'self'`，只有样式放行内联以满足 Monaco 主题），全部动态内容通过 `textContent` 写入，不拼接 `innerHTML`，不展示 `target_device_id`，不开放 D2 规则编辑或 D3 执行日志。

## Windows WebView2 宿主、托盘与 per-user 安装（G6）

### 唯一窗口拥有者与控制管道

- 当前持有 `runtime.lock` 的后台拥有者（`desktop-service` 或 Windows `tray` / `run --tray`）通过同一 `uiHostManager` 创建、激活并监督唯一的 `labex-gui.exe --host` 子进程，不会另起第二个 `desktop-service` 导致锁冲突。
- service/tray ↔ host 控制流复用继承的 `stdin`/`stdout` 长度前缀 JSON 帧（`internal/desktop/host_pipe.go`，单帧上限 16 KiB）：发送 `ready` / `bootstrap` / `activate` / `shutdown` / `host_error`。一次性 bootstrap token 与 UI URL 只经该内存管道传递，绝不写入 `argv`、环境变量、URL、日志、配置或浏览器持久存储。
- 首次请求打开启动唯一宿主；重复快捷方式或托盘“打开状态面板”发送 `activate` 聚焦同一 HWND；宿主正常关窗（只调用 `Destroy()`，绝不调用 `Terminate()`）、崩溃、启动失败或后台退出时立即撤销对应的 bootstrap 与活跃 UI session，同时关窗口不会关闭后台 daemon 或释放目录锁。
- Windows 托盘的“打开状态面板”（及 `--open`、左键点击托盘图标）复用同一 `OpenWindow` / `uiHostManager` 路径；“退出”通过同一 service shutdown / cancel 路径有序收尾。

### WebView2 安全与 Runtime 预检

- 采用项目内固定版本的 MIT fork（`daemon/third_party/go-webview2/`，补丁清单见 `PATCHES.md`）：关闭默认 `window.external.invoke`、禁用 `IsWebMessageEnabled` / `AreHostObjectsAllowed` / `IsStatusBarEnabled` / `AreDefaultScriptDialogsEnabled`，并移除默认 `ClipboardRead` 放行。
- 启动导航固定流程：等待初次 `about:blank` 完成加载 -> 立即锁死后续 `about:blank` -> 调用 `InitOnceWithCallback` 注册按精确 `location.origin` 校验的 pre-document 脚本 -> 再导航至 loopback UI URL；导航拦截层（主框架与 iframe）拒绝外站、`localhost` 别名、带 query 的地址与非 HTTP(S) 协议；用户点击的 HTTP(S) 新窗口交由系统浏览器打开并在 WebView 内标记 handled，非用户脚本弹窗与危险 scheme 一律拦截。
- 创建 WebView 前强制调用 `webviewloader.GetInstalledVersion()`：
  - 缺失时 `labex-gui.exe`（与 `--install-runtime`）弹出原生 Win32 引导窗口，启动安装目录中的微软官方 Evergreen Bootstrapper（`MicrosoftEdgeWebview2Setup.exe /silent /install`），向用户展示进行态、失败细节、官网下载地址（`https://go.microsoft.com/fwlink/p/?LinkId=2124703`）与“重试安装”按钮；安装失败或取消时绝不误报窗口已打开。
  - 若后台直接启动 `--host` 时缺失 Runtime，会通过控制管道立即返回 `host_error` (`runtime_missing`) 并撤销授权，由 Windows 托盘向用户提示并可拉起安装向导。

### Windows per-user 安装器（`deploy/windows/desktop/`）

- `deploy/windows/desktop/LabexAgent.iss` 配置 Inno Setup `PrivilegesRequired=lowest`，安装至 `%LOCALAPPDATA%\Programs\LabexAgent` 并创建桌面与开始菜单快捷方式（仅普通用户权限）；卸载仅删除安装的应用可执行文件与快捷方式，保留 `%LOCALAPPDATA%\LabexAgent`（凭据定位、配置、journal、`ui-profile` 主题缓存）与本地 workspace 目录。
- **可选配置**：向导提供「程序安装位置」、「数据存储位置」（config、journal、同步日志与 `ui-profile` 放哪里）、「创建桌面快捷方式」（默认勾选）与「开机时自动启动后台同步」（默认不勾）。自启项写 `HKCU\...\Run`，值为 `labex-daemon.exe desktop-service`——登录后只起后台同步，点快捷方式才开窗口。静默安装可用 `/DIR=` 与 `/DATADIR="<路径>"` 指定位置。
- **卸载入口**：开始菜单 `LabexAgent` 组内含「卸载 LabexAgent」快捷方式（指向 `{uninstallexe}`），也可从「设置 → 应用」卸载；`unins000.exe` 是底层程序，不需要用户直接运行。
- **存储位置的传递方式**：选定路径写入注册表 `HKCU\Software\LabexAgent\StateDir`，daemon 启动时读回（`internal/device/state_dir.go`），优先级为环境变量 `LABEX_AGENT_STATE_DIR` > 注册表 > 平台默认位置。该值卸载后保留，重装时沿用上次选择。
- **为什么不用文件或环境变量**：Inno Setup 6 的 Pascal 脚本没有 UTF-8 写文件 API（`SaveStringToUTF8File` / `LoadStringFromUTF8File` 均不存在），`SaveStringToFile` 按 ANSI 代码页写、Go 按 UTF-8 读，中文路径会被写成乱码并在磁盘上创建出一个乱码目录（已实测复现）。环境变量则受 Explorer 对 `HKCU\Environment` 的缓存影响，装完立刻点快捷方式会读到旧值，导致 GUI 与终端里的 `pair` 落在两个状态目录。注册表是 Unicode，两项都避开。
- **旧 sidecar 仍兼容**：早期版本写在安装目录的 `state-dir.txt` 仍会被读取；内容非法 UTF-8（旧安装器的中文路径）时忽略并回落到默认位置，不猜测原始编码。
- **存储位置不影响配对**：设备凭据存在 Windows 凭据管理器的固定条目（`LabexAgent` / `device-credentials`），换目录不会迁移也不会丢失已配对身份；换目录后 journal 与 `ui-profile` 从空开始。

## Linux Chrome/Chromium UI 宿主与用户安装（G7）

### 唯一宿主与浏览器启动安全边界

- Linux 下应用菜单/桌面快捷方式调用 `labex-daemon desktop`，由单实例 `desktop-service` 启动并监督唯一的内部子进程 `labex-daemon desktop-ui`；不占用第二套后台状态或目录锁。
- **仅识别 PATH 中的已安装系统浏览器**：依次查找 `google-chrome`、`google-chrome-stable`、`chromium`、`chromium-browser`（可通过 `LABEX_LINUX_BROWSER` 显式覆盖，均经 `argv` 传递、绝不经 shell）。绝不下载、捆绑浏览器，绝不静默调用 `apt`/`dnf`/`snap`，也绝不传入 `--no-sandbox`。
- **临时 profile 与进程组回收**：每次开窗在临时目录创建权限 `0700` 的独立 `--user-data-dir` 与独立进程组（`Setpgid: true`），绝不复用用户日常浏览器进程或 profile；用户关窗（`Target.targetDestroyed`）或收到 `shutdown`/控制管道断开时，先经 `Browser.close` 与 `-pgid`（`SIGTERM`/`SIGKILL`）结束整个浏览器进程组并等待主进程完全退出，再删除临时 profile 并由 `uiHostManager` 撤销会话。后台 `desktop-service`、WSS 连接与目录锁继续保持运行；只有在 UI 中点击具备 `shutdown` 权限的「退出后台」才会触发有序停服。
- **Pre-document 注入与导航门禁**：先以 `--app=about:blank` 启动窗口并附着 CDP `Fetch.enable`（`Document`），等待 `Page.addScriptToEvaluateOnNewDocument` 注入精确比较 `window.location.origin` 的 bootstrap 脚本并清零内存引用后，再调用 `Page.navigate` 访问 `http://127.0.0.1:<port>/`。外站导航、`localhost` 别名、`?query=` 与 frame 导航在 `desktop.ClassifyUINavigation` 拦截拒绝；`Page.windowOpen` 复用 `desktop.ClassifyUINewWindow` 将用户显式触发的 HTTP(S) 外链交由 `xdg-open` 打开并在临时实例内通过 `Target.closeTarget` 关闭次级窗口；重复 `desktop` 经 `Target.activateTarget` 激活同一窗口。
- **缺少浏览器 / 图形会话 / 共享库**：启动前依次检查 `DISPLAY`/`WAYLAND_DISPLAY`、PATH 浏览器、ELF `ldd` 缺失库及早退 stderr（含 root 无沙盒报错、缺失 `.so`）。缺失时通过管道回传明确 `host_error`，经 `desktop` 输出可诊断文本与非零退出码；若存在图形桌面与 `notify-send` / D-Bus 通知服务则尽最大努力发出桌面通知，通知服务不可用时不阻塞且保留 stderr 兜底。

### 用户级安装与卸载（`deploy/linux/desktop/`）

- 打包规则：`deploy/linux/desktop/package.sh <amd64|arm64> <daemon-binary> <output.tar.gz> [version]` 生成包含 `labex-daemon`、`install.sh`、`labex-agent.desktop.in` 与品牌图标的架构归档。
- 安装位置（纯用户权限，不写 `/usr`、`/opt` 或 system-wide 服务）：
  - 可执行文件与脚本：`${XDG_DATA_HOME:-$HOME/.local/share}/labex-agent/bin/labex-daemon` 与 `uninstall.sh`
  - 应用菜单：`${XDG_DATA_HOME:-$HOME/.local/share}/applications/labex-agent.desktop`（`Terminal=false`，执行 `desktop`）
  - 桌面快捷方式：仅当 `xdg-user-dir DESKTOP`（或 `$HOME/Desktop`）存在且可写且不等于 `$HOME` 时放入桌面。
- `install.sh` 在写入任何快捷方式之前先检查 Linux OS、`amd64`/`arm64` ELF 架构匹配、图形会话、PATH 中 Chrome/Chromium 与 ELF 共享库；不满足则中止并打印发行版安装命令（`apt`/`dnf`/`pacman`）与 `./install.sh` 重试指令，不留死入口。重跑已安装目录的 `~/.local/share/labex-agent/install.sh` 时可自动识别 `~/.local/share/labex-agent/bin/labex-daemon` 刷新桌面入口并提示使用 `--binary <路径>` 替换升级。
- 卸载（`install.sh --uninstall` 或 `~/.local/share/labex-agent/uninstall.sh`）只删除应用二进制、图标与 `.desktop` 快捷方式；完整保留配置、同步状态与 `journal`（`~/.config/labex-agent` / `$XDG_CONFIG_HOME/labex-agent`，含 `journal/`）、系统 keyring 凭据和本地项目目录。

## 发布流水线与桌面资产（G8）

`.github/workflows/daemon-release.yml` 在版本 tag（`v*`）或手动 `workflow_dispatch` 时运行（与生产 Web 部署 `deploy.yml` 独立），所有构建与验证都在 GitHub Runners 完成，禁止在低内存生产机就地编译：

| 平台 | 构建与打包产物 |
|---|---|
| Windows amd64 | `labex-daemon-windows-amd64.exe`（`.sha256`）、`LabexAgent-Setup-x64.exe`（`.sha256`，含 `labex-daemon.exe`、`labex-gui.exe` 与签名核验后的微软官方 Evergreen WebView2 Bootstrapper） |
| Linux amd64 | `labex-daemon-linux-amd64`（`.sha256`）、`labex-agent-desktop-linux-amd64.tar.gz`（`.sha256`，含 `install.sh` 与 `.desktop` 模板） |
| Linux arm64 | `labex-daemon-linux-arm64`（`.sha256`）、`labex-agent-desktop-linux-arm64.tar.gz`（`.sha256`）；通过 QEMU user-mode 在 `ubuntu:24.04` arm64 容器内完成 `--version` 与 `install_test.sh` 模拟 |

## 当前限制

- **Linux 发行版 X11 / Wayland 与 Chromium 形态真机验收未完全覆盖**（交叉编译、单测、WSL2 验证与 QEMU arm64 容器模拟均不等价于目标真机桌面验收）：
  - **已测试边界**：`internal/linuxui` 全套单元测试、Windows/Linux `cmd/labex-daemon` 管道/生命周期单测、`deploy/linux/desktop/install_test.sh` 在临时 `HOME`/`XDG_*` 下的安装/缺依赖拒绝/保留数据卸载验证，以及本机 WSL2（Debian 13 + Weston WM + Chromium 147）非 root 机制验证。
  - **尚未完成真机验证的项**：原生 Ubuntu 24.04 LTS（amd64 与 arm64）物理/VM 桌面环境中安装 **snap 形态 Chromium** 与 `.deb` Google Chrome/Chromium 时的完整安装/开窗/关窗/重开；X11 原生窗口管理器与纯 Wayland（GNOME Shell / KDE Plasma）下 `Target.activateTarget` 实际前台抢焦点效果及窗口装饰行为差异；卸载系统浏览器或移除共享库后通过应用菜单 `.desktop` 触发桌面通知弹窗的真实表现。
- **Linux 环境测试说明**：
  - 在运行 session D-Bus 但未启动 unlocked Secret Service 收集器（`gnome-keyring-daemon`）的 headless Linux 环境下，读取真实凭据库的测试需将 `DBUS_SESSION_BUS_ADDRESS` 设为隔离路径，否则 `go-keyring` 会等待 D-Bus activation 超时（约 25s）。
- **`desktop` 启动新 service 时**，若收到 `window_host_unavailable`（例如缺失同目录 `labex-gui.exe`、Windows 缺少 WebView2 Runtime、或 Linux 缺少 Chrome/Chromium 与图形会话），`desktop-service` 透传具体可诊断错误文本，`desktop` 会关闭本次新建的 service 并等到 runtime 锁释放再退出；若连接的是调用前已存在的 service，则不会关闭它。
- **`desktop` / `labex-gui` 只在探测结果为 `service_unavailable` 时启动新 service**。端点拒绝访问、存在但未响应、协议版本不兼容等情况下直接报错退出；启动等待阶段的失败也保留原始错误分类，不会统一折算成 `service_unavailable`。
- **服务所有权用 `service_status.pid` 确认**：只有 PID 与自己启动的子进程一致时才允许发送 `shutdown` 或终止该进程。两个 launcher 并发启动时，未取得 runtime 锁的一方只等自己的子进程退出，不会关闭对方的 service。
- **`desktop` 等待 service 就绪以一次成功的 `service_status` 往返为准**（上限 10 秒），不使用固定 sleep。
- **旧二进制不识别 runtime 锁。** 若旧实例没有绑定任何目录，无法靠目录锁发现它；安装/升级必须要求用户先正常退出旧 daemon。
- **Windows 下列真实环境/GUI 验收门槛当前未在干净隔离环境实机完成**（源码单测与交叉构建通过不代表这些平台验收已通过）：
  1. **Windows 命名管道跨用户实际拒绝**：本开发机仅单一活跃交互用户，尚未在第二个标准用户或干净 VM 实测跨用户连接被拒（仅验证了 SDDL 解析、单 ACE 主体与当前用户连通）。
  2. **WebView2 Runtime 缺失时普通用户 Evergreen Bootstrapper 安装实机流程**：本开发机已装系统级 Runtime 158.0.4370.61，未做破坏性卸载实测（仅以单测替身覆盖状态机、错误处理与重试）。
  3. **Inno Setup（`ISCC.exe`）打包与卸载保留数据实机测试**：本机未安装 `ISCC.exe`，未实际生成与运行 `LabexAgent-Setup-x64.exe`（仅做了 `.iss` 静态契约断言；CI workflow 已加入 `windows-latest` 打包与静默装卸 smoke）。
  4. **跨用户隔离与干净 VM 复现**：以上三项都需要第二个标准用户或干净 VM，本机不具备。
  5. **Windows 系统托盘右键「退出」仅有部分验证**：
     - **已确认**：`desktop-service` 在 `Shell_TrayWnd` 下成功创建 `LabexAgentDaemonTrayWindow` 并注册通知区域托盘图标，UIA 能定位该图标（`LabexAgent - 未配对: 请使用 labex-daemon pair 配对`）；托盘「退出」的 `OnQuit` 与本机 IPC `shutdown` 共用同一条有序 cleanup 路径，后者已实测（进程归零、`runtime.lock` 可重新取得）。
     - **部分验证**：在真实交互桌面上按 UIA 定位 + `SetProcessDPIAware()` 物理坐标右键点击菜单末项「退出」，两次成功触发并观察到 `desktop-service` 与 `labex-gui.exe` 同时退出归零、`locks/runtime.lock` 立即可独占；但同一方法无法稳定复现——物理 2560×1440 / 逻辑 1707×960 的 DPI 虚拟化叠加 flyout 动画与焦点抢占，使坐标不稳定，十余次尝试中多数表现为 flyout 未打开、右键弹出其他应用的菜单（截图实测到 Chrome 标签页菜单）或点击末项无响应。这是自动化点击在本机环境下的限制，不是产品缺陷。
     - **待办**：该项仍未闭环。需人在真实交互桌面手动点一次托盘「退出」，确认 `desktop-service` / `labex-gui.exe` 进程归零且 `runtime.lock` 可重新独占。多显示器、自动隐藏任务栏、远程会话、非 100% 缩放下的图标定位与菜单触发同样待覆盖。本轮命令环境 `Shell_TrayWnd=0`，没有取得新的托盘交互观测。
  6. **单窗口页面手点直击 HTTP `409 sync_busy` 响应**：WebView2 状态页在点击「立即同步」的 JS 回调内会同步将按钮置灰防重入，且 `desktop-service` 单进程仅维持单活跃会话；实机验证了后端挂起期间（`activeSyncs` 含 `pull_sent`）按钮禁用及「已有同步活动正在进行，请等待当前任务完成」提示，未绕过前端防呆直接在单窗口实机触发 `409 sync_busy` 返回码（该返回码映射仍由 `cmd/labex-daemon` 单测覆盖）。

## Windows GUI 实机验证（2026-12-09，本机 Windows 11）

以下结果来自真实 WebView2 窗口与真实进程，不是单测替身。

- `labex-gui --host` 在已安装 Runtime 的机器上创建窗口并通过控制管道上报 `ready`；收到 `bootstrap` 后导航至 `http://127.0.0.1:<port>` 并渲染 G5 状态页（标题 `LabexAgent`，页面显示配对状态与设备信息）。
- 重复执行 `labex-daemon desktop` 三次，`labex-gui.exe` 始终只有一个进程、HWND 不变，确认复用与聚焦同一窗口。
- 关闭窗口（`WM_CLOSE` → `Destroy()`）后 `labex-gui.exe` 退出、`msedgewebview2.exe` 子进程全部消失，`labex-daemon.exe` 继续运行且 `status` 正常；再次 `desktop` 会启动新宿主。
- 通过本机 IPC 发送 `shutdown` 后 service 与宿主同时退出，runtime 锁可重新取得。
- 系统托盘右键「退出」仅为部分验证：`desktop-service` 创建了 `LabexAgentDaemonTrayWindow` 并注册通知区域图标，`OnQuit` 与 IPC `shutdown` 共用同一有序 cleanup 路径（后者已实测）；用 UIA 定位 + `SetProcessDPIAware()` 物理坐标点击菜单末项「退出」有两次成功，但 DPI 虚拟化与 flyout 动画/焦点抢占导致坐标不稳定，同一方法不能稳定复现。详见「当前限制」第 5 项。
- `go test ./cmd/labex-gui -run TestGUIHostProcessSmoke` 在 `LABEX_GUI_HOST_SMOKE=1` 下会真实开窗并断言：`ready` 首帧、bootstrap 后本地 UI 服务确实收到请求、activate 后存活、shutdown 后 0 退出。默认跳过，避免无桌面环境跑测试时弹窗。

修复记录：控制管道 `bootstrap` 帧的 token 曾被 `Dispatch` 排队后提前清空，导致宿主误报 `invalid_bootstrap`；fork 的 `AddScriptToExecuteOnDocumentCreated` 完成回调错误地释放了 WebView2 拥有的 script id，导致宿主堆破坏退出（`0xc0000374`）。两处均已修复，上述实机流程在修复后复测通过。

## Windows 配对与同步实机验证（2026-12-09，本机 Windows 11）

以下结果在真实本机环境（`MySQL 8.0` + WSL `Redis` + `backend/target/labex-agent-backend-1.0.0.jar` 的 `acceptance` profile + Vite 前端 + `deploy/windows/desktop/labex-daemon.exe` 与 `labex-gui.exe`）中对真实 WebView2 窗口实测得到；后端以 `AcceptanceScriptedProvider` 合成同步变更集。

- **配对与不重启窗口实时刷新**：未配对状态下打开 `desktop-service` 与 `labex-gui.exe`（`HWND=2427972`），UI 显示 `连接状态 = 未配对`、`设备 ID = 未配对`、`绑定目录 = 0 条`、配对指引与禁用的「立即同步」（`本机尚未配对，请先运行 labex-daemon pair`）。执行 `labex-daemon pair --server http://localhost:8080 --code RXBX-WGT9`（`deviceId = fb5f9012-2c30-43a9-a398-3fc554b43f17`）后，在**同一个已打开的窗口**点击「刷新状态」，界面无需重启即更新为 `待确认`、`设备名称 = 青梅弄竹`、`服务端 = http://localhost:8080` 并隐藏配对指引；网页 `/devices` 点击「确认添加」后再次刷新，状态转为 `在线 · 已连接`。
- **零绑定 / 活跃防护 / 离线 / 失败状态真实投影**：
  - **零绑定**：已配对且在线但未配置绑定时，`绑定目录 = 0 条`，`立即同步` 禁用并提示 `尚未绑定本地目录，请先配置 --bind 或 config.json`。
  - **同步进行中**：用 `NtSuspendProcess` 挂起后端期间点击 `立即同步`，页面仅反馈 `同步请求已接受，正在等待同步状态更新（结果以下方同步活动与最近记录为准）。`（不误报完成），`activeSyncs` 展示 `2 项` 及 `pull_sent`（`等待云端响应（手动触发）`），按钮禁用且提示 `已有同步活动正在进行，请等待当前任务完成`；恢复后端后本地落盘 `postcondition-acceptance.txt` 并汇报 `SYNC_APPLIED`（`appliedCursor=405`）。
  - **写盘失败（`ErrorApply`）**：使用同名普通文件阻断 `acceptance-environment` 目录创建（project `337`，`changeSetId=406`），页面最近记录如实显示 `project 337 · 失败 | 失败: [apply] 写盘失败 2 个：mkdir acceptance-environment: ...`，后端仅记录 `SYNC_FAILED_REPORTED`（无 `SYNC_APPLIED`，`appliedCursor=0`、`complete=false`）。
  - **同步中途断线（`Detach`）**：`pull_sent` 挂起期间强杀后端，UI 转为 `离线 · 重连中`，活跃活动归零，最近记录写入 `失败: [detach] 设备连接已断开`，零虚假完成。
  - **离线点击同步**：强杀后端 `96ms` 后在 2s 轮询尚未置灰按钮前直接点击 `立即同步`，页面提示 `设备当前离线，无法向云端拉取变更`，随后轮询收敛为 `离线 · 重连中` 与禁用态（`设备尚未在线（当前：离线 · 重连中）`）。
- **自动同步（`run`）、UI 手动同步与 `runtime.lock` 互斥**：
  - `labex-daemon run` 持锁运行期间，并发启动 `desktop-service` 因无法取得 `locks/runtime.lock`（`CreateFile(FILE_SHARE_NONE)`）以退出码 `1` 拒绝；`L2` 项目 `335` 收到云端 `sync.notify` 自动完成同步（`SYNC_TIMINGS workspace=335 files=2 pulling_ms=43 verifying_ms=17 applying_ms=36 journal_ms=16 total_ms=71`，`appliedCursor=403`、`complete=true`）。
  - `desktop-service` 下在 WebView2 点击「立即同步」（L1 项目 `336`）：返回 `202` 时仅展示已接受提示，待服务端完成 `SYNC_BATCH_COMPLETE` 与 `SYNC_APPLIED`（`appliedCursor=404`）后才更新为 `project 336 · 完成 | 写盘 2 / 包内 2 文件 · cursor 404` 并确认工作区落盘一致。
- **在线 `unpair` 与服务统一收尾清理**：
  - 窗口开启并持有绑定与目录锁期间执行 `labex-daemon unpair`，窗口实时切回 `未配对`、`设备 ID = 未配对`、禁用动作按钮，全部 `locks/*.lock` 均已释放。
  - 通过本机控制管道发送 `shutdown` 触发与 tray 共用的 service 收尾清理路径后，`desktop-service` 正常退出（包装校验退出码 `0`）且 `labex-gui.exe` 进程清零、`runtime.lock` 立即可取；随后执行 `labex-daemon desktop`（退出码 `0`）重新持锁并拉起新窗口，再次退出后 `labex-daemon.exe`、`labex-gui.exe` 与 UI `msedgewebview2.exe` 全部归 `0`，`runtime.lock` 恢复可取。
- **本机 HTTP 安全边界（12 项实测全通过）**：匿名 `GET /api/status` 返回 `200` 且响应不含凭据/bootstrap/session 秘密；`Host: localhost:<port>` 返回 `403 forbidden_host`；缺失 Origin、外源 Origin 与 `Sec-Fetch-Site: cross-site` 返回 `403 forbidden_origin`；`OPTIONS /api/sync` 返回 `405 method_not_allowed` 且无 CORS 头；伪造 bootstrap 调 `POST /api/session` 返回 `401 invalid_bootstrap`；带业务参数 `{"projectId":1}` 调 `POST /api/sync` 返回 `400 invalid_arguments`；无 cookie 调 `/api/sync`、无 cookie 与伪造 cookie 调 `/api/shutdown` 均返回 `401 unauthorized` 且未影响存活中的服务与窗口。

## Linux UI 宿主 WSL2 实机验证（2026-12-09，WSLg Debian 13 + Weston + Chromium 147）

以下结果在真实非 root 沙盒（`uid=65534`、WSLg `DISPLAY=:0`、Debian GNU/Linux 13 trixie、Chromium `147.0.7727.116`）下实测得到；Chromium 启动参数未包含 `--no-sandbox`。**说明：WSLg + Debian 13 + Chromium 147 不等价于原生 Ubuntu 24.04 LTS 真机、X11/纯 Wayland 桌面焦点差异与 snap 形态 Chromium 验收，对应真机项仍在“当前限制”中保留。**

- **页面 origin、注入与存储边界**：`labex-daemon desktop` 启动窗口后页面 URL 严格为 loopback `http://127.0.0.1:<port>/`；`window.__LABEX_UI_BOOTSTRAP__` 在兑换消费后已变为 `undefined`，`localStorage` 与 `sessionStorage` 均为空，`POST /api/session` 成功生效（页面 `#shutdownBtn` 变为可点击状态）。
- **弹窗与外链门禁**：无用户手势脚本触发 `window.open('https://example.org/unsolicited', '_blank')` 被拦截取消，`xdg-open` 未被调用且 page target 维持 `1`；用户手势点击外链 `<a target="_blank">` 时经 `xdg-open` 传递外部 URL，次级 page target 被 `Target.closeTarget` 关闭，主列表 page target 数保持 `1`。
- **关窗不杀后台与可重开**：通过 CDP `Target.closeTarget` 关闭主窗口后，Chromium 进程与临时 `labex-ui-profile-*` 目录全部清除，`labex-daemon desktop-service` 保持存活；再次运行 `labex-daemon desktop` 可正常打开新窗口。
- **UI「退出后台」与 `SIGTERM` 清理解锁**：点击页面「退出后台」二次确认后，`desktop-service` 与 Chromium 进程同时归零并清理临时 profile，随后再次 `desktop` 可立即重获 `runtime.lock`；向持窗运行中的 `desktop-service` 发送 `SIGTERM` 后，`desktop-service`、`desktop-ui`、Chromium 与临时 profile 全部清理干净且可重新取得 `runtime.lock`。
- **环境缺失与策略诊断输出**：缺图形会话（无 `DISPLAY`/`WAYLAND_DISPLAY`）执行 `desktop` 返回退出码 `1` 并报错 `window_host_unavailable: UI host failed to become ready: no_graphical_session`；缺浏览器（空 `PATH`）执行 `desktop` 返回退出码 `1` 并报错 `window_host_unavailable: UI host failed to become ready: browser_missing`（附发行版手动安装指南）；向 `desktop-ui` 传入 `--no-sandbox` 直接拒绝并以退出码 `1` 退出。

## 目录

| 路径 | 职责 |
|---|---|
| `cmd/labex-daemon/` | CLI 与后台服务入口：子命令解析、service/tray 生命周期组装、`uiHostManager` |
| `cmd/labex-gui/` | Windows GUI 子系统启动器与 WebView2 窗口宿主（`--host` / `--install-runtime`） |
| `cmd/labex-daemon/desktop_cmd.go` | `desktop-service` 入口：runtime 锁、IPC、HTTP、托盘与 cleanup 顺序 |
| `cmd/labex-daemon/desktop_supervisor.go` | 凭据 supervisor：轮询与未配对/运行/错误三态切换 |
| `cmd/labex-daemon/desktop_state.go` | 状态投影切换与分阶段退出（`stopAccepting` / `drain` / `releaseLocks`） |
| `cmd/labex-daemon/desktop_runtime.go` | 已配对运行时的唯一 owner：装配与对称收尾 |
| `cmd/labex-daemon/desktop_ui_actions.go` | UI HTTP 动作回调、错误映射与宿主会话生命周期入口 |
| `cmd/labex-daemon/desktop_ui_host_manager.go` | 单宿主进程创建、激活、崩溃/退出会话撤销与关闭 |
| `cmd/labex-daemon/desktop_ui_host_process.go` | Windows 与 Linux 共用的子进程 stdin/stdout 长度前缀控制管道与并发安全的 Wait/Stop |
| `cmd/labex-daemon/desktop_ui_host_process_windows.go` | Windows `labex-gui.exe --host` 子进程宿主工厂 |
| `cmd/labex-daemon/desktop_ui_host_process_linux.go` | Linux 自身 `desktop-ui` 子进程宿主工厂与进程组强杀收尾 |
| `cmd/labex-daemon/desktop_ui_cmd_linux.go` | `desktop-ui` 子命令入口：标准流隔离、拒绝 `--no-sandbox`、驱动 `linuxui.RunHost` |
| `cmd/labex-daemon/desktop_launcher.go` | `desktop` 启动器 CLI 包装 |
| `cmd/labex-daemon/desktop_status.go` | service 的只读状态投影（身份与绑定来自权威来源） |
| `internal/desktop/` | 本机 IPC 协议、共享 launcher、host 控制帧协议与 UI 导航纯判定逻辑 |
| `internal/linuxui/` | Linux Chrome/Chromium PATH 发现、环境与缺失共享库预检、CDP 客户端、导航门禁与 profile 清理 |
| `internal/dirlock/` | 目录锁与 daemon-wide runtime 锁（共用 OS 文件锁原语） |
| `internal/device/` | 设备配对、凭据存储、设备通道 |
| `internal/sync/` | 云端变更到本地目录的同步执行 |
| `internal/tray/` | 托盘、本地 UI HTTP 服务与进程内临时 session 管理（`ui_session.go` / `ui_server.go` / `ui/`） |
| `third_party/go-webview2/` | 固定版本 `go-webview2` 本地 MIT fork（导航/新窗事件、`InitOnce`、HWND `Focus`、关闭 Bridge 与默认剪贴板放行） |
| `../deploy/linux/desktop/` | Linux amd64/arm64 用户级 `install.sh`、`.desktop` 模板、`package.sh` 与隔离安装测试 |
| `../deploy/windows/desktop/` | Windows x64 per-user Inno Setup 安装脚本与说明 |
