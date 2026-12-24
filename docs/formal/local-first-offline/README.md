# local-first 离线行为的 Quint 模型（每机一份文档库）

本目录只有建模产物，不改动任何产品代码或测试。模型对象是
`docs/ryugi/specs/2026-12-24-local-first-offline-behavior-design.md`
2026-12-24 定版（§5、§7）：每台机器是一个同步节点，只有一份文档库；
view 只读本机文档库；写入先落本机文档库再同步；执行仍归绑定 host；
删除是 workspace 文档墓碑（吸收态）；归档是 `archived_at` LWW，新消息
不自动取消归档。

- `LocalFirst.qnt` —— 模型（节点 A = Mac、B = Linux，单模块，两条文档槽）
- `run.sh` —— 可重复执行：typecheck、脚本化场景、随机模拟、五条变异检验、Apalache 有界验证（无 java 自动跳过并打印）
- 本 README —— 模型概要、行为对照表、真实输出摘要、已知边界

## 这个验证证明了什么，没有证明什么

Quint 验证的是**协议模型**：墓碑合并是否吸收、排队消息在删除后是否
还可能执行、视图是否只可能来自本机文档、归档 LWW 同步后是否收敛、
排队执行是否至多一次。它**不证明** Go 代码逐行符合定版——字节、JSON、
进程锁、GUI 本机通道、手机同步引擎都不在模型里。代码与模型的符合性
由 spec §10 的逐条映射（既有测试 + §11 新增测试）承担。

模型的结论：定版语义在两节点抽象下自洽——离线删除重连后传播且不
复活、离线排队消息重连后由绑定 host 只执行一次、远端离线时 view 仍
读出本机副本的历史、归档以最新盖章为准收敛、新消息不触碰归档位。

## 1. 模型概要

状态是一个记录 `sys`。每节点一份文档 `Doc`（A 在 `sys.a`、B 在
`sys.b`）加一份视图 `View`（`sys.va` / `sys.vb`）。被建模的会话绑定
host B：只有 B 的动作能执行排队消息。槽 1 初始为 `executed`（离线前
已执行的历史），槽 2 是排队路径实际使用的槽。

| 变量 | 取值 | 含义 | 实现对应（定版后的目标形态） |
|---|---|---|---|
| `a` / `b` | Doc | 各机唯一文档库中该会话的文档 | Mac 本机 host 持有的 docs/；Linux `jijm-host` 持有的 docs/；手机为 app 自持 docs/（不在本模型节点内，语义同 A） |
| `va` / `vb` | View | 客户端视图（可见性、归档、两槽执行态） | GUI 经本机通道读本机 host 文档库渲染的视图；只能由本机 Doc 填充（`refresh`） |
| `deleted` / `everDeleted` | bool | 墓碑是否在本机文档中；本机是否见过墓碑 | `internal/doc/workspace.go` 的 `ChatMeta.Deleted` + `mergeTombstone`；`everDeleted` 是观测 instrumentation，用于检出“合并丢了墓碑”的复活 |
| `archived` / `archStamp` | bool / int | `archived_at` 非零与否及该次写盖章 | `ChatMeta.ArchivedAt` + `localFieldWins`（`archived_at` 按 stamp 合并） |
| `m1` / `m2` | `none`/`queued`/`executed`/`void` | 每条消息在本机文档中的执行态 | 文档 item 的 exec 状态；排队消息另有 GUI outbox 行状态（`internal/app/projection_outbox.go`），定版后以文档为准 |
| `off1` / `off2` | bool | 该槽是否在链路断开时入队 | 规格 §8-2 的离线排队 instrumentation |
| `linkUp` / `needsSync` | bool | 同步链路是否连通；是否有本地写未同步 | 远端 host 在线/离线；`needsSync` 为“两库可合法分叉”的窗口，`ArchiveConverges` 只在窗口外断言一致 |
| `hlc`、`latestArchStamp/Val` | int / int / bool | 盖章分配器与最新归档写 | HLC 时间戳的抽象（见 §5 已知边界）兼 LWW oracle |
| `exec1` / `exec2` | int | 全系统对该槽的执行次数 | instrumentation：真实系统执行次数只能从绑定 host 的文档推进观察 |
| `sOffline*` | bool | 离线删除/离线入队后执行/离线读发生过 | witness instrumentation |

### 动作

| 动作 | 守卫 | 效果 |
|---|---|---|
| `disconnectLink` / `reconnectLink` | 链路状态翻转 | `linkUp` 翻转；离线期间的写入只进本机 Doc |
| `syncDocs` | `linkUp` | 双向合并两库（`mergeDocs` + 墓碑时 `voidQueued`），两节点各装合并结果并从**本机**合并副本刷视图，清 `needsSync` |
| `queueMessage(n)` | 本机未删、槽位未满 | 消息以 `queued` 落作者**本机** Doc；链路断开时标 `off*`。绝不触碰 `archived/archStamp`（§5.1“新消息不自动取消归档”的模型表述） |
| `deleteChat(n)` | 本机未删 | 本机 Doc 落墓碑（`deleted` + `everDeleted`）并把本机排队槽置 `void`；链路断开时记录 `sOfflineDelete` |
| `setArchive(n, v)` | 本机未删、归档值将翻转 | `archived_at` LWW 写：新盖章 `hlc+1`，更新 oracle |
| `readView(n)` | 无 | 视图从本机 Doc 重读（幂等）；链路断开且本机有历史时记录 `sOfflineRead` |
| `execute1` / `execute2` | 绑定 host B 本机为 `queued` 且 B 未见墓碑 | B 本机槽置 `executed`、执行计数 +1；B 是模型中唯一能执行者 |

唯一写视图的路径是 `sysWithDoc` / `syncDocs` 里的 `refresh(本机Doc)`；
模型里没有任何“拿对端 Doc 直接填视图”的动作——`ViewReadsLocalCopy`
的变异检验（m3）正是把这条路径打断后看不变量是否抓住。

### 检查的性质

| 不变量 | 含义 | 对应 spec |
|---|---|---|
| `WellFormed` | 槽位执行态取值合法、`nextSlot` 与执行计数在界内 | 类型层 |
| `NoResurrectAfterDelete` | 节点见过墓碑后，其 Doc 必为墓碑且视图必不可见——任何同步不得复活 | §5.2、§5.3、§8-5/7 |
| `QueuedVoidOnDelete` | 本机 Doc 为墓碑时，本机无 `queued` 槽残留 | §5.2、§8-5 |
| `ViewReadsLocalCopy` | 每节点视图四字段逐字等于本机 Doc 派生值 | §7.1、§8-1 |
| `ArchiveConverges` | `needsSync` 为假（已同步）时两库归档值与盖章一致且等于最新归档写的值；窗口内允许离线分叉 | §5.1、§8-6 |
| `QueuedExecutesAtMostOnce` | 每槽全系统执行次数 ≤ 1 | §8-2 |

witness（`quint run --witnesses` 覆盖统计 + `quint test` 确定性场景双守门）：
`w_OfflineDeletePropagated`、`w_OfflineQueuedExecutedOnce`、
`w_RemoteOfflineReadLocal`，另加 `w_BothDeletedInvisible`、`w_ArchiveConverged`。

## 2. 行为 × 实现 对照表

列：Mac GUI（经本机通道读 Mac host 文档库）、Linux host（`jijm-host`
持有文档库且为被建模会话的绑定执行 host）、host 进程共同体（文档与
同步层）、手机（app 自持文档库直连同步；本模型以 A 节点语义代表，
见 §5）。函数名是稳定锚点，不写行号。

| 行为 | Mac GUI | Linux host | host / 同步层 | 手机 app | 模型 |
|---|---|---|---|---|---|
| 读列表/历史 | 经本机通道读本机 host 的 docs，不再以 gui-cache 投影行为数据源（§11-1 迁移中） | 远端关机只断同步链路，不影响 Mac 本机读 | `docs/` 由各机 host 进程持有、同步引擎维护；GUI 不直读目录文件（进程锁不变） | app 自持 docs/ 直连各 host，读本机副本 | `readView("A")` + `ViewReadsLocalCopy`；场景 `t3` |
| 写消息（离线排队） | 先落本机文档库并进同步日志，发送行显示排队状态，重启后仍明确（§8-2） | 只执行同步到本机且绑定自己的排队消息 | 本地文档队列（幂等可重放）+ 同步传播；GUI 出站现经 outbox（`projection_outbox.go` 的 `flushOutboxHost`/`runOutboxHost`），定版后以文档队列为准（§11-3） | 同下：落 app 自持文档库，同步到绑定 host 执行 | `queueMessage` + `execute2`（仅 B）；场景 `t2` |
| 执行排队消息 | 不执行（非绑定 host 只同步文档） | 绑定 host 执行，且只执行一次 | 执行态回写文档并同步回各节点 | 不执行 | `QueuedExecutesAtMostOnce`；执行计数 instrumentation |
| 删除 | 离线先在本机文档库落墓碑操作，含排队消息时确认框明说一并放弃 | 收到墓碑后会话行不可见；已知墓碑后不再执行排队消息 | `mergeTombstone`：墓碑吸收、永久保留；`deletedChats`（`projection_store.go`）在定版后只是本机文档墓碑的派生投影 | 离线删落 app 文档库，同步传播，语义与桌面同一（§5） | `deleteChat` + `syncDocs`；`NoResurrectAfterDelete`、`QueuedVoidOnDelete`；场景 `t1`、`t5` |
| 归档/取消归档 | 写 `archived_at` 并同步 | 同步收敛到同一值 | `archived_at` 按 stamp LWW 合并（`localFieldWins`） | 同一 LWW 语义 | `setArchive` + `ArchiveConverges`；场景 `t4` |
| 新消息到达归档会话 | 保持归档，仅归档视图有活动标记 | 同左 | 无自动取消归档的文档规则 | 同左 | `queueMessage` 不写归档位；场景 `t4` 后段。现行 `unarchiveChatForTurn` 自动行为与之冲突，§11-3 删除（不在本次范围） |
| 对端删除打开中的会话 | 同步墓碑落本机后关页切走，不留可发送死会话 | — | 视图不可见由墓碑吸收保证；切页动画属 UI 层 | 同桌面语义 | `NoResurrectAfterDelete`（视图必不可见）；场景 `t5`。切页本身由 spec §10 的 UI 测试守门 |
| 审批/中断/切模型/Git/Files/Terminal | 仅在线，面板内联离线状态，不排队 | 实时通道 | 不进文档、不排队（§4） | 同左（各自端实现） | 不建模：它们在本模型里不存在，故不可能污染文档、复活会话或触发执行（§5） |

**对照表结论**：定版后三端共用同一条原则——文档是唯一数据源、视图
只是本机文档的派生读、写先进本机文档库再同步、执行只在绑定 host。
模型里的 `refresh`（视图唯一来源）、`mergeDocs`（墓碑吸收 + 归档
LWW）、`execute*`（仅 B）是对这四条的直接编码；与现行代码的差距
（投影缓存仍是数据源、`unarchiveChatForTurn` 自动取消归档）是 spec
§11 三步迁移要消除的，不在本模型要“证明”的范围里。

## 3. 如何运行

```sh
cd docs/formal/local-first-offline
bash -n run.sh
./run.sh                  # typecheck + 5 场景 + 20000×40 随机模拟 + 5 变异 + Apalache depth 6
SKIP_VERIFY=1 ./run.sh    # 跳过 Apalache 段（打印 skipped (SKIP_VERIFY=1)）
VERIFY_STEPS=8 ./run.sh   # 更深的 Apalache 有界验证
```

`run.sh` 是 `set -euo pipefail`；quint 通过
`npm exec --yes --package=@informalsystems/quint@0.33.1` 运行（与
`docs/formal/transport-sharing` 同版本钉死，包在 `~/.npm/_npx`，
仓库里不产生 `node_modules`），所有调用清掉本机失效的代理变量
（`env -u http_proxy …`）。无 java 时 Apalache 段自动跳过并明确打印
`apalache bounded verification: skipped (no java on PATH)`（本机已
实测该分支：受限 PATH 下 exit 0 且打印原文）。变异副本只写
`mktemp -d` 目录并在退出时删除；Apalache 从该临时目录运行，
仓库内不落 `_apalache-out`。注意：`quint verify` 要用逗号形式的
`--invariant="a,b,c"`（quint 0.33.1 的数组形式有坑，与 transport-sharing
README 记录一致）。

真实输出摘要（本机实测，quint 0.33.1，`./run.sh` exit 0）：

```
== quint typecheck
typecheck ok

== scripted reachability scenarios (quint test)
  5 passing (72ms)

== random simulation: 20000 samples x 40 steps
[ok] No violation found (3342ms at 5984 traces/second).
Trace length statistics: max=41, min=41, average=41.00
w_OfflineDeletePropagated was witnessed in 8070 trace(s) out of 20000 explored (40.35%)
w_OfflineQueuedExecutedOnce was witnessed in 1027 trace(s) out of 20000 explored (5.13%)
w_RemoteOfflineReadLocal was witnessed in 4354 trace(s) out of 20000 explored (21.77%)
w_BothDeletedInvisible was witnessed in 19997 trace(s) out of 20000 explored (99.98%)
w_ArchiveConverged was witnessed in 9861 trace(s) out of 20000 explored (49.30%)

== mutation checks (each broken copy must trip the invariant it targets)
   ok: m1_tombstoneMergeDropped trips NoResurrectAfterDelete -- ❌ NoResurrectAfterDelete
   ok: m2_queueNotVoided trips QueuedVoidOnDelete -- ❌ QueuedVoidOnDelete
   ok: m3_viewFromPeer trips ViewReadsLocalCopy -- ❌ ViewReadsLocalCopy
   ok: m4_reexecuteExecuted trips QueuedExecutesAtMostOnce -- ❌ QueuedExecutesAtMostOnce
   ok: m5_archiveIgnoresStamp trips ArchiveConverges -- ❌ ArchiveConverges

== apalache bounded verification (quint verify, depth 6)
The outcome is: NoError
[ok] No violation found (23100ms).
```

五条确定性场景（`quint test --match='t[0-9]_'`）覆盖：`t1` 离线删除
传播且对端离线排队作废、`t2` 离线排队重连只执行一次（且执行后 A 视图
仍为本机 `queued` 副本——陈旧但只来自本机）、`t3` 远端链路断开时读
本机历史、`t4` 归档 LWW 双向收敛且新消息保持归档、`t5` 双向同步后
墓碑不复活、排队作废。

变异检验的五处故意破坏（副本在 mktemp 目录，仓库模型未动）：

| 变异 | 破坏点 | 触发的不变量 |
|---|---|---|
| m1_tombstoneMergeDropped | 合并墓碑改 `and`（须两端都删才删） | `NoResurrectAfterDelete` |
| m2_queueNotVoided | `voidQueued` 对槽 2 不再置 `void` | `QueuedVoidOnDelete` |
| m3_viewFromPeer | 同步时 A 视图归档位取对端派生值而非合并后本机副本 | `ViewReadsLocalCopy` |
| m4_reexecuteExecuted | 执行守卫放行已 `executed` 的槽 | `QueuedExecutesAtMostOnce` |
| m5_archiveIgnoresStamp | 合并无视盖章恒取 A 侧归档值 | `ArchiveConverges` |

## 4. 结论

六条不变量在 20000×40 随机模拟与 Apalache depth-6 有界验证中均无
反例；五条变异全部触发各自目标不变量，说明“无反例”不是空转。
这只说明**模型内**无反例，不是定版实现已落地的证明——桌面切换
数据源、手机同步引擎、写入收口删旧路径（含删 `unarchiveChatForTurn`
自动行为）仍是 spec §11 的后续步骤，逐条以 §10 命令验收。

## 5. 已知边界

- **单会话、双槽**：模型只建模一个绑定 B 的会话与两条消息槽（槽 1
  为历史）。多会话并存、消息排序（§8-2“按顺序”）由文档层既有
  测试守门，模型只断言每条至多执行一次与删除作废。
- **同步是原子双向合并**：`syncDocs` 一次合并两库，不建模
  hello/plan/pull/push 的分块、乱序、重复投递与断点续传；真实到达
  顺序由同步层测试守门（spec §10-1 的既有测试）。
- **HLC 抽象为全局盖章分配器**：`hlc` 保证归档盖章全序且唯一，
  真实 HLC 的并发盖章靠时间戳+节点 tie-break；`>=` 的平局只在
  “同一次写已同步”时出现，不影响合并结论。
- **`everDeleted` 与执行计数是 instrumentation**：它们不是产品
  状态，作用是让“合并丢墓碑”“重复执行”在状态不变量上可检出，
  对应实现检查在绑定 host 的文档推进与测试里。
- **手机节点未单独建模**：手机 app 自持文档库、直连各 host，语义
  与 A 节点相同（一份文档库、view 只读本机、写先进库），故以 A
  代表；三节点并发删除/归档的传播由两库合并的同构性质覆盖，
  真机配对验收在 spec §11-2。
- **实时面板与 UX 规则不建模**：审批/中断/模型切换/Git/Files/
  Terminal 按定版不进文档，横幅/弹窗纪律（§8-3/4）属 UI 层，
  由 spec §10 对应 UI 测试与截图确认守门。
