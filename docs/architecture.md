# jijm 架构

> 一句话：**jijm 是一个 Chat 形式的 mygo 原生 GUI；你像聊天一样给编排器下任务，编排器 v1 只有 Claude Code（官方 Agent SDK），通过 `hc`（herdr-core）的 JSON-RPC 管理本机和 Tailscale 远端上长期存活的 `claude` / `codex` / `pi` TUI 终端。**

产品形态是 **Chat 优先**：对话是主线程，worker 的启动、状态变化、结果和审批请求作为卡片嵌在对话里；Run 列表只是侧边栏。后续的 Browser / Git / Files 是**跟随当前 Run 的辅助面板**，不是另一个应用。

本文只描述架构，不描述实现细节。所有决策都按同一个标准检查：

> **这是当前最极简、且当下最好的选择吗？**

---

## 0. 极简公理

每加一个功能，先回答这 5 个问题。答不上来就不要加。

1. **hc 已经能做的，不重写。** 终端生命周期、状态、事件、远程机器、文件读写、模板、持久化，hc 都有。
2. **编排器用 hc CLI 能做的，不加 GUI 代码。** 编排逻辑是 agent 的事，不是 UI 的事。
3. **必须活过 GUI 退出的状态，放 hc，不放 GUI。** 用 terminal、label、doc，不用本地数据库。
4. **需要真实 TUI 交互的，交给 `hc attach` / Herdr app。** v1 的 GUI 只读文本快照，不重造终端。
5. **新增状态存储 / 守护进程 / 网络监听 / WebView 之前，必须先证明 hc 的 label + doc 不够。**

由此得到五条硬约束：

- **主进程单二进制 + 一个随包 sidecar**：GUI 是 Go + mygo；Claude 编排器跑在一个随 .app 分发的 Node/Bun sidecar 里，用官方 Agent SDK。除 Browser 面板用 mygo 自带的 WebView 外，不引入其他 WebView。
- **UI 只用 mygo 原生组件**：凡是 mygo 已有的（Chat 文本/Markdown、列表、表格、输入框、编辑器、DiffView、终端、Tree、Split、WebView…），一律直接用；不引第三方 UI 库、不写 HTML/JS 界面。Browser 也用 mygo 的 `ui.WebView`，见 10.6。
- **无本地数据库**：运行态以 hc 为唯一真相；GUI 只存窗口偏好、选中项和会话 id。
- **无新常驻守护进程**：sidecar 是 GUI 的子进程，随 GUI 退出；唯一常驻的是 hc core（用户本来就跑着）。
- **无新网络入口**：GUI 不监听端口；远程由 hc 的 machine/SSH 负责。

---

## 1. 目标与非目标

### 目标

- 主界面是 **Chat**：用户和编排器对话；worker 的运行卡片嵌在对话里，而不是先看一个仪表盘。
- 在 GUI 里看到本机和远端所有长期运行的 agent 终端。
- 编排器 v1 只有 **Claude Code**（官方 Agent SDK），可以自主地启动 worker、等待、读取、追问、汇总；Codex App Server 不作为编排器。
- worker 在 GUI 退出、编排器崩溃、网络断开后继续运行。
- 人可以随时接管：看屏幕、发消息、按审批键、中断。
- worker 仍按原目标支持三种：`claude`、`codex`、`pi`（它们只是 hc 模板，不经过编排器引擎）；远端自带运行环境。

### 非目标（v1 明确不做）

- 不管 Tailscale：GUI 不安装、不配置、不探测 Tailscale。
- 不在远端安装 hc / agent；远端环境由用户准备。模板只在用户明确点击时写入，不算运行时安装。
- 不做多用户、权限系统、审计。
- 不做完整自研终端模拟器：直接复用 mygo 的 `plugins/terminal`（Ghostty VT，自绘）；v1 只读 `terminal.read` 文本，v2 接 `terminal.attach` framed 流。
- v1 不做内嵌 Browser / Files；Git 只读面板随 M3 提供。面板只做 hc 的投影（见 10.5），全部用 mygo 原生组件渲染，不引入本地文件/Git 库；Browser 用 mygo 自带 WebView，不引第三方 WebView 内核。
- 不做任务队列、cron、调度器：长任务由编排器的一个长 turn + hc 的持久终端完成。
- 不做 Web/移动端。

---

## 2. 名词

| 名词 | 含义 |
|---|---|
| **hc** | `herdr-core` 的 CLI 与 core。无 UI，JSON-RPC，负责让终端活过客户端。本文只用 `hc`，不用旧的 `herdr` TUI。 |
| **terminal** | hc 里的一个持久终端，地址如 `t7` 或 `box/t7`。 |
| **worker** | 跑在 hc terminal 里的交互式 agent：`claude` / `codex` / `pi`。 |
| **run** | 一个逻辑任务。1 个 run 通常对应 1 个 worker terminal；用 hc label 关联。 |
| **orchestrator** | GUI 内置的编排 agent；v1 只有 Claude Code，走官方 Agent SDK（随包 sidecar）。 |
| **Chat** | 主界面：可多开的编排器对话，内嵌 run 卡片、工具活动、审批；每个 tab 是一个 chat（4.7）。 |
| **sidecar** | 随 .app 分发的 Node/Bun 子进程，里面跑官方 Claude Agent SDK；不是守护进程，随 GUI 退出。 |
| **host** | 运行 hc 的机器。本机或 `hc machine` 里的远端。 |

---

## 3. 系统图

```
jijm (mygo Go GUI + Claude SDK sidecar)
├─ UI (Chat 优先)
│  ├─ Chats     多会话 tab / 编排器对话 / run 卡片 / 工具活动 / 审批
│  ├─ Sidebar   Project / Runs / Machines / 模板预检
│  └─ Panels    (v2) Browser / Git / Files，跟随当前 Run
├─ Orchestrator (v1: Claude Code only)
│  └─ sidecar (Node/Bun) ── stdio JSON ──▶ official Agent SDK ──▶ claude
├─ HerdrClient ── hc connect ──▶ 本机 herdr-core
└─ 编排器工具 ── hc CLI ──────▶ 本机 herdr-core ──SSH/Tailscale──┐
                                                                │
                     ┌──────────────────────────────────────────┴─────────────┐
                     ▼                                                        ▼
           ┌──────────────────┐                                     ┌──────────────────┐
           │ herdr-core (box) │                                     │ herdr-core (gpu) │
           │ claude/codex/pi  │                                     │ claude/codex/pi  │
           └──────────────────┘                                     └──────────────────┘
```

关键点：

- **GUI、编排器、人，都只是 hc 的客户端。** 没有中心调度器。
- 远端终端由本机 core 汇总进同一个 `terminal.list` 和 `events.subscribe` 流；GUI 不需要自己写 SSH。
- 编排器通过 `hc` CLI 操作终端；GUI 通过 `hc connect` 观察同一批终端。两边看到的是同一份真相。

---

## 4. 组件

### 4.1 mygo GUI（Chat 优先）

- 一个窗口，三块区域：
  - **左侧 Sidebar**：Project 行 + Runs 列表（状态徽标、host、cwd）+ Machines 入口。
  - **中间 Chat**：顶部是 chat tab 行；每个 tab 一条独立对话，worker 的启动、状态变化、结果、审批作为卡片嵌在该 chat 的消息流里。
  - **右侧 Panel（v1 可折叠/不显示）**：预留给 Browser / Git / Files；跟随当前项目（优先）或选中的 Run。
- Chat 里的一个 run 卡片就是该 worker 的入口：展开看最近输出，直接发消息、按审批键、中断。
- 只做三件事：**展示** hc 状态、**转发**人的操作、**承载**编排器对话。
- 不缓存运行态为业务状态；内存里的 `map[address]Terminal` 只是 hc 快照的投影，随时可丢。
- 所有 I/O 在 goroutine；结果通过 `Window.Update` 回到 UI 线程。
- 不在 goroutine 里持有 `ui.Element` / `ui.Handle`；只用普通数据和 `Services`。
- 列表项用 `ItemKey(address)`，保证重绘不丢选中/滚动。
- 消息列表用稳定 ID（turn/序号），流式输出只更新最后一条，不重建整个列表。

### 4.2 HerdrClient（`internal/hc`）

- 传输：`exec.Command(hcPath, "connect")`，stdio 上跑 JSON-RPC 2.0，一行一条消息。
  - 不直接连 Unix socket / named pipe：`hc connect` 已经把平台差异、session、远端代理都处理了。
  - 不自己实现 SSH：远端由本机 core 的 `machine` 层负责。
- **两条连接**：
  - `rpc`：普通请求/响应。
  - `events`：`events.subscribe` 返回快照后，这条连接只收通知。
- 只用 plain 模式。v1 不需要 framed mode（attach 流才需要）。
- 断线重连：指数退避；重连后重新 `events.subscribe` 拿新快照；`seq` 会重置，不跨连接比较。

最小接口：

```go
type Herdr interface {
    List(ctx context.Context) (ListResult, error)          // terminal.list
    Get(ctx context.Context, addr string) (Terminal, error)
    Read(ctx context.Context, addr string, lines int) (ReadResult, error)
    Run(ctx context.Context, spec RunSpec) (RunResult, error)
    Send(ctx context.Context, addr, text string, wait bool) (SendResult, error)
    Wait(ctx context.Context, addr string, opt WaitOpts) (WaitResult, error)
    Keys(ctx context.Context, addr string, keys ...string) error
    Interrupt(ctx context.Context, addr string) error
    Kill(ctx context.Context, addr string) error
    Label(ctx context.Context, addr string, labels map[string]string) error
    Machines(ctx context.Context) ([]Machine, error)
    DocGet(ctx context.Context, name string) (Doc, error)
    DocSet(ctx context.Context, name string, value any, version int) (Doc, error)
}

type runCaller interface {
    Call(ctx context.Context, method string, params, out any) error
}
```

### 4.3 Orchestrator（v1: Claude Code only，官方 Agent SDK）

v1 只有一个编排器引擎（Claude Code），但可以有多个 chat；每个 chat 一个 sidecar（4.7）。不抽多引擎接口；以后真的加第二个（例如 Codex App Server）再抽。

```go
type ClaudeSession struct { /* sidecar 进程 + 事件通道 */ }

func Start(ctx context.Context, opts Options) (*ClaudeSession, error)
func (s *ClaudeSession) Turn(ctx context.Context, text string) (<-chan TurnEvent, error)
func (s *ClaudeSession) Interrupt(ctx context.Context) error
func (s *ClaudeSession) SessionID() string
func (s *ClaudeSession) Close() error
```

**进程结构**

```
GUI (Go) ──stdio JSON lines──▶ jijm-claude-sdk (Node/Bun sidecar)
                                     └─ @anthropic-ai/claude-agent-sdk
                                          └─ spawn claude（SDK 自己管理）
```

- 每个 chat 有自己的 sidecar 进程（4.7）；协议和生命周期规则相同。
- sidecar 里 `import { query } from "@anthropic-ai/claude-agent-sdk"`。
- Go ↔ sidecar 用最小的行分隔 JSON 协议，不引完整 JSON-RPC 框架：
  - Go → sidecar：`start`（resume、cwd、system prompt、allowed tools、permission mode）、`turn`（text）、`interrupt`、`close`。
  - sidecar → Go：`ready`（含 session_id 时更新 resume 点）、`event`（原样转发 SDK 消息）、`permission`（启用 `canUseTool` 时）、`turn_end`、`error`、`closed`。
- 实现：`sidecar/main.mjs` 用了一个跨 turn 的异步输入队列（streaming input），因此 `interrupt()` 可用；`result` 到来时发 `turn_end`，进程 stdout 只放协议帧，SDK 日志走 stderr。
- sidecar 负责：`query()`、权限回调、hooks、in-process MCP（后续）、session id、错误归一化。
- Go 只负责：进程生命周期、把事件映射成 ChatItem、把用户操作转成 sidecar 命令。

**能力与权限**

- `permissionMode: "dontAsk"` + `permissionPrompts: "none"` + `allowedTools: ["Bash(hc:*)"]`：只允许 `hc` 的 Bash 规则，其它直接拒绝，不会挂起等人。
  - 前缀规则；若本机版本不认 `:*`，用 `Bash(hc *)`。
- 需要“审批弹到 GUI”时，去掉 `permissionPrompts: "none"`，用 SDK 的 `canUseTool` 回调，把请求转成 `permission` 事件，再把人的决定回传。v1 默认不用，避免长跑被审批打断。
- system prompt 用 `{ type: "preset", preset: "claude_code", append: SUPERVISOR_PROMPT }` 注入编排器契约（见 7.3），不要替换掉 Claude Code 的基础能力。
- 用 `SAFE_MODE` / 最小 settings 避免用户的 CLAUDE.md / hooks / plugins 干扰编排器；worker 不受影响。
- 认证：`settingSources: []` 意味着 spawn 出来的 `claude` 不会读 `~/.claude/settings.json`；代理式认证（`ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY`）恰好写在该文件的 `env` 里。所以 GUI 拉起 sidecar 前把这份 `env` 合并进子进程环境（配置值优先），否则编排器会报 `Not logged in · Please run /login`。只继承环境，CLAUDE.md / hooks / plugins 仍不加载。
- `resume`：保存 SDK 返回的 session id；重启后 resume。
- 版本：pin SDK 版本；启动时检查 `claude --version`。当前 pin 为 `@anthropic-ai/claude-agent-sdk` 0.3.312（sidecar/package.json）。

**打包**

- 优先 `bun build --compile` 把 sidecar 打成单文件，放进 .app；Bun 不兼容的 Node 原生依赖则随 .app 附一个最小 Node runtime。
- sidecar 是 GUI 的子进程，不是守护进程；GUI 退出就结束。worker 在 hc 里继续跑。
- 不把 SDK 逻辑塞进 Go；Go 侧只依赖上面 4 条命令和事件流。

**Codex App Server 不在 v1。** worker 仍然可以是 `codex` / `pi`：它们只是 hc 模板，不经过编排器引擎。

### 4.4 Worker terminals（`internal/run`）

worker 是 hc 里的普通交互式 TUI，不是 headless 模式。

- 启动：`terminal.run` / `hc run --bg`。
- 一律 `--no-parent`（API: `no_parent: true`），避免 GUI/编排器崩溃时连带 worker。
- GUI 启动 sidecar 前清理继承来的 `HC_TERMINAL_ID` 等变量（如果 GUI 自己是从 hc 终端里启动的）；`--no-parent` 是兜底。
- 用 **template** 交付第一个任务，而不是启动后再 send：
  - `terminal.run` 只有 template 才会把 task 合并成 first message（已验证源码）。
  - 直接 `hc run claude "task"` 不会自动发第一条消息，容易在 agent 启动时丢失。
- 模板放在每台机器的 `~/.config/herdr-core/templates/`：

```markdown
---
description: jijm worker: Claude Code
command: claude
---
You are a worker in a jijm run. Stay strictly within the assigned scope.
Do not start other agents unless the task explicitly allows it.
End your turn with a concise result. If the result is long, write RESULT.md
in the current directory and end your turn.
```

```markdown
---
description: jijm worker: Codex
command: codex --no-daemon
---
(same worker contract)
```

```markdown
---
description: jijm worker: pi
command: pi
---
(same worker contract)
```

- `codex` 必须带 `--no-daemon`，否则它的命令会跑在 hc 之外（hc 文档明确要求）。
- `pi` 必须是交互式 TUI，不要 `pi -p`。
- 所有 worker 必须打 label：

```text
jijm.run=<run-id>
jijm.kind=claude|codex|pi
jijm.project=<project-id>?      # 有活动项目时
jijm.chat=<chat-id>?            # 有活动 chat 时
jijm.parent=<run-id>?           # 可选，嵌套时
```

- `keep` 不用于 agent：`keep` 恢复的是一把新 shell，不是原 agent。worker 丢失就标记 `lost` 并通知人，不假装能恢复。
- `--rm` 不用于 agent：结果要靠 `terminal.read` 取，保留终端。

启动命令（编排器看到的形式）：

```sh
hc run --bg --no-parent --name <name> --cwd <cwd> \
  --label jijm.run=<run-id> --label jijm.kind=claude \
  jijm-claude "<task>"
# 远端：
hc run --bg --no-parent --on box --cwd /srv/app ... jijm-claude "<task>"
```

返回的 `address`（如 `t7` / `box/t7`）是后续 `send/read/wait/keys/interrupt` 的唯一句柄。

### 4.5 hc core 与 machines

- 本机 core 是唯一连接点。远端通过 `hc machine add <target> --name box` 加进来；之后远端终端和本机终端出现在同一个列表里。
- GUI 只读 `machine.list` 展示连接状态、版本、host；v1 不在 GUI 里做 add/remove/login（这些需要交互式 SSH，提示用户去终端跑）。
- 远端前置条件（不由 GUI 管理）：
  - 能 SSH（Tailscale 只负责网络可达）；
  - 远端有 `hc`、`claude`、`codex`、`pi`；
  - 远端有 `jijm-*.md` 模板。
- 预检：`machine.list` + `file.read --on box ~/.config/herdr-core/templates/jijm-claude.md`。缺失时显示安装提示/按钮（`file.write`，需用户明确点击）。
- 预检读取目标机器上的绝对路径：本机用 os.UserHomeDir()，远端用 machine.exec 执行 printf %s "$HOME" 取 home，再拼 .config/herdr-core/templates/jijm-<kind>.md。hc 不展开 ~。只在人点安装时 file.write；安装 30s 超时，部分写入会报告并重新预检。

### 4.6 Projects

项目是一个人工作的目录，可能在本机，也可能在 hc 的某台远端机器上。

```go
type Project struct {
    ID      string // 8 位小写 hex
    Name    string
    Machine string // "" = 本机
    Path    string // 目标机器上的绝对路径
    Created int64
}
```

- **存储**：hc doc `jijm.projects`，值为 `{projects: [...]}`；doc 名 13 字符，在 32 字符上限内。
  - `doc.set` 带 `doc.get` 返回的 version（CAS）；version 冲突说明别人先写了，重读一次新 version 再写一次，避免一次点击丢失。
  - 文档不存在视为空列表、version 0；单个文档上限 1 MiB。
  - GUI 不另存项目列表；本地 settings 只记选中 ID（8.3）。
- **校验**：新建前在项目自己的机器上执行 `machine.exec test -d <path>`（10s 超时），失败保留表单。路径必须绝对：hc 不展开 `~`。校验通过才写 doc。
- **匹配**：run 的 `jijm.project` 等于项目 ID 即属于该项目；否则要求同一台机器，且 run 的 cwd 在项目 path 之下。路径按分隔符边界比较，`/a/b` 不会认领 `/a/bc`。不匹配只显示警告图标，不停止、不通知。
- **选中约束**：
  - 新建 worker 表单默认 cwd / on 取项目；launch 给 worker 加 `jijm.project=<id>` 标签（4.4）。
  - 活动 chat 的编排器 system prompt = `SupervisorPrompt` + `ProjectPrompt(p)` + `ChatPrompt(c)`（7.3、4.7）：点名项目、machine、cwd，要求每个 worker `--cwd <path>`、远端加 `--on <machine>`、并带 `--label jijm.project=<id>`，不离开 cwd。
  - Git 面板优先绑定项目（项目本身就是目录）；没有项目时才跟随选中 Run（10.5）。
  - 不属于项目的 run 在侧栏和卡片上标警告图标，仍可查看和操作。
- **切换语义**：
  - `selected_project` 立即写入本地 settings。
  - 项目只作用于活动 chat：写入该 chat 的 `project_id`（4.7），其它 chat 保持各自的项目。
  - 活动 chat 的编排器空闲时，用同一 session id resume 重启它的 sidecar，使新 system prompt 生效，对话继续。
  - 有 turn 在跑或 sidecar 启动中则拒绝并提示；不中断正在进行的 turn。
  - 删除当前项目在同样条件下拒绝；doc 重新加载后发现选中的项目已不存在，清空选择并忘记。
  - 启动时选中项目尚未从 doc 到达，先以普通 supervisor prompt 启动；项目到达后若编排器空闲，再重启对齐。

### 4.7 Chats

一个 chat 是一条独立的编排会话 / tab；每个 chat 有自己的 sidecar。

```go
type Chat struct {
    ID        string // 8 位小写 hex
    Title     string // 默认 "chat N"；首条消息后取前 24 个字符
    SessionID string // Claude session id，resume 用
    ProjectID string // 可选；活动项目
    Created   int64
}
```

- **存储**：hc doc `jijm.chats`，值为 `{chats: [...]}`；`doc.set` 带 version（CAS），冲突重读一次、重试一次；文档不存在视为空列表、version 0；上限 1 MiB。消息不写入 doc。
- **本地设置**：`active_chat` 存最近活动的 chat id；`jijm.chats` 到达前先保留，到达后据此选中，找不到则回退到第一个 chat。
- **运行时**：每个 chat 独立持有 sidecar、消息、草稿、working / sending 状态。
  - 懒启动：载入时只启动活动 chat 的 sidecar；其它 chat 在首次被选中时启动。sidecar 就绪前输入的消息排队，就绪后按顺序发送。
  - 切 tab 只切换视图，后台 chat 的 sidecar 和事件流保持存活。
  - 关闭 tab 关闭该 chat 的 sidecar，不触碰 worker；删除当前 chat 后选中相邻的 chat，列表为空时新建一个默认 chat。
  - GUI 退出时关闭所有 sidecar；worker 仍在 hc 里运行。
- **项目**：新建 chat 继承当前 chat 的项目；项目切换只作用于活动 chat，并写入该 chat 的 `project_id`。每个 chat 的 sidecar 以自己项目的 path 为 cwd，并在 system prompt 中追加该项目的 `ProjectPrompt`。
- **编排器契约**：sidecar 的 system prompt = `SupervisorPrompt` + 活动项目的 `ProjectPrompt` + `ChatPrompt(c)`。`ChatPrompt` 给出 chat id，要求每个 worker 带 `--label jijm.chat=<id>`，后续追问只使用本 chat 的 run。
- **Run 路由**：run 按 `jijm.chat` 标签归属 chat，每个 chat 只显示自己的 run 卡片；没有标签的 run 只出现在侧栏（`jijm.chats` 到达前，为兼容旧行为，活动 chat 临时纳入无标签 run）。卡片由 hc 事件更新，切 tab 不丢。
- **消息**：只在内存，不写 doc（同 8.4）。重启后靠各 chat 的 session id resume 让 Claude 继续上下文；界面不重建历史消息。

---

## 5. 控制链

### 5.1 启动

1. 解析 `hc` 路径（PATH 或用户设置）。
2. 起 conn A（RPC）、conn B（events）。
3. conn B `events.subscribe` → `{seq, terminals}`，立即渲染。
4. 从 terminal labels 里收集 `jijm.run`，按需 `doc.get("jijm.r."+id)`（doc 名上限 32 字符，所以 run-id 用 16 位 hex）。
5. 读本地 `settings.json`：`active_chat`、上次选中的 run、窗口尺寸；旧文件的 session_id / selected_project 作回退。
6. 连接后读 `jijm.chats`（缺失则创建默认 chat），启动活动 chat 的 sidecar；其它 chat 懒启动。每个 sidecar 用自己 chat 的 session id resume。
7. 之后：事件驱动更新；30s 一次 `terminal.list` 兜底对账。

### 5.2 一次编排 turn

```
User            UI          Claude SDK            hc core             workers
 │  任务文本     │                │                    │                  │
 ├──────────────▶│  Turn(text)    │                    │                  │
 │               ├───────────────▶│  hc run --bg ...   │                  │
 │               │                ├───────────────────▶│  terminal.run    │
 │               │                │◀───────────────────┤  t7 / box/t8     │
 │               │                │  hc wait t7        │                  │
 │               │                ├───────────────────▶│                  │
 │               │                │                    │  OSC 7501 status │
 │               │◀── events ─────┼────────────────────┤  working/done    │
 │               │  状态徽标      │  hc read t7        │                  │
 │               │                ├───────────────────▶│                  │
 │               │                │◀── 屏幕/历史 ──────┤                  │
 │               │                │  继续决定/再发    │                  │
 │               │◀── 最终汇总 ───┤                    │                  │
```

- 一个 turn 可以持续很久（小时级）。编排器在 turn 内循环：`run → wait → read → send → wait ...`。
- `hc wait` 默认 180s 会 `reason: timeout` 返回；**这是 check-in，不是失败**，继续 wait。
- 多个 worker：逐个 `hc wait <t>`；编排器用 `hc ls --json` 检查其它 worker 的状态，避免死等一个。
  - 不用 `hc wait --children`：编排器不是 hc 终端，没有 `HC_TERMINAL_ID`。v1 不伪造它；显式地址更简单。
- 编排器的 Bash 工具调用和结果会出现在自己的 transcript 里，GUI 把它们渲染成“工具活动”行。

### 5.3 人如何干预

- **看**：`terminal.read <t> --lines 0`（只读可见屏幕）或 `--lines 200`（屏幕 + 历史）。
  - `working/blocked/error` 时历史读取可能不完整，`why` 会说明；GUI 标注“仅是当前屏幕”。
- **发消息**：`terminal.send <t> <text>`；可选 `wait`。
- **审批/对话框**：`terminal.keys <t> enter|esc|up|...`。
  - `blocked` 时 `send` 默认拒绝；**不要自动 `force`**。先读屏幕，由人决定。
- **打断当前 turn**：`terminal.interrupt <t>`（不是杀进程）。
- **结束**：`terminal.kill` + `terminal.rm`，只在人明确操作时。

### 5.4 GUI / 编排器 / core 重启

| 事件 | 发生什么 | 恢复 |
|---|---|---|
| GUI 退出 | worker 继续；编排器 turn 结束 | 重启后重连、快照、resume Claude session |
| 编排器崩溃 | worker 继续；turn 丢失 | SDK `resume`；先 `hc ls` 对账 |
| hc core 重启 | conn 断开；`seq` 重置；终端由 holder 保活 | 重连、重新 `events.subscribe`、用新快照覆盖 |
| 远端断连 | 本机 core 报 machine 断开；事件 `missed` | 等 machine 恢复；重新订阅；远端终端以 `created` 重放 |
| 终端程序丢失 | `lost` 事件 | 标记 lost，通知人；`keep` 终端会 `restarted` 成新 shell，不重跑任务 |

---

## 6. 关键决策（ADR）

| # | 决策 | 替代方案 | 理由 |
|---|---|---|---|
| 1 | **用 herdr-core（hc），不用 herdr TUI** | herdr 的 pane/agent API | hc 无 UI、JSON-RPC、状态/事件/远程/持久化齐全，就是为编排设计的；herdr 是终端复用器 UI，层次不对。 |
| 2 | **编排器在 GUI 进程内** | 把编排器也放进 hc 终端 | 需要官方 Claude Agent SDK 的结构化事件与审批；TUI 给不了。worker 才放 hc。 |
| 3 | **`hc connect` stdio 作为唯一传输** | 直接连 Unix socket / named pipe | 一套代码跨平台；本地/Windows/远端行为一致；不用写 SSH。代价只是多一个轻量代理进程。 |
| 4 | **两条 plain 连接（RPC + events）** | 一条 framed 连接多 channel | v1 不做 attach 流，framed 的 credit/CLOSE/RESIZE 全是额外复杂度；两条 plain 连接足够。 |
| 5 | **不建数据库；labels + docs 即状态** | GUI 本地 SQLite | hc 是唯一真相；label 能过滤/关联，doc 能原子持久化；GUI 重启零迁移。 |
| 6 | **Claude 用官方 Agent SDK（随包 sidecar）** | Go 直接说 stream-json，不引 Node | 官方 SDK 在权限回调、hooks、会话、协议兼容上更完整，效果优先；多一个随包 sidecar 是接受的代价。 |
| 7 | **v1 只支持 Claude 编排器** | 同时接 Codex App Server | 先把一条链路做透；Codex 以后再加，v1 不预抽多引擎接口。 |
| 8 | **v1 编排器用 hc CLI** | 自建 MCP 工具层 | hc 本来就是 agent-first（`hc --skill`）；零新协议最快跑通。Claude 用 `dontAsk`+`Bash(hc:*)` 已能硬限制。 |
| 9 | **v1 不做内嵌终端** | mygo terminal 插件 + `terminal.attach` | 文本快照已够监控和发消息；真实 TUI 交给 `hc attach`。v2 再用插件接 attach 流。 |
| 10 | **worker 一律 `--no-parent`** | 默认父子关系 | 编排器/GUI 不是 hc 终端；不要让 worker 连带退出。父子树留给 worker 自己嵌套时用。 |
| 11 | **状态只认 OSC 7501** | 解析屏幕文字猜状态 | hc 明确不猜；当前 claude/codex/pi 都上报 7501。首次启动用 `hc get` 验证 `reported`，否则显示 unknown。 |
| 12 | **模板交付第一条任务** | `run` 后立刻 `send` | 只有模板会把 task 合进首条消息；直启后再 send 可能丢在启动阶段。 |
| 13 | **Chat 优先，不做仪表盘** | 表格/看板优先 | 编排本质是对话；run 卡片嵌在消息流里，人不用在多个视图间切换。 |
| 14 | **未来面板只做 hc 投影** | GUI 内建 Git 库 / 文件树 / WebView | 当前 Run 的 host/cwd 决定 `--on`/`--cwd`；Git 用 `hc exec git`，文件用 `hc file`/`hc exec`；浏览器 v1 只系统打开。 |
| 15 | **UI 只用 mygo 原生组件** | 第三方 UI 库 / HTML+JS / 自研组件 | mygo 已有 Markdown、编辑器、DiffView、Tree、Table、终端、WebView；自己写只会更差、更慢、更难维护。Browser 也用 `ui.WebView`，且隔离在独立面板。 |

---

## 7. 接口契约

### 7.1 用到的 hc 方法

| 目的 | 方法 |
|---|---|
| 列表/单条 | `terminal.list`, `terminal.get` |
| 输出 | `terminal.read` |
| 启动 | `terminal.run` |
| 对话 | `terminal.send`, `terminal.keys`, `terminal.interrupt` |
| 等待 | `terminal.wait` |
| 结束 | `terminal.kill`, `terminal.rm` |
| 关联 | `terminal.label` |
| 机器 | `machine.list` |
| 事件 | `events.subscribe` |
| 持久化 | `doc.get`, `doc.set` |
| 预检 | `rpc.discover`（可选，检查 protocol generation） |

### 7.2 事件 reducer

`events.subscribe` 的通知：

```json
{"jsonrpc":"2.0","method":"event","params":{"seq":42,"type":"status","terminal":"t7","data":{...}}}
{"jsonrpc":"2.0","method":"heartbeat","params":{"seq":42}}
{"jsonrpc":"2.0","method":"missed","params":{"seq":57,"terminals":[...]}}
```

- `created` / `restarted`：整条 `Terminal` 替换。
- `finished` / `lost` / `removed`：标记结束/丢失/移除。
- `status`：替换 `status`、`records`、`reported`。
- `turn`：更新 `turn`，用作通知去重键。
- `title` / `labels` / `size` / `foreground` / `keep`：按文档直接覆盖。
- `missed`：丢弃旧 `seq`，用通知里的 terminals 重建；**重连后的第一份快照不触发通知**，避免风暴。
- `heartbeat`：15s 一次，用于判定连接还活着。

reducer 是纯函数：`(State, Event) -> State`，单测不依赖 UI。

### 7.3 编排器契约（系统提示）

```text
You are jijm's supervisor. You control long-lived agent terminals through hc.
Use only hc. Never use tmux, nohup, shell '&', or sleep.

Start a worker:
  hc run --bg --no-parent --name <name> --cwd <cwd> [--on <host>] \
    --label jijm.run=<run-id> --label jijm.kind=<claude|codex|pi> \
    jijm-<kind> "<task>"

Rules:
- Prefer templates jijm-claude / jijm-codex / jijm-pi. They deliver the task as
  the first message; a direct launch does not. If a template is missing, check
  `hc templates`; ask the user to install it, or launch directly and `hc wait`
  for readiness before `hc send`.
- Record the returned address. Use it for send/read/wait/keys/interrupt.
- hc wait returning reason=timeout is a check-in, not a failure. Wait again.
- Never infer success from an expected outcome. Read the actual screen/result.
- If status=blocked or error, read the screen and report to the user. Never
  approve a permission or answer a question for them.
- Do not let workers start more workers unless the task explicitly allows it.
- End every turn with: what finished, what is still running (addresses),
  what needs a person.
```

有活动项目时，末尾追加 `ProjectPrompt(p)`（4.6）：项目名、machine、cwd，并要求每个 worker `--cwd <path>`、远端 `--on <machine>`、带 `--label jijm.project=<id>`，不离开 cwd。

每个 chat 的 sidecar 再追加 `ChatPrompt(c)`（4.7）：chat id，要求每个 worker 带 `--label jijm.chat=<id>`，后续追问只使用本 chat 的 run。

### 7.4 Run 元数据

- run-id：16 位小写 hex（`[a-z0-9]{16}`），短且够用。
- 项目 / chat ID：8 位小写 hex；只做关联，不是秘密。
- label：`jijm.run=<run-id>`, `jijm.kind`, `jijm.project=<project-id>`（有活动项目时）, `jijm.chat=<chat-id>`（有活动 chat 时）, `jijm.parent`（可选）。
- doc：`doc.set("jijm.r.<run-id>", {goal, plan, created_at, cwd, host}, version)`；doc 名上限 32 字符，`jijm.r.` + 16 位 = 23。
- doc：`jijm.projects` 存项目列表 `{projects: [...]}`，带 version CAS；这是项目的唯一副本（4.6）。
- doc：`jijm.chats` 存 chat 元数据 `{chats: [{id, title, session_id, project_id, created}]}`，带 version CAS；不存消息（4.7）。
- 运行态（状态、turn、输出）永远不写 doc；从 hc 实时读。
- 删除 run：先 `kill`/`rm` 终端，run 从 UI 消失。hc 没有 doc.list，v1 不保证能枚举残留 doc；需要历史时再加 `jijm.runs` 索引（不在 v1）。

---

## 8. 数据模型

### 8.1 Terminal（只列用到的字段）

```go
type Terminal struct {
    Address    string            // t7 / box/t7
    Name       *string
    State      string            // live / finished
    Status     *Status           // OSC 7501
    Turn       uint64
    Title      string
    Labels     map[string]string
    Parent     *string
    Cwd        string
    Foreground *Foreground
    CreatedMS  uint64
    FinishedMS *uint64
    ExitCode   *int32
    Reason     *string
    Reported   bool
}

type Status struct {
    State    string  // idle / working / done / blocked / error
    Kind     string  // permission / question / auth（仅 blocked）
    Progress *uint8
    App      string
    Title    string
    Msg      string
}
```

### 8.2 Run（GUI 视图）

```go
type Run struct {
    ID       string // 16 hex；label jijm.run
    Terminal string // address；可能为空（终端已删）
    Kind     string
    Goal     string
    Project  string // 8 hex；label jijm.project，无项目时为空
    ChatID   string // 8 hex；label jijm.chat，无 chat 标签时为空
    Host     string // "" = 本机
}
```

### 8.3 本地 settings（唯一的 GUI 持久化）

```json
{
  "session_id": "uuid",
  "selected_run": "16-hex",
  "selected_project": "8-hex",
  "active_chat": "8-hex",
  "window": {"w": 1200, "h": 800}
}
```

用原子写文件（临时文件 + rename）。不做数据库。`active_chat` 是最近活动的 chat。每个 chat 的 `session_id` / `project_id` 存在 `jijm.chats`（4.7）；settings 里的 `session_id` / `selected_project` 用于旧文件和 chat 文档到达前的回退。

### 8.4 ChatItem（由 Claude SDK 事件映射）

Chat 只渲染 Claude SDK 的流式事件 + hc 的 run 状态，自己不产生业务事件。

```go
type ChatItem interface{ itemID() string }

type UserMessage      struct{ ID, Text string }
type AssistantMessage struct{ ID, Text string; Streaming bool }
type ToolActivity     struct{ ID, Name, Command, Summary string; OK bool }
type RunCard          struct{ ID, RunID, Address string; State string; Turn uint64 }
type ApprovalCard     struct{ ID, Kind string; Detail string }
type SystemNotice     struct{ ID, Text string }
```

- sidecar 原样转发 SDK 的 assistant / user / result / tool_use / tool_result 消息。
- run 卡片由 hc 事件驱动更新，不依赖 SDK 事件。
- **历史归属**：聊天历史不另存。每个 chat 用自己的 session id 在重启后 resume；GUI 不重建历史气泡，不伪造。

---

## 9. 长任务模型

### 9.1 worker 状态机

```
            ┌──────────── blocked ────────────┐
            │  (permission/question/auth)     │
            ▼                                 │
 idle ──▶ working ──▶ done ──▶ idle           │
   ▲          │                                │
   │          ├──▶ error ──▶ (read/decide) ────┘
   │          │
   └──────────┴──▶ finished / lost（进程结束或丢失）
```

- `working`：正在干活。
- `idle`：可接收下一条输入。
- `done`：这一轮结束，通常等人/编排器决定下一步。
- `blocked`：等人。`kind` 告诉你等的是什么。
- `error`：读原因，再决定 send 还是 kill。
- `reported=false`：该程序从不上报 7501；UI 显示 unknown，**不要猜**。

### 9.2 编排循环

```text
plan
  └─ for each planned worker:
       hc run --bg ... (template)
  └─ loop:
       hc wait <addr> (timeout 180s)
       timeout -> hc ls / hc read 其它 worker，继续
       status -> read -> decide
       blocked/error -> 通知人，等待人的指令
       done/idle -> 读结果 -> 追问或收尾
  └─ summarize + list live addresses
```

- 一个 turn 内完成；不把调度器写进 GUI。
- 如果 Claude SDK 对单 turn 有墙钟上限：turn 结束时保留 session + live addresses，GUI 提供“继续”按钮，发起同 session 的新 turn；不要为此加调度器。
- 人在 turn 中插话：v1 排队为下一个 turn；以后用 SDK 的流式输入做立即插入。
- 编排器主动“醒来”不靠定时器：它用 `hc wait` 阻塞等待；真正需要定时的事，交给 worker 自己或人的操作。

### 9.3 通知规则

- 触发：进入 `blocked` / `error` / `done`，且 `(address, turn)` 没通知过。
- 形式：mygo 原生通知 + 列表徽标；点击聚焦到该 run。
- 不触发：`working`、`idle`、`heartbeat`、重连后的第一份快照。
- 去重表只放内存；GUI 重启后按当前状态重建（已完成的不再弹）。

### 9.4 超时与退避

- `hc wait` 默认 180s check-in；编排器继续 wait。
- `hc send --wait` 的 timeout 覆盖投递后的 turn 观察，不是投递本身。
- GUI 重连：0.5s → 1s → 2s → 5s → 10s，上限 30s；成功后退避重置。
- 远端 machine：由 hc 自己重连；GUI 只展示 `machine.list` 的状态，不主动重连。

---

## 10. UI（mygo）

### 10.0 图标优先（UI 语言）

界面上不写句子：状态、操作、分区都用**布局 + 图标**表达。

- **文字只保留数据**：run 名称、终端地址、host、cwd、turn 数字、worker 的输出、表单里要输入的标识符。没有说明句、没有副标题、没有 “M0 只读” 之类的标签。
- **状态用图标 + 颜色**：`working` 是旋转的 loader；`blocked` 按 kind 用锁 / 问号 / 钥匙；`done` 用对勾；`error` 用警告三角；`unknown` 用中性圆点。颜色只表达语义。
- **操作一律图标按钮**：读取、中断、Enter、Esc、↑、↓、新建、发送、复制 attach 命令。按钮用 `Label` 给辅助技术，用 `Tooltip` 给指针；界面上不出现按钮文字。
- **分区靠布局**：间距、分隔线、图标本身区分 Runs / Machines / 连接；不用 “RUNS / MACHINES” 标题。
- **空状态只放一个淡色图标**，不写 “暂无数据” 一类的话。
- **只有暂时性反馈（toast）和无法省略的错误**有文字；成功不弹提示，界面自己更新。
- 图标是程序内嵌的 SVG（`ui.MustParseSVG` + `ui.Icon`），不引第三方 UI 库；动态图标用 `Loop` / `Rotate`（如 spinner）。

### 10.1 布局（Chat）

下图里的文字是信息项；实际界面用图标表示，文字只留数据。

```
┌──────────────┬──────────────────────────────────────────────┬──────────────┐
│ jijm         │ [fix-auth] [review] [+]                      │ Panel (v2)   │
│ ▣ app  local │  Chat                          Claude Code   │              │
│              │                                              │              │
│ ● fix-auth   │  You: 修复登录，跑测试，然后开个 PR            │ Browser      │
│   t7 working │                                              │ Git          │
│ ● review     │  jijm: 好，我先起两个 worker。                 │ Files        │
│   box/t8     │  ┌─ run: fix-auth ─────────────────────────┐  │              │
│   blocked    │  │ box/t7 · claude · working · turn 2      │  │ (跟随当前    │
│ ○ docs       │  │ [查看输出] [发消息] [中断]               │  │  Run 的      │
│   t9 done    │  └─────────────────────────────────────────┘  │  host/cwd)   │
│              │  ┌─ run: review ───────────────────────────┐  │              │
│ Machines     │  │ box/t8 · codex · BLOCKED · 需要授权      │  │              │
│ local ●      │  │ [查看屏幕] [允许] [拒绝]                 │  │              │
│ box ●        │  └─────────────────────────────────────────┘  │              │
│ gpu ○        │                                              │              │
│              │  [ 输入消息…                              ]  │              │
│              │  [发送]  [中断当前 turn]  [+ 新 worker]       │              │
└──────────────┴──────────────────────────────────────────────┴──────────────┘
```

- **Chat 是主视图**：顶部是 chat tab 行（会话标题 + 关闭图标，右侧新建图标）；切 tab 只换视图，后台 chat 的 sidecar 继续运行。编排器的文本、工具活动、run 卡片按时间顺序流动。人发的消息显示为右侧气泡；一条消息只对应一个动作，worker 的状态更新只改它自己的卡片。
- 空对话时，第一条消息直接启动一个 `claude` worker：有 `jijm-claude` 模板就用模板（任务作为首条消息）；没有模板就直启 agent，等它上报就绪后再 `terminal.send`（ADR 12 的兜底）。
- run 卡片是内联的；展开后是该终端的 `terminal.read` 快照和操作按钮。
- **一个 run 只有一张卡片**：在 created / blocked / done / error 时更新，不把每条 hc 事件都变成一条聊天消息；否则 Chat 会被状态刷屏。
- Sidebar 只做导航和状态；没有独立的“仪表盘”页面。
- Sidebar 顶部是**项目行**：文件夹图标 + 活动 chat 的项目名 + host；没有选中项目时只显示图标。点开项目弹窗：已加载列表（选中 / 删除图标）、新建表单（名称、machine 下拉、路径）。action 全是图标 + tooltip，名称和路径是数据。
- 状态颜色只表达语义（working/blocked/done/error/unknown），不玩花活。
- Machines 在 Sidebar 底部：只读列表 + 模板预检 + “在终端里添加机器”的提示。
- 右侧 Panel 默认收起；打开时绑定当前项目（优先）或选中的 Run（host + cwd）。

### 10.2 刷新策略

- 主路径：events。状态/标题/labels 事件直接更新。
- 选中的 run/终端的屏幕：在 `turn` / `status` 变化时读一次；`working` 时 1s 轮询；其它状态只在选中/手动刷新时读。
- `terminal.read` 是文本；不解析 ANSI 也算最小可用。若需要颜色，v2 接 attach 流。
- 兜底：30s `terminal.list` 对账，防止事件漏掉。

### 10.3 mygo 线程规则

- 所有 hc 调用、sidecar 读取在后台 goroutine；通过 `Window.Update` 提交结果。
- 不跨 build 保存 `ui.Element`；列表用稳定 `Key` / `ItemKey`。
- 后台只持有普通数据和 `c.Services()`，不持有 `*ui.Context`。
- 视图只做绘制；副作用放在 `OnClick` / `OnSubmit` / 显式 job。
- 用 `ui.NewTester` 测视图；用纯 reducer 测事件；`go tool mygo vet .` + `CGO_ENABLED=0 go test ./...`。

### 10.4 真实 TUI（v2）

mygo 已有 `plugins/terminal`（Ghostty VT，自绘，不嵌 WebView）。v2 可以：

- 用 framed mode 跑 `terminal.attach`（channel + DATA/CREDIT/RESIZE/FOCUS）；
- 把字节流喂给 terminal view；
- 键盘/鼠标/剪贴板转发到 attach 流；
- 这样 GUI 里就是完整的 TUI。

v1 不做：先用文本快照 + `hc attach` 命令。这样架构不变，只是多一个视图。

### 10.5 未来面板：Browser / Git / Files

Git 只读面板已在 M3 实现（status / diff --stat / log，全部经 machine.exec）；Browser 与 Files 仍为后续。

这三个面板都是**当前 Run 的上下文视图**，不是新的数据源。共同规则：

1. 作用对象是当前项目（优先）或当前 Run 的 `host` + `cwd`，不是 GUI 所在机器。
2. 读写都走 hc：Git 用 `hc exec --on <host> --cwd <cwd> git ...`；文件用 `hc file read/write/edit` 或 `hc exec ls`。
3. 不在 GUI 里引入 Git 库、文件同步、WebView 内核；面板只是把 hc 的文本/字节投影到 mygo 原生组件上（见 10.6）。
4. 面板失败不影响 Chat 和 worker；面板是可选视图。

**Browser**

- v1 最小：Chat 里的链接/端口用系统浏览器打开（`ui.Context.OpenURL` / `ui.Link`），零新代码。
- 内嵌时直接用 **mygo 自带 WebView**：`win.NewWebView(mygo.WebViewOptions{URL: ...})` 创建，`ui.WebView(c, v)` 放进右侧 Panel。它用系统已有内核（WKWebView / WebKitGTK / WebView2），不是第三方依赖，也不需要引入前端构建链。
- 不把整个应用变成 WebView：只有 Browser 面板是网页，Chat / Git / Files / 终端仍是 `ui` 原生组件；WebView 只占 Panel 的矩形，菜单、弹窗、Toast 仍由 mygo 绘制在它之上。
- 如果目标是“让 agent 打开网站”，那是 worker 的能力（它自己的 browser 工具），不是 GUI 的面板；两者不要混。

**Git**

- 只读优先：`status`、`diff`、`log`、`branch`，用 `hc exec` 在远端执行。
- 渲染：diff 用 mygo `ui/editor.DiffView`（原生 split/unified diff，不是自己拼文本）；status/log 用 `ui.Table` / `ui.Text`。
- 写操作（commit/push/rebase）先跳到 worker 或 `hc attach`，不在 GUI 里做交互式 Git。
- 不做 Git 缓存/索引；每次打开面板现查，数据量小。

**Files**

- 目录列表：`hc exec --on <host> --cwd <cwd> find ... -print0`，用 mygo `ui.Tree`（或 `ui.List`）渲染。
- 文本文件：`hc file read` 打开，用 mygo `ui/editor.View`（按扩展名做语法高亮）显示/编辑；保存走 `hc file write`/`edit`，必须显式点击。
- Markdown：预览直接用 `ui/markdown.View`；不要另找 Markdown 库。
- 二进制/大文件：不在 GUI 里预览；给“在终端打开”的入口。
- 不做远端文件同步/监听；需要实时看文件变化时用 `hc exec watch`/worker。

### 10.6 原生组件映射（mygo first）

规则：**先查 mygo，再写代码。** 下表是当前已确认存在的组件；实现时如果 mygo 新增了更合适的组件，替换掉手写版本。

| 界面 / 功能 | mygo 组件 | 备注 |
|---|---|---|
| Chat 消息（含流式输出） | `ui/markdown.View` | 直接渲染 SDK 文本；代码块、表格、链接、图片都由它处理 |
| 聊天输入 | `ui.TextArea` + `ui.Button` | Enter 提交、Shift+Enter 换行；不引富文本编辑器 |
| run 卡片 | `ui.Collapsible` + `ui.Badge` + `ui.Spinner` / `ui.Progress` | 一个 run 一张卡片；状态只改徽标，不重建列表 |
| Run 列表 / 文件树 | `ui.List` / `ui.Tree` | 稳定 `Key` / `ItemKey`，不跨 build 存 Element |
| 表格（Git status/log、机器列表） | `ui.Table` + `ui.ListState` | 文本来自 `hc exec` |
| 终端快照 | `ui.Text` / `ui.Scroll` | v1 只读文本 |
| 真实 TUI | `plugins/terminal`（Ghostty VT） | v2 接 `terminal.attach`；不自己写 VT 解析 |
| Git diff | `ui/editor.DiffView` + `editor.DiffState` | 原生 split/unified diff、行选择、hunk |
| 文本文件查看 / 编辑 | `ui/editor.View` + `editor.State` | 语法高亮、选区、编辑；保存仍走 hc |
| Markdown 预览（文件面板） | `ui/markdown.View` | 与 Chat 同一套 |
| 布局 | `ui.Split` / `ui.Tabs` / `ui.Scroll` | Chat 主区 + Sidebar + 右侧 Panel |
| 确认 / 选择 | `ui.Modal` / `ui.Popover` / `ui.Combobox` | 例如“允许 / 拒绝”、选择模板 |
| 通知 | `ui.Context.AddToast` + 原生通知 | 去重规则见 9.3 |
| 打开链接 / 浏览器 | `ui.Context.OpenURL`（v1）；`mygo.Window.NewWebView` + `ui.WebView`（内嵌） | 用 mygo 自带 WebView，不是第三方组件；见上文 Browser |

约束：

- 不引第三方 Go UI 库、不引前端框架、不写 HTML/JS 界面。
- 不自己实现已有组件（Markdown、diff、编辑器、终端、列表虚拟化）。
- 只有 Browser 可以例外；例外必须隔离在一个面板里，失败不影响其他面板。

---

## 11. 远程与 Tailscale

- 远端只需要：SSH 可达、`hc`、三个 agent、`jijm-*.md` 模板。
- 加机器（用户操作，不在 GUI）：

```sh
hc machine add <tailnet-host-or-ssh-alias> --name box
hc machine ls
```

- 之后本机 core 把远端终端汇总为 `box/t7`；GUI 无需感知 SSH。
- Tailscale 只提供网络；GUI 不管理、不依赖 Tailscale API、不监听端口。
- 远端 `cwd` 用绝对路径或 `~`；远端模板在该机器的 config 目录。
- 模板安装（可选，需用户点击）：GUI 用 `file.write --on box ~/.config/herdr-core/templates/jijm-claude.md` 写入内置模板；绝不静默改远端配置。

### 11.1 远程能力矩阵

核心原则：**本机 core 是唯一入口，远端能力都通过 `on` / `box/t7` 复用同一套 hc API。** 面板永远绑定当前 Run 的 `host` + `cwd`。

```
Git / Files 面板 ──hc connect──▶ 本机 core ──SSH/Tailscale──▶ 远端 core ──exec/file──▶ 远端仓库/文件
终端面板       ──hc connect──▶ 本机 core ──relay──────────▶ 远端 core ──attach──────▶ 远端 TUI
Browser(本地)  ──mygo WebView / 系统浏览器────────────────────────────────────────▶ 本地网络
Browser(远端)  ──Tailscale Serve / ssh -L─────────────────────────────────────────▶ 远端 dev server
远程投屏       ──VNC / OS 屏幕共享 / CDP（独立传输，不经 hc）──────────────────────▶ 远端桌面
```

| 能力 | v1/v2 | 机制 | 限制 |
|---|---|---|---|
| 远程终端 send / read / keys / interrupt / wait | v1 | `terminal.*` + `box/t7` | 依赖本机 core 与远端 core 的连接 |
| 内嵌真实远程 TUI | v2 | `terminal.attach` framed stream；本机 core relay | 需要 framed mode；有延迟/带宽成本 |
| Git diff / status / log / branch | v1 面板 | `hc exec --on box --cwd <cwd> git --no-pager ...` | 输出可能很大，先 `--stat` 或分页 |
| 文件浏览（列目录） | v1 面板 | `hc exec --on box --cwd <cwd> find ... -print0` | 不要依赖 `ls` 的平台差异；解析失败显示原文 |
| 文本文件显示 | v1 面板 | `hc file read --on box <path>` | 文本、单次 ≤8 MB |
| 文本文件编辑 | v1 面板 | `hc file write/edit --on box <path>` | 必须显式保存；不自动同步 |
| 图片 / 二进制预览 | 可选 | `hc exec --on box base64`（限大小）或远端 HTTP | 不作为 v1 |
| Browser（外部网站） | v1 | 系统浏览器打开；内嵌用 mygo `ui.WebView` | 与远端无关；不引第三方内核 |
| Browser（远端 dev server） | 需额外通路 | Tailscale Serve / `ssh -L` 转发，或远端 headless + CDP | hc 不做端口转发；GUI 不管 Tailscale |
| 远程投屏 / 远程桌面 | M6 | VNC / OS 屏幕共享 / CDP | 独立认证与加密，不塞进 hc |
| 远程文件实时监听 | 可选 | 轮询 `hc exec` / worker | hc 没有 file watch API |

**Browser 的边界**：Browser 面板永远是**本地**的：内核是本机系统 WebView（mygo `ui.WebView`），不是远端浏览器。它能打开什么，取决于本机网络能到达什么；远端 dev server 要么由 Tailscale Serve / SSH 转发暴露，要么用远端 headless browser 做截图流。GUI 不接管端口转发，也不把 hc 当浏览器协议。

**远程终端的边界**：`terminal.attach` 的地址就是 `box/t7`；本机 core 负责 relay，GUI 不写第二套 SSH/PTY。远端终端和本机终端在同一个 `terminal.list` / `events.subscribe` 里，接 attach 只是多一条 framed 流。

---

## 12. 安全边界

- **hc API 等于该账户的 shell 权限**（官方文档明确）。不要暴露 socket，不要把 `hc connect` 转发到不可信网络。
- GUI 只连本机 core；远端走 hc 的 SSH machine 层。Tailscale 不替代 SSH 认证。
- 编排器是最高权限组件：
  - Claude：SDK 的 `permissionMode: "dontAsk"` + `allowedTools: ["Bash(hc:*)"]`，只能跑 hc 命令；需要 GUI 审批时用 `canUseTool` 回调。
  - 后续 `jijm mcp` 可把能力面收窄到固定工具集。
- worker 的权限由 worker 自己决定（claude/codex/pi 的配置）。GUI **不自动审批**任何 `blocked`；只展示、只转发人的明确操作。
- `force` 发送、`kill`、`rm`、`workspace/machine` 变更都必须是显式用户动作。
- hc 的 state 可能含密钥/输出；按私有目录对待。

---

## 13. 失败模式

| 现象 | 检测 | 处理 |
|---|---|---|
| hc core 没跑 | `hc connect` 失败 | 显示“本机 hc 未运行”，提示 `hc server start`；不自动启动（避免抢用户会话） |
| core 重启 | 连接 EOF / `seq` 跳变 | 重连 + 重新订阅 + 新快照；抑制通知 |
| 远端断开 | `machine.list` 状态 / `missed` | 显示 machine 离线；恢复后重放 `created/removed` |
| 终端丢失 | `lost` 事件 | 标 lost；`keep` 的等 `restarted`；不重跑任务 |
| 首条任务没发出去 | `first_message.sent=false` | 读屏；可能是 trust dialog；人处理后手动 send |
| 模板缺失 | `hc run` 报 not found / `hc templates` 没有 | 提示安装；或直启 + `hc wait` + `hc send` |
| 编排器崩溃 | sidecar 进程退出 / turn 错误 | 保留 session id，重启后 resume；先 `hc ls` 对账 |
| GUI 崩溃 | 进程消失 | worker 不受影响；重启快照 + resume |
| worker blocked | status `blocked` | 通知；人读屏；用 `keys` 或明确回复 |
| 事件漏了 | 30s 对账 / `missed` | `terminal.list` 全量覆盖 |

---

## 14. 里程碑与验收

### M0 — Chat 壳 + 只读观察

- `hc connect` 客户端（RPC + events），`terminal.list` / `events.subscribe`。
- mygo Chat 壳：Sidebar Runs 列表 + 空对话区；状态以卡片形式呈现。
- 验收：打开 GUI 看到本机 + 远端终端；worker 状态变化 2s 内反映；GUI 重启后列表一致。

### M1 — 手动控制

- `terminal.read` / `send` / `keys` / `interrupt`；从 Chat 里用模板启动一个 worker；label 正确。
- 验收：启动 `claude`/`codex`/`pi` 任一 worker，发任务，观察 `working → done`；`blocked` 显示且不自动处理。

### M2 — Claude 编排器（官方 SDK sidecar）

- Claude sidecar；一个长 turn 启动 2 个 worker、等待、读取、汇总；通知；resume。
- 验收：turn 中杀掉 GUI，worker 继续；重启后 resume 并能看到同一批终端。

### M3 — 远程 Machine + 远程面板数据通路

- `machine.list`；远端模板预检/安装；Git / Files 面板用 `--on` 指向远端。
- 验收：在 `box` 上跑一个 worker；`hc exec --on box git diff` 和 `hc file read --on box` 在面板里正确显示；远程断网恢复后状态对账正确。

### M4（可选，不是 v1 必须）

- `terminal.attach` + mygo terminal 插件，内嵌真实 TUI；远端终端同样走本机 core 的 relay。
- `jijm mcp`：把 hc 收窄成固定工具集。
- 编排器“自动醒来”的监督器（事件 → 注入新 turn），必须带去重和显式开关。

### M5（可选，后续面板）

- 右侧 Panel 框架：绑定当前 Run 的 `host` + `cwd`。
- Git 只读（`hc exec git status/diff/log`，渲染用 mygo `editor.DiffView` / `ui.Table`）；Files 文本浏览（`hc file read`，渲染用 `ui/editor.View` + `ui.Tree`）；Browser 先系统打开，再评估独立原生 webview。
- 验收：面板只读不落库；断开远端时面板失败但 Chat/worker 不受影响。

### M6（可选，独立传输）

- 远程投屏 / 远程桌面：不经过 hc；用 VNC / OS 屏幕共享 / CDP 等独立传输，GUI 只做查看器。
- 前提：该传输自己解决认证和加密（Tailscale 只提供网络）；不在 hc 的 terminal 模型里硬塞桌面流。

---

## 15. 每个新功能的自检示例

| 需求 | 极简答案 | 不做什么 |
|---|---|---|
| 聊天式 UI | Chat 主视图 + 内联 run 卡片；chat tab 只切换会话 | 不做仪表盘、不做多页面路由 |
| 浏览器 | v1 系统打开 URL；内嵌另评估 | 不为浏览器把整个应用变成 WebView |
| Git | `hc exec --on ... git ...`，只读优先；diff 用 `editor.DiffView` | 不引 Git 库、不在 GUI 做交互式 rebase |
| 文件浏览 | `hc file read` + `hc exec find`；用 `ui.Tree` + `ui/editor.View` | 不做文件同步、本地缓存、远端监听 |
| Chat 渲染 | `ui/markdown.View` 直接渲染 | 不自己写 Markdown 解析器 |
| UI 组件 | 先查 mygo（Markdown/编辑器/DiffView/Tree/Table/terminal/WebView） | 不引第三方 UI 库、不写 HTML/JS、不自研已有组件 |
| 任务队列 | hc labels + docs；编排器自己维护顺序 | 不建 DB、不写调度器 |
| 定时/重试 | 编排器在 turn 里 `hc wait`；worker 自己重试 | 不引入 cron |
| 日志面板 | `terminal.read` / `hc read` | 不建日志库 |
| 远程支持 | `hc machine add`；面板加 `--on` | 不写 SSH/隧道 |
| 远程终端 | `terminal.attach`；本机 core relay 到远端 | 不自己写远程 PTY/SSH |
| 远程投屏 | 独立 VNC / CDP / OS 屏幕共享 | 不把 hc 当桌面协议 |
| 新 agent | 加一个模板 + 验证 OSC 7501 | 不改编排器 |
| 通知 | mygo `NewNotification` | 不做推送服务 |
| 真实终端 | v2 接 `terminal.attach`（本机/远端同一接口） | 不在 v1 重造终端 |
| 多编排器并行 | v1 不支持（只有 Claude） | 不做多引擎会话路由 |

---

## 16. 一句话总结

**Chat 是入口；hc 负责“活得久、看得见、够得着”；mygo 负责“看得懂、点得到”；Claude 负责“决定下一步”。三者之间只有一条契约：hc 的 terminal + events + labels/docs。**
