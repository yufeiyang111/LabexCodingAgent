# Agent Runtime 可维护性与代码卫生审计

审计日期：2026-11-12。范围：Agent runtime 与直接依赖。

## 1. 结论与推荐顺序

当前回归面过广的主要原因是：模型调用、工具调用、审批恢复、压缩、完成判定和事件投影已经有各自的模块，但 `AgentLoopEngine` 仍掌握这些模块之间大量具体协议。维护者修改一条工具路径时，还需要理解其他路径如何持久化、等待、恢复和收尾。继续按代码段增加协调类，容易把这些知识分散到更多文件。

推荐深化现有模块：用较小的接口隐藏完整行为，让调用方和测试通过同一个入口使用它们。先固定持久化行为，再逐条收敛调用路径。暂缓拆 Maven 工程或独立服务，优先解决同一进程内的职责、事务和验证归属。

本次最明确的功能缺陷是 **outbox 在一次可恢复失败后可能永久饥饿**。死代码方面，当前范围找到 **7 个高置信度私有未调用方法，共 84 个物理行**，以及 **3 个只赋值不读取的注入字段**。这些清理有价值，但缩小回归面还需要消除活跃路径中的重复编排。

建议依次推进：

1. 独立修复 outbox 饥饿，并加入真实数据库查询的回归测试。
2. 独立清理私有未调用方法；冗余字段与构造参数分开处理。
3. 把关键行为固定在已有模块的接口测试上，逐步替代源码字符串断言和私有方法反射。
4. 先直接消费模型的类型化结果，再逐条收敛工具路径。
5. 分别深化压缩、完成判定、事件投影与配置归属。
6. 职责稳定后再决定是否需要 Maven 模块化。

## 2. 审计基线与证据等级

| 项目 | 本次基线 |
|---|---|
| 仓库 | `D:\LabexAgent`，`main`，HEAD `c76a85e` |
| 实际审计对象 | 当前工作树；存在其他开发中的修改，不能把全部内容等同于该提交 |
| 主体 | `backend/src/main/java/com/labex/labexagent/runtime` |
| 直接依赖 | `run`、`context`、工具/审批、Provider、MCP、完成证据、事件订阅及相关测试 |
| 路线图与门禁 | `PROJECT_OPTIMIZATION_PLAN.md`、状态收敛计划、发布 workflow、runtime 验收脚本 |
| OpenCode 参考 | 本地 `D:\opencode\opencode-dev`，`packages/opencode/package.json` 版本 `1.17.4` |
| 产出 | 源码审计与分阶段建议 |

本文的证据分为三类：

- **确认的源码缺陷**：受支持的调用路径可达，源码足以推导失败；动态验证状态统一见第 11 节。
- **确认的维护性问题**：重复职责、调用耦合、测试形状或配置分散可直接从仓库观察到。
- **待契约确认的清理候选**：仓库内没有调用，但涉及公开入口、动态装配或外部扩展，不能据此直接删除。

`E01` 等编号指第 12 节的文件链接。行号均对应本次工作树；物理行数包含空行，不能当作复杂度、注入依赖数或拆分目标。

## 3. 为什么改动会扩散

### 3.1 已有权威归属

| 事实或行为 | 现有归属 | 拆分时应保留的接口契约 |
|---|---|---|
| 任务状态、执行 epoch、租约 | `AgentTask`、`AgentRunLifecycleService` 及执行租约模块 | 状态迁移经 lifecycle；执行写入携带有效 fence；终态和等待态有明确区别 |
| transcript、tool call/result、Tool Part | `AgentRunMessage`、`AgentRunPart` 及既有写入模块 | 持久化事实可恢复；不能新增长期驻留的 Provider 历史 |
| Provider、预算与恢复读取视图 | `AgentTranscriptProjectionService` | 从 Message/Part 重建；压缩后读取最新 checkpoint 与 tail；只读投影不成为新事实源 |
| 审批与用户交互 | 持久化 interaction、原始 `toolCallId` 对应的 Part | 批准/拒绝/恢复幂等；不能靠内存 waiter 恢复 |
| 单轮模型流 | `AgentModelTurnExecutor` | 能力协商、流聚合、工具身份、取消及 watchdog |
| 工具解析与执行门禁 | `AgentToolTurnExecutor` | scope/mode/exposure、schema、fence、超时与调用身份 |
| 原生工具批次 | `LabexNativeToolBatchExecutor` | 完整批次先落库、确定性结果顺序、中断与剩余 Part 收口 |
| 压缩 | `AgentCompactionService`、`CompactionAgent`、projector | 压缩记录与状态有唯一写入方；完整 turn、摘要、tail、预算可恢复 |
| 完成证据与最终答复 | `AgentRunFinalizer`、`AgentFinalizationRecoveryService`、`LabexNativeCompletionProjector` | 服务端证据决定是否可完成；最终任务迁移仍经 lifecycle |
| 可重放事件与实时显示 | `AgentRunEvent`、transactional outbox、`AgentTaskEventSubscriptionService`、`AgentSsePublisher` | durable event 与游标是事实；连接只是观察者 |
| 文件与验证证据 | workspace、Git/change-set、verification | 实际副作用和服务器记录决定证据；不能以模型自述替代 |

这意味着本轮应调整“调用方需要知道什么”，而不是重新建立一套运行时所有权。

### 3.2 主循环的实际职责跨度

`AgentLoopEngine` 为 **5,944 个物理行**；实际 `runLoop` 为 `E01:809–2173`，`803–807` 只是转发重载。启动、恢复和后台子代理都会进入这里：普通入口见 `E24:253`，用户交互恢复见 `E24:437、467`，调度恢复见 `E25:213`，重试见 `E26:81`，子代理见 `E27:136`。

| 主循环区间 | 当前职责 | 扩大回归面的原因 |
|---|---|---|
| `809–1011` | 任务/配置、execution lease/fence、workspace checkout | 启动准备与恢复前提集中在同一大方法 |
| `1012–1107` | 上下文、计划/进度投影、工具暴露、durable transcript 与交互恢复 | prompt、兼容视图、恢复消费顺序相互可见 |
| `1108–1238` | guard、mode、计划、预算、压缩、admission | 同一轮次需要组合多项准入与恢复结果 |
| `1239–1375` | 模型请求、执行、事件、usage | 已有执行模块，调用方仍操作动态结果结构 |
| `1377–1802` | 原生批次、其他结构化工具、文本恢复工具 | 三类入口的持久化/等待/收口知识没有完全收敛 |
| `1803–1930` | 完成质量、证据、恢复、最终答复 | 完成决策与显示/状态顺序由 loop 组合 |
| `1934–2080` | overflow、timeout、retry | 调用方理解压缩、schema 缩减和有限恢复预算 |
| `2082–2173` | 异常与资源清理 | 各提前退出路径都需维持一致清理语义 |

其中，原生结构化调用已走 `processLabexNativeToolBatch` → 批次执行模块（`E01:1394–1407、4776、4814`）；其他结构化路径（`1410–1643`）和文本恢复路径（`1648–1802`）仍在 loop 中维护 journal、执行、结果投影与等待分支。`execTool`（`E01:2365` 起）还组合命令归一化、审批/失败守卫、快照、post-edit hook、指标与投影。

因此，一次“修改工具执行结果”的变更，实际可能同时碰到执行门禁、批次收口、审批恢复、完成证据和事件输出。把 `execTool` 原样搬进一个转发类，调用方仍需知道同样多的约束，回归面不会自然缩小。

## 4. 问题清单与优先级

P1 表示应优先修复或先建立保护；P2 表示分阶段治理；P3 表示局部债务。优先级不代表已经发生生产事故。

| 编号 | 优先级 | 结论 | 证据与影响 |
|---|---|---|---|
| F01 | P1 | outbox 的失败退避与前驱阻塞组合会造成永久饥饿 | 确认的源码缺陷；`E11:50–54、107–113、183–192`；详见第 5 节 |
| F02 | P1 | 工具生命周期与收尾协议仍由多个活跃分支分别编排 | 确认的维护性问题；`E01:1377–1802、2365、4776`；修改和验证不能局限在工具模块 |
| F03 | P1 | 部分关键连线测试依赖源码文本/私有方法，不能单独证明恢复行为 | 确认的测试可维护性问题；`E17:33–41`、`E18:13–55`、`E19:164`；与真实行为测试并存 |
| F04 | P2 | 模型类型化结果在 loop 中被转回 Map 与字符串分派 | 确认的维护性问题；`E01:1278–1280` 对比 `E03:395–426`；协议知识泄漏给调用方 |
| F05 | P2 | 活跃的超时、线程数与队列容量仍散落在业务类中 | 确认的配置治理缺口；`E01:3216–3230`、`E03:34–36`、`E04:21–33`、`E05:44–46、77–94` |
| F06 | P2 | 子代理结果投影反向依赖 Engine 的静态 publisher 入口 | 确认的包间耦合；`E14:43–46`；run 层需要知道 runtime 活跃连接机制 |
| F07 | P2 | 仓库内自动测试门禁集中在发布 workflow | `.github/workflows` 当前只有 `deploy.yml`，触发为 `v*` tag 或手动（`E22:3–7`）；PR 阶段缺少仓库内声明的同等入口 |
| F08 | P3 | 子代理事件锁按历史 subagent ID 常驻 | `E15:4、6` 的 `computeIfAbsent` 没有释放路径；长驻进程不断创建 ID 时锁对象会累计 |

F03 的判断不是“没有测试”。已有模型流、schema 拒绝、多工具顺序、审批、取消、投影恢复、事件重放和 JVM 重启验收；需要改善的是模块接口的行为保护，以及个别真实故障的覆盖。

## 5. F01：outbox 一次失败后永久饥饿

### 5.1 可达路径与失败条件

Agent 的工具事件经过 `sendEvent` → `AgentSsePublisher.send` → lifecycle 的事件/outbox 持久化（`E01:1442、5620–5621`；`E08:75–96`；`E10:780、858–869`）。默认总轮数没有任意硬上限（`E28:10–13`）；正常长任务或投递积压可以产生超过 100 条事件。

publisher 的三个规则组合存在活性问题：

1. 查询只取 `pending`、已到期的记录，按 `available_time` 升序，`LIMIT 100`（`E11:50–54`）。
2. 真正失败的前驱按退避推迟 `available_time`；首次 claim 的 attempts 为 1，对应 2 秒（`E11:156–171、183–192`）。
3. 因前驱未发布而阻塞的后继恢复为 pending，保留原来的旧 `available_time`，同时还原 attempts（`E11:107–113`）。

取同一 task 已积压的事件 `1…101`，原始到期时间按序递增，且都早于事件 1 失败后的重试时间：

| 轮询 | 选中记录 | 处理结果 |
|---|---|---|
| 第一次 | `1…100` | 事件 1 的投影或 sink 临时失败，重试时间移到未来；`2…100` 因前驱未发布恢复到原来的到期时间 |
| 第二次 | `2…101` | 100 条旧记录占满查询窗口；全部因未发布前驱被推回旧到期时间 |
| 事件 1 的重试时间到达后 | 仍是 `2…101` | 它们仍排在事件 1 之前；事件 1 永远进不了这 100 条候选 |

失败原因即使已经消失，也没有下一次执行机会。其他 task 的较晚记录还可能被同一个窗口挤住。这里需要的是任务长度、短暂投递失败和正常轮询，不需要异常输入或并发竞态。

### 5.2 影响与修复方向

outbox 是事件到 Message/Part 的持久化修复屏障（`E11:119–127`），因此该缺陷会卡住后续投影修复与 outbox 广播。lifecycle 已有同步 Part 投影与失败后的 outbox 修复路径（`E10:816–824`）。事件订阅还会直接按数据库日志追赶游标（`E09:114–125、232–242`），所以不能把这项缺陷等同于“所有 SSE 永久丢失”或“transcript 全部没有写入”。

优先选择局部修法：**前驱阻塞时保留 attempts 语义，但推进后继的下次可选时间，使已到期前驱最终能进入查询窗口。** 另一种有效方案是先筛选满足前驱条件的记录，再应用 LIMIT；它需要审查数据库查询与索引代价。无需增加内存 registry 或另一套调度状态。

### 5.3 必须新增的失败回归

现有 `AgentRunOutboxPublisherTest` 覆盖单条失败重试（`E12:86–109`）和单个后继阻塞（`157–182`），没有验证满批次候选的最终进展。

新增测试应使用真实 mapper 与隔离数据库查询，构造上述 101 条记录，令事件 1 只失败一次；推进到重试已到期的时刻后，经过有限次轮询，断言全部按序发布，并验证后继的阻塞不消耗失败 attempts。再加入另一个 task，确认没有被同一候选窗口长期饿死。

固定 mock 返回列表会绕过排序与 LIMIT，不能作为这项缺陷的主要回归证据。

## 6. 死代码与冗余依赖

### 6.1 高置信度私有未调用方法

本次对 `backend/src/main`、`backend/src/test`、`scripts` 做名称与反射字符串检索，包含隐藏/忽略文件；下列私有方法只命中声明，没有发现注解、接口实现、生命周期或自定义 AOP 入口。它们是下一轮局部删除的优先候选。

| 文件 | 方法 | 声明到结束行 | 物理行数 |
|---|---|---|---:|
| `AgentLoopEngine` | `nativeToolCallId(Map<String,Object>)` | `E01:2898–2905` | 8 |
| `AgentLoopEngine` | 实例方法 `sha256(String)` | `E01:2922–2924` | 3 |
| `AgentLoopEngine` | `shellTimeout(JsonObject)` | `E01:3244–3255` | 12 |
| `AgentLoopEngine` | `interactionWaitingState(ToolResult)` | `E01:5595–5598` | 4 |
| `AgentLoopEngine` | `extractToolNameFromContent(String)` | `E01:5893–5904` | 12 |
| `AgentLoopEngine` | `extractToolArgsFromContent(String)` | `E01:5906–5936` | 31 |
| `AgentContextManager` | `legacyCompactToolResult(String,String)` | `E02:190–203` | 14 |
| 合计 | 7 个私有方法 |  | **84** |

只统计方法声明和方法体；不包含相邻注释、import、空白整理或字段。删除时应单独复核本轮之后的新调用，并用编译和已有相关行为测试确认结果。

### 6.2 只赋值不读取的注入字段

`AgentLoopEngine` 中以下字段只有声明和构造赋值：

| 字段 | 声明 | 赋值 | 可收敛内容 |
|---|---|---|---|
| `miniMaxChat` | `E01:240` | `308` | 先删除冗余字段/赋值，再确认构造参数契约 |
| `ollamaChat` | `E01:241` | `309` | 同上 |
| `ragConfig` | `E01:242` | `310` | 同上 |

这是 3 个字段、3 次赋值，不是 3 个死亡 Bean。`MiniMaxChat`、`OllamaChat`、`RagConfig` 仍被 Provider 工厂/Web 搜索路径使用（`E31:70、74–75`；`E32:152–153`）。

构造器是 `@Autowired` 的 public 入口（`E01:302–303`），含 26 个参数；MiniMax/Ollama 参数还带 `@Lazy`。直接减少参数会同时影响 Spring 装配和直接构造的测试（例如 `E17:160–164`），应与纯字段删除分开审查。

### 6.3 公开入口与明确保留项

| 对象 | 当前证据 | 处理结论 |
|---|---|---|
| `AgentLoopEngine.getActivePublisher` | `E01:200–202`；仓库内只找到定义 | 公开入口候选，确认扩展/外部调用契约后再删除 |
| ToolRegistry 动态注册入口 | `E29:291、296`；无生产调用 | 公开扩展接口候选；不能按私有方法标准直接删除 |
| `sha256Static` | `E01:2912–2920`；`2895` 有调用 | 保留；不能与未调用的实例包装混淆 |
| `escapeJson` | `E01:5938–5943`；`5884` 有调用 | 保留 |
| `AgentContextManager.compactToolResult` | `E02:67、71、79` 通向工具输出投影 | 活跃路径；只投影模型输入，不替代原始 Part |
| `pruneToolResult`、`smartLimit` | `E02` 内有实际调用 | 保留；不能随 legacy 方法一起删除 |
| `publishToActiveTask` 与活跃 publisher Map | 子代理结果仍调用；loop finally 使用 `remove(taskId,sse)`（`E01:2143`） | 活跃实现；治理静态耦合，不应作为死代码删除 |
| Spring AgentTool 与 MCP 适配器 | `E29:61–80` 自动收集；`E30:61–69、123、139–147` 按作用域暴露 | Java 直接引用数量不能证明工具死亡 |

当前证据没有支持“RAG 子系统已经无用”或“工具全部注册在全局会造成跨用户 MCP 调用”的结论。后续扩大全仓死代码审计时，应沿 Spring 装配、MCP scope、HTTP/调度入口、配置与反射入口追踪可达性，再决定清理。

## 7. 模块拆分方案

### 7.1 取舍

| 方向 | 收益 | 代价 | 决策 |
|---|---|---|---|
| 深化现有 executor/projector/压缩/完成模块 | 复用现有权威归属，变更可局部验证和回滚 | 需要认真设计结果语义并逐条迁移调用方 | **本轮推荐** |
| 按 loop 阶段新增一组 Coordinator | 文件体量可以快速下降 | 若继续传入大上下文、回调和 Map，调用方知识只是分散 | 不作为默认路线 |
| 立即拆 Maven 模块或进程服务 | 可以强化编译/部署隔离 | 当前事务、恢复和事件仍跨职责；会先增加迁移与运维成本 | 待内部接口稳定后评估 |

模块深度的验收依据是：调用方需要理解的配置、顺序、错误模式更少，维护知识集中，测试能从模块入口验证完整行为。行数下降是结果之一，不能作为唯一目标。

### 7.2 各模块对外应隐藏什么

下表为建议的语义契约，不表示这些签名或结果枚举已经存在；建议的结果仅表达本次操作，不另建持久化任务状态。

| 模块及现有入口 | 建议的小接口 | 应收进实现的知识 | 调用方保留的职责 |
|---|---|---|---|
| `AgentModelTurnExecutor.execute`（`E03:64`） | request → 现有类型化 `ModelTurnResult`；保留 event sink | Provider 能力、流片段拼接、原生 ID、watchdog/取消、结构化失败 | 选择是否进行下一轮；usage 与可见输出采用结果字段 |
| `AgentToolTurnExecutor.resolve/execute`（`E04:81、154、183`） | 归一化调用 + durable identity + fence → 本次工具结果/等待/中断等类型化结果 | schema/作用域门禁、命令归一化、审批判定、调用事实、执行前后证据和 hooks 的一致顺序 | 使用结果决定继续或等待；任务迁移仍调用 lifecycle |
| `LabexNativeToolBatchExecutor.execute`（`E05:119`） | 已准入的完整原生 batch → 现有 typed batch result | 全批 pending 落库、并发派发、provider 顺序投影、终止与剩余 Part 收口 | 选择下一轮；不逐工具重做 journal 与等待逻辑 |
| `AgentTranscriptProjectionService`（`E06:178、308、314、326`） | 显式读取 provider/budget/recovery/compaction 视图 | 最新压缩记录、tail、交互恢复视图、输出投影 | 使用只读结果；不能把投影视图维护成第二份跨迭代 transcript |
| 既有压缩模块 | 完整压缩请求 → changed/no-change/cancelled/failed 的结果与预算 | 选材、previous summary、压缩记录、模型与确定性 checkpoint、token 减少判定、终态收口 | 选择是否继续、缩减 schema 或结束；无需操作 compaction record |
| `AgentRunFinalizer` 及既有 recovery/projector | final text + fence + 服务端证据 → 完成处置结果 | 证据判定、preview 声明、有限纠正、可见但未验证的处理 | 通过 lifecycle 应用唯一任务迁移，并按既有协议发布 FINAL/DONE |
| 既有事件发布/订阅模块 | durable event sequence → 实时追赶 | 活跃连接查找、游标去重、进程内通知 | run 领域模块只追加事实，不静态调用 Engine |

工具模块深化仍通过现有 journal、Part、interaction、permission、证据与 lifecycle 写入方工作；集中调用顺序不等于重建事实源。避免把每一步重新暴露成对 Engine 的回调，否则调用方仍需掌握全部生命周期。

压缩应作为现有模块的完整操作：由 `CompactionAgent` 承接运行时执行入口，在内部组合既有 `AgentCompactionService`、projector、选材与 token 估算；`AgentCompactionService` 继续唯一管理压缩记录状态。不要把模型调用塞进纯持久化写入方，也不要新增同职责的平行压缩协调器。当前完整操作仍留在 `E01:4492–4626`，这是后续迁移的具体 seam。

最终答复同样保留现有分工：`AgentRunFinalizer.assess` 已基于 fenced 持久化证据判定（`E07:32–57`），应让调用方得到明确处置结果，而不是复制评估器或在 finalizer 中直接写 `AgentTask.status`。

### 7.3 工具路径逐条收敛

1. 保留输入适配差异：原生结构化调用、其他 profile 的结构化调用、文本恢复各自解析。
2. 逐条调用共同的解析准入/单工具执行模块，统一 durable identity、命令策略、审批和执行证据。
3. 原生批次继续由批次模块处理完整持久化、并发与有序投影。
4. 每收敛一条路径，删除该路径原有的重复执行/收口分支，并验证输入到持久化事实的行为。

不能把文本解析器机械接入原生并行 batch，也不能在收敛接口时顺便改变其他 profile 的执行顺序。结构化批次仍须先持久化全部调用；恢复出来的调用 ID 必须保持确定性。

## 8. 必须保住的行为与现有覆盖

| 行为 | 已有证据 | 下一轮改造的保护重点 |
|---|---|---|
| 单轮模型流、参数/名称/ID 聚合 | `AgentModelTurnExecutorTest:103–117` | 从 executor 接口断言结果；loop 直接消费类型化字段 |
| 无效 JSON/必填参数拒绝 | `AgentToolTurnExecutorTest:163–182` | 拒绝时零工具执行、零副作用；各输入适配走同一门禁 |
| 批次先落库、完成顺序与 provider 投影顺序 | `LabexNativeToolBatchExecutorTest:49–91` | 并发完成顺序可不同，结果归属和投影顺序固定 |
| 审批阻塞与剩余 skipped | 同上 `95–138`；loop `E01:1563–1573、4915–4921` | waiting 与 terminal 分开；不能伪发 FINAL/DONE |
| 批次取消 | 同上 `142–179` | 已完成副作用有记录，未执行 Part 显式 interrupted/skipped |
| interaction 恢复 | `E01:1070–1094、1778–1791` | 原始 toolCallId、claim 消费、等待事实、resolved 投影一致 |
| 最新压缩记录加 tail 恢复 | `AgentTranscriptProjectionServiceTest:275–291` | Provider/预算/恢复都从 durable projection 读；选材视图不注入 Base64 |
| 压缩取消只收口一次 | `E19:38、58、79、102`；`E20:1667–1681` | 无 running 悬挂、无取消后成功记录、唯一 RUN_CANCELLED |
| JVM 重启后的审批/压缩 | `E20:1215–1266、1771–1813` | 重启后等待可继续、epoch/fence 有效、Part 与调用身份一致 |
| overflow 有限恢复 | `E01:1947–2001` 已组合 policy、压缩、重估、schema 缩减和有限失败 | 保持有界；不能退回同一 prompt 无限重试 |
| SSE 断线、cursor、重放 | 现有 controller replay/task-event、run replay、publisher durability 测试及 `E09` | 从持久化事件追赶；不能把断开连接当作任务完成 |
| 完成与文件验证证据 | `E07` 及现有 finalization/evidence 测试 | 模型不能设置完成布尔值；preview 声明与真实证据一致 |
| 会话隔离与前端 reducer | 现有会话/事件测试；跨层验收要求 | 新旧会话、重复 cursor、审批重复提交、Part 合并和持久化状态一致 |

当前源码断言例如 `source.contains("processLabexNativeToolBatch(")`（`E17:33–41`）能约束文本形状，但不能证明运行时确实保存了所有 Part、取消后未继续执行或重启正确恢复。私有反射行为测试有实际价值，但它们绑定实现位置，导致移动方法也需要一起迁移测试。

改造时应在同一 PR 中，用模块入口的同等或更强行为断言替代相应旧断言。保留必要的架构禁令测试，例如禁止回到跨迭代可变 transcript；它们作为补充，不能替代状态与恢复测试。

## 9. 分阶段路线图

各阶段单独审查和提交。除真正引入新的权威模型/读取契约外，不增加迁移框架、feature flag 或长期平行路径。若实际发生状态模型迁移，按现有状态收敛计划执行双写、shadow compare、切换读取、观察旧写入与删除兼容路径。

| 阶段 | 改动范围 | 验收证据与完成条件 | 回滚单位 |
|---|---|---|---|
| S1：outbox 修复 | publisher 的前驱阻塞调度与对应测试 | 第 5.3 节真实查询回归先失败后通过；保持同 task 顺序、重试 attempts、claim 恢复和现有修复屏障 | 一个修复提交；不混入线程池、schema 或 loop 重构 |
| S2：局部清理 | 第 6.1 节 7 个私有方法；另行处理 3 个字段 | 删除前确认调用未变化；编译和已有相关测试通过；公开入口/Bean 不跟随删除 | 私有方法一个提交；构造契约变更另一个提交 |
| S3：接口行为保护 | model/tool/batch/projector/compaction/finalization 的现有测试 | 入口测试能够定位具体协议失败；替代的源码/反射测试同步退出；优先补等待、取消和恢复交界 | 每个模块的测试与必要入口调整一个提交 |
| S4a：模型类型收敛 | loop 的 `toMap()`/字符串分派及相关直接调用 | 直接用现有 `ResultType`、`FailureReason`、`NativeToolCall`；流输出、usage、取消/错误语义一致 | 一个类型收敛提交 |
| S4b：工具路径收敛 | 一次只迁移一个 profile/输入路径 | 归一化后执行事实一致；完整批次、toolCallId、审批恢复和副作用记录不变；对应旧分支删除 | 每条路径一个提交，不同时修改并发策略 |
| S5：压缩操作深化 | `compactContextWithFallback` 与既有压缩模块 | loop 不再直接组合压缩记录状态；模型/确定性摘要、token 减少、取消/异常终态、重启 tail 恢复均受接口保护 | 一个压缩操作迁移提交；持久化所有权不变 |
| S6a：完成处置深化 | finalizer/recovery/completion projector 的组合 | 服务端证据与 preview 判定、有限纠正、visible-unverified、FINAL/完成/DONE 顺序一致 | 一个完成处置提交 |
| S6b：事件依赖收敛 | `SubagentResultSummaryService` → Engine 静态入口 | 子代理先持久化摘要；实时显示与断线重放使用同一 sequence；run 层不依赖 Engine | 一个事件投影提交；复用已有发布/订阅实现 |
| S6c：配置归属 | 活跃超时、线程数、队列等归入对应 properties | 默认行为和毫秒/秒转换不变；覆盖值可生效；有配置测试；新增环境变量同步 README 与 `.env.example` | 按配置域拆提交，不与执行顺序变更混合 |
| S7：日常集成门禁 | 增加适用于 PR 的检查入口，复用现有测试命令 | PR 就能发现受影响模块和全量回归失败；发布 workflow 继续承担发布阻断 | 一个 CI 提交，不变更发布触发或生产环境 |

S2 不需要为每个未调用方法新增一组“证明删除”的测试；应复用已有行为保护。S3 的测试针对真实协议失败，不能只是把同一段 implementation 换一个测试位置再断言。

局部失败先运行受影响模块的定向测试进行定位；涉及 runtime 行为的最终合并验收仍遵守仓库规定的全量后端、前端测试、构建和 live smoke 门槛。缩小日常定位范围不等于取消跨层验收。

可复用的现有命令如下；以下是后续实施的验证入口：

```powershell
# 在 backend 下：模型/工具/批次/投影模块的定向回归示例
mvn -s settings-local.xml '-Dtest=AgentModelTurnExecutorTest,AgentToolTurnExecutorTest,LabexNativeToolBatchExecutorTest,AgentTranscriptProjectionServiceTest' test

# 在 backend 下：后端全量回归
mvn -s settings-local.xml test

# 在 frontend 下：前端回归、未定义引用与生产构建/体积预算
npm run test
npm run check:undef
npm run build

# 在仓库根目录：对明确指定的本地构建产物进行真实 JVM 协议验收
pwsh -File scripts/acceptance/agent-runtime.ps1 -JarPath '<绝对路径的后端JAR>'
```

runtime 验收脚本经公开 HTTP 入口驱动（`E20:440–451`），并包含独立进程、隔离数据与重启场景。执行前应读脚本前置条件并核对实际 JAR、启动时间、PID、classpath 与加载类；不能把源码测试通过等同于已运行 JVM 验证。生产数据库不作为这项改造的验证环境。

后续衡量收益应记录：同一类协议变更需要修改多少调用路径、单模块测试能否指出失败位置、Engine 是否还直接管理具体工具 Part/压缩收尾，以及旧分支是否真正删除。不要用新增模块数量或单文件行数预算替代这些判断。

## 10. 与现有文档、门禁及 OpenCode 参考的对齐

### 10.1 旧优化计划的使用方式

`PROJECT_OPTIMIZATION_PLAN.md` 的基线为 2026-10-25、提交 `3fc47e8`。以下历史描述不能继续作为当前事实：

| 旧描述 | 当前源码事实 | 使用方式 |
|---|---|---|
| Engine 约 5,896 行 | 本次为 5,944 个物理行 | 作为历史快照保留；当前设计按职责和调用路径判断 |
| 前端主视图约 4,532 行 | 前端不在本轮详细审计范围，且工作树仍在改动 | 不把历史数值作为现状或拆分验收依据 |
| 后端 CI 只编译、不执行测试 | `E22:100–110` 已声明高风险集与后端全量测试 | 优先补具体遗漏与 PR 入口，不重复建设已存在的发布门禁 |
| 没有前端 test 脚本 | `E23:7–15` 已有 test、check:undef、build/预算与浏览器验收入口 | 以 package.json 与执行脚本为准 |
| 发布只有 `docker compose ps` | `E22:231` 已调用 `post-deploy-check.sh` | 需评价现有应用级检查，不再假设完全没有 |
| Step 12 默认新建多种 Coordinator | 现有 executors/projector/finalizer 已覆盖相当部分职责 | 用第 7–9 节深化与收敛建议替代机械新增同名职责 |

旧计划 Step 11 的行为固定（`E21:299–319`）与 Step 13 的配置收敛（`348–364`）仍有价值。仓库说明文件也有“没有前端测试”等过期段落，后续文档维护应统一到当前可执行配置。

当前部署 workflow 已声明前端测试、未定义引用、文件行数预算、构建/体积预算，以及后端高风险集和全量测试。声明了门禁与门禁最近一次真实通过是两件事；本次不依据配置推断执行结果。

### 10.2 OpenCode 参考记录

参考本地 MIT 快照 `1.17.4`，仅采用设计与不变量，没有复制实质代码。

| 参考文件与区间 | 参考内容 | LabexAgent 的适配 |
|---|---|---|
| `packages/opencode/src/session/prompt.ts:1143–1399` | 主循环组合 processor、压缩与下一轮决策；完成时需考虑未收口工具 | 对外仍为 Spring Web 任务；决策必须基于数据库任务、interaction、Message/Part 和有效 epoch/fence |
| `packages/opencode/src/session/processor.ts:138–239、468–649` | 按调用身份跟踪、完成或失败工具；流事件与工具结果对应 | 原生批次全部调用先持久化；并行执行与 provider 顺序投影分开；中断后的副作用必须留证 |
| `packages/opencode/src/session/compaction.ts:198–299、299–440、554–580` | 近期 turn 保护、裁剪、previous summary、压缩流程与 tail 标识 | 压缩记录、预算与状态持久化；跨 JVM 重启恢复；不能把内存摘要当唯一上下文 |

这里借鉴的是小接口下的完整操作与协议约束。OpenCode 的单机进程结构不能直接替代本项目的多用户 Web 控制面、事务 outbox 和执行租约。

## 11. 已知问题与验证限制

- 本次只交付审计文档。没有修改业务代码、删除候选、执行测试/构建、启动 JVM/浏览器验证、提交或部署。
- F01 为源码推导成立的缺陷，尚未执行动态复现；修复完成的证据必须是第 5.3 节的真实查询回归，不能仅引用本文。
- 已有测试和验收脚本经过静态阅读；本次没有证明它们在当前工作树全量通过，也没有测得执行耗时、覆盖率或生产发生率。
- 死代码结果只覆盖本轮 runtime 与直接依赖检索，不是全仓清理数量。公开接口、Spring 装配与动态扩展入口必须另行确认契约。
- F08 确认的是历史锁对象累计。多 JVM 下是否会造成子代理序号冲突，以及生产内存影响，当前证据不足；主任务事件已有行锁/事务保护，不能据此声称主事件序列不安全。
- `.github/workflows` 能证明仓库内声明的触发条件，不能证明仓库外检查、分支保护和远端 CI 的实际结果。
- 证据包含当前工作树的未提交修改；后续实施须以届时源码重新确认受影响段落和调用方，保留其他开发中的变更。

## 12. 证据索引

以下链接均相对于仓库根目录。第 8 节中列出的测试均位于 [runtime 测试目录](backend/src/test/java/com/labex/labexagent/runtime/)。

| 编号 | 文件 |
|---|---|
| E01 | [AgentLoopEngine.java](backend/src/main/java/com/labex/labexagent/runtime/AgentLoopEngine.java) |
| E02 | [AgentContextManager.java](backend/src/main/java/com/labex/labexagent/runtime/AgentContextManager.java) |
| E03 | [AgentModelTurnExecutor.java](backend/src/main/java/com/labex/labexagent/runtime/AgentModelTurnExecutor.java) |
| E04 | [AgentToolTurnExecutor.java](backend/src/main/java/com/labex/labexagent/runtime/AgentToolTurnExecutor.java) |
| E05 | [LabexNativeToolBatchExecutor.java](backend/src/main/java/com/labex/labexagent/runtime/LabexNativeToolBatchExecutor.java) |
| E06 | [AgentTranscriptProjectionService.java](backend/src/main/java/com/labex/labexagent/runtime/AgentTranscriptProjectionService.java) |
| E07 | [AgentRunFinalizer.java](backend/src/main/java/com/labex/labexagent/runtime/AgentRunFinalizer.java) |
| E08 | [AgentSsePublisher.java](backend/src/main/java/com/labex/labexagent/runtime/AgentSsePublisher.java) |
| E09 | [AgentTaskEventSubscriptionService.java](backend/src/main/java/com/labex/labexagent/run/AgentTaskEventSubscriptionService.java) |
| E10 | [AgentRunLifecycleService.java](backend/src/main/java/com/labex/labexagent/run/AgentRunLifecycleService.java) |
| E11 | [AgentRunOutboxPublisher.java](backend/src/main/java/com/labex/labexagent/run/AgentRunOutboxPublisher.java) |
| E12 | [AgentRunOutboxPublisherTest.java](backend/src/test/java/com/labex/labexagent/run/AgentRunOutboxPublisherTest.java) |
| E13 | [AgentRunOutboxMapper.java](backend/src/main/java/com/labex/mapper/AgentRunOutboxMapper.java) |
| E14 | [SubagentResultSummaryService.java](backend/src/main/java/com/labex/labexagent/run/SubagentResultSummaryService.java) |
| E15 | [AgentSubagentEventService.java](backend/src/main/java/com/labex/labexagent/run/AgentSubagentEventService.java) |
| E16 | [状态收敛计划](docs/superpowers/plans/2026-07-29-agent-runtime-state-convergence.md) |
| E17 | [AgentLoopEngineNativeToolBatchWiringTest.java](backend/src/test/java/com/labex/labexagent/runtime/AgentLoopEngineNativeToolBatchWiringTest.java) |
| E18 | [AgentLoopEngineDurableCompactionWiringTest.java](backend/src/test/java/com/labex/labexagent/runtime/AgentLoopEngineDurableCompactionWiringTest.java) |
| E19 | [AgentLoopEngineCompactionTerminalityTest.java](backend/src/test/java/com/labex/labexagent/runtime/AgentLoopEngineCompactionTerminalityTest.java) |
| E20 | [agent-runtime.ps1](scripts/acceptance/agent-runtime.ps1) |
| E21 | [PROJECT_OPTIMIZATION_PLAN.md](PROJECT_OPTIMIZATION_PLAN.md) |
| E22 | [deploy.yml](.github/workflows/deploy.yml) |
| E23 | [package.json](frontend/package.json) |
| E24 | [StudentAgentController.java](backend/src/main/java/com/labex/labexagent/controller/StudentAgentController.java) |
| E25 | [AgentRunResumeScheduler.java](backend/src/main/java/com/labex/labexagent/run/AgentRunResumeScheduler.java) |
| E26 | [AgentRunRetryScheduler.java](backend/src/main/java/com/labex/labexagent/run/AgentRunRetryScheduler.java) |
| E27 | [SubagentLaunchService.java](backend/src/main/java/com/labex/labexagent/run/SubagentLaunchService.java) |
| E28 | [AgentLoopProperties.java](backend/src/main/java/com/labex/labexagent/runtime/AgentLoopProperties.java) |
| E29 | [ToolRegistry.java](backend/src/main/java/com/labex/labexagent/tool/ToolRegistry.java) |
| E30 | [ToolExposurePlanner.java](backend/src/main/java/com/labex/labexagent/runtime/ToolExposurePlanner.java) |
| E31 | [LlmProviderFactory.java](backend/src/main/java/com/labex/labexagent/llm/LlmProviderFactory.java) |
| E32 | [TavilyWebSearchProvider.java](backend/src/main/java/com/labex/labexagent/websearch/TavilyWebSearchProvider.java) |
| E33 | [AgentCompactionService.java](backend/src/main/java/com/labex/labexagent/context/AgentCompactionService.java) |
| E34 | [CompactionAgent.java](backend/src/main/java/com/labex/labexagent/runtime/CompactionAgent.java) |
