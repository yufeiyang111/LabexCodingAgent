# LabexAgent

<div align="center">

**自主 AI 编程 Agent 与云端编程工作区**

[![Java](https://img.shields.io/badge/Java-17-orange.svg)](https://www.oracle.com/java/)
[![Spring Boot](https://img.shields.io/badge/Spring%20Boot-3.2.5-brightgreen.svg)](https://spring.io/projects/spring-boot)
[![Vue](https://img.shields.io/badge/Vue-3.4.21-blue.svg)](https://vuejs.org/)
[![Vite](https://img.shields.io/badge/Vite-5.1.6-646CFF.svg)](https://vitejs.dev/)
[![MySQL](https://img.shields.io/badge/MySQL-8.0%2B-4479A1.svg)](https://www.mysql.com/)
[![Tests](https://img.shields.io/badge/Backend%20Tests-1714%20PASS-success.svg)]()

</div>

---

LabexAgent 是一个自托管的 AI 编程 Agent 平台：Spring Boot 3 后端 + Vue 3 前端，为每个用户提供独立的云端工作区。核心能力包括 Agent 对话与工具调用、项目文件操作、交互式终端、MCP 服务配置、流式对话，以及文件改动的 diff 审查与 apply / reject / undo 流程。鉴权走 JWT，subject 是用户数字 ID。

## 特性

- **Agent 工作区**：流式对话（SSE 推送）、工具调用过程实时可见、任务状态机（running / waiting_approval / completed / failed / cancelled）、改动 diff 审查与逐条 apply / reject / undo。
- **运行时状态管理**：任务状态、执行 epoch、租约由 `AgentTask` + `AgentRunLifecycleService` 唯一管理；可重放事件走 `AgentRunEvent` 事务型 outbox；模型 transcript 与 tool call/result 落库到 `AgentRunMessage` / `AgentRunPart`，进程重启后可按事件游标恢复，浏览器刷新或 SSE 断线不影响任务推进。
- **上下文与压缩**：基于持久化 transcript 投影生成 provider 请求，支持上下文压缩（compaction）、token 预算控制与超预算时的结构化处理。
- **工具与权限**：内置 31 个工具（文件、搜索、命令执行、测试、LSP、Web 搜索、计划、提问、MCP 等），危险操作进入 `waiting_approval` 等待前端审批；终端命令另有黑白名单校验，出站请求有 SSRF 防护。
- **多模态输入**：对话中支持拖拽 / 粘贴图片，由图片理解工具交给模型分析。
- **交互式终端**：基于 WebSocket 的项目内终端（xterm.js），可运行 shell 命令与语言运行时。
- **MCP 支持**：按用户配置连接 MCP server 并自动适配为 Agent 工具。
- **工作区记忆**：跨会话的 workspace 记忆与项目代码索引（repo map、文件树），帮助 Agent 在多次对话中保持对项目的理解。

---

## 目录

- [技术栈](#技术栈)
- [项目结构](#项目结构)
- [1. 环境依赖](#1-环境依赖)
- [2. 配置](#2-配置)
- [3. 数据库初始化](#3-数据库初始化)
- [4. 启动后端](#4-启动后端)
- [5. 启动前端](#5-启动前端)
- [6. 使用流程](#6-使用流程)
- [7. 桌面端 daemon](#7-桌面端-daemon)
- [8. Agent 工具集](#8-agent-工具集)
- [9. 生产部署](#9-生产部署)
- [10. 常见问题](#10-常见问题)
- [License](#license)

---

## 技术栈

| 层 | 技术 |
|---|---|
| 后端 | Java 17 · Spring Boot 3 · MyBatis-Plus · Spring Security · Spring WebSocket |
| 前端 | Vue 3 · Vite · Pinia · Vue Router · Element Plus · xterm.js · Monaco Editor |
| 数据库 | MySQL 8.0+（本地启动自动初始化；生产只走受控迁移，表名沿用历史 `t_` 前缀） |
| 缓存 / 会话 | Redis 7+（认证限流、验证码、OAuth 状态） |
| 鉴权 | JWT（HS512）+ BCrypt 密码哈希 + 图形验证码 + OAuth（GitHub / Google，可选） |
| 模型接入 | OpenAI-Compatible 协议（DeepSeek、Qwen、GPT 等），密钥加密存储 |
| 部署 | Docker / docker-compose / Caddy（Linux 生产），PowerShell 脚本（Windows） |

---

## 项目结构

```text
LabexAgent/
├── backend/                          # 后端服务（Spring Boot 3 + Java 17 + Maven）
│   ├── src/main/java/com/labex/
│   │   ├── controller/               # REST 控制器（Auth、StudentProject、Agent）
│   │   ├── service/                  # 业务服务（Auth、StudentProject、Terminal）
│   │   ├── entity/ + mapper/         # MyBatis-Plus 实体与 Mapper（表名沿用 t_ 前缀）
│   │   ├── filter/ + security/       # JWT 鉴权过滤器与工具
│   │   ├── config/                   # Security、MyBatis-Plus、WebSocket 配置
│   │   ├── common/                   # 统一返回 Result
│   │   ├── labexagent/               # Agent 核心层
│   │   │   ├── runtime/              # AgentLoopEngine（主循环）、SSE 推送、ToolCall 解析
│   │   │   ├── run/                  # 任务生命周期、Part 持久化、transcript 投影、compaction、恢复
│   │   │   ├── tool/                 # 工具接口与 31 个实现（tool/impl/）
│   │   │   ├── permission/           # 工具调用权限规则与审批
│   │   │   ├── llm/                  # LLM Provider 抽象与 OpenAI-Compatible 实现
│   │   │   ├── mcp/                  # MCP server 连接与工具适配
│   │   │   ├── diff/                 # 改动快照、apply/reject/undo（GitSnapshotService）
│   │   │   ├── service/              # 对话、任务、上下文编排、交互、token 统计等
│   │   │   ├── prompt/               # 系统提示词装配
│   │   │   ├── terminal/             # 项目内终端（WebSocket）
│   │   │   ├── command/              # Agent 内部命令
│   │   │   ├── worker/ + preview/    # 沙箱执行与 Web 预览
│   │   │   ├── websearch/            # 网络搜索
│   │   │   ├── lsp/                  # lsp4j 语言服务器进程管理
│   │   │   ├── skill/                # 用户自定义 skill 扫描
│   │   │   ├── network/              # 出站 URL 校验（SSRF 防护）
│   │   │   ├── attachment/ + multimodal/  # 输入附件与图片理解
│   │   │   └── ...                   # 其余子包按职责划分
│   │   ├── rag/                      # 独立 LLM 抽象（RAG / 图片理解 / Web 搜索用）
│   │   └── monitor/                  # 站点访问统计与监控
│   └── src/main/resources/
│       ├── application.yml           # 后端配置（含 labex-agent.* 环境变量默认值）
│       └── sql/schema.sql            # 数据库全量 DDL（启动时自动执行）
├── frontend/                         # 前端应用（Vue 3 + Vite + Element Plus）
│   └── src/
│       ├── views/                    # Login、CloudSpace、CloudWorkspace、ops 监控
│       ├── components/cloud/         # 工作区子组件
│       ├── components/terminal/      # xterm.js 终端封装
│       ├── components/MonacoEditor.vue
│       ├── stores/ + api/            # Pinia 状态与统一 API 封装
│       └── styles/                   # 全局主题样式
├── deploy/linux/                     # 生产部署（Dockerfile、docker-compose、Caddy）
├── deploy/windows/                   # Windows 公网部署脚本
├── daemon/                           # 桌面端同步常驻程序（Go 1.25：cmd/labex-daemon、internal/{device,sync}、tools/）
└── scripts/                          # 验收脚本等
```

---

## 1. 环境依赖

| 依赖 | 版本 | 验证命令 |
|---|---|---|
| JDK | 17 | `java -version` |
| Maven | 3.8+ | `mvn -v` |
| Node.js | 18+ | `node -v` |
| MySQL | 8.0+ | `mysql --version` |
| Redis | 7+ | `redis-cli ping` |

Windows 本地开发（命令执行走沙箱）建议安装 WSL2 + Debian；仅调试时可临时用 `unsafe-local` 诊断模式绕过沙箱，生产环境禁用。

---

## 2. 配置

复制根目录 `.env.example` 为 `.env`，后端启动时读取。所有环境变量都有默认值，不配置也能本地跑起来，但生产环境必须覆盖以下几项：

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `LABEX_AGENT_DB_URL` | `jdbc:mysql://localhost:3306/labex_agent?...` | MySQL 连接串 |
| `LABEX_AGENT_DB_USERNAME` / `LABEX_AGENT_DB_PASSWORD` | `root` / 无 | 数据库账号 |
| `LABEX_AGENT_DB_CONNECTION_TIMEOUT_MS` | `5000` | 借数据库连接最多等多久；必须远小于租约时长（`LABEX_AGENT_EXECUTION_LEASE_DURATION_MS`，默认 30000），否则租约心跳等不到连接时租约已过期，任务会被判给新 epoch 重跑 |
| `LABEX_AGENT_DB_POOL_MAX_SIZE` / `LABEX_AGENT_DB_POOL_MIN_IDLE` | `30` / `10` | Hikari 连接池上限 / 空闲下限 |
| `LABEX_AGENT_EXECUTION_HEARTBEAT_RETRY_ATTEMPTS` / `LABEX_AGENT_EXECUTION_HEARTBEAT_RETRY_PAUSE_MS` | `3` / `1000` | 租约心跳遇到瞬态数据库故障时同一拍内的续租尝试次数与间隔；总耗时要留在租约时长内 |
| `LABEX_AGENT_TASK_EVENT_POLL_MS` | `2000` | SSE 订阅的 durable 游标兜底轮询间隔；outbox 正常时它只是兜底，250ms 会让每个浏览器标签页每秒打 4 次查询 |
| `LABEX_AGENT_TASK_EVENT_HEARTBEAT_MS` | `15000` | 直连 Agent 流与 `/subscribe` 订阅共用的 SSE 心跳间隔；代理/浏览器回收静默连接的周期必须比它长 |
| `LABEX_AGENT_JWT_SECRET` | 占位 | JWT 签名密钥，生产必须为 ≥64 字节的高熵串 |
| `LABEX_AGENT_SECRET_STORE_MASTER_KEY` | 占位 | AES-GCM 主密钥（加密模型 API Key 与 MCP 凭证） |
| `LABEX_AGENT_AUTH_REDIS_URL` | `redis://localhost:6379` | 认证限流 / 验证码 / OAuth 状态存储（Redis 必用）；Web Search L2 复用该连接 |
| `LABEX_AGENT_CONVERSATION_CACHE_ENABLED` | `true` | 会话列表、最近历史第一页、上下文状态 Redis 热缓存开关；关闭时回退 MySQL |
| `LABEX_AGENT_WEB_SEARCH_CACHE_ENABLED` | `true` | Web Search 总缓存开关；关闭后同时跳过 L1 与 L2 |
| `LABEX_AGENT_WEB_SEARCH_CACHE_TTL_SECONDS` | `600` | Web Search L1/L2 统一 TTL |
| `LABEX_AGENT_WEB_SEARCH_CACHE_MAX_ENTRIES` | `100` | 每实例 L1 LRU 最大条目数 |
| `LABEX_AGENT_WEB_SEARCH_CACHE_REDIS_ENABLED` | `true` | Web Search Redis L2 开关；关闭时保留 L1 |
| `LABEX_AGENT_WEB_SEARCH_CACHE_MAX_VALUE_BYTES` | `131072` | 单项序列化缓存值 UTF-8 上限；超限不进入任何缓存层 |
| `LABEX_AGENT_WEB_SEARCH_CACHE_REDIS_KEY_PREFIX` | `labex:web-search` | Web Search 缓存 key 前缀；按用户/项目/provider/请求摘要隔离 |
| `LABEX_AGENT_CONVERSATION_CACHE_LIST_TTL` | `120s` | 会话列表缓存 TTL |
| `LABEX_AGENT_CONVERSATION_CACHE_HISTORY_TTL` | `60s` | 最近历史第一页缓存 TTL |
| `LABEX_AGENT_CONVERSATION_CACHE_CONTEXT_STATUS_TTL` | `30s` | 上下文状态缓存 TTL |
| `LABEX_AGENT_CONVERSATION_CACHE_DOUBLE_DELETE_DELAY_MS` | `500` | 数据库提交后的延迟二次删缓存时间 |
| `LABEX_AGENT_CONVERSATION_CACHE_LIST_MAX_VALUE_BYTES` | `262144` | 单个会话列表 Redis 值的 UTF-8 字节上限；超限时仍返回数据库结果但不缓存 |
| `LABEX_AGENT_CONVERSATION_CACHE_KEY_PREFIX` | `labex:conversation` | 会话热缓存键前缀，与认证 Redis key 隔离 |
| `LABEX_AGENT_PROJECT_BASE_PATH` | `D:/LabexAgent/workspaces` | 用户工作区根路径 |
| `LABEX_AGENT_PROJECT_ARCHIVE_MAX_BYTES` | `524288000`（500 MiB） | 项目压缩包上限；**同一变量同时约束** Spring multipart、Caddy `request_body max_size`、分片会话累计字节与解压阶段判定。前端从 `GET /student/projects/archive-limits` 读取，不硬编码 |
| `LABEX_AGENT_PROJECT_ARCHIVE_MAX_EXTRACTED_BYTES` | `2147483648`（2 GiB） | 解压后总字节上限；超限报「解压后超过上限」并清理半成品 |
| `LABEX_AGENT_PROJECT_ARCHIVE_MAX_EXTRACTED_FILES` | `50000` | 解压后文件数上限；带 `node_modules` 的项目常达数万 |
| `LABEX_AGENT_PROJECT_ARCHIVE_CHUNK_BYTES` | `8388608`（8 MiB） | 浏览器切片大小；必须低于 CDN 单请求体上限（Cloudflare Free/Pro 为 100 MB），否则整包上传会先被边缘 413 拦掉 |
| `LABEX_AGENT_PROJECT_ARCHIVE_STAGING_DIR` | 空 | 分片与待导入压缩包的暂存目录；留空落在 `${LABEX_AGENT_PROJECT_BASE_PATH}/.upload-staging`，导入结束即删除 |
| `LABEX_AGENT_PROJECT_ARCHIVE_SESSION_TTL_MINUTES` | `120` | 上传会话无活动多久后失效，过期会话连同暂存文件一起清理 |
| `LABEX_AGENT_PROJECT_ARCHIVE_MAX_SESSIONS` | `200` | 同时存在的上传会话上限，防止暂存目录被无限占满 |
| `LABEX_AGENT_PROJECT_ARCHIVE_MIN_FREE_DISK_BYTES` | `1073741824`（1 GiB） | 接受上传前要求的最小可用磁盘余量，避免解压到一半磁盘写满 |
| `LABEX_AGENT_PROJECT_ARCHIVE_SKIP_DEPENDENCIES` | `true` | 解压时是否默认跳过依赖与构建产物目录（用户可在上传对话框取消） |
| `LABEX_AGENT_DOCKER_HOST_WORKSPACE_BASE_PATH` | 空 | 控制面容器化部署（backend 容器 + 宿主 docker.sock）时必填：把容器内工作区前缀改写为 daemon 可见的宿主机目录，否则 worker 容器 bind mount 报 `bind source path does not exist`。Linux 生产 compose 填 `/srv/labex-agent/data/workspaces` |
| `LABEX_AGENT_SUBAGENT_MAX_TURNS` | `16` | 子代理工具循环最大轮数 |
| `LABEX_AGENT_SUBAGENT_TOKEN_BUDGET` | `65536` | 单个子代理默认生成 token 预算 |
| `LABEX_AGENT_SUBAGENT_MAX_PARALLEL` | `4` | 同一父任务并行子代理上限 |
| `LABEX_AGENT_SUBAGENT_TASK_TIMEOUT_MS` | `900000` | 单个前台子代理工具调用 watchdog（15 分钟） |
| `LABEX_AGENT_SUBAGENT_MAX_SPAWN_DEPTH` | `3` | 子代理嵌套深度上限（主 Agent=0 层，最多再派 3 层） |
| `LABEX_AGENT_SUBAGENT_RUN_POOL_SIZE` | `12` | 子代理运行专用线程池大小（独立于主 Agent 执行池，防前台等待死锁） |

**子代理会话**：`task` 工具派发的子代理是拥有独立 `AgentConversation + AgentTask` 的真实会话，与主 Agent 复用同一套 durable 运行时（transcript / Part / 状态机 / 压缩 / SSE 订阅），不再使用内存循环。类型分工对齐 OpenCode：`explore`/`scout` 只读白名单，`general` 可写并走既有审批 + diff 审查流；所有子代理开放 `todo_write` 规划自身任务；嵌套由 `spawn_depth ≤ 3` 硬上限约束。父任务卡片可一键在新标签页打开子代理会话，支持多轮追问、断线恢复与刷新回放；子代理会话不混入普通会话列表，且服务端拒绝任何把子会话升级为主 Agent 写模式的请求。


**工作区文件操作护栏**：资源管理器的上传 / 复制 / 移动 / 下载 / 目录搜索 / 图片预览受 `LABEX_AGENT_FILE_OPS_*` 系列环境变量约束（单文件与整批大小、递归深度与文件数、每用户每分钟频控、全局并发槽），完整清单见 `.env.example`。频控复用认证域 Redis 计数，Redis 不可用时退化为进程内窗口计数；图片预览仅放行 PNG/JPEG/GIF/WEBP/BMP/ICO（magic byte 校验，SVG 拒绝），响应带 `nosniff` 与 CSP sandbox；复制/移动/上传遇同名冲突时由用户逐个裁决跳过或覆盖，可勾选对剩余冲突整批生效。

**项目异步导出**：导出走异步任务——点击后创建任务立即返回，后台打包到 `LABEX_AGENT_EXPORT_STORAGE_DIR`（默认 `${LABEX_AGENT_UPLOAD_PATH}/exports`），前端轮询进度条，完成后从磁盘下载成品，长任务不再占用 HTTP 连接、不会触发网关超时。默认排除 node_modules/dist/target 等依赖与构建产物目录（可在对话框勾选"包含全部文件"）；`.labex/` 等平台保留目录任何模式都不导出。成品 zip 按 `LABEX_AGENT_FILE_OPS_EXPORT_JOB_TTL_MINUTES` 定时清理，服务重启后的孤儿文件按 mtime 兜底清除。

**项目压缩包上传**：只支持 `.zip`。浏览器把压缩包按 `LABEX_AGENT_PROJECT_ARCHIVE_CHUNK_BYTES`（默认 8 MiB）切片，逐片 `PUT` 到 `/student/projects/uploads/{sessionId}/chunks/{index}`，全部到齐后由服务端异步解压并建项目。分片的原因不是性能而是上限：整包一次 POST 会被反向代理或 CDN 按单请求体截断——实测生产域名前置 Cloudflare（Free/Pro 单请求上限 100 MB），101 MiB 的请求直接收到 Cloudflare 自己的 413，根本到不了 Caddy，因此 `LABEX_AGENT_PROJECT_ARCHIVE_MAX_BYTES` 只能是应用层的事，传输层必须切片才谈得上 500 MB。分片写进预分配文件的固定偏移，重复上传同一片是幂等覆盖；单片失败先在原片重试（默认 3 次，指数退避），仍失败则保留会话，重试时按 `receivedChunkIndexes` 只补缺失的片。导入阶段进度来自服务端逐条推进的 `processedEntries / totalEntries`（条目总数读 zip 中央目录得到），前端轮询 `/uploads/{sessionId}` 展示真实百分比；条目数读不出时退回不确定进度。默认跳过 `node_modules`/`target`/`dist` 等依赖与构建产物目录（名单与 Agent 扫描、项目导出共用 `ProjectScanPolicy.ignoredDirectoryNames()`），跳过的文件数与前 5 个样本随结果返回。解压成功后原始压缩包立即删除，`archive_path` 留空——导出、下载、预览都从工作区取，留一份等于每个项目多占接近一半体积。列表页支持把 zip 拖到页面任意位置上传。

**桌面端同步数据面（I7 / S3）**：`POST /student/projects/{projectId}/sync/delivery` 按本次载荷**序列化后的字节数**选通道，与"首次还是增量"无关——`< 256 KiB` 单帧直发、`256 KiB–4 MiB` 切分片、`> 4 MiB` 改走 HTTP + `Range`。超过 4 MiB 时响应带短期票据（`packageHash` + `sizeBytes` + 10 分钟有效期），daemon 用 `GET /sync/download/{ticketId}?sig=…` 加 `X-Labex-Device-Id` 头自行分段下载，断点续传后校验整包 SHA-256。分片长度是 **195,840 B** 而不是 256 KiB：分片帧是 JSON 文本帧，`data` 走 base64 膨胀 4/3，按 256 KiB 切会让每一片都超过帧上限；两端算法由 `shared/sync-transport-vectors.json` 双向约束（后端生成、Go 复现）。票据**不是一次性的**：有效期内可多次读取，否则 `Range` 续传无法实现，防滥用由设备绑定 + 包哈希绑定 + 10 分钟 TTL 承担。阈值与 TTL 见 `LABEX_AGENT_SYNC_*`。

**桌面端设备通道（I7 / S4）**：`POST /api/devices/pair-code` 生成 8 位配对码（去易混字符、5 分钟、单次、只存 SHA-256），daemon 用 `POST /api/devices/register` 换 `deviceId` + `refreshToken`（明文只此一次），在网页 `POST /devices/{id}/confirm` 确认后设备从 `pending` 变 `active`。之后 daemon 通过出站 WSS `wss://host/api/ws/device` 发 `auth.hello` 换 session ticket（仅内存），每 30s 心跳，90s 无心跳判离线。**凭据在消息体里而不是 URL 里**——refresh token 进 query 会落进 Caddy 与代理的访问日志。吊销会**主动关闭在线连接**并以 `4401` 通知 daemon：daemon 清本地凭据且**不重连**（其它关闭码 `4403` 未确认可重试、`4409` 被顶替重连、`4426` 协议不兼容提示升级）。可执行文件：`labex-daemon pair|run|status|unpair`。配置见 `LABEX_AGENT_DEVICE_*`。

**桌面端网页触发链路（I7 / S5）**：网页点「同步到本地」调 `POST /api/sync/{workspaceId}/pull`，该端点**只投递 `sync.notify`**（含 `latest_cursor`），不承载文件内容；daemon 按本地 journal 游标回 `sync.pull`，云端在同一连接内发 `sync.batch`（按字节数选单帧 / 分片 / 票据），daemon 写盘后回 `sync.applied`，网页轮询 `GET /api/sync/{workspaceId}/status` 到 `complete`。设备离线时通知入队（按 project 去重、TTL 7 天）并返回 `queued=true`，上线后由 `hello_ack.pending_counts` + 补发消费——UI 据此区分「正在同步」与「已排队」两态。同一 workspace 已有同步在跑时连点返回 `inProgress=true` 且**不重复投递**（单飞，判定在服务端，因为多标签页之间互相看不见）。设备选择优先取**在线**的已确认设备：只按"上次同步过"会挑到已报废的旧机器，用户在新机器上点同步只会看到"已排队"而无任何线索。配置见 `LABEX_AGENT_SYNC_TRIGGER_*` 与 `LABEX_AGENT_SYNC_PUBLIC_BASE_URL`。

**桌面端进度通道（I7 / S6）**：daemon 每页同步输出一行固定格式 `SYNC_TIMINGS workspace=... files=... pulling_ms=... verifying_ms=... applying_ms=... journal_ms=... total_ms=...`，四段耗时分开记录（pulling 看网络、verifying 是 CPU+读、applying 是 fsync 等待、journal 是整文件重写）。进度消息 `sync.progress` 限流到 250ms 间隔（4 条/秒），阶段切换与终帧不受限；云端把它写进内存会话，网页经 `GET /sync/{ws}/status` 的 `applied`/`total`/`currentPath`/`progressPhase` 读取。进度分母是**包内条目数**（含跳过/冲突/已应用），不是"要写盘的文件数"——否则 287 号项目 200 条删除落在空目录时进度永远停在 13%。前端 `useDaemonSync` 触发后轮询 status 到终态，`daemonSyncView.js` 把云端相位投影成与浏览器版同形状的进度视图，让 `SyncProgressBar` 不必区分执行主体。

**桌面端降级语义（I7 / S7）**：执行主体（daemon / 浏览器）由 `syncExecutor.resolveExecutor` 纯函数判定，三态文案 `SYNC_UI_COPY` 是唯一来源。**不存在静默切换**：用户选过 daemon 而 daemon 掉线时返回 `needsDecision`，必须由用户确认——两条路径写的是不同目录（daemon 写配对绑定的目录，浏览器写当场选的目录），自动切换等于换目录写一遍，用户看到"成功"而项目目录没变。`GET /sync/{ws}/device-availability` 分开回答 `available`（有没有已确认设备）与 `online`（其中有没有连着），前端据此区分"没装桌面端"（直接走浏览器，不问）与"装了但关机了"（必须问）。浏览器降级且桌面端恢复在线时，面板显示「桌面端在线了，切回桌面端同步」。冲突策略由调用点显式传安全默认值，路由层不兜底——它决定会不会覆盖本地文件。

**Agent 临时产物清理**：后台单一调度者按保留期清理 workspace 内可再生的诊断文件——`.labex/agent-logs/` 运行日志（默认 7 天）、`.labex-agent/artifacts/task-N/` 工具输出与 `.labex-agent/artifacts/preview/` 预览日志（默认 7 / 3 天）、`.labex-agent/{worker-tmp,terminal-tmp,runtime}/` 执行临时目录（默认 6 小时）。只处理终态（completed/failed/cancelled）任务的产物：归属会话存在 `waiting_*` 等非终态 task 或活跃 preview 时一律跳过，checkpoint、git snapshot/worktree、workspace memory、会话历史与 token 明细等恢复类数据永不触碰；删除失败（Windows 文件锁）留待下一轮重试。单轮项目数 / 条目数 / 字节数有硬预算，完整清单见 `.env.example` 的 `LABEX_AGENT_CLEANUP_*`。

**上下文压缩调优**：压缩链路的可调参数集中在 `labex-agent.loop.*`（`prune-protect-tokens` / `prune-minimum-tokens`）与 `labex-agent.compaction.*`（摘要输出 token、checkpoint 字符上限、摘要输入历史预算与各段落裁剪边界），默认值对齐 OpenCode `session/compaction.ts` 的 `PRUNE_PROTECT`(40000) / `PRUNE_MINIMUM`(20000)，压缩 agent 的 system prompt 段落顺序与上游 `SUMMARY_TEMPLATE` 一致（Goal / Constraints & Preferences / Progress: Done、In Progress、Blocked / Key Decisions / Next Steps / Critical Context / Relevant Files）。完整变量清单与默认值见 `.env.example` 的 `LABEX_AGENT_PRUNE_*` / `LABEX_AGENT_COMPACTION_*`。压缩后的 provider 请求由持久化 transcript 投影重建，原始消息永不删除。

**历史工具输出占位化（prune）**：在「模型配置」中开启 `compactionPrune` 后，Provider 投影会对**安全尾部之外、且超出最近 40000 token 保护额度**的历史工具结果做语义占位化（净可回收不足 20000 token 时整次不动手，`skill` 与变更/计划类工具永不占位化）。它同时作用于 Provider 请求与预算估算，因此能降低压缩触发频率；占位化仅发生在**投影边界**，`t_agent_run_part.output_text` 与 `t_agent_run_message.content` 原文完整保留，`read_tool_output` 仍可按键分页回读全部内容。开关的唯一权威是模型级 `compactionPrune`（默认关闭）。

**认证模块**：注册 / 登录 / 图形验证码（按风险阈值按需生成）/ GitHub、Google OAuth（可选，未配置时登录页隐藏按钮）/ 邀请注册。第三方登录不会自动建号，需先在账号设置中绑定。

**模型配置**：主 Agent 使用用户在前端「模型配置」中创建的 OpenAI-Compatible 模型（API Key / Base URL / 模型名 / 推理程度），凭证加密存储。RAG 图片理解等辅助能力可选配 `MINIMAX_API_KEY`、`TAVILY_API_KEY`。

**使用教程**：登录后从主页面主题按钮左侧的书本图标进入 `/tutorials`。教程目录和正文来自 `t_tutorial_document`，首启会幂等写入默认教程；后续可由运维管理端在同一表上进行编辑、发布和下线。`GET /tutorials` 只返回已发布目录，`GET /tutorials/{slug}` 返回已发布正文。

**站点监控（可选）**：`/ops` 页面查看 PV/UV、热门路径、状态码分布、访问明细与系统资源曲线，以及 MySQL / Redis / Provider / Worker / MCP / Workspace 的依赖健康状态（`/ops/health`，单个依赖超时或异常被隔离，不会拖垮整体）、Agent 运行任务查询（`/ops/runtime`：任务列表分页、状态/用户/Provider/超时租约过滤、任务详情、事件时间线，全部只读投影自权威状态）、指标趋势（`/ops/metrics`：系统/任务/token 低频采样、1h~30d 历史趋势、按保留天数自动清理）、告警中心（`/ops/alerts`：规则 CRUD、基于持久化采样的低频评估、FIRING/ACKNOWLEDGED/SILENCED/RESOLVED 状态机、去重与冷却、可选 Webhook 通知及失败重试、确认/静默/恢复）、故障（`/ops/incidents`：OPEN/ACKNOWLEDGED/MITIGATING/RESOLVED/CLOSED 状态机、处理时间线）、事件流（`/ops/events`：启动、告警、故障、受控操作统一落库）与审计日志（`/ops/audit`：敏感键值自动脱敏、按保留天数清理）。入口用独立访问校验码，配置 `LABEX_AGENT_MONITOR_ACCESS_CODE` 后启用；**默认只读**，配置 `LABEX_AGENT_MONITOR_OPERATOR_CODE` 后用操作码登录可获得 `OPS_OPERATOR` 角色以执行告警/故障处理与受控操作（`/ops/operations`：取消任务、重试任务、释放过期租约、Worker 暂停/恢复，全部要求幂等键并写审计；任务取消/重试/租约恢复都委托既有生命周期服务，不直接改 `AgentTask`）。IP 归属地使用离线 `ip2region_v4.xdb` 库本地查询，不外发访客 IP。

**项目版本库（源码管理面板）**：每个项目在 `<workspace>/.labex/git-snapshots` 有一份 bare 仓库，用户在「审查 → 源代码管理」里勾选文件、写提交信息后提交，形成可 clone、可回滚的永久历史。它与 Agent 改动是两套独立系统：Agent 改动只走 change-set + diff + undo，不进 git；两者唯一的接触点是工作区文件。排除规则写进仓库的 `info/exclude`（不在工作区生成 `.gitignore`），名单唯一来源是 `ProjectScanPolicy`，与 Agent 扫描共用。

clone 走 `git http-backend`，地址由面板生成（`GET .../git/clone-url`），内嵌只读短期令牌（默认 1 小时，`LABEX_AGENT_PROJECT_GIT_CLONE_TOKEN_TTL_MINUTES`）。clone 端点挂在根路径 `/git/{projectId}.git`，不在 `/api` 之下——git 客户端不经过前端代理，`SecurityConfig` 对该路径放行，安全性完全由令牌承担。**部署镜像必须包含 `git-http-backend`**，缺失时该端点返回 503 并在日志记 error。

git 是后端的**运行期依赖**：版本库面板（status / stage / commit / log / diff / revert）、Agent 改动的 before/after 快照、background run 的 worktree 与提交，全部通过子进程调用它。`deploy/linux/backend.Dockerfile` 已在运行镜像里安装 git 并设置 `HOME`；`post-deploy-check.sh` 会在发布后进容器验证 `git --version` 与 `git-http-backend` 是否存在，缺失即阻断发布。

「回滚到此提交」不会改写历史：它把工作区恢复到目标树并新增一条 `Revert "..."` 提交，因此回滚本身可以再回滚。工作区有未提交改动时拒绝执行，不覆盖用户正在写的内容。其余可调参数（查询/写入超时、分页大小、状态条目上限、diff 字节上限、clone 对外基地址）见 `labex-agent.project-git.*` 与 `.env.example` 的 `LABEX_AGENT_PROJECT_GIT_*`。

改动文件很多时（几千个）有两个上限需要注意：暂存路径经 `--pathspec-from-file` 传给 git，不受命令行长度限制；`status` / 提交详情的清单按 `LABEX_AGENT_PROJECT_GIT_STATUS_MAX_ENTRIES`（默认 2000）截断，超出部分需分批提交。细节见 `backend/src/main/java/com/labex/labexagent/git/README.md` §6.8。

面板读的是工作区唯一仓库（`.labex/git-snapshots`）的 `HEAD`，因此**面板提交、终端里的 `git commit`、Agent 在 shell 里的提交都会出现在同一张提交图里**；Agent 直接改文件不会产生提交，只进 change-set。面板提交记当前登录用户，终端/Agent 提交的兜底身份是 `Labex Agent`，回滚提交同样是 `Labex Agent`；沙箱 `HOME/.gitconfig` 里的 `user.name` 可被用户改写。分支徽章显示 `HEAD` 的真实分支，但**没有图形化的分支切换/合并**（在终端里 `git checkout -b` 之后面板会跟随显示）。

完整环境变量表见 `.env.example` 与 `backend/src/main/resources/application.yml`。

---

## 3. 数据库初始化

```sql
CREATE DATABASE labex_agent CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci;
```

本地开发默认 `spring.sql.init.mode: always`，启动时自动执行 `schema.sql` / `data.sql`（表名沿用历史 `t_` 前缀，约 40 张表）。

生产 profile 明确设置 `spring.sql.init.mode: never`，启动期加性迁移器也不会加载；生产结构变更只能新增严格匹配 `deploy/linux/migrations/upgrade-YYYYMMDD.sql` 的脚本（既有 `upgrade-20261201-desktop-sync.sql` 为 `preflight-release.mjs` 放行的唯一历史兼容例外，不得再新增带后缀迁移），由发布流水线的 `apply-migrations.sh` 按台账执行。

> 注意：生产新库必须先显式初始化基线，再启动应用；不要依赖应用启动自动建表。

---

## 4. 启动后端

```bash
cd backend
mvn spring-boot:run
```

打 JAR 并运行：

```bash
cd backend
mvn clean package -DskipTests
java -jar target/labex-agent-backend-*.jar
```

- REST 根路径：`http://localhost:8080/api`（`server.servlet.context-path=/api`）
- WebSocket 终端端点：`/api/ws/terminal`（与 SSE 不共享连接）

**本机 8080 被其他程序占用时**，用环境变量覆盖端口，不要改 `application.yml` 的默认值（生产 Caddy 与 docker-compose 都按 `backend:8080` 反代，改默认值会打断生产链路）：

```bash
# PowerShell
$env:SERVER_PORT=8081
# bash
export SERVER_PORT=8081
```

前端开发服务器的代理默认指向 `http://localhost:8080`（`VITE_API_TARGET` 可覆盖；改过代理配置必须重启 dev server）。仓库脚本 `scripts/start_backend.ps1` / `scripts/restart_backend.ps1` 默认端口也是 8080，可用 `-Port` 参数改。

仓库自带 Maven 配置：`mvn -s settings-local.xml spring-boot:run`（默认空 mirror）。

---

## 5. 启动前端

```bash
cd frontend
npm install
npm run dev
```

- 前端地址：`http://localhost:3000`
- `vite.config.js` 里 `/api` 代理到 `http://localhost:8080`（`ws: true` 透传 WebSocket，流式对话依赖此配置；**改了代理配置必须重启 dev server**）。后端若在别的端口，用 `VITE_API_TARGET=http://localhost:<port>` 覆盖。
- 生产构建：`npm run build`（产物在 `frontend/dist`）
- 本地预览：`npm run preview`

---

## 6. 使用流程

1. 打开 `http://localhost:3000`，注册 / 登录。
2. 创建项目（支持本地新建、上传压缩包、克隆已有代码库）。
3. 在「模型配置」中添加一个 OpenAI-Compatible 模型（如 DeepSeek、Qwen、GPT 等），作为主 Agent 的 provider。
4. 进入工作区，输入需求开始对话。Agent 执行工具时：
   - 文件改动会以 diff 形式展示，可逐条 Apply / Reject / Undo；
   - 危险命令（`rm -rf`、`git reset --hard`、`git push --force`、读取 `.env` 等）会先等待你审批；
   - 输入框输入 `/` 可调出快捷指令（`/plan`、`/test`、`/help`、`/clear` 等）；
   - 支持拖拽 / 粘贴图片给模型做多模态理解。

---

## 7. 桌面端 daemon

`labex-daemon` 是 LabexAgent 云本混合同步的桌面端常驻程序（替代浏览器单文件慢速写入，支持后台推送、WSS 分片与 HTTP `Range` 断点续传）。普通用户无需安装 Go 环境，直接下载对应平台的预编译可执行文件即可使用。

> **不支持 macOS（需求 NG-08）**：桌面端 daemon 仅面向 Windows（x86_64）与 Linux（x86_64 / ARM64）发布与测试，不提供 macOS 构建产物与运行支持。macOS 用户可继续在「同步到本地」面板中使用浏览器同步。

### 7.1 从 GitHub Release 下载与校验

- 发布页：<https://github.com/yufeiyang111/LabexCodingAgent/releases>
- 固定版本直链格式：`https://github.com/yufeiyang111/LabexCodingAgent/releases/download/<tag>/<文件名>`（获取最新正式版可将 `/download/<tag>/` 替换为 `/latest/download/`）

| 平台 | 二进制产物文件名 | 校验文件 |
|---|---|---|
| Windows x64 | `labex-daemon-windows-amd64.exe` | `labex-daemon-windows-amd64.exe.sha256` |
| Linux x86_64 | `labex-daemon-linux-amd64` | `labex-daemon-linux-amd64.sha256` |
| Linux ARM64 | `labex-daemon-linux-arm64` | `labex-daemon-linux-arm64.sha256` |

### 7.2 Windows 安装、加 PATH 与开机自启

1. **存放目录与重命名**（建议放到当前用户可写且无需管理员权限的程序目录）：
   `%LOCALAPPDATA%\Programs\LabexAgent\labex-daemon.exe`
2. **校验哈希并加入用户 `PATH`**（PowerShell）：

```powershell
$installDir = "$env:LOCALAPPDATA\Programs\LabexAgent"
New-Item -ItemType Directory -Force -Path $installDir | Out-Null

# 核对下载文件 SHA-256（与对应 .sha256 文件首列比对）
(Get-FileHash .\labex-daemon-windows-amd64.exe -Algorithm SHA256).Hash.ToLower()
Get-Content .\labex-daemon-windows-amd64.exe.sha256

Move-Item -Force .\labex-daemon-windows-amd64.exe "$installDir\labex-daemon.exe"

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if (($userPath -split ';') -notcontains $installDir) {
  $nextPath = if ([string]::IsNullOrWhiteSpace($userPath)) { $installDir } else { "$userPath;$installDir" }
  [Environment]::SetEnvironmentVariable("Path", $nextPath, "User")
}
```

新开一个 PowerShell 窗口执行 `labex-daemon --version`，能打印版本号即安装成功。

3. **配置 Windows「任务计划程序」开机自启**（先完成下文的 `pair` 与网页「确认添加」）：

```powershell
# 登录后自动启动（替换为实际 projectId 与本地项目目录）
schtasks /Create /TN "LabexAgentDaemon" `
  /TR "\"$env:LOCALAPPDATA\Programs\LabexAgent\labex-daemon.exe\" run --bind 42=D:\work\my-project" `
  /SC ONLOGON /RL LIMITED /F

# 立即后台拉起测试
schtasks /Run /TN "LabexAgentDaemon"
```

### 7.3 Linux 安装与 systemd 用户级开机自启

1. **赋权并放入 `/usr/local/bin`**：

```bash
# x86_64 示例；ARM64 请替换为 labex-daemon-linux-arm64
sha256sum -c labex-daemon-linux-amd64.sha256
chmod +x labex-daemon-linux-amd64
sudo install -m 0755 labex-daemon-linux-amd64 /usr/local/bin/labex-daemon
labex-daemon --version
```

2. **创建 `systemd --user` 服务实现开机自启**（先完成 `pair` 与网页确认）：

```ini
# ~/.config/systemd/user/labex-daemon.service
[Unit]
Description=LabexAgent Desktop Sync Daemon
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
ExecStart=/usr/local/bin/labex-daemon run --bind 42=/home/user/work/my-project
Restart=always
RestartSec=5

[Install]
WantedBy=default.target
```

启用并查看状态：

```bash
systemctl --user daemon-reload
systemctl --user enable --now labex-daemon
systemctl --user status labex-daemon
# 如需未登录图形/SSH 会话时也在开机后常驻：
sudo loginctl enable-linger "$USER"
```

### 7.4 子命令说明与典型输出

- **`--version`**：打印编译期注入的版本号，与配对/握手时上报云端 `daemon_version` 的值完全一致。

```text
$ labex-daemon --version
labex-daemon v1.0.9
```

- **`pair`**：使用网页「设备管理」生成的一次性 8 位配对码注册本机并写入系统凭据库（注册前会先校验系统凭据库可用性；Linux 需运行 D-Bus 与已解锁的 Secret Service，随后需到网页点击「确认添加」）。

```text
$ labex-daemon pair --server https://labex.example.com --code ABCD-1234
配对成功。
  设备 ID：7b9c3b8e-4d1a-4c32-9a11-2a8e15c4f102
  凭据存储：Windows 凭据管理器 (LabexAgent:device-credentials)
下一步：打开网页「设备管理」点击「确认添加」，然后运行 labex-daemon run
```

- **`run`**：建立到云端 `/api/ws/device` 的出站 WSS 长连接、按已绑定目录对账，并持续响应网页点同步或自动同步触发。默认无界面运行（`Ctrl+C` 退出），生产日常使用推荐按 7.2 / 7.3 节配置开机自启；追加 `--tray` 可同时启用桌面托盘/本地只读状态面板。

```text
$ labex-daemon run --bind 42=D:\work\my-project
连接 https://labex.example.com（设备 7b9c3b8e-4d1a-4c32-9a11-2a8e15c4f102）…
[21:15:02] connected 
[21:15:18] SYNC_TIMINGS workspace=42 files=12 pulling_ms=18 verifying_ms=2 applying_ms=6 journal_ms=1 total_ms=27
```

- **`tray`**：显式启动本地只读状态面板（监听 `127.0.0.1` 随机端口，采用与 Web 端同源的设计变量，不开放本地写接口；可加 `--open` 在启动时打开浏览器）并保持设备连接与同步。Windows 下同时注册原生系统托盘图标与右键菜单（连接状态、打开状态面板、立即同步、打开工作/数据目录、打开网页设备管理、查看发布页与退出；尚未启用的 D2 规则文件显示为禁用占位）；Linux（`CGO_ENABLED=0`）仅启动本地只读状态面板（无原生系统托盘图标）；macOS 暂不支持。

```text
$ labex-daemon tray --bind 42=D:\work\my-project --open
```

- **`status`**：离线查看本机版本号、凭据存储位置与配置文件路径、配对状态和目录绑定列表（不需要联网；系统凭据库不可用时将明确报错而非显示未配对）。

```text
$ labex-daemon status
版本：v1.0.9
凭据存储：Windows 凭据管理器 (LabexAgent:device-credentials)
状态：已配对
  设备 ID：7b9c3b8e-4d1a-4c32-9a11-2a8e15c4f102
  云端：https://labex.example.com
  设备名：ALICE-PC
配置文件：C:\Users\alice\AppData\Local\LabexAgent\config.json
  自动同步：false
  目录绑定：1 条
    project 42 → D:\work\my-project
```

- **`unpair`**：删除系统凭据库中的本机凭据条目（若磁盘存在旧版遗留 `device.json` 也会一并删除），不会调用服务端接口；如需彻底禁止该设备连接，请在网页「设备管理」中点击「吊销」。

```text
$ labex-daemon unpair
本地凭据已从 Windows 凭据管理器 (LabexAgent:device-credentials) 删除。服务端仍保留该设备记录，如需禁止其接入请在网页吊销。
```

### 7.5 凭据与配置存储位置及卸载清理

| 项目 | Windows | Linux |
|---|---|---|
| 设备凭据（`deviceId`、`refreshToken`、`serverUrl`） | **Windows 凭据管理器**（通用凭据 `LabexAgent:device-credentials`） | **Linux Secret Service**（`org.freedesktop.secrets`，默认/login 集合，`service=LabexAgent`、`username=device-credentials`） |
| 目录绑定与配置 | `%LOCALAPPDATA%\LabexAgent\config.json` | `$XDG_CONFIG_HOME/labex-agent/config.json`（默认 `~/.config/labex-agent/config.json`） |
| 同步日志与下载缓存根目录 | `%LOCALAPPDATA%\LabexAgent\`（含 `sync-journal-*` 等状态文件） | `$XDG_CONFIG_HOME/labex-agent/`（默认 `~/.config/labex-agent/`） |

> **Linux Secret Service 强制要求与旧版 `device.json` 迁移**：
> - `session_ticket` 仅存内存；设备长期凭据仅存系统凭据库。Linux 无头或 `systemd --user` 会话必须具备可用的 D-Bus 会话总线与已解锁的 Secret Service（如 `gnome-keyring` + `dbus-user-session`）；不可用时 daemon 会**失败关闭**并提示安装/启动密钥环，绝不回退或新建明文文件。
> - 从旧版升级且磁盘仍存在旧 `device.json` 时：系统凭据库可用时会自动将其写入系统凭据库并回读验证后删除旧文件；若系统凭据库不可用，daemon 会拒绝使用旧文件联网并保留旧文件等待密钥环恢复后重试迁移。

**完全卸载步骤**：
1. 停止运行中的程序：Windows 删除计划任务 `schtasks /Delete /TN "LabexAgentDaemon" /F`（并结束前台窗口）；Linux 执行 `systemctl --user disable --now labex-daemon` 并删除 `~/.config/systemd/user/labex-daemon.service`。
2. 清除身份：在网页「设备管理」吊销该设备，并在本机运行 `labex-daemon unpair` 从系统凭据库移除条目（如需手工确认：Windows 可在「控制面板 → 凭据管理器」删除 `LabexAgent:device-credentials`，Linux 可用密钥环工具或 `secret-tool clear service LabexAgent username device-credentials`）。
3. 删除程序与数据目录：Windows 删除 `%LOCALAPPDATA%\Programs\LabexAgent` 与 `%LOCALAPPDATA%\LabexAgent`；Linux 删除 `/usr/local/bin/labex-daemon` 与 `~/.config/labex-agent`（或自定义 `$XDG_CONFIG_HOME/labex-agent`）。

*(开发者自行本地交叉编译：`cd daemon && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=<tag>" ./cmd/labex-daemon`；`cmd/` 只包含正式产物入口，内部压测与联调辅助工具位于 `daemon/tools/`)*

---

## 8. Agent 工具集

`tool/impl/` 下有 34 个工具实现；其中 `invalid` 是内部占位（不注册给模型），`repo_clone`、`external_directory` 已禁用。实际注册给模型的工具 **31 个**，按 `ToolRegistry` 的模式白名单暴露（plan / explore 模式受限，build 模式默认全量）：

| 类别 | 工具 |
|---|---|
| 文件 | `read_file` `write_file` `edit_file` `apply_patch` `list_files` |
| 搜索 | `grep` `glob` `search_code` `repo_map` `project_overview` |
| 执行 | `run_command` `bash` `run_tests` `execute_code` `read_tool_output` |
| LSP | `lsp` |
| 网络 | `web_search` `web_fetch` |
| 计划 | `create_plan` `plan_exit` `todo_write` |
| 交互 | `question` `task` `context_note` |
| 扩展 | `mcp_call` `skill` `understand_image` |
| 预览 | `start_preview` `stop_preview` |
| 配置 | `propose_project_config`（及兼容别名 `repo_overview`→`project_overview`、`todowrite`/`todo`→`todo_write`、`lsp_symbols`/`diagnostics`→`lsp` 等） |

新增工具：实现 `labexagent/tool/AgentTool` 接口，在 `ToolRegistry` 注册，权限规则加到 `permission/DefaultPermissionRuleset`。

---

## 9. 生产部署

Linux 生产部署配置在 [deploy/linux/](deploy/linux/)：`backend.Dockerfile`、`docker-compose.yml`、`Caddyfile`、初始化与迁移脚本、构建发布脚本、`smoke.sh` 冒烟检查，以及独立的 `deploy/linux/README.md`。生产只使用 Caddy 作为边缘网关；`nginx.conf` 不属于当前生产链路。

要点：

1. `SPRING_PROFILES_ACTIVE=production`；
2. 配置生产沙箱镜像（`LABEX_AGENT_WORKER_DOCKER_IMAGE`）、高熵 `LABEX_AGENT_JWT_SECRET`、`LABEX_AGENT_SECRET_STORE_MASTER_KEY`；
3. 使用 Caddy 提供 HTTPS，并将 `/api/*`（含 WebSocket / SSE）反代到 `backend:8080`。

生产 profile 启动时做 Fail-Fast 自检：发现 Windows 路径残留、默认弱密钥、未配置沙箱镜像或不安全权限 profile 会拒绝启动并输出诊断。

Windows 公网部署脚本在 [deploy/windows/](deploy/windows/)。

---

## 10. 常见问题

**Q1: 后端报数据库连接失败？**
确认 MySQL 在 `3306` 监听、库已创建、`.env` 中的连接串与账号密码正确。

**Q2: 提示 JWT secret 太短？**
HS512 要求 ≥64 字节。本地占位符会自动派生安全密钥；生产必须配置高熵随机串（`openssl rand -base64 64`）。

**Q3: 前端请求 Network Error？**
确认后端在 `8080`（本地默认）启动、`vite.config.js` 代理 target 正确；改过代理配置要重启 dev server。
后端端口被占用时用 `SERVER_PORT` 覆盖（见第 4 节），不要改 `application.yml` 默认值。

**Q4: 流式对话变成一次性返回？**
`vite.config.js` 里 `proxy['/api']` 的 `ws: true` 被去掉，或反代没有关闭 buffering 且未透传 Upgrade 头。

**Q5: 命令执行报 WSL / bubblewrap 错误？**
确认 WSL2 正常且 Debian 里已装 bubblewrap（`wsl -d Debian -- bash -lc "apt-get install -y bubblewrap"`）。仅调试可临时用 `unsafe-local` 诊断 profile。

---

## License

本项目源码以 MIT 许可证发布。部分架构设计参考 OpenCode（MIT License, Copyright (c) 2024 SST Inc），复刻与适配记录见 [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md)。
