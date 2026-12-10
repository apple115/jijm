# Chat 原生 Agent 状态框（Loop / Todo / 子代理）液态玻璃设计

> **已被取代。** 这份设计把状态切成 loop / todo / 子代理三个平行桶，只观察引擎原生工具，
> 后台命令（`Bash run_in_background` / `Monitor`）和 hc worker 都不在视野里，于是状态框经常整条不显示。
> 现行设计见 [2026-12-10 chat activity](2026-12-10-chat-activity-design.md)：一个 `ChatActivity` 模型、
> 一个生命周期、两个投影器（引擎与 host），胶囊与 iOS Sheet 同轮合并为一个列表。


让 jijm 在不自造调度器或任务系统的前提下，统一感知各聊天引擎（Claude Code / AGY / Codex / Pi）原生的运行状态——包括 **循环定时（`/loop`）**、**任务清单（Todo / Plan）** 与 **子代理（Subagents）**，并在 iOS 聊天页以单个自适应的液态玻璃胶囊呈现、支持点击查看详情与触发原生取消。

## 1. 背景与意图

用户在手机端通过 `jijm` 远程使用 Claude Code、AGY、Codex、Pi 时，原生 `/loop` 循环任务、多步 Todo 计划、以及后台子代理的进度信息很快会被长消息流与工具输出淹没。

核心原则：**不自己再造一套调度器、任务系统或子代理框架**，完全依附于各引擎的原生能力——哪个引擎吐出了原生状态就自动呈现，没有就不显示。

## 2. 目标、非目标与反目标

### 目标（Goals）
1. **统一原生状态观察器（`mobilehost`）**：监听各引擎原本就会发出的事件/工具调用，按会话实时投影三类原生状态：
   - **Loops（原生循环/定时）**：
     - Claude Code：`CronCreate`、`CronDelete`、`CronList`、`ScheduleWakeup`
     - AGY：`schedule`、`manage_task`（`Action == "kill"`）
     - Pi / Codex：无内置 loop 工具，不显示
   - **Todos（原生任务清单/计划）**：
     - Claude Code：`TodoWrite`（全量替换）、`TaskCreate` / `TaskUpdate` / `TaskList`（增量维护）
     - Codex：app-server `turn/plan/updated` 通知（在 `internal/chatengine/codex.go` 透传为标准 `ToolStart`/`ToolEnd` 合成事件 `update_plan`）
     - AGY / Pi：若工具名命中 `TodoWrite` / `update_plan` 则自动识别，否则不显示
   - **Subagents（原生子代理/后台代理）**：
     - Claude Code：`Agent` / `Task`（识别 `description`、`subagent_type`、`run_in_background`、`prompt`），配合 `TaskStop` 更新结束态
     - AGY：`invoke_subagent`（`Role`、`TypeName`、`Prompt`）、`manage_subagents`（`kill` / `kill_all`）、`swarm`（`add` / `kill`）
     - Pi / Codex：无原生子代理事件时不显示
2. **会话防休眠保护**：对话存在活跃原生 loop（或运行中的后台子代理）时，跳过 `sessionIdleDue` 的 1 小时空闲休眠回收，避免误杀引擎进程。
3. **单一推送通道（`internal/remote`）**：镜像 `ChatBtwState` 机制，新增 `ChatAgentStatusBackend` 与 `"chat.agent_status"` 事件，一处推送同步全部三类状态。
4. **iOS 液态玻璃状态胶囊 + 统一详情 Sheet（`ios/JijmMobile`）**：
   - 无任何状态时完全隐藏。
   - 有任意 1 类或多类状态时，在 `ChatView` 输入框上方显示 1 个与 `phoneTitleSurface` / `ComposerStopPill` 同款的液态玻璃胶囊（`jijmFloatingSurface(in: Capsule(), interactive: true)`），按当前活跃维度自适应展示摘要或紧凑徽标。
   - 点击拉起原生 Sheet（`ChatAgentStatusSheet`），多类并存时顶部自动出现分段切换（仅展示非空维度）；支持查看完整内容，并对活跃 loop / 运行中后台子代理提供「通知引擎取消/停止」按钮。

### 非目标（Non-Goals）
- 不在 `jijm` 后端自建 `/loop` 调度器、Todo 存储或子代理编排器。
- 不替换或改动现有的项目级定时任务（`internal/schedule` / `iPadCronView`）。
- 本次不做 macOS 桌面端 UI 改动（后续可直接复用同一 `ChatAgentStatus` 投影）。

### 反目标（Anti-Goals）
- **禁止**在不支持某项原生能力的引擎上伪造或模拟该能力。
- **禁止**客户端点击取消后直接强删本地状态假装已取消——必须发指令让引擎真正调用原生取消/停止工具，待引擎返回后再由投影自然更新。
- **禁止**在聊天页堆叠 3 个独立横幅（Loop 一条、Todo 一条、子代理一条）挤占阅读空间——三类状态必须收拢进同一个自适应液态玻璃胶囊。

## 3. 约束与边界

- **内存态投影**：与 `ChatBtwState` 一致，原生状态跟随引擎进程生命周期（不写入 `LocalDocs`）。会话关闭、重启（`onClosed` / `restart` / `restartIdle`）或切换引擎时清空并推送空快照。
- **单次定时自动过期**：`ScheduleWakeup` / `DurationSeconds` 超过 `ExpiresAtMs + 30s` 宽限期后自动移除。
- **已完成 Todo 与子代理的收敛**：
  - 若一次 `TodoWrite` 全部任务已变为 `completed`，保留展示直到下一轮新任务覆盖或用户新一轮对话开始时自动收敛（或保持简短完成态，留给实现者做清爽收敛）。
  - 非后台同步子代理结束后可保留在当前轮次列表中供查看，并在开启新一轮 `Turn` 时清理上一轮已结束的子代理记录，避免列表无限增长。

## 4. 后端设计（Go）

### 4.1 协议模型（`internal/remote/proto.go` & `internal/remote/server.go`）

```go
type ChatLoop struct {
    ID          string `json:"id"`
    Engine      string `json:"engine"`
    Tool        string `json:"tool"`
    Prompt      string `json:"prompt"`
    Schedule    string `json:"schedule"`
    Expression  string `json:"expression,omitempty"`
    Recurring   bool   `json:"recurring"`
    CreatedAtMs int64  `json:"created_at_ms"`
    ExpiresAtMs int64  `json:"expires_at_ms,omitempty"`
}

type ChatTodo struct {
    ID         string `json:"id"`
    Content    string `json:"content"`
    Status     string `json:"status"` // "pending" | "in_progress" | "completed"
    ActiveForm string `json:"active_form,omitempty"`
}

type ChatSubagent struct {
    ID          string `json:"id"`
    Engine      string `json:"engine"`
    Tool        string `json:"tool"`
    Role        string `json:"role"`
    Prompt      string `json:"prompt,omitempty"`
    Status      string `json:"status"` // "running" | "completed" | "failed"
    Background  bool   `json:"background,omitempty"`
    StartedAtMs int64  `json:"started_at_ms"`
}

type ChatAgentStatus struct {
    ChatID    string         `json:"chat_id"`
    Version   int64          `json:"version"`
    Loops     []ChatLoop     `json:"loops"`
    Todos     []ChatTodo     `json:"todos"`
    Subagents []ChatSubagent `json:"subagents"`
}
```

- `internal/remote/server.go` 新增可选接口：
  ```go
  type ChatAgentStatusBackend interface {
      ChatAgentStatusSnapshot(chatID string) (ChatAgentStatus, error)
  }
  ```
- 在 `CollectPublish` / `FlushPublish` 中按 `ChatBtwBackend` 相同模式采集并去重推送 `"chat.agent_status"`（`nonNilChatAgentStatus` 确保三个切片均为 `[]` 而非 `null`）。`chat.open` 与重连 resync 时全量下发。

### 4.2 引擎与观察器（`internal/chatengine/codex.go` & `internal/mobilehost/agent_status.go`）

1. **Codex Plan 透传（`internal/chatengine/codex.go`）**：
   - 在 `codexSession` 处理通知的 `switch msg.Method` 中新增 `case "turn/plan/updated":`，将 `explanation` 与 `plan` 透传为一个已完成的合成工具事件（`ToolName: "update_plan"`），使观察器无需特判 Codex 私有帧即可统一解析 Todo。
2. **统一观察器（`internal/mobilehost/agent_status.go`）**：
   - 在 `runtimeSession` 增加 `agentStatus runtimeAgentStatus`（含 `version`、`pendingTools`、`loops`、`todos`、`subagents`），挂入 `applyToolStart` / `applyToolEnd`：
     - **Loops**：解析 `CronCreate`/`CronDelete`/`CronList`/`ScheduleWakeup`（Claude）与 `schedule`/`manage_task`（AGY）。
     - **Todos**：解析 `TodoWrite`（全量替换）、`TaskCreate`/`TaskUpdate`/`TaskList`（增量更新）、`update_plan`（全量替换）。
     - **Subagents**：解析 `Agent`/`Task`/`TaskStop`（Claude）与 `invoke_subagent`/`manage_subagents`/`swarm`（AGY）。
   - `sessionIdleDue(c, now)`：存在活跃 loop 或运行中后台子代理时返回 `false`。
   - `onClosed` / `restart` / `restartIdle` / 切换引擎时清空并递增 `version`。

## 5. iOS 端与液态玻璃 UI 设计

### 5.1 视觉方向（对齐 `Theme.swift` 与现有液态玻璃体系）
- **Product**：在 iPhone 上随时掌握 Mac 端 Claude Code / AGY / Codex 运行态（循环、计划进度、子代理）的 `jijm` 用户。
- **Character**：克制、通透、单胶囊收纳——像系统原生动态状态胶囊一样悬浮在输入框上方，不喧宾夺主。
- **World**：暖纸底色（Light `#FDFCFA` / Dark `#171613`）、iOS 26 液态玻璃（`jijmFloatingSurface(in: Capsule(), interactive: true)`）、语义色点与等宽徽标（Loop 用 `Theme.ok`，Todo 用 `Theme.unread`，Subagent 用 `Theme.warn`）。
- **Moments**：
  1. **自适应液态玻璃胶囊（`ChatAgentStatusPill`）**：
     - 单维度活跃时展示可读摘要（如 `● /loop · 每 5 分钟 · 检查 CI 状态 ›`、`● Todo 2/4 · 接入观察器 ›`、`● 子代理 · 1 个运行中 ›`）。
     - 多维度同时活跃时切换为紧凑多徽标（如 `● /loop 1  Todo 2/4  代理 1 运行 ›`），宽度克制、不截断 `ComposerStopPill`。
  2. **统一详情 Sheet（`ChatAgentStatusSheet`）**：
     - `.presentationDetents([.medium, .large])`，仅展示有数据的维度；多维度时顶部出现分段切换器（循环 / Todo / 子代理）。
     - Todo 展示顶部进度条 + 状态列表；Loop / 运行中后台子代理底部提供「通知引擎取消 / 通知引擎停止」按钮。
- **Signature**：同源液态玻璃胶囊 + 语义脉冲点 + 等宽计数徽标。

### 5.2 数据流与交互（`ios/JijmMobile`）
- `JijmProtocol.swift` 新增 `ChatLoopPayload`、`ChatTodoPayload`、`ChatSubagentPayload`、`ChatAgentStatusPayload`。
- `JijmClient.swift` 新增 `.chatAgentStatus(ChatAgentStatusPayload)` 并在 `"chat.agent_status"` 解码分发。
- `AppModel.swift` 维护 `chatAgentStatus: [String: ChatAgentStatusPayload]`，提供过滤过期单次 loop 后的访问方法。
- 取消/停止动作复用 `model.sendChatMessage` 发送明确指令（如 `请取消定时循环 <id>` / `请停止后台子代理 <id>`），主对话运行中时置灰提示避免并发冲突。

## 6. 留给实现者的决定（Left to the Builder）

- 常见 5 段 cron 表达式转中文可读周期的格式化细节（无法简化时直接显示原始 cron）。
- `ChatView` 中 `ChatAgentStatusPill` 与 `ComposerStopPill` 同时出现时在 375pt 窄屏上的精确换行/截断策略。
- 已全部完成的 Todo 与已结束子代理在新一轮用户消息发送时的清理时机细节。
- Go 端（4 个引擎工具解析、防休眠、推送去重）与 Swift 端（协议解码、胶囊摘要与多维度切换）的单元测试组织。

## 7. 参考预览（Artifacts）

- **iOS Chat 原生 Agent 状态框交互预览**（`html`，id: `efcllmeubzmekbcn4g52zai3pe`，`http://127.0.0.1:3425/a/efcllmeubzmekbcn4g52zai3pe/`）：包含浅色/深色主题切换，以及「组合态（Loop + Todo + 子代理）」「仅 /loop」「仅 Todo（Codex Plan）」「无状态（Pi）」四种场景与详情 Sheet 交互。

## 8. 默认判断清单（待用户确认）

1. **三合一单胶囊**：Loop、Todo、子代理共用 1 个自适应液态玻璃胶囊与 1 个分段详情 Sheet，不堆叠多条横幅。
2. **会话防休眠**：有活跃原生 loop 或运行中后台子代理时，跳过 Claude 1 小时空闲休眠回收。
3. **取消/停止走原生指令**：点击取消/停止后给当前对话发送简短指令，由引擎调用原生删除/停止工具，不硬删本地投影。
4. **单次定时 30 秒过期宽限**：到期 30 秒后自动从投影移除，避免残留。
5. **macOS 桌面端暂不动**：本次先落地 Go 后端投影 + iOS 液态玻璃 UI，桌面端后续复用同一协议。
