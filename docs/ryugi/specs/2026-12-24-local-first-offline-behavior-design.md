# Local-first 离线行为设计（桌面端）

日期：2026-12-24
状态：已确认（决策日期：2026-12-24）
关联：[Local-first 多端同步设计](2026-11-10-local-first-sync-design.md)、[iOS Local-first 离线能力与提示设计](2026-12-07-ios-local-first-offline-design.md)

## 1. 意图

local-first 的意思是：**远程 host 关闭时，本机上的数据仍然能查阅、查看、写入并排队**。数据一旦同步到本机，本机就是完整副本；远程只负责执行，不独占数据。

现在不符合这个预期：远端关机后，在本机点开远端会话可能看不到历史（见 §6 实证）。本次要把桌面端的离线行为定死并补齐：

1. 读历史不依赖连接，离线无感；
2. 离线可以写消息并排队，远端回来后只执行一次；
3. 离线状态不在顶部挂横幅、不弹全局通知，只在真正影响当前操作的地方就地出现；
4. 依赖远端实时的面板离线时原地停工、说明原因，绝不假装、绝不排队；
5. 一端删除/归档的会话，另一端重连后也必须已删除/已归档，这也是同步的一部分。

## 2. 核心原则

### 2.1 读无感

只是在读数据（会话列表、历史、搜索）时，离不离线无所谓，不显示任何离线提示，不打断。阅读依赖的是本机副本，不是连接。

### 2.2 状态可查，但不打扰

“无感”不等于“完全不可发现”。连接状态常驻在有人需要时能找到的地方：侧栏 host 行的状态点、会话行的 host 归属。不用顶部横幅、不用弹窗。否则用户会把“没回复”误读成“agent 还在想”，而不是“远端已经关了”。

### 2.3 提示就地、与动作绑定

提示只出现在操作被影响的当下、发起操作的位置：

- 发送失败 → 就在 composer / 那条消息行显示排队状态；
- 面板连不上 → 面板内部说明原因和恢复方式。

不用全局通知承载离线状态。

### 2.4 离线按 host 隔离

一台 host 离线只影响绑定它的会话与面板。其他 host（包括本机）的会话、Git / Files / Terminal 照常可用，不受牵连。

### 2.5 能离线做的静默做，做不到的原地停工

判断标准：操作依赖什么。

- 依赖本机副本的（读历史、写消息入队、改名、归档、删除、已读、草稿）→ 离线可用，无需提示；
- 能进入本地文档队列的追加写（消息）→ 可以排队，因为它幂等、可重放、有明确的行状态；
- 依赖远端机器实时状态的（Terminal 按键、Files 编辑、Git 操作、审批回答）→ 不排队、不代理执行，控件禁用并就地说明，等重连自动恢复。

### 2.6 不拿缓存冒充实时

Git status / diff、文件列表这类实时数据，离线时不展示过期缓存冒充当前状态。给空状态，或（仅确有需要时）带明确“上次读取时间”且禁用一切写操作。默认空状态。

## 3. 离线能力矩阵（桌面端）

| 操作 | 现在离线（远端 host 关闭） | 本次目标 | 界面状态（内联） |
|---|---|---|---|
| 会话列表 / 项目列表 | 元数据在投影缓存，可见 | 保持 | 无提示；host 状态点常驻侧栏 |
| 读会话历史 | **只有打开过的远端会话有本地行；没打开过的点开为空**（§6） | 全部可读（已同步到本机的会话） | 无提示 |
| 历史从未同步到本机 | 静默空白（会被误读成“没有内容”） | 线程内明说“尚未同步到本机” | 仅该线程内，且只在真没有副本时 |
| 发送文字 / 图片 | outbox 排队（已实现） | 保持，并保证排队状态持久、明确 | 消息行持久显示“未送达 · 等待 <host>”；composer 就地提示“离线 · 已排队，连接后发送” |
| 新建对话（绑定离线 host） | 本地创建、消息排队（已实现路径需复验） | 保持可用 | 会话行/头部安静标注等待的 host，不挂横幅 |
| 改名 | 本地可用 | 保持 | 无提示；失败原地说明 |
| 归档 / 取消归档 | 本地可用 | 保持，且必须双向同步（§5） | 无提示 |
| 删除 | 本地可用 | 保持，且必须双向同步、防复活（§5） | 无提示；删除含排队消息时确认框明说一并放弃 |
| 草稿 / 已读 | 本地可用 | 保持 | 无 |
| 模型 / 推理强度 / 权限模式切换 | 仅在线（离线排队等待 flush 已部分实现） | 保持仅在线或排队，控件状态就地说明 | chip 处说明，不弹窗 |
| 审批 / 回答问题 | 仅在线 | 保持仅在线；卡片离线保留可见但不可答 | 卡片内标“等待主机连接” |
| 中断运行 | 仅在线 | 保持仅在线 | 停止控件处说明 |
| Slash 命令列表 | 有缓存则显示 | 保持 | 命令面板内联状态 |
| Git | 不可用（报错形态待收敛到面板内空状态） | 保持仅在线 | 面板内空状态“离线不可用 · 连接后自动恢复”，不展示缓存 diff |
| Files | 不可用 | 保持仅在线；编辑不排队 | 面板内说明原因，控件禁用 |
| Terminal / Shell | 不可用 | 保持仅在线；按键不排队、不重放 | 面板内“未连接 <host>”；保留终端地址，重连自动接回原终端 |
| Browser | 本机可用 | 保持；仅依赖远端预览隧道的页面在页面本身报错 | 不加全局提示 |
| Bot 看板 / 记忆面板 | 目标 host 在线才有实时数据 | 在线保持；离线时面板内标“离线 · 显示上次读取的内容”或不可用 | 面板头部内联，不挂顶部 |

## 4. 实时面板的离线规则（展开）

Git / Files / Terminal 这类面板的共同规则：

1. **提示只在面板内部**。不挂顶部、不弹全局通知——与发送排队同理，哪里不能做就在哪里说。
2. **不拿缓存冒充实时**。过期的 diff 会让人审错代码；过期文件列表会让人改错文件。宁可空状态。
3. **什么都不排队**。聊天消息能排队，是因为它是进入本地文档的追加操作，幂等（按 item id）可重放；终端按键重放会突然执行命令，文件编辑排队会把旧内容写到新文件上，Git 操作同理。离线禁用 + 就地说明就是终点，等重连自动恢复。
4. **按 host 隔离**。面板跟当前会话/项目绑定的 host 走；远端 host 关闭只影响绑在它上面的面板，本机项目的面板照常工作。
5. **保留目标，重连接回**。Terminal / Shell 离线时保留会话地址与机器，重连后 attach 回原终端，不另起一个；期间已退出的终端恢复时显示退出状态。

审批 / 提问卡是聊天线程内的一部分：卡片若已同步到本机副本，离线时保留显示但不可答（按钮禁用 + “等待主机连接”），不要藏掉——它一回来还要处理。

## 5. 删除与归档的同步语义

删除和归档不是本地 UI 动作，是要传播的同步操作：在一端删除/归档，另一端在同步后必须同样删除/归档。

### 5.1 数据规则

- **删除 = 工作区文档里的墓碑操作（tombstone），是吸收态。** `internal/doc/workspace.go` 的 `ChatMeta.Deleted` 是 grow-only 墓碑（`mergeTombstone`），合并时“有一端删了，所有端永久删”，v1 不提供反删除。删除必须产生一条能进同步日志的墓碑操作并传播（§5.3），不是只删本地缓存行。离线删除先落本机文档库，再由同步传播；排队未执行消息随墓碑作废（见 §5.2）。
- **归档 = 普通字段的后写赢（LWW）。** `ArchivedAt` 按操作时间戳（HLC）合并；归档与取消归档互为同一字段的更新，后写者赢，所有端收敛到同一结果。新消息不自动取消归档（见下一条）。
- **墓碑永久保留**（v1 不做 GC）。墓碑只有一个 id 加几个字段，体积可忽略；删掉墓碑就等于将来把旧副本同步回来时复活已删会话。
- **新消息到达不自动取消归档。** 归档中的会话收到新消息（含任意一端回合开始）仍保持归档，只在归档视图里有活动标记；恢复只有显式的取消归档。现行 `internal/app/chat_archive.go` 的 `unarchiveChatForTurn`“回合开始自动取消归档”与本条冲突，按定版删除，列入 §11 第 3 步；本次修订不改代码。

### 5.2 冲突裁决

| 冲突 | 裁决 |
|---|---|
| A 离线删除，B 离线仍往里写消息 / host 还在跑 turn | 删除赢。新 item 可以进文档，但会话行是墓碑则永远不可见——晚到的 item 不能复活会话（2026-11-10 设计的反目标）。B 在知道删除后，排队未执行的消息作废、不执行；已在 running 的 turn 可跑完，但结果不展示、不复活 |
| A 删除，B 同时改名 / 归档 / 取消归档 | 删除赢，无条件下吸收；改名/归档操作不复活会话 |
| A 归档，B 发新消息 | 保持归档（见 5.1） |
| A 归档与 B 取消归档同时发生 | HLC 时间戳后写赢 |
| 删除同步到 B 时 B 正开着该会话 | B 关页并切到其他会话，不报错、不保留可发送的死会话。B 的本地草稿随会话消失（草稿是本地态，不同步，不复活）；B 的排队消息作废不发 |
| 本地删除时存在排队消息 | 队列条目随会话一起丢弃；确认文案明说“含 N 条未发送消息，将一并放弃” |

### 5.3 防复活的实现要求（定版表述）

1. **只删本地缓存行是不够的。** 删除必须产生一条能进同步日志的墓碑操作并传播；本地缓存（GUI 投影的 `deletedChats`）只是墓碑的投影，不是墓碑本身。按 §7 定版，迁移完成后投影缓存不再是数据源，墓碑的唯一来源是各机文档库里的 workspace 文档。
2. **离线删除先落本机文档库，再同步传播。** 任一端离线删除，先在本机文档库落墓碑操作，随后由同步引擎推给其他机器；不能被对端仍活着的副本覆盖复活。§6 实证的“GUI 离线删除只进 gui-cache”缺口按此关闭（§11 第 1、3 步落实并验证）。
3. **所有入站路径先查墓碑。** host 的会话摘要（summaries）、实时投影（chat/chat.delta）、同步进来的文档 ops，在应用前都必须先过墓碑检查；墓碑中的 id 不得重新出现在列表或线程里。
4. **墓碑跨重启保留。** 墓碑随 workspace 文档在各机文档库中持久化；任何本地派生缓存重启后都必须能从文档库重建墓碑状态，缓存本身丢失不得复活会话。
5. **排队消息随墓碑作废。** 墓碑落到某节点（本地删除或同步合并）时，该节点排队未执行的消息作废、不执行；已在对端先执行完的回合不可撤回，但会话不复活、结果不展示（§5.2）。

## 6. 当前差距（2026-12-24 本机实证）

本机（Mac，同时是 host `e6963910…`，另配对远端 Linux host `9d7a82a3…`）的数据实测：

- **同步层已经把远端数据拉全到本机**：远端 host 的 92 个会话，在本机 `docs/` 里全部有文档文件（snapshot 或 ops）。
- **但 GUI 读取的投影缓存只有打开过的会话有行**：`gui-cache/projection.db` 里 92 个远端会话有元数据，只有 58 个有消息行，34 个为 0 行。
- 例：会话「优化一下这个 Host…」（`64b41e3d…`）在本机 `docs/chat-64b41e3d.ops.jsonl`（13,903 B）里历史完整，GUI 缓存里 0 行——远端关机时打开就是空的。这正是与预期不符的现象。
- 本机 host 的 403 个会话同样只有 209 个有投影行（本机 host 在线时打开会话会实时拉取投影行，所以平时不显形；本机 host 也离线时会暴露同一问题）。

结论：**差距不在“没同步”，在“同步了但 GUI 离线时不读本机副本”**。同步层（`hostcore` 的 PairedHost 同步 + `localstore` 文档）与 GUI 投影缓存（`internal/app/projection_store.go`）是两份数据，GUI 只在连上 host、打开过某会话后才把它的投影行落进缓存。

## 7. 定版设计：每台机器一份文档库

决策日期：2026-12-24。本节是已拍板设计，替换此前候选方案讨论；§8 验收标准不变，§10 给出守门映射，§11 给出实施顺序。

### 7.1 一份文档库一台机器

每台机器是一个同步节点，只有一份文档库（同步引擎维护的 docs）：

- **Linux**：由 `jijm-host` 进程持有。
- **Mac**：由本机 host 进程持有；GUI 经本机通道读写同一份，**不再维护第二份投影缓存副本**。
- **手机**：由 app 进程自己持有，并直接与各 host 同步文档。

```
┌─ Mac ─────────────────────────────────────────┐    ┌─ Linux ────────────────────────────┐
│ 本机 host 进程 ── docs/（唯一文档库）          │◄──►│ jijm-host 进程 ── docs/（唯一文档库）│
│       ▲ 本机通道（读写同一份 docs/）            │ 同步 │       ▲                            │
│ GUI（view 只读本机 docs/）                      │    │ 绑定 host 在此执行排队消息          │
└───────────────────────────────────────────────┘    └────────────────────────────────────┘
              ▲ 手机 app 进程持有自己的 docs/，直连同步 Mac / Linux 的 docs/
```

- **view 只读本机文档库。** 会话列表、历史、搜索都读本机 docs，不依赖远端 link 是否在线，也不再依赖“该会话在 GUI 打开过没有”——§6 的差距由此消除。
- **写入先落本机文档库，同步引擎推给其他机器。** 写消息、删除墓碑、归档字段等都先进本机 docs 并进入同步日志，再同步传播。
- **执行仍归绑定 host。** 会话绑定创建时的 host 不变：排队消息同步到绑定 host 后由它执行，其他节点只同步文档、不代为执行。
- **进程锁不变。** docs/ 仍由 host 进程独占持有与写入；GUI 不是直读目录文件，而是经本机通道读写同一份文档库（§9 非目标“不直读 host 文档目录”仍成立）。

### 7.2 删除与归档（定版）

- **删除 = workspace 文档墓碑操作（吸收态）。** 离线删除先落本机文档库，同步传播；排队未执行消息随墓碑作废。语义细节见 §5。
- **归档 = `archived_at` 字段 LWW。** 新消息不自动取消归档；现行 `unarchiveChatForTurn` 自动行为按此删除，列入 §11 第 3 步，不在本次修订内动代码。
- **实时类操作不变**：审批回答、中断、切模型、Git / Files / Terminal 不进文档、不排队，面板内联离线状态（§2、§4 不变）。

### 7.3 废弃投影缓存作为数据源，迁移三步

明确废弃投影缓存（gui-cache/projection.db 及 `deletedChats` 墓碑表）作为数据源——它至多是可重建的派生索引，不得再作为列表、历史或墓碑的唯一来源。迁移分三步，每步独立可验收（命令见 §11）：

1. **桌面切换数据源**：GUI 改为经本机通道读本机 host 持有的文档库，view 只读本机 docs。
2. **手机同步引擎**：手机 app 持有文档库并直连各 host 同步，与桌面共用 §5 删除/归档语义。
3. **写入收口删旧路径**：所有写先落本机文档库进同步日志；删除以投影缓存为数据源/墓碑来源的旧路径，以及 `unarchiveChatForTurn` 自动取消归档行为。

另需保留的行为不变：从未同步到本机的会话离线打开时线程内明说“尚未同步到本机”；排队消息行状态重启后仍明确；实时面板离线收敛到面板内空状态（§4）。

**实施状态**：§11 三步均已落地并提交（见 git log）。投影缓存代码已删除；旧 gui-cache 数据由 `scripts/migrate-projection.py` 一次性迁移进桌面 durable 本地写入队列；“尚未同步到本机”提示、文档通道存储契约与双执行入口不变量均有测试守门。§10 表中个别测试名已随重构更名，以现行代码为准回填。

## 8. 验收标准

1. **远端冷关机读历史**：关掉远端 Linux host，重启 GUI，侧栏远端项目/会话都在；打开一个从未在 GUI 打开过、但已同步到本机的远端会话，历史完整可见、可搜索。
2. **离线写排队**：远端关机时发送消息，消息行持久显示“未送达 · 等待 <host>”，重启 GUI 后仍是该状态；远端上线后按顺序只执行一次，不重复、不丢失。
3. **阅读零打扰**：上述操作全程无顶部横幅、无全局弹窗；连接状态只在侧栏 host 状态点、发送处、面板内出现。
4. **面板隔离**：远端 host 离线时，本机项目的 Git / Files / Terminal 照常可用；远端项目的面板为面板内空状态，Terminal 按键不被排队重放，Files 编辑被禁用。
5. **删除传播**：A 端离线删除、B 端离线写入，重连后两端该会话都已删除且不复活；B 端排队消息作废。
6. **归档收敛**：两端分别归档/取消归档后重连，两端状态一致；归档会话收到新消息保持归档。
7. **对端删正在打开的会话**：自动切走，无死会话残留、无报错弹窗。

## 9. 非目标

- 不做会话迁移（会话仍绑定创建时的 host，v1 不换绑执行端）、不做 workspace 合并。
- 不做 Git / Files 的离线编辑队列，不做 Terminal 按键队列。
- 不让 GUI 直读 host 文档目录（不破进程锁设计）。
- iOS 端的离线新建对话、全局弹窗清理等以 2026-12-07 设计为准；本文只定桌面端目标行为与两端共同的删除/归档语义，两端实现分开验收。

## 10. 门禁与可追溯性

§8 验收标准原文不变、不增删；下表把每条标准映射到守门测试、形式化模型与运行命令。标注“新增”的测试随 §11 对应步骤落地，落地前该条以模型场景 + 既有测试守门，并依 §11 验收命令实证，不得以标注冒充已存在。模型见 `docs/formal/local-first-offline/`（`LocalFirst.qnt`、`run.sh`、`README.md` 对照表）。

| §8 | 标准要点 | 守门测试 / 模型 | 验收命令 |
|---|---|---|---|
| 1 | 远端冷关机读历史 | 既有：`TestSyncStoreWorkspaceAndChatConverge`（`internal/app/syncstore_test.go`）、`TestServerSyncConvergesDocuments`（`internal/remote/sync_test.go`）证明文档已同步到本机；新增（§11-1）：桌面集成测试，远端关机后从未打开过的已同步会话经本机通道从本机 docs 读出完整历史。模型：`ViewReadsLocalCopy` + 场景 `t3_remoteOfflineReadsLocalCopy` | `go test ./internal/app/ ./internal/remote/ -run 'TestSyncStoreWorkspaceAndChatConverge|TestServerSyncConvergesDocuments' -count=1`；§11-1 落地后加 `sh scripts/install-local.sh` 本机实证（§6 会话离线打开） |
| 2 | 离线写排队、只执行一次 | 守门：`TestLocalWriteQueueReplayAfterCrashMidApplyStaysIdempotent`（`internal/app/local_write_queue_test.go`，桌面离线写队列重启重放幂等）、`TestExecPathDocChannelDepositExactlyOnce`、`TestExecPathDirectSendUnqueuedExactlyOnce`、`TestExecPathItemIDSendQueuedDefersToPump`（`internal/hostcore/exec_paths_test.go`，双入口只执行一次）、`TestRestartResumeRemoteExecItemRetriesAndSettlesDone`（`internal/hostcore/restart_resume_test.go`，绑定 host 重启不重发）。模型：`QueuedExecutesAtMostOnce` + 场景 `t2_offlineQueuedExecutesOnce` | `go test ./internal/app/ ./internal/hostcore/ -run 'TestLocalWriteQueueReplayAfterCrashMidApplyStaysIdempotent|TestExecPath|TestRestartResumeRemoteExecItemRetriesAndSettlesDone' -count=1`；`bash docs/formal/local-first-offline/run.sh` |
| 3 | 阅读零打扰 | 模型不覆盖（UX 规则，见模型 README 已知边界）；守门为新增（§11-1）桌面 UI 测试与截图确认：全程无顶部横幅/全局弹窗，状态只在侧栏 host 点、发送处、面板内 | §11-1 的 `go test ./internal/app/ -count=1` 加本机截图复核（`sh scripts/install-local.sh` 后冷关机远端复现 §8-1/2 操作） |
| 4 | 面板隔离 | 既有：`TestRemoteGitPanelOfflineClearsRepositories`（`internal/app/remote_git_panel_test.go`）、`TestOpenChatFileRemoteOfflineShowsInFilesPanel`（`internal/app/chat_file_links_remote_test.go`）；新增（§11-1）：同机隔离集成断言——远端 host 离线时本机 Git/Files/Terminal 照常、远端面板内空状态且按键/编辑不排队。模型不覆盖实时面板（按定版不进文档，见 README 边界） | `go test ./internal/app/ -run 'TestRemoteGitPanelOfflineClearsRepositories|TestOpenChatFileRemoteOfflineNotifies' -count=1` |
| 5 | 删除传播、防复活、排队作废 | 既有：`TestSyncDeletedChatPrunesDocument`（`internal/app/syncstore_test.go`）、`TestFinishingADeletedElsewhereChatOnlyClearsState`（`internal/app/chat_delete_async_test.go`）；新增（§11-3）：A 离线删 + B 离线写、重连后两端删除且 B 排队作废的跨机集成测试。模型：`NoResurrectAfterDelete`、`QueuedVoidOnDelete` + 场景 `t1_offlineDeletePropagates`、`t5_deleteVoidsQueued` | `go test ./internal/app/ ./internal/doc/ -run 'TestSyncDeletedChatPrunesDocument|TestFinishingADeletedElsewhereChatOnlyClearsState' -count=1`；`bash docs/formal/local-first-offline/run.sh` |
| 6 | 归档收敛、新消息保持归档 | 既有：`TestWorkspaceArchivedAtOp`（`internal/doc/workspace_test.go`）、`TestArchiveSurvivesRealDocumentRestart`、`TestDesktopArchiveAndRenameSyncThroughDocuments`。注：断言旧自动取消归档行为的 `TestTurnStartUnarchivesRealDocument` 已随行为删除。模型：`ArchiveConverges` + 场景 `t4_archiveLwwAndMessageKeepsArchive` | `go test ./internal/doc/ ./internal/app/ -run 'TestWorkspaceArchivedAtOp|TestArchiveSurvivesRealDocumentRestart|TestDesktopArchiveAndRenameSyncThroughDocuments' -count=1` |
| 7 | 对端删正在打开的会话自动切走 | 既有：`TestDeletingActiveChatPicksThePreviousLiveNeighbour`、`TestFinishingADeletedElsewhereChatOnlyClearsState`；新增（§11-1/3）：远端删除同步到本机后打开中的会话自动切走、无死会话的 UI 测试。模型：`NoResurrectAfterDelete`（view 必不可见）+ `t5`，切换动画本身由 UI 测试守门 | `go test ./internal/app/ -run 'TestDeletingActiveChatPicksThePreviousLiveNeighbour|TestFinishingADeletedElsewhereChatOnlyClearsState' -count=1` |

模型门禁固定命令（工具版本钉死、无 java 时 Apalache 段自动跳过，见模型 `run.sh`）：

```sh
bash docs/formal/local-first-offline/run.sh
```

## 11. 实施步骤

每步独立可验收、验收通过后才进下一步；06 节实证会话（「优化一下这个 Host…」`64b41e3d…`）是第 1 步的回归样本。

### 第 1 步：桌面切换数据源

GUI 经本机通道读本机 host 持有的文档库：列表、历史、搜索、线程只读本机 docs；投影缓存至多保留为可重建派生索引，不再是数据源（写入路径的彻底收口在第 3 步）。对应 §8-1、§8-2（桌面侧）、§8-3、§8-7。

验收命令：

```sh
go test ./internal/app/ ./internal/hostcore/ ./internal/localstore/ -count=1
sh scripts/install-local.sh   # 本机安装后冷关远端 Linux、重启 GUI 复现 §8-1/2/3 并截图确认
```

### 第 2 步：手机同步引擎

手机 app 进程持有自己的文档库，直接与各 host 同步文档；删除墓碑与归档 LWW 与桌面共用 §5 语义，执行仍归绑定 host。对应 §8-5、§8-6 的手机侧验收。

验收命令：

```sh
go test ./internal/remote/ ./internal/localstore/ -run 'Sync' -count=1
# 手机端在其所属构建中跑既有客户端测试套件（连接/同步/中断相关），全绿后做真机配对冷关机复核
```

### 第 3 步：写入收口删旧路径

所有写先落本机文档库并进同步日志；删除投影缓存作为数据源/墓碑来源的旧路径（`deletedChats` 只保留为本机 docs 墓碑的派生投影，或随数据源切换一并删除）；删除 `unarchiveChatForTurn` 自动取消归档行为并改写 `TestTurnStartUnarchivesRealDocument`；落实 §5.3 全部要求。对应 §8-5、§8-6、§8-7 的最终验收。

验收命令：

```sh
rg -n 'unarchiveChatForTurn' internal/   # 应无自动调用残留（函数删除或仅剩显式取消归档路径）
go test ./internal/app/ ./internal/doc/ ./internal/remote/ -run 'Archive|Delete|Sync|Outbox' -count=1
bash docs/formal/local-first-offline/run.sh
```
