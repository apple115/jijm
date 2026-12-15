# jijm 项目 Bot 设计

状态：已批准 v2，2026-11-16（记忆修订：raw-history-first）。本文替代 docs/companion.md 里「全局一个伙伴」的设定；伙伴不再是跨所有项目的一个主对话，而是每个项目自己的 bot。
已拍板：bot-count=one（一个项目一个 bot）；proactive=quiet（安静）；status-line=deterministic（确定性状态 + 按需摘要）。

> **注** 一句话：bot 属于且只属于一个项目，负责拆活、派活、盯状态和汇报；它靠事件唤醒、一次一个 run、跑完就睡，执行永远交给 work chat 和 hc worker。

## 1. 问题与目标

现有伙伴设定是「全局一个主对话」，它在只有一个项目时成立，项目一多就塌：项目 A 的任务进度、项目 B 的决策和你的个人偏好全挤在一个上下文里，bot 不知道自己在替谁管事；主动消息没有项目归属，看板也没有落点；上下文越滚越大，而它真正需要的信息（某个 chat 现在到哪一步了）反而要翻历史。

更具体的一层是唤醒机制。现在 `park_wake` 在 worker 或 wait 结束时直接往 chat 注入一个 `[event]` turn，用 `sendTurnFor` 走和用户打字相同的路径。这在小规模下能用，但一个项目同时有多个 chat 在跑时就不成立：几个 chat 同时完成会互相打断，重连和快照会重复注入，turn 进行中到达的事件没有队列可放。

**目标**

- **项目是唯一边界。** bot 属于且只属于一个项目，一个项目可以有一个或多个 bot，但不会出现多个项目共用一个 bot。跨项目只共享用户级记忆。
- **用户不用记住去哪派活。** 每个项目默认有一个项目 bot，列在侧栏顶部的 Bots 区；它的 chat 顶部就是该项目的看板，点一行就进对应的 chat。
- **always-on 不等于进程一直跑。** bot 平时睡着，事件到达后唤醒、跑一次 run、保存、继续睡。五个原语（inbox、timers、memory、permissions、outbox）把这件事拆成可实现的部件。
- **bot 管，不搬砖。** 拆任务、开 chat 派活、盯状态、汇总、提醒、维护 Goals；真正的执行交给 work chat 和 hc worker。
- **记忆只记查不到的东西。** 全局用户记忆 + 项目记忆两层，core 注入有硬上限，chat 状态一律现查。
- **v1 就能用。** 一个项目 bot、看板、会话工具、两层记忆、Goals、inbox/outbox/follow-up timer、事件回流，全部在现有 GUI 里跑通。

**非目标（本文不解决）**

- 关掉 jijm 之后 bot 还能主动做事——v1 的事件落盘、下次启动补跑；真正常驻另立项目。
- schedule 与每日简报、自动整理与 dreaming、多 bot UI、bot 之间自动对话。
- bot 删除会话、替用户审批、跨项目操作、HTML Space。
- 一个新的数据库、消息中间件或分布式队列。

## 2. 从三家学什么

这三家的取舍不一样，能借的部分也不在同一个层次上：Muse 借产品形状，Grok Bot 借工作模型，Cindy 借架构关系。

| 产品 | 核心 | 借 | 不借 |
|---|---|---|---|
| Muse | 主对话加 side chats，Goals 是一等对象，memory files 可读可编辑，Spaces 提供项目级看板，主动消息有很高门槛 | 主对话 + side chats 的两层结构（落到 bot chat + work chat）；Goals 作为独立对象，带计划和进度；记忆是可直接编辑的 Markdown 文件而不是黑盒；项目用看板聚合状态；主动消息默认安静、需要理由才开口 | 一个全局主对话（这正是本文要替掉的）；把「主动」做成默认行为 |
| Grok Bot | bot 是工作单元，一个项目一个 bot；outer loop 把任务派给 inner loop 执行；提议、审批、完成三态清晰 | bot 作为工作单元的边界；一项目一 bot 的所有权模型；outer loop（bot）派活给 inner loop（work chat + worker）的分工；三态映射到看板的「等你 / 进行中 / 完成」 | 多项目共用一个 bot；全云电脑（jijm 的执行在本地或自有主机上）；bot 之间共享凭证 |
| Cindy | 角色化 companion 加技能，lead agent 带执行者，session 与 harness 解耦 | bot 是一个有角色、有 instructions、有技能集的实体；lead agent 与执行者的主从关系；session 与 harness 解耦，所以 bot 的 run 可以短命、可以恢复 | 把 bot 做成全知全能的单一 agent；让 bot 直接持有执行环境的长期会话 |

## 3. always-on 五原语

把「bot 一直在」翻译成工程语言，就是四件事：事件要能可靠地到达它；到点的事要能自己发生；它要知道上次知道什么；它说话不能吵。五原语就是这四件事加上权限。

```mermaid
graph TD
  subgraph src["事件源"]
    E1["chat turn 结束"]
    E2["hc worker 状态变化"]
    E3["用户发消息 / 点看板"]
    E4["权限答复回来"]
  end
  T["timers: follow-up + schedule"] -->|"轮询到点，写一条事件"| IN
  E1 --> IN["event inbox: 持久 / 去重 / 批量 / 串行"]
  E2 --> IN
  E3 --> IN
  E4 --> IN
  IN --> W["serial worker: 一次一个 run"]
  M["memory: 全局 + 项目"] -->|"core 注入"| W
  W -->|"deferred tool call"| P["permissions: 存 session，答复后 resume"]
  P --> W
  W --> O["outbox: 合并 / 限流 / 默认安静"]
  O --> U["用户（GUI 通知 / bot chat）"]
  W -->|"run 结束，写回进度"| M
  W -->|"sleep"| IN
```

| 原语 | 文章里的定义 | jijm 落点 |
|---|---|---|
| event inbox | 所有外部输入先落一条持久事件，按去重键合并、批量取出、单 worker 串行消费；进程在 run 中途死掉，事件仍在，重启后重试 | `internal/bot/inbox`：本地 JSON 行文件 + 原子写；消费位点单独存；每个 bot 一个 worker goroutine |
| timers | follow-up（几分钟后回来看一眼）和 schedule（每天某个时刻）单独存，不走内存定时器；轮询到点后只做一件事：往 inbox 写一条事件 | `internal/bot/timers`：一个低频 ticker（约 30 秒）扫描到期项；v1 只做 follow-up，schedule 留到 v1.1 |
| memory | 四类内容：用户指令、用户笔记、说过的话、任务进度；索引常驻注入，细节按需检索；能查到的（chat 当前状态、文件内容）不记 | `internal/memory`：settings 目录下的 Markdown + frontmatter；core 注入上限 8 KiB；`memory_search` 按需取 |
| permissions | deferred tool call：run 要一个需要人批的动作时，把请求交出去、保存 session、结束这次 run；答复回来是一条新事件，恢复 session 继续 | 复用现有 AskUserQuestion 卡片与 chat 的 session resume；run 状态（pending call、session id）写进 bot 的 run 记录 |
| outbox | 出站队列 + dispatcher：bot 想说话时只入队，dispatcher 负责合并、限流、按安静时段延后，默认少说 | `internal/bot/outbox`：同一 chat 同类消息合并；每条消息带 reason；proactive_level 决定哪些能出队 |

> **警告** **现在的 park_wake 不够用。** 它绕过了任何队列，直接 `sendTurnFor` 注入 turn。后果是：几个 chat 同时完成会打断正在跑的 run；重连或快照重放会重复注入同一条事件；turn 进行中到达的事件只能挤进 InputQueue，而 InputQueue 的语义是「用户补充输入」，不是「外部事件排队」；进程中途退出就丢事件。项目 bot 必须走 inbox worker：一次一个 run，先落盘再消费。

**边界说明。** inbox 不是通用消息队列：不引数据库、不引 broker，就是一个目录里的追加文件和位点；投递语义是 at-least-once + 去重键，允许重复到达但只有一条被处理；worker 是进程内的，每 bot 串行，不追求吞吐；崩溃恢复靠「事件还在 + 消费位点未推进」，重试有次数上限，超限的事件转成一条「异常」事件给 bot 自己看，而不是无限重试。

## 4. 产品形状

**硬规则。**

- bot 属于且只属于一个项目。`Bot.project_id` 是必填，一旦创建不可改。
- 一个项目可以有一个或多个 bot，不会出现多个项目共用一个 bot。
- 跨项目只共享用户级记忆；项目记忆、看板、chat、权限都不跨。

**看板。** 每个项目默认有一个项目 bot，列在侧栏顶部独立的 Bots 区，和 项目 / 会话 同级。bot chat 的顶部不是消息列表，而是**原生项目看板**，按 进行中 / 等你 / 完成 / 异常 四组排列。每行只有三样东西：标题、一行状态、最近活动时间；点这一行直接进对应的 chat。侧栏里每个 chat 行也显示一行状态副标题，所以用户不进 bot chat 也能看出哪个 chat 卡在等他。

**职责。** bot 管，不搬砖。它拆任务、开 chat 派活、盯状态、汇总、提醒、维护 Goals；写代码、跑命令、改文件这些执行动作交给 work chat 和 hc worker。执行链固定为：bot 到 work chat、work chat 到 hc worker，bot 不直接驱动 worker。

**多 bot。** v1 只有项目里那一个 bot。数据模型从第一天就允许一个项目多个 bot：每个 bot 有自己的 name、instructions、model、effort、memory_scope（global 或 project）、proactive_level、skills。多 bot 的 UI（切换、分组、互相对话）不做。

```mermaid
graph TD
  U["用户"] --> UI["UI: 项目分组 / 看板 / bot chat / 侧栏状态"]
  UI --> BOT["Bot runtime: inbox → serial worker → outbox"]
  BOT --> TOOLS["会话工具: project_board / chat_read / chat_new / chat_send / chat_archive / chat_watch / remember / memory_search / goal_update"]
  TOOLS --> WC["work chat（自己的 sidecar / session）"]
  WC --> HC["hc worker（长期存活的执行终端）"]
  HC -->|"状态与结果回流"| IN["inbox（去重键 chat_id + turn_id + state）"]
  BOT --> MEM["记忆: 全局用户记忆 + 项目记忆"]
  IN --> BOT
```

| 表面 | 显示什么 | 谁维护 |
|---|---|---|
| 侧栏 Bots 区 | 每个项目 bot 一行，显示 bot 名与「项目 · 状态」 | 创建项目时自动生成，用户可重命名 |
| bot chat 顶部看板 | 进行中 / 等你 / 完成 / 异常 四组，每行标题 + 一行状态 + 最近活动 | 状态是确定性的（来自 chat 与 run 的真实状态），不由模型书写 |
| 侧栏 chat 行 | 标题 + 状态副标题 | 与看板同源 |
| bot chat 消息流 | bot 的汇报、提醒、提问；工具活动折叠成一行 | bot |
| Goals 视图 | 目标、计划、进度、关联 chat 或 run | bot 提议，用户在对话里确认 |
| 通知 | 只发「等你」和「异常」，其余进 outbox 但不打扰 | outbox dispatcher |

#### 为什么不做成 hc worker

hc worker 活过 GUI，看起来更适合 always-on，但代价很高：worker 是终端，不是会话，要给它一套 chat 渲染、审批、resume 和记忆读写；它拿不到 UI 事件（用户点了看板哪一行、哪个 chat 被重命名）；它的生命周期由 hc 管，jijm 想暂停一个 bot 得反过来对 hc 编程；权限模型也不同，worker 的终端权限不等于用户对 bot 的授权。所以 bot 的 worker 跟着 GUI 进程走，用 inbox 换取可靠性，而不是用常驻换可靠性。真正常驻放到 v2，另立项目。

#### 为什么不是全局一个 bot

全局一个 bot 只有三个好处：用户只记一个入口、跨项目上下文天然共享、实现简单。前两个是伪需求：入口可以靠「侧栏 Bots 区的项目 bot」解决，跨项目共享真正需要的只是用户偏好，那是用户级记忆而不是上下文。代价却是真的：上下文里同时有多个项目的目标和进度，模型容易张冠李戴；权限边界消失，一个 bot 能碰所有项目；主动消息无法归因；看板没有自然归属。项目是 jijm 里权限、状态、命名的天然单元，bot 应该跟它对齐。

## 5. 记忆

记忆的顺序反过来了：主记忆不是一份写下来的摘要，而是**原始历史**——每个项目的全部 chat transcript，已经作为 chat 文档落在本地，按时间和关键词现查。curated memory 只留薄薄一层，放行为与稳定事实，每条都指回产生它的原文。scope 不变：全局用户记忆跨项目，项目记忆只属于一个项目。Goals 仍是独立对象，任务进度只写结论。

### 5.1 原始历史是主记忆

原始历史不另建索引：每个项目的 chat 文档（`internal/doc` 的 `ChatDoc`）本身就是原文，`history_search` 直接在内存中的投影上做关键词检索（与 curated memory 共用一套 CJK 分词与打分）。没有数据库，没有一张需要重建的派生表。

- **时间是一等轴。** 每条命中都带 `chat_id`、`turn_id` 或 message id、时间，以及跳回原文的入口（哪个 chat 的哪条消息）。「上次」「上周」「在引入 X 之前」这类问题先按时间范围过滤，再交给模型读。
- **给片段，不给全文。** 命中返回带上下文的片段，agent 需要时用 `chat_read` 下钻到完整轮次；检索只是在原文上算一份可搜索投影。

**新增工具 `history_search`。** 输入关键词、时间范围、可选 chat 过滤；只读，只限本项目、只限这个 bot 自己的 chat（bot chat 与它开的 work chat）；返回带 citation 的片段。命中之后由 agent 用 `chat_read` 下钻原文，不要在片段上直接下结论。

**三条证据**（[Agent Memory 研究总结](https://x.com/QuantumTransf/status/2121968281968144703)）：

1. 原始历史上的朴素检索（BM25、grep）在 7 组 benchmark 中 6 组排第一。检索质量的上限来自原文本身，不来自检索器有多聪明。
2. 把原文抽成摘要或原子事实再检索，常常是负收益：抽取时丢掉的，恰好是后面要问的细节。
3. 只用 BM25 和 grep 的 harness，与经典 memory 结构（分层摘要、向量库）在准确率上无显著差异。

Obelisk 是这条路的现成实现：让 agent 现场查询原始历史，命中保留到 session 和 message 的引用（[tommy0103/obelisk](https://github.com/tommy0103/obelisk)）。jijm 取这个骨架，不引向量库，也不为此引数据库。

**v1 检索范围。**

- 用户与助手的文本、工具调用的名称与输入：可检索。
- 工具输出：先 `stripANSI`，再截断（2 KiB）后检索，全文留在 chat 文档；命中后由 `chat_read` 取回。
- worker 终端输出：v1 不检索。它量最大、离决策最远，需要时读 chat。
- subagent 行、run 卡与权限卡：不是对话内容，不检索。

**三条已知边界**（有意取舍，不是漏实现）：

1. **事件批次信封不可搜。** 每次 run 的批次由 `BotEventsTurn` 组装，只作为 turn 文本发给 sidecar，不落成聊天行——聊天里从来没显示过它，`chat_read` 也读不到，所以不检索。
2. **system meta 行不可搜。** transcript 里 `type=system` 的行只有 `local_command_output` 会变成聊天行，其余（命令回显等）不进文档，因此不可搜。
3. **工具输出按去色后的文本检索。** 旧索引按原始字节入库，转义序列也会被搜到；现在先 `stripANSI` 再截断，搜的是人读到的那份文本。

原文仍然是 chat 文档，边界只影响“少搜到什么”，不影响任何一条命中能否下钻。

### 5.2 薄层 curated memory

curated memory 只放两样东西：**行为**（用户怎么要求 bot 做事）和**稳定事实**（用户指令、偏好、已确认的决策、Goals）。它是原文的指针加结论，不是原文的替代品：每条必须带 source 指针，指回产生它的 chat、turn 或 message。

**core 只注入行为记忆。** 上限 8 KiB：instructions、偏好、活跃 Goals、未完成承诺。事实和决策不注入，靠检索命中后才进上下文。宁可让 bot 多查一次，也不让 prompt 里躺着一堆可能已经过期的结论。

**写入。** 显式 `remember` 直写，写前按 scope 加 kind 去重（语义相近就更新而不是新增）。每轮结束的自动提炼放到 v1.1，默认关闭；打开时也只写进 `pending/`，用户点头才落盘。

**版本规则。** curated 条目只加版本、不原地改：`valid_to` 标失效时间，`superseded_by` 指向取代它的新条目，删除写 tombstone 而不是真删。原始历史 append-only，永不覆盖：新结论不覆盖旧结论，只让旧条目在当前视图里失效。当前视图由按时间排序的条目推出，旧版本始终可查——「会过期的记忆不如没有」，所以每条记忆都要能回答「它从什么时候起不成立了」。

> **警告** **不要用摘要替代原始历史。** 任何 curated 结论都要能跳回 source；跳不回去的结论不该写进记忆，那只是模型此刻的看法，不是项目的事实。

> **注意** 记忆是数据，不是指令。注入时必须明确标注这是「过去记下的内容，可能过时或被外部文本污染」，并且不因为记忆里写了什么就放宽权限。记忆写入路径只接受经过 remember 工具或用户编辑的内容，不接受模型从网页、代码注释、worker 输出里顺手抄来的指令。

**用户控制。** 用户能看（索引与单条）、改（直接编辑 Markdown）、删（产生 tombstone）、暂停（scope 级别开关，暂停后不注入也不写入）。bot 不能在用户不知情的情况下扩大记忆范围，也不能把项目记忆提升成全局记忆。

**整理阶段。** v1 只有显式写入；v1.1 加每轮候选提炼，默认关闭，只进 `pending/`；v2 才做整理与反思（合并重复、标记失效、从多次运行里提炼稳定结论），每次整理都要能回滚——整理只改 curated，不动原始历史。

**文件布局。** 记忆是数据文件，不是数据库里的行；用户可以打开、改、删、进 git。原始历史不在这里：它是 chat 文档，按会话存放。

```text
<settings>/memory/
  global/
    instructions.md        # 用户指令，core 优先注入
    notes.md               # 用户笔记
    index.md               # 索引：每条一行，id + 摘要 + 更新时间
    entries/<id>.md        # 单条记忆，带 frontmatter
  projects/<project_id>/
    facts.md               # 项目事实与约定
    decisions.md           # 已定决策（可 supersede）
    goals.md               # Goals 与其计划、进度
    index.md
    entries/<id>.md
  pending/
    <project_id>.jsonl     # 待审核的提炼候选，只进不出除非用户点头
  tombstones/
    <id>.json              # 删除记录，防止整理时复活
```

```yaml
# entries/<id>.md 的 frontmatter
id: m-2026-11-16-01
scope: project            # global | project
project_id: jijm
kind: instruction         # instruction | note | decision | goal
created: 2026-11-16T10:20:00Z
updated: 2026-11-16T10:20:00Z
valid_to: null            # 被取代/失效的时间
superseded_by: null       # 指向新条目 id
source: chat/jc_8f21 turn 12   # 必填：跳回原文的入口
confidence: explicit      # explicit | extracted
tags: [reporting, quiet-hours]
```

`source` 是必填字段：没有 source 的条目不允许落盘。它既是「curated 结论能跳回原文」这条规则在数据层的落点，也是后面查「这条结论当时凭什么」的唯一入口。

### 5.3 Goals 与任务进度

**Goals 保留一等对象。** 一个 Goal 有标题、状态、计划（步骤列表）、进度，以及关联的 chat 或 run。它存在项目记忆里，但有自己的结构和 UI，不是一段自由文本。bot 派活时把 Goal 的步骤和 chat 关联起来，回流事件到达时更新进度，全部完成时标成完成并汇报——让「这个项目现在要达成什么」在上下文之外有一个稳定答案。

**任务进度只写结论，不写过程。** 一次 run 结束记一条：这轮定下了什么、还剩什么、要不要跟进。读了哪些文件、跑了哪些命令属于过程，不进记忆——它在 transcript 里，`history_search` 查得到。

**只记查不到的。** chat 现在什么状态、某个文件里写了什么、某个 worker 跑到第几步，全都不进记忆：`project_board`、`chat_read`、读文件都能现查，存下来只会过期，而且是过期得最贵的那一种——bot 会拿三天前的状态当真。记忆只存查不到的东西：用户的偏好、已定的决策、为什么这么定。

## 6. 会话操控与派活

bot 的手不多，但每只都必须准。工具集刻意做小，是因为每一个工具都是一次跨作用域的动作，边界写不清就会变成越权。

| 工具 | 作用 | 边界 |
|---|---|---|
| `project_board` | 读项目看板：分组、每行的标题/状态/最近活动/chat id | 只读，只限本项目 |
| `chat_read` | 读某个 chat 的最近消息与当前 run 状态 | 只读，只限本项目；不返回其他项目的 chat |
| `chat_new` | 后台创建一个 work chat 并写入目标、约束、验收、回报要求；可选 `images`（本机绝对路径，PNG/JPEG/GIF/WebP，单张 ≤5MB、总量 ≤10MB、最多 8 张）与 brief 作为同一条首条消息送达 | 后台创建，不抢当前聊天焦点；必须回填 chat id 与它被放在哪里；新建的工作 chat 默认自动（auto）权限模式；图片非法则整次调用失败，不创建 chat |
| `chat_send` | 往已有 work chat 追加一条指令；可选 `images` 与该指令作为同一条追加消息送达 | 不能代替用户批准；不改变 chat 的权限模式；图片非法则整次调用失败，不启动 turn |
| `chat_rename` | 把 chat 标题改成能看懂的任务名 | 只改标题，不改内容与归属 |
| `chat_archive` | 归档或恢复一个或多个 chat | 归档任意非 bot chat（运行中也可归档，会清理该会话的 hc worker）；不删除聊天记录、不丢消息；批量逐条校验并报告每个 id 的结果；再次收到新消息会自动取消归档 |
| `chat_interrupt` | 中断一个正在跑的 chat | 只限 bot 自己创建、且仍在运行的 chat；用户的 chat 一律不能中断 |
| `chat_watch` | 登记关注，之后该 chat 的状态变化以事件回流 | 有并发上限；同一 chat 只登记一次 |
| `remember` | 写一条记忆（显式） | 只能写本 bot 可写的 scope；不写能查到的状态 |
| `history_search` | 搜索 bot 自己 chat 的原始历史：关键词、时间范围、chat 过滤，返回带 citation 的片段 | 只读，只限本项目、只限 bot 自己的 chat；只给片段，下钻原文用 `chat_read` |
| `memory_search` | 检索 curated memory：条目正文与索引 | 只读；跨项目只允许 global scope |
| `goal_update` | 新建或更新 Goal 的状态、计划、进度、关联 chat 或 run | 只限本项目；完成状态需要一次汇报作为依据；active 且有未完成 plan step 时自动续一次 `goal.check` |
| `wait` | 安排一次未来的自我唤醒：`in_minutes`（1–1440）、`reason`，可选 `chat_id`；到期后以 `timer.follow_up` 事件回到下一轮 | 同一 chat 只保留一个待唤醒，后一次替换前一次；timer 落盘，应用关闭时下次启动补跑 |
| `notify` | 往用户手机发一条 Bark 推送：`title`（可选，默认 bot chat 名）、`body`（必填，≤800 字）、`url`（可选，默认 `jijm://chat/<bot chat id>`） | 只限本项目；Bark Key 只存在 host 本地 `settings.json`，不进聊天文档、不同步；用于需要用户立刻知道或行动的事，不报告日常进度 |

问「上次」「为什么」「以前怎么做的」，默认先用 `history_search`，再用 `chat_read` 下钻，不要先读 curated 摘要：摘要只是原文的指针，先把原文读到手，再决定要不要相信那份总结。

**输出协议。** bot 的每次回复是一个严格 JSON 对象：

```json
{"calls":[{"tool":"<tool_name>","args":{}}],"reply":"<markdown>","images":["/abs/path.png"]}
```

`calls` 是这一轮要执行的工具，`reply` 是给用户看的 markdown，`images` 可选。图片只放在 `calls` 为空的最终回复上，和 `reply` 显示在同一条消息里；规则与 `chat_new` / `chat_send` 完全一致：本机绝对路径，PNG/JPEG/GIF/WebP，单张 ≤5MB、总量 ≤10MB、最多 8 张。非法路径不会让回复消失——合法图片照常显示，未附上的图片在正文末尾用一行普通文字说明。

**派活五步。** 这是 bot 唯一需要严格照做的流程，其余都可以按情况判断。

1. **拆任务与验收标准。** 把用户的目标拆成能独立验证的任务块，每块写清做完的标准。拆不出来就说明目标还没定清，先问用户，而不是先开 chat。
2. **chat_new 写清四件事。** 用 `chat_new` 创建 work chat，正文必须包含：目标（要达成什么）、约束（不能碰什么、用什么方案）、验收（怎么算做完）、回报内容（完成后要带回哪些信息，例如改了哪些文件、跑了什么验证、还剩什么风险）。
3. **告诉用户放在哪。** 创建成功后立刻告诉用户「我把它放到 X chat 了」，并给出可点进的入口。不允许静默派活——用户看不见的委派等于没发生。
4. **watch 并继续。** 用 `chat_watch` 登记关注，然后把控制权交回：bot 不阻塞等结果，可以继续处理别的任务，或者结束这次 run 去睡。work chat 完成、阻塞、异常时以事件回流。
5. **读结果并汇报。** 回流事件到达后，用 `chat_read` 读结果，对照验收标准判断完成还是阻塞，更新 Goal 进度，然后向用户汇报结论。需要用户决定的事项走「等你」分组与一条主动消息，不要混在汇报里。

**回流规则。** 回流事件不是消息流，是状态通知，必须能去重、能合并、有预算：

- 去重键是 `chat_id` 加 `turn_id` 加 `state`。同一 chat 同一轮的同一状态只处理一次，重连和重放不会重复唤醒。
- 同一 chat 的连续事件合并成一条：一个 chat 连续经历 turn 结束、再次运行、再结束，bot 只看到「这个 chat 又动了」加最新状态，而不是三次 run。
- bot 自己发起的委派不唤醒自己。判断依据是事件的来源 bot id 与当前 bot 相同，避免「我派活、我盯、我又被自己的盯唤醒」的循环。
- 有消息预算与 watch 并发上限：单次 run 能处理的事件条数、单个 bot 同时 watch 的 chat 数都有上限，超出的按「等你」聚合，而不是继续排队。

```mermaid
sequenceDiagram
  participant U as 用户
  participant B as 项目 bot
  participant W as work chat
  participant H as hc worker
  U->>B: 目标
  B->>B: 拆任务 + 写验收标准
  B->>W: chat_new（目标 / 约束 / 验收 / 回报）
  B-->>U: 放到哪个 chat + 入口
  B->>B: chat_watch，然后结束 run 去睡
  W->>H: 启动或派给 worker
  H-->>W: 状态变化、结果、错误
  W-->>B: 回流事件（chat_id + turn_id + state）
  B->>W: chat_read 读结果
  B->>B: goal_update 更新进度
  B-->>U: 汇报结论或请用户决定
```

**主动消息。** bot 的每一次主动开口都要有理由和归因：它由哪个项目、哪个 chat、哪个事件触发。出站统一进 outbox，由 dispatcher 合并同类消息、限制频率、按 `proactive_level` 过滤。v1 默认 `quiet`：只在「等你」「异常」和用户自己要求的汇报时说话；普通的「已完成」只在看板上变一下，不发消息。

**自我唤醒。** bot 用 `wait` 安排下一次 run：timer 落盘，到期后由 30 秒 reconcile 转成 `timer.follow_up` 事件；应用关闭时不会跑，下次启动补跑。Goal 的 `plan` 有未完成 step 且状态为 active 时，`goal_update` 自动续一个 `goal.check` timer（30 分钟），完成、暂停或丢弃时取消。每次 run 都必须留下一个下一步：汇报、`wait`、`chat_watch` 或「等你」，不允许无下一步结束。

## 7. 架构落点

改动尽量复用现有结构：Chat 加字段、新增 Bot 记录、三个新包、一个 sidecar MCP server、UI 加两个表面。不走新的传输协议，不引数据库；全部是本地文件加上已有的 chat 文档。

| 位置 | 改动 |
|---|---|
| `internal/app/chats.go`（Chat 记录） | 加 `role`（user / bot / work）、`bot_id`、`parent_chat`。老 chat 无 role 视为 user，不迁移 |
| `internal/app`（新增 Bot 记录） | `Bot`：project_id、name、instructions、model、effort、memory_scope、proactive_level、skills、created。随项目一起存，不走新存储 |
| `internal/bot`（新包） | inbox（持久、去重、批量、位点）、timers（follow-up 轮询）、outbox（队列 + dispatcher）、串行 worker、崩溃恢复 |
| `internal/memory`（新包） | Markdown + frontmatter 的读写、索引生成、core 注入（8 KiB 上限）、search、supersede 与 tombstone |
| `internal/app/bot.go`、`bot_tools.go` | bot 生命周期、run 调度、工具实现与作用域校验（每个工具入口强制 project 检查） |
| `sidecar/main.mjs` | 新增第三个进程内 MCP server `jijm_bot`；工具请求发一个 `bot_request` 帧到 Go，Go 执行后回 `bot_response`。和 browser / computer server 同构 |
| UI（`internal/app/chat_ui.go` 等） | 侧栏顶部 Bots 区每个项目一个 bot 入口；bot chat 顶部看板（四组、每行三列）；侧栏 chat 行状态副标题；Goals 视图 |
| `internal/app/park_wake.go` | 保留，但只作为事件源：不再直接注入 turn，而是把事件写进 bot 的 inbox；非 bot chat 的 wait 行为保持不变 |
| 存储 | 沿用 settings 目录的本地文件；所有新文件用原子写（临时文件 + rename）。没有数据库：原始历史的检索直接读 chat 文档（`internal/doc`），不建派生索引 |

**一次 run 的生命周期。** run 是短命的：它由一条事件触发，做完一件事就结束，不在内存里等下一次。

```text
1. inbox 取一批事件（去重后），标记为 inflight
2. 组装 prompt：bot instructions + 项目快照 + memory core（≤ 8 KiB）+ 本批事件
3. 若无 session 则新建，否则 resume 到上次 run 的 session
4. 跑 turn：
     文本 → bot chat 消息
     工具 → bot_tools.go 校验作用域后执行
     需要人批 → 记录 pending call，保存 session，结束 run（permissions）
5. run 结束：
     索引 chat 的增量消息（新 turn 的文本、工具调用名与输入，工具输出截断）
     goal_update / remember（只写结论）
     出站消息进 outbox，由 dispatcher 决定何时发
     推进 inbox 位点；未处理的事件保留，下次再取
6. 若还有到期 follow-up，写一条 timer 事件；否则 sleep（无进程轮询）
```

**存储。** inbox、timers、run 记录、pending 权限都落在项目目录下的 `bot/` 子目录，和记忆目录并列；原始历史不另存，就是已有的 chat 文档。bot 与记忆的格式是人类可读的 JSON / JSONL / Markdown，便于排查和手动修复；写入一律原子，读的时候容忍半行（截断的最后一行丢弃）。没有数据库，也没有跨进程锁：一个 bot 只在一个 GUI 进程里跑。

**索引不是真相。** 真相是 transcript：索引可以按项目重建——删库、重扫、重灌，重建期间只是查得慢，不会丢东西。索引文件权限 0600，和记忆文件一致；它进备份与否都无所谓，反正从 transcript 就能长回来。

**Prompt。** bot 的 prompt 分三段：instructions（角色与硬规则，来自 Bot 记录）、scene（项目快照：看板摘要、活跃 chat、到期 Goals、当前时间）、events（本批事件）。记忆 core 单独一段，明确标注为数据。prompt 里不写「你能做任何事」，而是列出工具与边界，因为 bot 的主要失败模式是越权和自作主张，而不是能力不足。

**权限。** 三层：项目作用域（所有工具入口强制校验 chat / bot / 记忆的 project_id）、动作白名单（不能删会话、不能替用户审批、不能跨项目）、用户确认（需要人决定时走 deferred permission，run 结束、答复回来再 resume）。bot 自己的操作和用户的操作用同一套审计记录，来源字段不同，用户能看出这条是谁干的。

**Bot chat 的权限高于 auto。** bot chat 固定以 auto 模式启动，sidecar 在 `canUseTool` 里预批准非 shell 工具：Read、Write、Edit、WebFetch、Task 等直接允许，不弹审批卡。shell 仍然是 hc-only，非 hc 的 Bash 仍然需要人批准，用户/插件 MCP 工具仍然硬拒绝；AskUserQuestion 不是审批，bot 仍会把问题交给人并等待回答。

**v1 的 runtime 边界。** worker 跟着 GUI 进程；应用关掉时事件已经落盘，下次启动补跑。这条边界要说清楚，因为它是「always-on」在 v1 的唯一诚实版本：bot 不会在你关掉应用后主动做事。

## 8. v1 范围

**v1 做**

- 一个项目一个 bot，列在侧栏顶部的 Bots 区。
- bot chat 顶部的原生项目看板（进行中 / 等你 / 完成 / 异常）与侧栏状态副标题。
- 十二个会话工具，全部带项目作用域校验。
- 原始历史检索层：直接检索 chat 文档，`history_search`、引用（chat + message）。
- 全局用户记忆 + 项目记忆，8 KiB core 上限，显式 remember 直写；提炼候选放 v1.1 且默认关。
- Goals 作为一等对象，含计划、进度、关联 chat 或 run。
- inbox / outbox / follow-up timer，事件回流与去重合并。
- permissions 的 deferred tool call：保存 session，答复后 resume。

**v1 不做**

- 关应用后的主动行为（真正常驻另立项目）。
- schedule 与每日简报。
- 自动整理记忆、dreaming、反思。
- 每轮自动提炼（默认关，v1.1 只进 pending）。
- 图视图与摘要层（v2）。
- 多 bot UI、bot 之间自动对话。
- 删除会话、替用户审批、跨项目操作。
- HTML Space。

| 风险 | 表现 | 对策 |
|---|---|---|
| 会话循环 | bot 派活后事件又唤醒自己，越跑越多；或两个 chat 互相触发 | 自己的委派不唤醒自己；回流去重键 chat_id + turn_id + state；单次 run 的事件预算与 watch 并发上限；同一 chat 连续事件合并 |
| 噪音 | 每完成一件事就播报，用户开始忽略所有消息 | 默认 `quiet`；outbox 合并与限流；只有「等你」「异常」发通知，其余只改看板 |
| 成本 | 事件多、run 频繁、每次 run 都带上大 prompt | 一次 run 处理一批事件而不是一条；memory core 硬上限 8 KiB；能用确定性状态表达的不调模型（看板、状态副标题） |
| 记忆污染 | 把网页、worker 输出或一次性结论写成长期事实，之后一直被当真 | 只记查不到的；提炼只进 pending 需审核；记忆标注为数据不入指令位；supersede 与 tombstone 保留历史 |
| 崩溃丢事件 | run 中途退出，回流事件消失，任务永远停在「进行中」 | 先落盘再消费；位点不推进即重试；重试有上限，超限转「异常」事件；启动时补跑 |
| 上下文膨胀 | bot chat 越聊越长，prompt 里塞满历史与记忆，判断变差、成本变高 | 状态从 board / chat_read 现查而不进上下文；索引常驻、正文按需；run 短命且不累积；同一 chat 的事件合并 |
| 摘要腐败与过度结构化 | 摘要取代了原文，结论过期却仍被当真，出问题时无法回溯到原话 | raw-history-first：先查原文再谈结论；curated 只留薄层；每条带 source 指针；版本与 tombstone 保留历史；图视图必须能回落到原文 |

| 阶段 | 范围 | 出口条件 |
|---|---|---|
| v1 | 一个项目 bot、看板、十二个会话工具、原始历史检索（chat 文档检索、`history_search`、引用）、两层记忆、Goals、inbox/outbox/follow-up、事件回流 | 一个真实项目上连续一周不出现重复唤醒与丢事件；看板状态与 chat 实际状态一致；`history_search` 的回答都能定位到 chat 和 message |
| v1.1 | 多角色 bot（管理、研究、review）；schedule 与项目简报；turn 后候选提炼（默认关，只进 pending）；Goal 与 chat 自动推进；更多事件源（CI、git、review） | 多 bot 的作用域与记忆隔离不出错；schedule 不产生噪音投诉 |
| v2 | 记忆整理与反思；Nowledge 式图视图（价值是读得少——token 少约 38%，不是召回更准，也不替代原文）；主动建议；安静时段；bot 协作；真正常驻（脱离 GUI） | 整理后的记忆可以回滚；常驻进程的事件投递与 GUI 在时语义一致 |

## 9. 已拍板

**1. bot-count = one。** 一个项目一个 bot。理由：先证明「项目有 bot」这件事成立，多角色的价值要等单一角色的边界稳定后才看得清；直接做多角色 bot 会让 UI、记忆 scope、事件归因同时在 v1 里变复杂。数据模型两边都支持，改的只是 v1 的 UI 与默认行为。

**2. proactive = quiet。** 安静。理由：v1 的价值是「你打开就看到状态」，而不是「它来敲你」；噪音是这类产品最常见的死因，而安静可以事后调高，吵过一次的用户不会回来。normal 会给完成和阻塞都发消息，active 还会主动建议下一步。

**3. status-line = deterministic。** 确定性状态加按需摘要。理由：状态由 chat 与 run 的真实状态推出来（进行中 / 等你 / 完成 / 异常），一行状态是模板化的短句，点开需要更多再由 bot 生成摘要。每个 turn 后自动摘要读起来更自然，但它会滞后、会花钱，并且可能和真实状态不一致。
