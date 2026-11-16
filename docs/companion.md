> 已被 docs/project-bot.md 取代（2026-11-16）：伙伴改为每个项目自己的 bot。

# jijm 伙伴（Companion）设计

> 状态：设计稿，待确认。2026-11-12。
> 依据：Muse 的主对话 / 跨聊天记忆 / Side Chats / Memory files / Goals / 六阶段生命周期；jijm 现有 Chat + sidecar + hc 架构。
> 修订：消息机制改为 **Content-first**（文本流 + XML 标签），不再用 `send_message` 工具作为主通道。

## 1. 一句话

伙伴是 jijm 里一个**独立、持续存在的主对话**：它跨聊天记住你和你的项目，把目标当成一等对象，能在干活的过程中用 Content 主动说话（`<message>` 标签分割消息与反应）；工作编排器继续负责执行任务，两者共享记忆但不共享上下文。

## 2. 从 Muse 借什么，改什么

| Muse 的做法 | jijm 的落地 | 取舍 |
|---|---|---|
| 一个长期存在的主聊天 | 固定第一个 Chat tab「伙伴」，独立 session/sidecar | 适合；jijm 已有 chat/session/resume |
| 跨聊天持续的记忆 | 全局 + 项目两层文件记忆，所有聊天共享 core | 适合；工作 chat 只读，伙伴写 |
| Side Chats | 复用现有工作 chat，加 `parent_chat` 关联 | 不新增第三种 chat 概念 |
| 随时插入新任务 | 主对话 InputQueue 已支持 turn 中插入；长任务开新 chat/worker | 当前实现已具备，不需要新队列 |
| Memory files 可读可编辑 | settings 目录下的 Markdown + frontmatter，面板可改 | 适合；不用 hc doc |
| 用 SendMessage 工具发消息 | **Content-first**：文本流就是消息，XML 标签分割消息/反应 | Tool 要等 assistant message 完成并多一次 round trip；Content 先到 |
| Goal 是独立记忆对象 | `goal` 类型 + 计划/进度，可关联 run | 进 v1，先手动进度 |
| 六阶段记忆生命周期 | Capture/Understand/Consolidate/Reflect/Active Recall/Act & Suggest 映射到 turn/事件/用户动作 | 自动整理放后面，先显式+审核 |
| 永远在线、主动出现 | jijm 没有常驻守护进程；伙伴随 GUI 运行，重启 resume | v1 接受应用关闭时沉默；真正常驻另立项目 |
| Act & Suggest | 伙伴能建议、能创建 work chat；启停 worker 只在用户明确要求时 | 不让主动 agent 自主 kill/审批 |

## 3. 产品形状

### 3.1 主对话

- Chat 顶部固定第一个 tab：**伙伴**。它有自己的 session、sidecar、system prompt 和工具集，不随工作 chat 关闭。
- 关闭 jijm 后伙伴不运行；重新打开时用 session resume + transcript 回放恢复对话。记忆是文件，跨重启保持。
- 伙伴聊天**只显示伙伴的 Content 消息**；工具活动不生成气泡，可折叠成一行「活动」。消息由 `<message>` 标签分割；未标记文本按一条消息兜底，避免因忘标签而沉默。
- 工作 chat 保持现状：普通 assistant 文本、工具活动、run 卡片照常显示。

### 3.2 Side chats / 工作 chat

- 现有 chat 继续存在，作为伙伴的 side chats：每个有自己的 session/上下文，共享伙伴的全局记忆和项目记忆。
- 伙伴可以在对话中创建一个 side chat 来隔离复杂主题；side chat 不继承主对话的上下文，只继承记忆。
- chat 增加可选的 `parent_chat`，只做关联和 UI 分组，不改变现有 chat 的生命周期。

### 3.3 任务插入

- 用户在主对话里说「顺便把这个也做了」，伙伴先回一条 ack 消息，然后：
  - 查询/整理类：继续当前 turn；
  - 长任务：创建一个 side chat 或 work chat，启动 worker，主对话继续。
- 伙伴至少要说清楚「我把它放到另一个 chat 了」；不能因为忙而沉默。
- 用户也可以随时在主对话继续问别的事，InputQueue 会把消息排进当前会话，SDK 在安全点合并或作为下一 turn 执行。

## 4. 消息机制：Content-first

### 4.1 为什么不是 send_message tool

Claude 的流里，TextPart 先产生，tool_use 在 assistant message 里；宿主通常要等整条 assistant message 结束才执行工具，工具结果还要再经过一次模型 round trip。用工具发消息意味着：

- 消息被推迟到 assistant message 结束，而不是文本出现的那一刻；
- 多一次工具执行和模型调用；
- 占用工具槽，长任务里更容易被审批、校验或超时影响；
- 放弃 TextPart 天然的流式优势。

所以消息的主通道是 **Content**，不是 Tool。Tool 只留给有结构化副作用或必须阻塞的动作：记忆写入、目标更新、档案检索、结构化提问、启动/停止 worker。

OpenHands 的 `send_message` 是「用户 → agent」的事件列表注入；Grok 的 `SendMessage` 是「agent → 用户」的工具。后者适合它的渲染模型，但在 Claude SDK + jijm 的流式 Chat 里，工具会把消息推迟；jijm 统一走 Content。

### 4.2 输出协议

系统提示（CompanionPrompt）约定：

```text
你的文本输出就是和用户的对话。
- 每条用户可见消息用 <message>...</message> 包起来；可以连续发多条。
- 轻量反应/状态用 <reaction>...</reaction>。
- 不想显示的内部推理用 <internal>...</internal>。
- 未标记文本按一条消息显示；不要依赖它表达结构。
- 发完一条消息后继续工作；不要在最终回答里重复它。
- 不要用工具发消息；工具只用于记忆、目标、检索和动作。
```

| 标签 | 含义 | 宿主行为 |
|---|---|---|
| `<message>` | 一条用户可见消息 | 生成/更新一个气泡；支持 Markdown |
| `<reaction>` | 轻量反应/状态 | 显示在最后一条消息旁或状态区，不生成气泡 |
| `<internal>` | 内部推理 | 不显示，只留在 transcript |
| `<action name="...">` | 宿主动作帧（预留） | 白名单校验后执行；v1 不开放 |

- 未标记文本按一条消息兜底：模型忘标签时不会完全沉默（失败模式是「不回答」）。
- `<message>` 可以跨多个 text block；解析器按标签边界合并。
- 一条消息内允许 Markdown；标签本身不进入渲染文本。
- 反应/动作是「小巧思」：Muse 用 XML Tag 分割消息/反应，AIRI 用自定义帧驱动 L2D；jijm 的扩展点是 `<reaction>` 和受白名单约束的 `<action>`。

### 4.3 流式解析

- 当前 `sidecar/main.mjs` 是 `includePartialMessages: false`，Go 只在完整 assistant message 到达时看到文本。要真正做到「先说后做」，伙伴 chat 的 sidecar 打开 partial messages，转发 `content_block_delta` 的 `text_delta`。
- 工作 chat 保持 `includePartialMessages: false`，不改变现有渲染；sidecar 是每 chat 一个，启动参数带 `companion: true` 时打开。
- Go 新增增量解析器（纯函数/状态机）：
  - 输入：turn id、block index、text delta；
  - 状态：当前标签、缓冲、消息序号；
  - 输出：message start/delta/end、reaction、internal；
  - 未闭合标签在 block 结束时 flush 为消息并记录 warning。
- 稳定 id：`as:<uuid>:<blockIndex>:<messageOrdinal>`；完整消息到达时用同一 id 替换/补齐，不重复。
- 回放：transcript 存原始文本（含标签），用同一解析器重新生成气泡；不另存解析结果。
- 解析器不依赖 UI，单测覆盖：跨 chunk 标签、未闭合标签、连续消息、`<internal>`、fenced code block 内的标签不解析、Markdown 内的 `<`。

### 4.4 Content 与 Tool 的分工

| 用途 | 通道 |
|---|---|
| 进度、结论、提醒、普通提问 | Content `<message>` |
| 轻量反应/状态 | Content `<reaction>` |
| 内部推理 | Content `<internal>` 或直接不输出 |
| 记忆写入、目标更新、档案检索 | Tool |
| 需要结构化选项的阻塞提问 | 现有 AskUserQuestion 卡片 |
| 启动/停止 worker、创建 chat | Tool（受权限约束） |

- 普通问题用 Content；只有需要按钮/选项时才用 AskUserQuestion。
- 工具活动在伙伴聊天里不生成气泡，可折叠成一行「活动」。
- 伙伴的最终回答如果是给用户看的，也走 `<message>`；`turn_end` 只表示这轮结束，不替代消息。

### 4.5 节流与语义

- 系统提示要求：每条消息尽量短；同一 turn 不要重复；长工具调用前先发一条进度。
- 宿主合并同一 turn 内 300 ms 内的连续 `<message>`（可配置）；不静默丢弃。
- `turn_end` 仍是「这轮结束」的唯一信号；消息只是 turn 中的发言。
- 通知：每 turn 第一条消息通知一次；后续消息只更新聊天徽标；后台且开关打开时。
- 不告诉模型「已读/未读」；`<message>` 发出即代表进入聊天。
- 主动消息不回写用户输入，不伪造用户消息；需要用户决定时必须用 Content 提问或 AskUserQuestion。

### 4.6 主动消息

- 主动消息不是特殊通道：伙伴被事件唤醒后，照常用 Content 回复；宿主只负责唤醒和渲染。
- 事件作为一条紧凑的 user-role 文本注入（`[event] ...`），伙伴决定是否输出 `<message>`。
- 防循环：伙伴自己的消息不触发伙伴；同一事件去重；冷却时间；每 turn 预算。

## 5. 记忆

### 5.1 两层

- **全局用户记忆**：称呼、偏好、工作习惯、承诺、跨项目事实。
- **项目记忆**：项目目标、决策、约束、下一步、关键链接。
- chat 上下文不算记忆；它在 transcript 里。

### 5.2 文件布局

```text
~/Library/Application Support/jijm/memory/
  global/MEMORY.md
  global/<entry-id>.md
  global/goals/<goal-id>.md
  projects/<project-id>/MEMORY.md
  projects/<project-id>/<entry-id>.md
  projects/<project-id>/goals/<goal-id>.md
  pending/<candidate-id>.md
```

- 原子写、权限 0600；`JIJM_SETTINGS` 可重定向整个目录，便于测试。
- 不用 hc doc：1 MiB 上限、CAS 合并和「远端胜出」不适合可编辑记忆。
- Claude Code 项目记忆继续只读，作为额外输入，不是系统真相。
- 远端项目：jijm 的项目记忆存本机，按 project id 分目录；不写远端 `~/.claude`。

### 5.3 条目

YAML frontmatter + Markdown 正文：

```yaml
id: mem_...
type: profile | preference | commitment | fact | goal | episode | feedback
scope: global | project
title: ...
source: chat:<id>/turn:<id> | url | user
observed_at: ...
valid_from: ...
valid_to: ...
superseded_by: ...
confidence: 0.0-1.0
pinned: true | false
sensitivity: normal | private
```

- 正文写「为什么」：证据、上下文、反例；UI 能跳回来源消息。
- 矛盾：新的显式用户陈述胜出；旧条目写 `valid_to` + `superseded_by`，保留在磁盘；推断冲突进 `pending/`，不自动覆盖。
- 遗忘：episode 有 TTL（如 90 天）；profile/pinned/open commitment 不自动删；用户删除写 tombstone，防止后台整理复活。

### 5.4 Goal 是一等对象

目标文件字段：

```yaml
id: goal_...
title: Build a personal AI workspace
status: proposed | active | paused | done | abandoned
project: <project-id>?
plan:
  - step: Research Agent Memory
    status: done
  - step: Design Memory Core
    status: doing
  - step: Build retrieval
    status: todo
progress: 1/4
linked_runs: [<run-id>...]
source: chat:<id>/turn:<id>
created_at: ...
updated_at: ...
```

普通记忆与 Goal 的区别：

- 普通记忆：用户想做一个 Personal AI Workspace。
- Goal：用户正在建设 Personal AI Workspace，目前研究 Memory Core，下一步确定存储与检索架构。

后者直接影响伙伴下一步做什么、建议什么。v1 伙伴可以创建/更新目标，用户在 UI 里改，计划步骤手动勾选；v1.1 起，关联 run 完成可以自动推进明确链接的步骤。

### 5.5 写入

- **显式**：用户说「记住」或 UI 操作 → 直接写 active，可编辑。
- **每轮提炼**：turn 结束后由一个结构化提炼步骤生成 `pending/` 候选（事实/偏好/目标变化），不直接进核心；用户在记忆面板批准、编辑或拒绝。
- **目标更新**：伙伴在对话中确认后写；run 事件只生成建议，不自动改用户目标（v1.1 可自动推进明确链接的步骤）。
- **整理**：用户点「整理记忆」或伙伴在空闲时执行（v1 手动；v2 可自动）。去重、合并、矛盾处理。
- **反思**：用户触发或目标里程碑触发；输出「模式/教训/目标变化」建议，进 pending。

### 5.6 读取

- **核心**：sidecar 启动时注入 global core（profile + pinned + active goals + open commitments）和 project core（项目目标/决策/下一步），总上限 8 KiB；`MEMORY.md` 索引 ≤100 行/8 KB。
- **档案**：伙伴用 `memory_search` 按需检索；不默认注入全量项目记忆（现有 64 KiB 快照太大）。
- **工作 chat**：注入同一份 core（只读），保证偏好一致；工作 chat 不写记忆，需要时让伙伴写。
- 记忆变更在下一次 sidecar 启动生效；面板可预览「下次注入的块」。

### 5.7 用户控制

扩展右侧「记忆」面板：

- 作用域：伙伴记忆 / 目标 / 项目记忆 / Claude Code（只读）。
- 列表：类型、来源、更新时间、最近使用；搜索、编辑、删除、pin。
- 每条可看「为什么」：来源消息/链接，可跳回原 chat。
- 预览注入块与 token 估算；导出；揭示文件夹。
- 临时对话开关：不注入、不写入。
- 记忆是数据，不是指令：注入时明确标注，降低 prompt injection 风险。

## 6. 唤醒与主动

### 6.1 事件源

- 用户消息（主对话或 side chat）。
- hc 事件：worker `blocked` / `error` / `done` / `lost` / `removed`；turn 结束；与目标关联的 run 完成。
- 项目事件：git 状态变化、文件变化（v1 可选，避免噪音）。
- 目标/承诺：到期、步骤完成、长期无进展。
- 记忆：用户编辑、候选批准（可选）。

### 6.2 触发方式

- Go 侧 wake filter：只把匹配规则的事件注入伙伴 sidecar，作为一条紧凑的 user-role 事件（`[event] ...`）。
- 伙伴自己决定是否输出 `<message>`；不想说就结束 turn，不产生气泡。
- 不引入定时器/守护进程。v1 不做「每天早上简报」；以后需要时用显式 opt-in 的调度（或一个 hc worker 的 wait 循环）单独评估。
- 防循环：伙伴自己发的消息不触发伙伴；同一事件去重；每事件类型冷却时间；每 turn/每小时预算。

### 6.3 主动级别

- 每个伙伴 chat 一个 `proactive` 设置：`quiet`（只回复用户）/ `normal`（事件 + 目标）/ `active`（更多建议）。
- 默认 `normal`；安静时段同时静音气泡，事件排队，等用户回来再汇总。
- 失败模式优先：「不回答」比「话多」更糟，但仍要节流。

## 7. 架构落点

| 位置 | 改动 |
|---|---|
| `jijm.chats` | 新增 `role`（companion/work/side）和 `parent_chat`；伙伴 chat 固定一条，不随便删 |
| `sidecar/main.mjs` | 伙伴 chat 打开 `includePartialMessages` 并转发 `stream_event`；新增 `jijm_companion` MCP server（remember/goal_update/memory_search/动作工具）；CompanionPrompt 的输出协议 |
| `internal/claude/prompt.go` | CompanionPrompt + Content 协议 + memory core 注入；工作 chat 注入同一 core |
| `internal/chat/message_parser.go`（新） | 增量解析 `<message>`/`<reaction>`/`<internal>`；稳定 id；未标记兜底 |
| `internal/memory`（新） | 文件存储、索引、检索、注入、pending 队列、goals、tombstone、原子写 |
| `internal/app/companion.go`（新） | 伙伴 chat 生命周期、事件桥、wake filter、节流、通知 |
| `internal/app/orchestrator.go` | 伙伴 chat 处理 `stream_event`，文本交给解析器；工作 chat 保持现状 |
| `internal/app/chat_ui.go` | 伙伴 tab、消息气泡、reaction、活动折叠 |
| `internal/app/project_memory_panel.go` | 扩展为 Memory 面板；保留 Claude Code 只读页 |
| `internal/hc` | 复用 events；不需要新 RPC |
| 通知 | 伙伴每 turn 第一条消息通知一次；点击定位伙伴 chat |

- 事件注入复用 sidecar 的 streaming input 队列（`turn` 命令带结构化文本），不新增协议帧。
- 记忆文件由 sidecar 直接读写（启动时传入目录和作用域），Go 读同一目录做 UI 和注入。文件是唯一真相，不需要新的 IPC 通道。
- 单用户、单进程写入，用临时文件 + rename 和简单锁；外部编辑与 agent 写入冲突时保留两份并提示，不静默覆盖。

## 8. v1 范围

**做**

- 伙伴主对话（固定 tab、独立 session、Content-first 消息）。
- `<message>` / `<reaction>` / `<internal>` 协议，伙伴 chat 打开 partial streaming，未标记文本兜底。
- `remember` / `goal_update` / `memory_search` 工具；结构化提问走现有 AskUserQuestion。
- 文件记忆（global + project）、core 注入、pending 审核、Memory/Goals 面板。
- 目标对象（创建/编辑/进度手动）。
- 事件唤醒：worker `blocked`/`error`/`done` + 目标关联 run 完成；防循环/去重/节流。
- 工作 chat 共享 core（只读）。
- 通知每 turn 最多一条。

**不做**

- 定时器、每日简报、应用关闭时的主动消息。
- 自动整理/反思（先手动）。
- 向量检索/知识图谱。
- 跨设备同步/iOS 写记忆。
- 伙伴自主 kill/interrupt/审批 worker。
- 富消息（附件/卡片）；先文本 + 提问。
- `<action>` 宿主动作帧（只留协议位置）。

## 9. 分阶段

- **v1**：主对话、Content-first 消息协议、文件记忆、目标、事件唤醒、Memory 面板。
- **v1.1**：side chat 创建、goal-run 自动推进、更多事件源、自动提炼候选、`<action>` 白名单动作。
- **v2**：自动整理/反思、主动建议、安静时段、可选跨设备同步。
- **v3**：真正常驻（hc worker + 推送桥），应用关闭时也能主动出现。

## 10. 开放决策

1. **伙伴能不能启停 worker？** 推荐：只在用户明确要求时创建 work chat/启动 worker；不能 kill/interrupt/审批。
2. **目标是否进 v1？** 推荐：进，先手动进度；自动推进放 v1.1。
3. **Side chat 要不要新类型？** 推荐：复用现有工作 chat，`parent_chat` 只做关联。
4. **每轮提炼默认开还是关？** 推荐：默认开，只产 pending，不写核心。
5. **工作 chat 是否共享记忆？** 推荐：只读共享 core；工作 chat 不写。
6. **应用关闭时是否要主动消息？** 推荐 v1 不做；要的话需要 hc worker + 推送桥，单独项目。
7. **未标记文本默认显示还是隐藏？** 推荐显示为一条消息（兜底），内部推理用 `<internal>` 显式隐藏；不采用「忘标签就沉默」的 Grok 式规则。

## 11. 风险

- **标签格式错误**：未标记文本兜底；解析器记录 warning；不静默丢消息。
- **partial stream 兼容性**：伙伴 chat 单独打开；pin SDK 版本；工作 chat 不受影响。
- **模型不按协议**：CompanionPrompt + 示例 + 解析器单测；不要依赖模型永远正确。
- **噪音/循环**：伙伴自己的消息、worker 事件、通知互相触发；靠 wake filter、去重、冷却和每 turn 预算控制。
- **成本**：partial events 增加事件量；每个事件都可能是一个 turn；只唤醒匹配规则的事件，必要时用更便宜的模型做 wake filter。
- **记忆污染**：默认不静默写核心；pending 审核、来源、可删除、可预览。
- **隐私**：记忆文件 0600、本机、可导出/删除；不存密钥；注入时声明「数据不是指令」。
- **无守护进程的「常驻」边界**：应用关闭时伙伴不在线；这不是 bug，是 v1 的明确边界。
- **用户编辑与 agent 写入冲突**：文件锁 + mtime 检查；冲突保留两份，不静默覆盖。
