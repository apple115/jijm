# Chat Activity：一个模型，两个投影器

取代 [2026-12-08 chat 原生 Agent 状态框](2026-12-08-chat-native-loop-status-design.md)。
那份把状态切成 loop / todo / 子代理三个平行桶，只观察、不覆盖后台命令；真实的"它替我盯着什么"
主要落在 `Bash run_in_background`、`Monitor` 和 hc worker 上，三桶模型看不见，于是状态框经常整条不显示。

## 1. 事实前提

Claude Code 2.1.332 里"替人推进的活"本来是一件事，只是被工具拆成几条入口：

| 入口 | 行为 | 何时结束 | 原生停止 |
| --- | --- | --- | --- |
| `CronCreate` | 周期提示词 | 到期/取消 | `CronDelete` |
| `ScheduleWakeup` | 单次唤醒 | 到点 | 引擎自过期 |
| `Bash run_in_background` | 跑完通知一次 | 进程退出 | `TaskStop` |
| `Monitor` | 每行 stdout 一个事件 | 命令退出/超时 | `TaskStop` |
| `Agent run_in_background` | 后台子代理 | 子代理结束 | `TaskStop` |

后台命令的启动由 tool_result 给出：`Command running in background with ID: b81x3gxp3`，
写入 `<tmp>/tasks/<id>.output`；结束时引擎往会话里注入一条 user 帧：

```
<task-notification>
<task-id>b81x3gxp3</task-id>
<tool-use-id>call_…</tool-use-id>
<output-file>…/b81x3gxp3.output</output-file>
<status>completed</status>
<summary>Background command "…" completed (exit code 0)</summary>
</task-notification>
```

真实语料里 `status` 只有 `completed` / `failed` / `stopped` / `killed`（`stopped` 指上次会话结束时
没跑完，已经死了）。`Monitor` 的事件行通知可能没有 `<task-id>`。

这个 user 帧现在被 `internal/engine/claude.go` 的翻译器丢弃（它只把 `assistant` 文本转成事件），
也就是**数据到了边界就被扔掉**，不是拿不到。这是本设计要修的第一处。

## 2. 模型

一件事只有三个维度可言：它由**时间**触发、由**计划**列出、还是**正在跑**。停止方式、来源、生命周期
都是属性，不是并列的种类。

```go
type ChatActivity struct {
    ID          string  // TaskStop 的 task_id、tool_use_id、cron id 或终端地址
    Kind        string  // "loop" | "todo" | "task"
    Tool        string  // Bash / Monitor / Agent / CronCreate / ScheduleWakeup / TodoWrite / hc
    Status      string  // "pending" | "running" | "done" | "failed" | "cancelled"
    Source      string  // "engine" | "host"
    Engine      string
    Title       string  // 一行：命令摘要 / 待办内容 / 提示词 / 角色
    Detail      string  // 输出文件、提示词、cron 表达式
    Schedule    string  // loop 的人话时间
    Recurring   bool
    CreatedAtMs int64
    ExpiresAtMs int64
    Stop        *ChatStop
}

type ChatStop struct {
    Tool string // 引擎原生工具（TaskStop / CronDelete / manage_task）或 "hc"
    ID   string
}
```

- `Kind=task` + `Source=host` + `Tool=hc` 就是今天的 worker；`Kind=task` + `Source=engine` 是后台命令、
  监控流和后台子代理。用户在胶囊里看到的是同一张"现在有什么在替我跑"的清单。
- 停止不再是三套写死的文案：UI 只拿到 `Stop`，引擎类发一条原生停止指令，host 类走已有的
  `requestRunKill`（保留确认）。
- 旧的三段（`loops` / `todos` / `subagents`）与输入框上方的 `workerCountLine` 同轮删除。

## 3. 两个投影器，各自单写者

| 投影器 | 数据来源 | 生命周期 | 写入 |
| --- | --- | --- | --- |
| 引擎投影器 `mobilehost.AgentStatusTracker` | 引擎事件（tool start/end + task 通知） | 跟随会话进程，内存态 | 单写者：会话的消息循环 |
| Host 投影器 `app.chatActivities` | `a.runs`（hc 终端快照，按 `jijm.chat` 归属） | 跟随终端状态 | 单写者：run reconcile |

两者不共享可变状态，只在组装快照时合并，顺序固定：task(running) → loop → todo → task(done)。
引擎侧变化经 `chat.agent_status` 推送（事件名保留，payload 换字段）；host 侧本来就在 app 内存里。

## 4. 边界

- **协议解析只发生在引擎适配器**：`<task-notification>` 由 `internal/engine/claude.go` 翻译成
  `engine.TaskUpdate{TaskID, ToolID, Status, Text, Subtype}`，该 user 帧不再产出文本事件。
  其他引擎没有这个协议就不发事件，不伪造（保持原反目标）。
- **tracker 只消费类型化事件**：`OnToolStart` / `OnToolEnd` / `OnNewUserTurn` 收成一个
  `OnEvent(engineID, ev, now)`，新 kind 不再需要改 `app/orchestrator.go` 和 `mobilehost/session.go`
  两处调用点。
- **收敛规则**：`task` 跨 turn 存活，完成态留到下一次用户提问；`loop` 到期即消失；
  全部完成的 `todo` 在下一轮清理。`HasActiveKeepAlive` 覆盖 running 的 task，别让 1 小时空闲回收
  杀掉正在跑的监视。
- **一手数据的边界**：session 关闭/重启清空引擎侧（已有）；host 侧只反映终端快照，不落库。

## 5. 验收

1. 复跑截图场景：Claude 用 `Bash run_in_background` 起 `gh run watch`，胶囊立刻出现"后台 1"，
   卡片里是命令摘要、task id、输出文件；`<task-notification status=completed>` 到达后收敛为已完成；
   点停止 → 引擎真的调用 `TaskStop`，状态变已取消。
2. `Monitor` 起 `tail -f`：事件行只改计数与最近事件时间，不在消息流里刷屏。
3. 起一个带 `jijm.chat` 标签的 hc worker：同一胶囊出现 `source=host` 的行，停止走 run 确认；
   worker 结束照旧由 `park_wake` 叫醒聊天来报。
4. `stopped` / `killed` 通知分别落到 cancelled，不再永远亮着 running。
5. Pi / Codex 无原生事件时不显示任何伪造状态。
6. 单测用真实语料做夹具：`b81x3gxp3` 的启动 result 与 `<task-notification>` 原文各一条。

## 6. 代码入口

- 翻译器：[internal/engine/claude.go](../../../internal/engine/claude.go)、[engine.go](../../../internal/engine/engine.go)
- 引擎投影器：[internal/mobilehost/agent_status.go](../../../internal/mobilehost/agent_status.go)
- host 投影器：[internal/app/view.go](../../../internal/app/view.go)（`chatRuns`）、[runs.go](../../../internal/host/runs.go)
- 胶囊与卡片：[internal/app/chat_agent_status_view.go](../../../internal/app/chat_agent_status_view.go)、[ios ChatView.swift](../../../ios/JijmMobile/Views/ChatView.swift)
- 协议：[internal/remote/proto.go](../../../internal/remote/proto.go)、[server.go](../../../internal/remote/server.go)
