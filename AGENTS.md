# AGENTS.md

This file provides guidance to coding agents (OpenCode / Codex / Claude Code) working in this repository.

---

## Project at a glance

LabexAgent 是从 Labex 云编程工作台剥离出来的独立版本：Spring Boot 3 后端 + Vue 3 前端，提供 Agent 工作区、项目文件操作、终端、MCP 服务配置、流式对话、以及改动 diff 的 apply / reject / undo 流程；`daemon/` 是配套的桌面同步常驻进程（Go 1.24 独立 module）。鉴权靠 JWT，subject 是用户数字 ID（前端代码仍以 `studentId` 命名沿用历史逻辑）。

三个独立构建单元：`backend/`（Maven）、`frontend/`（Vite）、`daemon/`（Go，不参与 Maven/npm 构建）；`shared/` 存放跨语言契约向量 JSON，被三端测试共同读取。

完整的启动步骤、环境变量、端口表、故障排查都在 [README.md](README.md) 里。**改 AGENTS.md 之前先读一遍 README.md，不要重复里面的内容。**

`docs/`、`CLAUDE.md`、`LabexAgent.md` 整体被 `.gitignore` 忽略（本地可见、不会推送到仓库）。必须随代码走的契约要写在代码目录里（先例：`backend/src/main/java/com/labex/labexagent/sync/README.md`、`frontend/src/composables/sync/STATUS.md`），不要只写进 `docs/`。

---

## Deployment topology (confirmed 2026-10-30)

- 生产边缘网关只使用 **Caddy**，不使用 nginx。`deploy/linux/docker-compose.yml` 仅由 caddy 服务发布宿主 80/443，并将 `/api/*` 反代到 `backend:8080`。
- `deploy/linux/nginx.conf` 不是当前生产链路；不得因该文件存在就推断生产启用了 nginx，也不得把 nginx 配置变更当作生产性能修复。
- 当前 `deploy/linux/Caddyfile` 已声明 `encode zstd gzip`。这只能证明配置意图，不能证明线上响应确实压缩；验证必须检查生产域名实际响应的 `Content-Encoding`、`Vary` 和传输体积，优先定位协商、反代或部署配置问题，而不是另建 nginx 压缩路径。

---

## Architecture and AI development governance (mandatory)

本项目的 Agent 只能作为实现助手，不能成为架构事实源。任何 AI 生成或修改的代码都必须服从当前仓库的唯一状态模型、服务边界和持久化契约。完整迁移顺序见 [Agent Runtime State Convergence Plan](docs/superpowers/plans/2026-07-29-agent-runtime-state-convergence.md)。

### 1. AI 是实现助手，不是架构负责人

- 修改前必须先定位架构归属：运行生命周期、持久化 transcript、上下文压缩、Provider 协议、工具执行、审批、事件投影、前端 reducer 分别由哪个模块负责。
- 不得因为某个调用点缺少能力，就在 controller、tool、loop、composable 中临时增加第二套 Provider 历史、任务状态、审批等待或上下文摘要。
- 不得新增没有明确唯一所有者的 `Service`、fallback、registry、全局 Map、前端本地状态或字符串协议；如果已有路径失效，应修复或删除旧路径，而不是并行堆叠。
- Slash command 的唯一后端职责是通过 AgentCommandService / CommandRegistry 解析模板；任何文件、Git、测试、构建或系统副作用都必须回到 Agent Tool + permission/approval + durable task，不得重新引入并行 CommandExecutor。
- 不得把“能编译”“mock 返回正确”“字符串里出现某个方法名”作为核心状态机或恢复能力的唯一验证。
- Agent 生成的改动必须小步、可回滚、可定位；跨层改动先写计划，先加失败回归测试，再改实现。
- 不得把兼容代码当作永久架构。兼容期必须写明读取/写入方向、退出条件、删除版本和验证命令。

### 2. 唯一事实源、所有权和投影

运行时必须区分权威事实与派生视图：

| 事实 | 唯一所有者 | 禁止作为权威来源 |
|---|---|---|
| 运行状态、执行 epoch、租约 | `AgentTask` + `AgentRunLifecycleService` | Pinia 状态、SSE 连接、任意 tool 内部 status 写入 |
| 可重放事件 | `AgentRunEvent` + transactional outbox | 仅存在内存的 publisher、前端时间线、日志文本 |
| 模型 transcript、tool call/result、Part 状态 | **目标状态**：`AgentRunMessage` + `AgentRunPart` | Provider 请求中的临时 `Map`、UI DTO、Promise、日志 |
| 审批/用户交互 | 持久化 interaction + 原始 `toolCallId` 对应的 Tool Part | 仅存在内存的 waiter、SSE 回调 |
| 文件改动和验证证据 | workspace + Git/change-set + verification | Agent 自述、diff 文本、前端缓存 |
| workspace 记忆 | 明确作用域的 workspace/conversation memory | `AgentContext` 中未持久化的 prompt 片段 |

Provider 请求、预算、压缩选择和恢复必须以 `AgentRunMessage` / `AgentRunPart` 经 `AgentTranscriptProjectionService` 生成的 durable projection 为唯一读取来源。`AgentLoopEngine` 不得维护跨迭代的可变 `msgs` transcript；`AgentContext`、`ContextUsageRegistry`、前端 composable 状态、SSE/EventSource 连接、`AgentConversation.summary` 或 Markdown 摘要都只能是派生缓存或只读兼容投影。

所有派生数据必须能从权威事实重建；不能反过来把派生数据写回成新的事实源。

### 3. 状态机不变量

- `AgentRunLifecycleService` 是 `AgentTask.status` 的唯一写入入口；其他服务只能发起带原因的迁移请求。
- 每次恢复必须校验 execution epoch、lease owner 和稳定幂等键；重复审批、重复恢复、重复完成必须是幂等操作。
- `completed`、`failed`、`cancelled` 等终态不能回到 `running`；任何重开都必须创建新的 epoch 或新的 task。
- `waiting_approval`、`waiting_user`、`waiting_workspace`、`retry_backoff` 是可恢复等待态，不能发送伪终态 `FINAL/DONE`。
- SSE 断开、浏览器刷新、前端卸载都不等于任务完成；恢复必须从数据库事件和游标继续。
- 每个 `toolCallId` 必须在 task/epoch/request/tool-call 作用域内唯一，并对应一个有明确终态或可恢复等待态的 Tool Part。
- 同一 assistant turn 的全部 tool call 必须先持久化，再按确定性策略执行；中断、审批阻塞或循环保护时，剩余 Part 必须显式标记为 `skipped` 或 `interrupted`。
- 任何状态迁移必须记录 actor、reason、previous state、next state、epoch 和时间；前端只能依据事件/Part reducer 渲染。

### 4. 上下文和压缩不变量

- Provider 请求必须由持久化 Message/Part 的 projector 生成，不能以 `Map<String,Object>` 的内存列表作为长期事实。
- assistant `tool_calls` 与 `role=tool` 必须保持一一对应，不能丢失 `tool_call_id`、工具名、参数和结果归属。
- 裁剪只能删除完整、协议安全的 turn；不得把 assistant tool call 与 tool result 拆开，也不得把工具结果伪装成普通文本。
- compaction 必须持久化 previous summary、压缩 head、保留 tail、token 预算、epoch 和状态；重启后必须可解释、可重放、可继续。
- 最近 tail 必须从真实 user turn 和完整 tool batch 计算，禁止使用“消息数乘二”作为 turn 算法。
- token 估算必须覆盖 system prompt、工具 schema、历史消息、tool call arguments、tool results、role/name 字段和输出预留，并优先采用 Provider 实际 usage。
- `contextWindowTokens` 未知时不得使用 1,000,000 之类的宽松默认值；必须进入明确的配置缺失或安全保守分支。
- context overflow 必须是带结构化原因的可处理错误；禁止用同一 prompt 无限重试或把错误吞成空响应。
- 模型思考过程默认不作为永久原文事实保存；只保存用户可见输出、必要的运行状态和可审计元数据。
- 构建成功不代表运行时已加载修复；验证 JVM 时必须核对启动时间、PID、classpath 和实际加载 class。

### 5. 改动与迁移纪律

所有 Agent Runtime 改造必须遵循 [Agent Runtime State Convergence Plan](docs/superpowers/plans/2026-07-29-agent-runtime-state-convergence.md)：

1. 先写 characterization/regression test，固定当前真实协议和失败现象；
2. 引入新的权威模型或 projector，先双写并做 shadow compare；
3. 切换读取路径后，监控旧路径是否仍被写入；
4. 旧路径只保留明确的兼容投影，达到删除条件后立刻删除；
5. 运行后端单测、前端测试、构建和 live smoke（范围按「测试执行纪律」一节的改动类型表，不跑全量）；
6. 最终报告必须区分“源码/测试通过”和“已启动 JVM/浏览器真实验证”。

禁止一次性重写整个 AgentLoopEngine、整个前端工作区或数据库；优先围绕单一事实源、协议 projector、持久化 compaction 和生命周期服务分阶段收敛。

### 6. 强制验收门槛

涉及运行状态、审批、上下文、工具调用、SSE 或前端回放的改动，至少必须覆盖：

- 新会话与旧会话隔离；
- SSE 断线、刷新、重复 cursor 和恢复；
- 审批批准/拒绝/过期/重复提交；
- 多 tool call 的顺序、toolCallId 和终态；
- compaction 后的协议合法性、重启恢复和 token 预算；
- context overflow 的有限重试与明确终态；
- 文件改动、验证证据和失败分级；
- 前端 reducer 只消费持久化事件/Part，不以连接生命周期猜测状态。

任何新增运行时状态字段、事件类型、工具 Part 类型或 API 恢复参数，都必须同步更新对应的 DTO、持久化层、reducer、测试和文档。

### 7. OpenCode 源码参考规则（强制，不可跳过）

本仓库的 Agent 运行时大量能力是对 OpenCode 的复刻。任何人在（AI 或人）动手实现**任何迭代任务或架构问题**之前，必须先确认自己是否真的理解该能力的成熟实现形态；**只要对某个模块的设计、协议、不变量或交互流程不熟悉，就必须先读 OpenCode 源码，看它怎么实现，再动手**。

- **本地参考快照**：`D:\opencode\opencode-dev`（固定参考 `packages/opencode/package.json` 版本 `1.17.4`）。OpenCode 快照可能更新，引用时以本地快照为准，不凭空引用网上记忆。
- **必查范围**：Agent 主循环（`packages/opencode/src/session/prompt.ts`、`processor.ts`）、上下文与压缩（`session/compaction.ts`、`session/llm/request.ts`、`session/message-v2.ts`、`session/system.ts`、`session/instruction.ts`）、工具（`tool/*.ts`、`tool/truncate.ts`）、权限（`permission/`）、LLM 与缓存（`session/llm.ts`、`session/session.ts` getUsage、`provider/transform.ts` applyCaching、`packages/llm/src/cache-policy.ts`）、文件快照（`snapshot/`）、子代理（`tool/task.ts`）、前端事件 reducer（`packages/app/src/context/global-sync/event-reducer.ts`）。
- **记录义务**：迭代文档/提交说明必须写明——参考了哪个文件哪一段、复刻了哪些不变量、哪些地方按 LabexAgent（Spring Boot + 多用户 Web + durable transcript）做了适配、是否复制了实质代码。
- **禁止行为**：
  - 不读源码，凭"我猜 opencode 大概是这样做的"直接写实现；
  - 把记忆里的 API 名称当作事实（必须回到本地快照核对行号和签名）；
  - 未理解差异就逐行机械翻译 TypeScript；
  - 把 OpenCode 的单机进程假设直接套到多用户 Web 控制面。
- **License**：OpenCode 快照为 MIT。仅复刻设计思想时在迭代文档注明即可；复制实质代码必须维护 `THIRD_PARTY_NOTICES.md` 并保留版权与 MIT 文本。
- 计划文档中的模块映射表（如 `docs/superpowers/plans/**/spec.md` 第 6 节）是本规则的落地形式；计划未列出的模块也要遵守本规则。

### 8. 代码卫生纪律：禁止 mock、配置集中管理、复用优先

**8.1 业务代码禁止 mock 数据**

- 生产业务路径（controller / service / tool / loop / provider / worker / 前端页面与 store）禁止硬编码假数据、假响应、假文件、假时间等任何 mock / fake / stub 内容；测试替身只允许出现在测试代码（`backend/src/test`、前端 `*.test.*`）里，并用标准测试框架显式声明。
- 验收/诊断专用实现（如 `AcceptanceScriptedProvider`）只能通过显式选择（provider id / profile / 开关）进入，不得成为默认调用路径；新增此类实现必须写明启用条件，并在生产 profile 下验证不可用。
- 不得用 mock 数据"先把界面跑通"后留着不管；临时桩必须随真实功能完成而删除。

**8.2 可调参数集中管理，禁止散落魔法数字**

- 所有可调参数（`max_tokens`、上下文窗口、超时、重试次数、预算、大小上限、阈值等）必须集中到配置类，不得在各业务类里散落 `static final` 魔法数字或内联字面量。既有模式是带默认值的 `@ConfigurationProperties` 类（如 `runtime/AgentLoopProperties`、`runtime/AgentExecutionProperties`、`run/AgentRecoveryProperties`、`websearch/WebSearchProperties`、`worker/WorkerResourceDefaults`）：默认值写在字段初始化处，用户可通过 `application.yml` / `labex-agent.*` 环境变量覆盖。
- 新增配置按域归入已有 properties 类，或在域包内新建一个；禁止建一个包罗万象的 `Constants` 类。新增环境变量必须同步更新 README 对应表格和 `.env.example`。
- 纯协议常量（JWT claim、事件类型、状态枚举值、命名空间字符串等不需要用户调参的）留在所属模块内且只定义一次，全仓库引用，不得复制。
- 前端同理：可调常量集中到一个 constants 模块，禁止在组件里内联魔法数字。
- 已知待收敛点（改动到这些文件时必须顺手收敛，不得新增同类硬编码）：`MiniMaxChat` / `OllamaChat` 的 `8192 / 4096`，以及 `ProjectTerminalService` 与 `commandsecurity/AgentApprovedCommandExecutor` 重复的 `MAX_OUTPUT_CHARS = 60_000`。

**8.3 复用优先，禁止复制粘贴**

- 新建方法、变量、常量、工具函数前，先在仓库里搜索是否有等价实现；已有可复用的必须复用或扩展原实现，禁止复制出第二份。
- 已有实现不满足需求时优先改造旧实现并保持调用方兼容；只有改造会破坏权威契约（本文件第 1、2 节）时才允许新增路径，且必须写明兼容期与删除条件（第 5 节）。
- 前端同理：先查 `components/`、`stores/`、`api/index.js` 和已有 composable 是否有等价物，再决定新增。
- 禁止新增无人认领的 `utils` / `helper` 垃圾堆；复用归属按域划分。

### 9. CI/CD 自动化流水线与生产发布纪律（强制执行）

任何涉及**代码上线、版本发布、环境升级或数据库变更**的任务，AI Agent 必须严格查阅并遵循 [CI/CD 自动化流水线发布与数据库迁移规范手册 (deploy/linux/CI_CD_DEPLOYMENT_PLAYBOOK.md)](deploy/linux/CI_CD_DEPLOYMENT_PLAYBOOK.md)：

- **禁止生产现编译**：生产机为 2GB 低内存环境，所有编译打包必须交由 GitHub Actions 云端隔离容器完成，严禁在生产机执行 `mvn package` 或 `npm run build`。
- **本地验证用 preflight**：`node scripts/preflight-release.mjs`（可 `--fast` / `--only=`）在 push 前复刻 CI 判据；注意 migrations 命名门禁要求严格 `upgrade-YYYYMMDD.sql`。
- **数据库增量迁移铁律**：严禁直接导入全量 `schema.sql`。涉及表结构或索引变更时，必须编写幂等脚本 `deploy/linux/migrations/upgrade-YYYYMMDD.sql`，使用存储过程与 `information_schema` 校验 `IF NOT EXISTS`，做到重复执行零破坏、零报错，同时对齐更新开发基线 `backend/src/main/resources/sql/schema.sql`。
- **触发规范**：推送语义化版本标签 `v*`（如 `git tag -a v1.0.0` && `git push origin v1.0.0`）或在 GitHub Actions 页面手动运行流水线，保障容器拉取与服务重启的确定性。注意 `v*` 标签会同时触发 `deploy.yml`（生产发布）和 `daemon-release.yml`（daemon 二进制），只发 daemon 也会带一次完整生产发布。

### 10. 生产数据库受控迁移：当前剩余风险（2026-10-29）

本轮已落实：production 禁用 Spring SQL 初始化、禁用启动期加性迁移器、发布缺少迁移包时阻断、smoke 显式初始化、生产配置契约测试。以下风险仍未闭环，涉及发布前必须逐项确认：

1. **教程种子不会随生产启动自动更新**：`data.sql` 中的 18 条教程 upsert 现在只用于本地/ smoke 基线初始化。教程内容变更必须新增幂等 `upgrade-YYYYMMDD.sql`（或建立独立受控 seed 发布通道）；只改 `data.sql` 不会更新生产。
2. **生产老库缺少启动期自愈**：生产不再由 `AdditiveSchemaMigrator` / `AuthSchemaMigrator` 自动补齐列、索引、表和触发器。发布前必须在只读副本或隔离库核对生产结构；发现缺口只能新增迁移修复，不能依赖应用启动兜底。
3. **迁移台账 checksum 尚未强制校验**：`apply-migrations.sh` 已记录 checksum，但已入账迁移被修改时目前仍只会跳过。上线前应核对 `t_schema_migration` 与仓库迁移文件的 SHA-256；后续应升级为不一致即阻断。
4. **迁移脚本负向测试与幂等自动化仍不足**：目前没有覆盖“已入账文件被改、第二个迁移失败后第三个不执行、非法迁移名、破坏性 SQL”等 CI 用例。修改迁移器时必须补隔离数据库测试，禁止直连生产验证。
5. **首次部署与新库初始化仍是人工步骤**：生产新库必须先显式导入 `schema.sql` 与 `data.sql`，再执行迁移和启动应用。当前没有一条受确认保护的 `init-schema.sh`；操作遗漏会表现为表不存在而不是自动恢复。
6. **真实 JVM + MySQL 生产 smoke 尚未在本次改动后执行**：本次仅完成源码、单测、配置契约和 Shell 语法验证。发布前必须在不触碰生产库的测试环境执行 `bash deploy/linux/smoke.sh [backend-jar] [worker-image]`，确认日志无 `schema.sql` / `data.sql` / 两个 SchemaMigrator 执行记录。
7. **数据库回滚不可自动完成**：镜像和前端可回滚，但已执行迁移不会自动反向。回滚前必须确认迁移是否向后兼容；禁止靠回滚镜像来“回滚数据库”。

以上风险未全部关闭前，不得把生产数据库初始化重新切回 `always`，也不得绕过 `apply-migrations.sh` 直接在全量 schema 上启动生产。

## Build & run

### Backend (Spring Boot, Java 17, Maven)

从仓库根目录：

```bash
cd backend
mvn spring-boot:run                                    # 开发模式，热启动由 spring-boot-devtools 接管（如果引入了）
mvn clean package -DskipTests                          # 打 JAR，产物在 backend/target/
java -jar target/labex-agent-backend-*.jar             # 跑 JAR
mvn -s settings-local.xml spring-boot:run              # 用仓库自带的 Maven 配置（settings-local.xml 默认空 mirror）
mvn test                                               # 跑后端单测（spring-boot-starter-test + spring-security-test 已包含）
```

主类：[com.labex.LabexAgentApplication](backend/src/main/java/com/labex/LabexAgentApplication.java)，带 `@MapperScan("com.labex.mapper")`。

后端测试**不启动 Spring 容器**：450 个测试文件里没有 `@SpringBootTest`，MyBatis 测试手工装配 `SqlSession` + H2 内存库；真实 MySQL 用例（`AgentSyncFeedServiceMySqlIsolationTest` 等）在缺少 `LABEX_AGENT_DB_PASSWORD` 时经 `assumeTrue` 自动跳过。所以 `mvn test` 不需要本地 DB，但"全绿"不代表 MySQL 语义被验证过。

### Frontend (Vue 3, Vite)

```bash
cd frontend
npm install                                            # 仅首次或依赖变更后
npm run dev                                            # 开发服务器：http://localhost:3000
npm run test                                           # node --test 收集 src/**/*.test.mjs（130+ 文件）
npm run check:undef                                    # acorn 作用域检查，等价 ESLint no-undef
npm run build                                          # vite build + chunk 预算检查
npm run preview                                        # 本地预览生产构建
node --test src/composables/sync/syncVerdictVectors.test.mjs   # 跑单个测试文件
```

`vite.config.js` 里 `/api` **和 `/ws`** 都代理到 `http://localhost:8080`（可用 `VITE_API_TARGET` 覆盖；含 WebSocket 透传 `ws: true`）。**改了 vite 配置必须重启 dev server。**

前端测试大多是**读源码做正则断言**（`readFile` + `assert.match`），不挂载组件：改 `.vue` 的结构、props、import 语句会打破对应的 `.test.mjs`。`npm run build` 会检查 chunk 预算（`CloudWorkspace-` / `index-` / `TerminalPanel-` 各自恰好一个 chunk 且不超预算），改懒加载会同时踩"恰好一个"和体积上限两条。

### Desktop daemon（Go 1.24，`daemon/`）

```bash
cd daemon
go vet ./...                                            # deploy.yml 的 daemon 门禁
go test ./internal/... ./cmd/labex-daemon/... -count=1  # daemon-release.yml 只测受测包
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=<tag>" ./cmd/labex-daemon
```

- `daemon/` 是独立 Go module（`github.com/yufeiyang111/LabexCodingAgent/daemon`，唯一外部依赖 gorilla/websocket），没有 go.work：**所有 go 命令必须在 `daemon/` 里跑**。
- **只构建 `./cmd/labex-daemon`**：`cmd/bench-*`、`cmd/live-*` 是诊断/验收辅助命令（live-* 需要真实后端 + JWT），不随发布编译。
- `cmd/bench-sync-write/cputime_windows.go` 只有 Windows 实现：Linux/CI 上 `go vet ./...` / `go test ./...` 会报 `undefined: cpuTime`。
- 版本由 ldflags 注入 `main.version`，未注入时 `--version` 显示 `dev`；CLI 版本必须与 `auth.hello` 上报的 `daemon_version` 一致（`main_test` 覆盖）。
- 凭据/配置在 `%LOCALAPPDATA%\LabexAgent\`（Linux `$XDG_CONFIG_HOME/labex-agent/`）：`device.json`（0600）、`config.json`（目录绑定）、journal 同目录；`run --bind 42=路径` 只是本次临时绑定，不落盘。
- 协议：daemon 只发起出站连接 `/api/ws/device`（`--server` 根地址不带 `/api`）；关闭码 4401 吊销（清凭据不重连）/ 4403 待网页确认 / 4409 被新连接顶替 / 4426 协议不兼容，与后端 `DeviceRevokedCloseStatus` 逐条对应；`protocolVersion = 1` 对应后端 `labex-agent.device.protocol-min/max`。
- 同步的两条进度线（`afterChangeSetId` + `tailUpdateTime`/`tailChangeId`）必须分开保存，契约见 `backend/src/main/java/com/labex/labexagent/sync/README.md`。

### 跨语言契约向量（`shared/`）

- `shared/sync-verdict-vectors.json`：由 JS 实现（`frontend/src/composables/sync/syncFileVerdict.js`）经 `frontend/scripts/acceptance/generate-verdict-vectors.mjs` 生成，JS 测试和 Go `internal/sync` 测试读同一份文件；CI 跑 `--check`。
- `shared/sync-transport-vectors.json`：由后端 `SyncTransportVectorsTest` 从服务端实现生成（回写用 `-Dlabex.sync.writeTransportVectors=true`），Go 测试断言能复现同样的片数 / 片长 / CRC32。
- **改判定顺序或分片算法必须同时跑三端（JS / Go / Java）**，不能手改 JSON。

### 测试执行纪律

**全量测试只属于 preflight 和 CI，开发过程中不执行全量测试。** 后端全量 `mvn test`（约 2400+ 用例、20~40 分钟）跑在 CI 的 `Gate - Backend Full Test Suite`；前端全量 `npm run test` 跑在 CI 和 preflight 的 `frontend-test` 门禁。本地开发再跑一遍是重复付费：跑绿了不额外证明什么，跑红了多半是本地环境差异（例如 export 了 `LABEX_AGENT_DB_*` 会顶掉 `.env`，把 `LabexAgentDatasourceConfigurationTest` 跑挂）。

开发过程中按改动范围跑对应门禁：

| 改动性质 | 开发中本地门禁 |
|---|---|
| 单类 / 单包内部逻辑 | 该包测试 + `mvn compile` |
| 共享构造器、bean 装配、启动路径 | 该包测试 + 全仓扫描型测试（如 `BeanConstructorWiringTest`）+ **启动一次真实 JVM 看 `Started`** |
| schema / 迁移 | 迁移测试 + 隔离库实跑 + 启动一次 |
| 前端单组件 / 单 composable | 对应 `*.test.mjs` + `npm run check:undef`；未改 `.vue` 结构或懒加载时不必跑 `npm run build` |
| 跨语言契约（`shared/*.json`） | 三端（JS / Go / Java）对应测试，见上一节 |
| 涉及运行状态、审批、上下文、工具调用、SSE、前端回放 | 第 6 节那套场景，逐条覆盖 |
| 发版前 | `preflight-release.mjs`（前端全量 + 后端 `test-compile` + 高风险回归）；后端全量由 CI 承担 |

注意 preflight **不含**后端全量测试：它的 `backend` 门禁只做 `test-compile`，`backend-tests` 只跑 7 个高风险测试类。需要后端全量时必须走 CI，不要在本地手工补跑。

少数"对应功能"本身就是全仓范围的测试（`BeanConstructorWiringTest` 扫整个 `com.labex`、`AdditiveSchemaMigratorTimingTest` 断言全量 DDL 条数），改到相关代码时必须跑——它们秒级完成，不属于全量测试。

结论按"源码/测试通过"与"已启动 JVM / 浏览器真实验证"分开写；没有真实验证就不要写成已验证。

### 发布前本地门禁

`node scripts/preflight-release.mjs`（可 `--fast` / `--only=seed,migrations,frontend-undef,file-lines,...`）复刻 CI 判据。CI（`.github/workflows/deploy.yml`）顺序：verify-seed-version → npm ci → check:undef → check-file-lines → npm run test → verdict vectors `--check` → daemon `go vet`/`go test` → `SyncTransportVectorsTest` → `npm run build` → 后端高风险回归 → 后端全量 `mvn test`。

`scripts/check-file-lines.mjs` 强制 400 行/文件上限，只对登记过的目录生效（前端 sync/device 目录、`daemon/internal/sync`、`daemon/internal/device`、`daemon/cmd/labex-daemon`）；**新增受约束目录必须先在脚本 `DEFAULT_TARGETS` 里登记**。迁移文件名必须是 `upgrade-YYYYMMDD.sql`（preflight 的 migrations 门禁会拒绝其他形式；CI 不查命名，`apply-migrations.sh` 只按 `upgrade-*.sql` 排序执行）。

### 没有的命令

前端没有 ESLint / Prettier / `tsc` typecheck（`tsconfig.json` 存在但没有 typecheck script）；后端也没有单独的 `lint` / `format` profile。引入任何新的构建工具前先确认不会和现有依赖打架。

---

## Backend architecture

主入口之上分两层包结构：**基础设施层** (`com.labex.*`) 和 **Agent 核心层** (`com.labex.labexagent.*`)。

### 基础设施层 (`com.labex.*`)

| 包 | 职责 |
|---|---|
| `LabexAgentApplication` | 启动类，扫描 `com.labex.mapper` |
| `controller/AuthController` | `/auth/register`、`/auth/login`、`/auth/userinfo`（在 `SecurityConfig` 里放行 `/auth/**`） |
| `controller/student/StudentProjectController` | `/student/projects/**` 下的项目 CRUD、文件读写、压缩包上传/下载、agent 入口 |
| `controller/student/ProjectCommandSafety` | 终端命令安全校验（黑白名单） |
| `service/AuthService` | 注册 / 登录 / 当前用户查询，密码用 BCrypt |
| `service/StudentProjectService` (+ `impl/StudentProjectServiceImpl`) | 项目列表、文件读写、上传、目录解析 |
| `service/ProjectTerminalService` | 项目内终端命令调度 |
| `filter/JwtAuthenticationFilter` | 解析 `Authorization: Bearer <token>` 写入 `Authentication` |
| `security/JwtUtil` | JWT 签发 / 解析 |
| `config/SecurityConfig` | 默认 `authenticated()`；放行 `/auth/**`、`/error`、`/preview/**`、`/ws/**`、`/ops/**`、`/git/**`、`/sync/download/**`、`/devices/register`、`/tutorials`（后三类靠 ticket / 配对码 / 设备头自校验，不是漏配过滤器） |
| `config/MybatisPlusConfig`、`config/WebSocketConfig` | MyBatis-Plus 分页 / WebSocket 端点注册（`/ws/terminal` 终端、`/ws/device` 设备通道） |
| `entity/` | MyBatis-Plus 实体，命名沿用历史：`AppUser`（对应表 `t_user`）、`StudentProject`（`t_student_project`）、`AgentConversation`、`AgentMessage`、`AgentTask`、`AgentChangeSet`、`AgentFileChange`、`AgentModelConfig`、`AgentMcpServer`、`AgentSkill`、`AgentTokenUsage`、`AgentVerification`、`AgentPermissionApproval`、`AgentRunEvent`、`AgentRunOutbox`、`AgentRunInteraction`、`AgentRunArtifact`、`AgentSubagent`（含 `parentSubagentId` 支持树形结构）、`AgentSubagentEvent`、`AgentEvaluationRun` |
| `mapper/` | MyBatis-Plus BaseMapper，每个 entity 一个 |
| `common/Result` | 统一返回 `{code, data, message}`（前端 request.js 里只把 `code === 0` 视作成功） |

**鉴权闭环**：`SecurityConfig` 放行 `/auth/**` → 用户登录拿 token → 前端把 token 放进 `Authorization` header（`stores/user.js`）→ `JwtAuthenticationFilter` 校验 → 把 userId 写进 `Authentication`（`auth.getName()` 就是 userId）→ Controller 从 `Authentication` 取 userId 当 studentId 用。

### Agent 核心层 (`com.labex.labexagent.*`)

这是项目里最复杂的一块。Agent 调用链大致是：

```
HTTP request
  → StudentAgentController / AgentExtensionController / AgentModelConfigController
  → AgentContextOrchestrator / AgentConversationService / AgentInteractionService
  → AgentLoopEngine                       ← 整个 Agent 的主循环
      → LlmProviderFactory                ← 选 provider（OpenAiCompatibleProvider 等）
      → 模型返回 tool_call 序列
      → ToolRegistry                      ← 按 name 找实现
      → labexagent/tool/impl/*Tool        ← 31 个模型可见工具
      → DiffService / GitSnapshotService  ← 改动落盘 / 回滚
      → AgentSsePublisher                 ← 通过 SSE 把事件流式推回前端
```

每个子包负责什么：

| 包 | 职责 |
|---|---|
| `runtime/AgentLoopEngine` | Agent 主循环、SSE 推送、工具调度（约 6000 行单文件，改动要小步）；循环/预算阈值集中在 `AgentLoopProperties`（`labex-agent.loop.*`），总轮数上限默认 0 = 不启用 |
| `runtime/AgentContext` / `AgentContextManager` | 会话级派生缓存（token 计数、上下文视图）；**不是 transcript 权威**——权威在 `AgentRunMessage` / `AgentRunPart`（见治理第 2 节） |
| `runtime/AgentCancellationRegistry` | 中断信号（前端 `/agent/interrupt`） |
| `runtime/AgentSsePublisher` | Spring `SseEmitter` 封装 |
| `runtime/ToolCallExtractor` | 从模型输出里解析 tool_call JSON |
| `service/AgentConversationService` | 对话 + 消息的 CRUD（落库到 `t_agent_conversation` / `t_agent_message`） |
| `service/AgentTaskService` | 任务级编排 |
| `service/AgentContextOrchestrator` | 跨轮上下文裁剪、压缩、fork |
| `service/AgentInteractionService` | 跟 permission / question tool 的人机交互 |
| `service/AgentMetricsService` + `service/TokenTracker` | token 用量统计（落库 `t_agent_token_usage`） |
| `service/AgentPostEditHookService` | 文件改完之后的钩子（lint、format、auto-test） |
| `service/AgentWorkspaceMemoryService` | 跨会话的 workspace 记忆 |
| `service/ProjectCodeMapService` / `ProjectIndexService` | 项目代码索引（repo map、文件树） |
| `tool/AgentTool` (接口) + `tool/impl/*Tool` | 34 个实现类，31 个注册给模型（`repo_clone` / `external_directory` 在 `ToolRegistry.DISABLED_TOOLS` 禁用、`invalid` 仅内部；旧名经 `ToolRegistry.COMPATIBILITY_ALIASES` 映射） |
| `tool/ToolRegistry` | 按 name 注册 / 查找工具实现 |
| `permission/*` | 工具调用前的权限规则匹配 + 等待前端 approve |
| `llm/LlmProvider` (接口) + `OpenAiCompatibleProvider` | 抽象 LLM 调用；走 OpenAI-compatible 协议 |
| `mcp/McpManager` / `McpClient` / `McpToolAdapter` | MCP server 连接与工具适配 |
| `lsp/LspSessionManager` | lsp4j 进程管理（按需启动 jdtls / ts / vue / pyright） |
| `skill/SkillDiscoveryService` | 扫描用户自定义 skill |
| `diff/DiffService` / `GitSnapshotService` / `PendingChange` | 改动快照 + apply/reject/undo |
| `prompt/LabexSystemPrompt` | 系统提示词装配 |
| `terminal/TerminalWebSocketHandler` + `TerminalSession` | 项目内交互式终端（WebSocket） |
| `command/*` | Agent 内部命令（区别于终端命令） |
| `run/AgentRunLifecycleService` + `AgentRunStateMachine` | `AgentTask.status` 唯一写入入口、状态机与租约（见治理第 3 节） |
| `device/` | 设备配对 / 凭据 / `/ws/device` 长连接（`DeviceChannelHandler`）、`DeviceRevokedCloseStatus` 关闭码契约 |
| `sync/` | 桌面同步供给：`/agent/changes/feed` 只读投影、`sync.*` WSS 下发、下载票据；**契约见本包 `README.md`** |
| `dto/AgentEvent` + `AgentStreamRequest` | SSE 事件 / 流式请求体 |

工具列表（[backend/src/main/java/com/labex/labexagent/tool/impl/](backend/src/main/java/com/labex/labexagent/tool/impl/)，34 个类）：`ReadFileTool`、`WriteFileTool`、`EditFileTool`、`ApplyPatchTool`、`BashTool`、`RunCommandTool`、`ExecuteCodeTool`、`RunTestsTool`、`GrepTool`、`GlobTool`、`SearchCodeTool`、`RepoMapTool`、`ProjectOverviewTool`、`ReadToolOutputTool`、`ListFilesTool`、`LspTool`（旧名 `lsp_symbols` / `diagnostics` 是兼容别名）、`WebSearchTool`、`WebFetchTool`、`ImageUnderstandingTool`、`RetrieveContextTool`、`SkillTool`、`McpCallTool`、`TodoWriteTool`、`CreatePlanTool`、`PlanExitTool`、`QuestionTool`、`TaskTool`、`ProposeProjectConfigTool`、`StartPreviewTool`、`StopPreviewTool`、`ContextNoteTool`；`RepoCloneTool` / `ExternalDirectoryTool` 已禁用，`InvalidTool` 是内部占位。plan / explore 模式的工具白名单在 `ToolRegistry.MODE_ALLOWED_TOOLS`。

### RAG 子系统 (`com.labex.rag.*`)

跟 `labexagent.llm` 是两套独立的 LLM 抽象，**不要混用**：
- `rag/llm/MiniMaxChat`、`OllamaChat` + `LLMChat` 接口 —— 给 RAG / 图片理解 / Web 搜索用的。
- `labexagent/llm/OpenAiCompatibleProvider` —— Agent 主循环用的。

`rag/config/RagConfig` 把 `MINIMAX_API_KEY` / `MINIMAX_BASE_URL` / `TAVILY_API_KEY` 读成 Spring Bean。

---

## Frontend architecture

```
main.js  ── 装载 Pinia、Vue Router、主题 store；Element Plus 按需引入（unplugin-vue-components + ElementPlusResolver，不要 app.use(ElementPlus)）
  └─ App.vue
       ├─ router/index.js  ── 懒加载路由（懒加载 chunk 受 check-chunk-budget 门禁约束）
       │    ├─ / /login /legal/:slug /tutorials(/:slug) /ops          (公开)
       │    └─ /projects /workspace/:projectId /devices               (auth)
       └─ stores/user.js   ── token + userInfo (localStorage 持久化)
            └─ utils/request.js  ── axios 实例，baseURL /api，自动带 Bearer
                 └─ api/index.js ── 所有后端 API 封装 (authApi / projectApi)
```

- `components/cloud/` 是 CloudSpace / CloudWorkspace 里用到的子组件。
- `components/sync/` + `composables/sync/`、`composables/device/` 是桌面同步与设备管理的前端侧（与 `daemon/`、后端 `sync/` 走同一套契约；STATUS.md 说明接线范围）。
- `components/terminal/` 是 xterm 终端封装（`@xterm/xterm` + `addon-fit` / `addon-search` / `addon-web-links`）。
- `components/MonacoEditor.vue` + `@guolao/vue-monaco-editor` 提供编辑器。
- 主题样式：[src/styles/wabi-sabi.scss](frontend/src/styles/wabi-sabi.scss)。
- 鉴权守卫在 [router/index.js](frontend/src/router/index.js) 的 `beforeEach`：未登录访问受保护路由会被踢到 `/`（Landing），不是 `/login`。

API 调用全部走 `projectApi.xxx(projectId, ...)` 形式，路径前缀 `/student/projects/{id}/...`。**新增前端 API 调用时在 `src/api/index.js` 集中加，不要在组件里写裸 axios。**

---

## Configuration & data

- 后端配置：[backend/src/main/resources/application.yml](backend/src/main/resources/application.yml)。所有环境变量都带默认值，所以即便不 export 也能起来，但生产环境必须覆盖 `LABEX_AGENT_JWT_SECRET`（≥64 字节，不能用占位值）、`LABEX_AGENT_DB_PASSWORD`、`LABEX_AGENT_SECRET_STORE_MASTER_KEY`（Base64 32 字节）、`MINIMAX_API_KEY`——缺了会被 `ProductionStartupValidator` 直接拒绝启动。
- `application.yml` 通过 `spring.config.import` 读取 `${user.dir}/../.env` 与 `${user.dir}/.env`：从 `backend/` 目录启动才会加载仓库根的 `.env`。`.env` 已被 gitignore，不要提交。
- 本地开发默认由 `spring.sql.init.mode: always` 在启动时执行 [schema.sql](backend/src/main/resources/sql/schema.sql) 与 `data.sql`。**生产 profile 强制 `never`，且启动期 `AdditiveSchemaMigrator` / `AuthSchemaMigrator` 不加载（`@Profile("!prod & !production")`）**；生产结构变更只能新增 `deploy/linux/migrations/upgrade-YYYYMMDD.sql`，由发布流水线的 `apply-migrations.sh` 按台账执行。
- 前端配置：[frontend/vite.config.js](frontend/vite.config.js)（别名、端口、代理）。
- 用户级运行时数据落在 `${LABEX_AGENT_PROJECT_BASE_PATH}`（默认 `D:/LabexAgent/workspaces`）下，**已被 .gitignore 忽略**。

---

## Common gotchas

- **改了 application.yml 里的 `server.servlet.context-path`**：前端 Vite 代理的 `target` 也要相应调整（默认就是 `/api`）。
- **改了 vite.config.js 里 `proxy['/api'].target`**：必须重启 Vite dev server，HMR 不会重载代理配置。
- **改了 vite.config.js 把 `ws: true` 去掉**：流式对话回退成一次性返回，用户体验直接崩。
- **Agent 流式对话走 `SseEmitter`（POST `/agent/stream`），不是 EventSource 也不是 WebSocket**：前端 `useAgentStream` 用 `fetch` + `agentSse.js` 手动解析 SSE 帧（90s 空闲看门狗），断线 / 刷新恢复走 `/agent/tasks/{taskId}/subscribe` 的 durable 事件通道；`api/index.js` 里的 `askAgent`（POST `/agent/ask`）不是流式路径。
- **`TerminalWebSocketHandler`（`/ws/terminal`）和 `DeviceChannelHandler`（`/ws/device`）才走 WebSocket**，端口和 SSE 不共享连接池。
- **新增 Tool**：实现 `labexagent/tool/AgentTool` 接口，然后在 `ToolRegistry` 里注册。权限策略对应在 `labexagent/permission/DefaultPermissionRuleset` 加规则；名字不能撞 `COMPATIBILITY_ALIASES`（旧名仅供 durable replay，不再暴露给模型）。
- **新增 MCP server**：UI 走 `AgentModelConfigController` / `AgentMcpServerService`，后端通过 `McpManager` 连接。
- **JWT secret 不足 64 字节**：`JwtUtil` 只会 warn 并派生 HS512 key；真正拒绝启动的是生产 profile 的 `ProductionStartupValidator`（同时要求 secret-store master key）。
- **改同步判定 / 分片算法**：`shared/*.json` 是三端契约，先看"跨语言契约向量"一节，不能只改一侧。
- **新增受 400 行约束的模块目录**：先在 `scripts/check-file-lines.mjs` 的 `DEFAULT_TARGETS` 登记，否则 CI 之外的目录不设防。
- **`t_user` / `t_student_project` 等表名沿用历史**（前缀 `t_`，列名 snake_case），跟 entity 类名驼峰无关。MyBatis-Plus 已开 `map-underscore-to-camel-case`，所以 entity 字段直接驼峰即可。