# jijm 架构

> 一句话：**jijm 是一个 Chat 形式的 mygo 原生 GUI；你像聊天一样给编排器下任务，编排器 v1 只有 Claude Code（官方 Agent SDK），通过 `hc`（herdr-core）的 JSON-RPC 管理本机和 Tailscale 远端上长期存活的 `claude` / `codex` / `pi` TUI 终端。**

产品形态是 **Chat 优先**：对话是主线程，worker 的启动、状态变化、结果和审批请求作为卡片嵌在对话里；Run 列表只是侧边栏。右侧检查器里的 Git / Terminal / Files / Browser 是**跟随当前项目或 Run 的辅助面板**（Shell 是例外：按项目/聊天作用域各自保活，见 4.8），不是另一个应用。

本文只描述架构，不描述实现细节。所有决策都按同一个标准检查：

> **这是当前最极简、且当下最好的选择吗？**

---

## 0. 极简公理

每加一个功能，先回答这 5 个问题。答不上来就不要加。

1. **hc 已经能做的，不重写。** 终端生命周期、状态、事件、远程机器、文件读写、模板、持久化，hc 都有。
2. **编排器用 hc CLI 能做的，不加 GUI 代码。** 编排逻辑是 agent 的事，不是 UI 的事。
3. **必须活过 GUI 退出的状态，放 hc，不放 GUI。** 用 terminal、label、doc，不用本地数据库。
4. **需要真实 TUI 交互的，接 `hc attach` 的 framed 流，用 mygo 的终端组件渲染。** 不重造终端。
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
- 不做完整自研终端模拟器：直接复用 mygo 的 `plugins/terminal`（Ghostty VT，自绘），数据来自 `terminal.attach` framed 流。
- 面板只做 hc 的投影（见 10.5）：Git 只读，写操作交给 worker；Files 支持有界文本编辑与搜索；Browser 用 mygo 自带 WebView，不引第三方 WebView 内核、不引本地文件/Git 库。
- 不做任务队列、cron、调度器：长任务由编排器的一个长 turn + hc 的持久终端完成。
- 不做 Web 端；移动端只做 iOS 伴生应用（11.2），且只做投影，不复制业务状态。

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
│  └─ Inspector Git / Terminal / Files / Browser，跟随当前项目或 Run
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
  - **右侧检查器（可收起）**：Git / Terminal / Files / Browser / Skills 与 MCP / 记忆 六个图标页；左边界可拖宽至窗口宽度的 60%，窄窗口优先保护聊天宽度，宽版断点为实际面板宽 480；Git 优先绑定当前项目，Files 优先绑定选中的 Run（各自回退到另一方），Terminal 支持当前聊天/项目的 worker，Browser 独立。个人 Shell 位于 composer 下方抽屉（4.8）。
- Chat 里的一个 run 卡片就是该 worker 的入口：展开看最近输出，刷新屏幕、发消息、中断、结束、移除、打开终端、按 Enter/Esc（10.9）。
- 只做三件事：**展示** hc 状态、**转发**人的操作、**承载**编排器对话。
- 不缓存运行态为业务状态；内存里的 `map[address]Terminal` 只是 hc 快照的投影，随时可丢。
- 所有 I/O 在 goroutine；结果通过 `Window.Update` 回到 UI 线程。
- 不在 goroutine 里持有 `ui.Element` / `ui.Handle`；只用普通数据和 `Services`。
- 列表项用 `ItemKey(address)`，保证重绘不丢选中/滚动。
- 消息列表用稳定 ID（turn/序号），流式输出只更新最后一条，不重建整个列表。
- 聊天行的 key 与折叠组状态每帧只遍历一次（`chatRowsAndKeys`），List 的 key 查询不再从行首重算（10.8）。

### 4.2 HerdrClient（`internal/hc`）

- 传输：`exec.Command(hcPath, "connect")`，stdio 上跑 JSON-RPC 2.0，一行一条消息。
  - 不直接连 Unix socket / named pipe：`hc connect` 已经把平台差异、session、远端代理都处理了。
  - 不自己实现 SSH：远端由本机 core 的 `machine` 层负责。
- **两条连接**：
  - `rpc`：普通请求/响应。
  - `events`：`events.subscribe` 返回快照后，这条连接只收通知。
- RPC 与 events 两条连接只用 plain 模式；`terminal.attach` 另开一条 framed 连接（DATA / CREDIT / RESIZE / CLOSE），普通请求不受影响。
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
  - Go → sidecar：`start`（resume、cwd、system prompt、权限模式、显式 Skills/MCP 配置、`auto_title`）、`turn`、`interrupt`、`close`；运行时另有 `set_model`、`set_effort`、`set_permission_mode`、`permission_decision`；能力管理另有 `refresh_capabilities`、`mcp_status`、`set_mcp_servers`、`reconnect_mcp`。
  - sidecar → Go：`ready`（含 session_id 时更新 resume 点）、`event`（原样转发 SDK 消息）、`permission_request` / `permission_expired`（`canUseTool` 审批通道）、`permission_mode`（模式确认）、`turn_end`、`title`（best-effort 自动标题，4.7）、`error`、`closed`，以及 `commands` / `models` / `mcp_status` 能力帧。
- 实现：`sidecar/main.mjs` 用了一个跨 turn 的异步输入队列（streaming input），因此 `interrupt()` 可用；`result` 到来时发 `turn_end`，进程 stdout 只放协议帧，SDK 日志走 stderr。
- sidecar 负责：`query()`、权限策略、命令发现与刷新、受管 Skills 指令快照、显式 MCP 配置/状态/重连、session id、错误归一化。
- Go 只负责：进程生命周期、把事件映射成 ChatItem、把用户操作转成 sidecar 命令。

**能力与权限**

- 每个 chat 有可切换的 `permissionMode`，随 `jijm.chats` 的 `mode` 持久化；空或未知值按 `dontAsk`，保持旧行为。只提供五种：`dontAsk`（仅 hc，默认；未预授权直接拒绝、不弹窗）、`default`（询问；需要额外工具时在聊天里请求授权）、`acceptEdits`（自动编辑；文件编辑自动允许，其他敏感操作仍请求授权）、`plan`（计划；只读规划、不执行修改）、`auto`（自动；分类器判断，无法判断时请求授权）。**不提供 `bypassPermissions`**：它会绕过 hc 边界，且需要 SDK 的危险开关。
- bot 角色的 chat 没有权限模式选择，固定以 `auto` 启动；sidecar 的 `canUseTool` 对它预批准非 shell 工具，shell 仍 hc-only、非 hc Bash 仍需人批准、用户 MCP 仍硬拒绝，AskUserQuestion 仍以问题卡片交给人。
- 所有模式都固定 `allowedTools: ["Bash(hc:*)", "Bash(hc *)", "mcp__jijm_browser__open", "mcp__jijm_browser__read", "mcp__jijm_browser__screenshot", "mcp__jijm_browser__click", "mcp__jijm_browser__type", "mcp__jijm_browser__keys", "mcp__jijm_browser__scroll", "mcp__jijm_browser__wait", "mcp__jijm_browser__navigate", "mcp__jijm_browser__eval"]`：`hc` 的 Bash 规则加内置 `jijm_browser` 的 `open`、`read`、`screenshot`、`click`、`type`、`keys`、`scroll`、`wait`、`navigate`、`eval` 工具（在 Browser 标签页打开网页并读取、操作当前页面）。`disallowedTools` 始终按用户配置的 MCP 服务器生成 `mcp__<name>__*`，配置或连接服务器不增加工具权限；用户 MCP 工具在所有模式下都被硬拒绝。权限模式只扩大“可请求/可批准”的范围，从不移动这条边界。
- SDK 的 Bash 分析器会在 `allowedTools` 之前拒绝含 `&&`、`;`、管道或 `$()` 的复合命令（headless 的 `dontAsk` 直接拒绝整条命令，`default` 也会先报 “nested command can't be checked”）。因此 sidecar 注册一个 `PreToolUse` Bash hook：一个保守解析器把命令按顶层 `&&`/`||`/`;`/`|`/换行切段，并递归校验每个 `$()`，只有每段首个词都是 `hc`（或绝对路径 `/…/hc`）时才返回 `allow`，从而在**每个模式**都预批准 hc-only 命令；反引号、重定向、裸 `&`、其它命令一律不返回决定，交回模式的正常审批/拒绝。hook 与 `canUseTool` 共用同一解析器，`dontAsk` 下非 hc 工具在回调里也无卡片地按原 SDK 文案拒绝。
- 绑定到 host 的 chat 在桌面端切换权限模式时，除了持久化到 chat 文档，还会通过 live link 发 `chat.set_permission`；host 的 `SetChatPermission` 走同一条 `setChatPermissionMode` 路径，对正在运行的 sidecar 发 `set_permission_mode`。启动中的 sidecar 在就绪后补发最新值；文档同步仍是链路离线时的回落路径（reconcile 合并到新 `mode` 时同样会补发），不重启 sidecar。
- sidecar 固定 `permissionPrompts: "host"` 并提供 `canUseTool`。会询问的模式把请求发成 `permission_request`（工具、输入、SDK prompt/理由、blocked_path），等 Go 回 `permission_decision` 后才放行或拒绝；`allow` 返回 `updatedInput` + `decisionClassification: "user_temporary"`，`deny` 返回 `user_reject`，**不返回 `updatedPermissions`**，因此批准只对当次调用生效、不写持久规则。abort、close、shutdown 把未决请求按拒绝结算并发 `permission_expired`。`set_permission_mode` 与模型/推理强度/输入串行，成功发 `permission_mode` 确认，失败发 scope 错误；改模式不重启 sidecar。若在 sidecar 启动期间改模式，就绪后补发最新值。
- `review.mjs` 是独立的只读审查 sidecar，仍为 `dontAsk` + `permissionPrompts: "none"` + 无工具；审批通道只属于聊天编排器。
- system prompt 用 `{ type: "preset", preset: "claude_code", append: SUPERVISOR_PROMPT }` 注入编排器契约（见 7.3），不要替换掉 Claude Code 的基础能力。
- 用 `SAFE_MODE` / `settingSources: ['project']`、禁用 Skill shell execution / 云插件同步及 `strictMcpConfig: true` 避免自动加载用户配置；项目级 `.claude/settings.json` 的插件、hooks 与 CLAUDE.md 会生效（项目可据此给编排器添加插件），worker 不受影响。受管插件仍由 jijm 根据启用的 Skills 指令快照生成。
- 认证：`settingSources: ['project']` 意味着 spawn 出来的 `claude` 不会读 `~/.claude/settings.json`；代理式认证（`ANTHROPIC_BASE_URL` / `ANTHROPIC_AUTH_TOKEN` / `ANTHROPIC_API_KEY`）恰好写在该文件的 `env` 里。所以 GUI 拉起 sidecar 前把这份 `env` 合并进子进程环境（配置值优先），否则编排器会报 `Not logged in · Please run /login`。只继承环境，不自动加载用户级的 CLAUDE.md / hooks / plugins。
- `resume`：保存 SDK 返回的 session id；重启后 resume。
- 版本：pin SDK 版本；启动时检查 `claude --version`。当前 pin 为 `@anthropic-ai/claude-agent-sdk` 0.3.312（sidecar/package.json）。

**打包与运行时解析**

- 打包由 `mygo.config.ts` 声明：`resources: ["sidecar"]`，整个 `sidecar/` 目录（`main.mjs` + `node_modules`）进入 `.app/Contents/Resources/sidecar/`。构建前先 `npm --prefix sidecar install` 安装 SDK。配置导出一个函数，`command === "build"` 时按 `sidecar/main.mjs` 的 import 找到 SDK 包，检查包目录以及 `package.json`（`exports["."]`、`main`、`index.js`）声明的入口文件是否存在；目录或入口缺失（例如安装中断）就在配置求值阶段抛错，`mygo build` 停止且不产出包，避免发出一个 import 不了 SDK 的 sidecar。产物目录 `build/` 已 gitignore。不捆 Node runtime，运行时用解析到的系统 Node。
- Node 查找顺序：`JIJM_NODE` → 设置里的 `node_path` → `PATH` → 固定目录（`/opt/homebrew/bin`、`/usr/local/bin`、`~/.local/bin`、`~/bin`、`/usr/bin`）→ nvm/fnm 的版本目录（新的优先）。显式路径不存在是错误，不静默回退。
- sidecar 查找顺序：`JIJM_SIDECAR` → 设置里的 `sidecar_path` → 由 `os.Executable()` 推导的 .app 布局（`../Resources/sidecar/main.mjs`、`Resources/sidecar/main.mjs`、`sidecar/main.mjs`）→ 开发树（从 cwd 向上找 `sidecar/main.mjs`）。Finder/launchd 启动没有登录 shell 的 `PATH`，固定目录和开发树就是兜底。
- 找不到时错误列出所有搜索过的位置；设置里的路径可以用文件选择器指定。
- sidecar 是 GUI 的子进程，不是守护进程；GUI 退出就结束。worker 在 hc 里继续跑。
- 不把 SDK 逻辑塞进 Go；Go 侧依赖上述会话/能力管理命令和事件流。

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

新建 worker 表单的 cwd 也用目录选择器：按表单里选中的机器（本机或远端）浏览，确认后写回绝对路径，不走手填（4.6）。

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

- **存储**：hc doc `jijm.projects`，值为 `{projects: [...]}`。读取时机、CAS、三方合并与重试规则见 4.9。
  - GUI 不另存项目列表；本地 settings 只记选中 ID（8.3）。
- **选路径**：路径一律用目录选择器，不手填。选择器按表单选中的机器浏览（本机用 `os.UserHomeDir`，远端用 `machine.exec` 问 `$HOME`），每一级都用 `machine.exec ls -1Ap` 列出；确认时只写回绝对路径。
- **校验**：新建前在项目自己的机器上执行 `machine.exec test -d <path>`（10s 超时），失败保留表单。路径必须绝对：hc 不展开 `~`。校验通过才写 doc。
- **匹配**：run 的 `jijm.project` 等于项目 ID 即属于该项目；否则要求同一台机器，且 run 的 cwd 在项目 path 之下。路径按分隔符边界比较，`/a/b` 不会认领 `/a/bc`。不匹配只显示警告图标，不停止、不通知。路径变更后，cwd 仍在旧路径下的 worker 不再匹配该项目。
- **编辑路径**：项目弹窗每行的文件夹图标或右键打开编辑器。machine 固定（路径只在被校验的机器上有意义），路径是只读输入框 + 目录选择器，按该机器浏览，不手填。保存前在同一台机器上执行 `machine.exec test -d`（10s 超时），空路径、相对路径、项目已不存在或 hc 未连接都拒绝，编辑器保持打开并显示错误；通过后经 `saveProjectsList` 的 baseline/CAS 合并写回，失败不写。已运行的 worker 不动，只提示仍使用旧目录。绑定该项目的 chat，空闲 sidecar 立即以新 cwd resume 重启；正在跑的 turn 不打断，其 sidecar 标记 stale，由 `alignChatProject` 在 turn 结束后替换。
- **改名 / 删除**：项目弹窗每行有铅笔与垃圾桶图标。改名折叠空白、最多 64 字符、空名拒绝，写回 `jijm.projects`（CAS），失败不改侧栏。删除先弹确认，写明仍在运行的关联 worker 数；删除当前项目时若有编排器 turn 在跑则拒绝。删除只移除项目记录，不杀 worker、不删目录。
- **选中约束**：
  - 新建 worker 表单默认 cwd / on 取项目；launch 给 worker 加 `jijm.project=<id>` 标签（4.4）。
  - 活动 chat 的编排器 system prompt = `SupervisorPrompt` + `EnvironmentPrompt(cwd)` + `ProjectPrompt(p)` + 远端项目的 Project instructions / Project memory + `ChatPrompt(c)`（7.3、4.7）：点名项目、machine、cwd，要求每个 worker `--cwd <path>`、远端加 `--on <machine>`、并带 `--label jijm.project=<id>`，不离开 cwd。
  - Git 面板优先绑定项目（项目本身就是目录）；没有项目时才跟随选中 Run（10.5）。
  - 不属于项目的 run 在侧栏和卡片上标警告图标，仍可查看和操作。
- **远端项目指令**：编排器 sidecar 始终在本机，Claude SDK 只从本机 cwd 加载 `CLAUDE.md`/`AGENTS.md` 和 `.claude` 设置，远端项目 path 里的文件不会自动读取。启动 chat sidecar 时，jijm 用一次 `machine.exec`（`On` = 项目 machine，`cwd` = 项目 path，5s 超时）读取固定候选文件：`AGENTS.md`、`CLAUDE.md`、`CLAUDE.local.md`、`.claude/CLAUDE.md`、`.claude/AGENTS.md`、`.claude/rules/*.md`（`LC_ALL=C`，按文件名排序）。脚本只使用固定相对路径，项目路径只作为 cwd 传入，不拼进 shell；每个文件最多 16 KiB，总输出最多 64 KiB，截断处与因预算省略的文件都有标注，每个文件前打印 `===== <file> =====` 头。读到的内容作为 Project instructions 段落追加在 `ProjectPrompt` 与 `ChatPrompt` 之间（7.3）。
  - 读取失败（hc 未连接、transport 错误、超时、非零退出、hc 截断）只写入 prompt 的一条可读提示，sidecar 仍以原 cwd 启动；提示给出手动重读命令 `hc exec --on <machine> --cwd <path> cat AGENTS.md`。没有候选文件时说明在 `<machine>:<path>` 未找到。
  - 只在 sidecar 启动时读取：新 chat、项目变更导致的空闲重启、手动重启都会重新读取；turn 之间不重读，也不监听远端文件。不做 ancestor / nested 目录发现，只读项目 path 下的固定候选。
- **远端项目 memory（只读）**：Claude Code 的项目 memory 在 `<CLAUDE_CONFIG_DIR 或 ~/.claude>/projects/<encoded-cwd>/memory/`；cwd 用物理路径（`pwd -P`，symlink 已解析），编码规则与 transcript 目录相同（4.10）。启动 chat sidecar 时，jijm 在 Project instructions 之后再做两次 `machine.exec`（`On` = 项目 machine，`cwd` = 项目 path，各 5s）：第一次输出 `JIJM_CONFIG=${CLAUDE_CONFIG_DIR:-$HOME/.claude}` 与 `JIJM_PHYSICAL=$(pwd -P)`，Go 按前缀解析；第二次把 memory 目录经 env `JIJM_PROJECT_MEMORY_DIR` 传给 shell（不拼进命令行），目录不存在 exit 3、无法进入 exit 4、其他非零为读取失败。候选文件：`MEMORY.md` 优先，然后按文件名排序（`LC_ALL=C`）的 `*.md`（跳过 `MEMORY.md`）；每个文件最多 16 KiB，总输出最多 64 KiB，每个文件前打印 `===== <file> =====`，截断与因预算省略的文件都有标注。读到的内容作为 Project memory 段落追加在 Project instructions 与 `ChatPrompt` 之间（7.3）。
  - 只读快照，不回写远端：本 chat 的 memory 更新写入本机项目 memory；要改远端项目的 memory，需在远端机器上起一个 worker。只在 sidecar 启动时读取（新 chat、项目变更重启、手动重启），turn 之间不重读，不监听远端文件变化，也不做写回。
  - 失败（hc 未连接、路径解析失败、transport 错误、超时、目录不存在、读取失败）都只写入 prompt 的一条可读提示，sidecar 照常启动；目录不存在时写 `No project memory found on <machine> at <memoryDir>.`，读取失败给出手动命令 `hc exec --on <machine> --cwd <memoryDir> cat MEMORY.md`。
- **切换语义**：
  - 选中目标项目已有的 chat，没有时新建绑定该项目的独立 chat/session（4.7）；不改绑原 chat 的项目或复用原 session。
  - `active_chat`、`selected_project` 与活动 session 的兼容回退写入本地 settings，各 chat 的项目/session 映射保存在 `jijm.chats`。
  - 原 chat 的 sidecar、正在执行的 turn 与待发送队列继续在后台运行；有 turn 在跑或 sidecar 启动中仍可切换。返回原 chat 恢复消息、草稿与滚动位置。
  - 删除当前项目时，若有 turn 在跑或 sidecar 启动中仍拒绝；doc 重新加载后发现选中的项目已不存在，清空选择并忘记。
  - 启动时选中项目尚未从 doc 到达，先以普通 supervisor prompt 启动；项目到达后若编排器空闲，再重启对齐。

### 4.7 Chats

一个 chat 是一条独立的编排会话 / tab；每个 chat 有自己的 sidecar。

```go
type Chat struct {
    ID        string // 8 位小写 hex
    Title     string // 默认 "chat N"；首条消息后取前 24 个字符；首轮成功后可能被自动标题替换一次
    SessionID string // Claude session id，resume 用
    ProjectID string // 可选；活动项目
    Model     string // 可选；模型覆盖
    Effort    string // 可选；推理强度覆盖
    Mode      string // 可选；权限模式，空 = dontAsk
    AutoTitle bool   // 只有自动标题上线后新建的 chat 为 true；旧文档缺省为 false
    Created   int64
}
```

- **存储**：hc doc `jijm.chats`，值为 `{chats: [...]}`；CAS 与三方合并规则见 4.9。消息不写入 doc。
- **本地设置**：`active_chat` 存最近活动的 chat id；`jijm.chats` 到达前先保留，到达后据此选中，找不到则回退到第一个 chat。
- **运行时**：每个 chat 独立持有 sidecar、消息、草稿、working / sending 状态。
  - 懒启动：载入时只启动活动 chat 的 sidecar；其它 chat 在首次被选中时启动。sidecar 就绪前输入的消息排队，就绪后按顺序发送。
  - 切 tab 只切换视图，后台 chat 的 sidecar 和事件流保持存活。
  - 关闭 tab 关闭该 chat 的 sidecar，不触碰 worker；删除当前 chat 后选中相邻的 chat，列表为空时新建一个默认 chat。
  - GUI 退出时关闭所有 sidecar；worker 仍在 hc 里运行。
  - 权限模式：composer 的模型、推理强度、权限模式三个选择 chip 已移除；按 chat 保存的 `model`/`effort`/`mode` 仍在启动时使用，有 live sidecar 时 `set_permission_mode` 仍可热更新（不重启），等匹配的 `permission_mode` 确认才结束 pending；写失败或 scope 错误保留旧状态并提示。sidecar 启动期间的选择在就绪后补发；存储或默认模式产生请求时仍追加下面的内联审批卡片。
  - 审批：`permission_request` 在所属 chat 追加一张 `ChatPermission` 内联卡片（按 request id 去重；工具、输入摘要、SDK prompt/理由、允许一次 / 拒绝）。决定经 `permission_decision` 发给侧车；写失败把卡片恢复为 pending 并追加错误行。sidecar 重启、退出、启动失败或收到 `permission_expired` 时，未决卡片标记「已失效」。非活动 chat 的请求走通知。
- **项目**：新建 chat 继承当前 chat 的项目；切换项目选中或新建目标项目的 chat，保留原 chat 的项目绑定、session 和后台队列。编排器始终在本机，所以本机项目的 sidecar 以项目 path 为 cwd；远端项目的 path 在本机不存在，sidecar 改用 jijm 的 cwd。system prompt 中追加该项目的 `ProjectPrompt`；远端项目还在 sidecar 启动时用 `machine.exec` 读取该项目机器上的指令文件与 Claude Code 项目 memory，依次追加 Project instructions 与 Project memory 段落（4.6），读取失败不阻塞启动。
- **编排器契约**：sidecar 的 system prompt = `SupervisorPrompt` + `EnvironmentPrompt(cwd)` + 活动项目的 `ProjectPrompt` + 远端项目的 Project instructions + 远端项目的 Project memory（4.6；读取失败时是一段可读提示）+ `ChatPrompt(c)`。`EnvironmentPrompt` 给出 sidecar 的真实 cwd，没有项目时也给出 worker 的 `--cwd`；`ChatPrompt` 给出 chat id，要求每个 worker 带 `--label jijm.chat=<id>`，后续追问只使用本 chat 的 run。
- **Run 路由**：run 按 `jijm.chat` 标签归属 chat，每个 chat 只显示自己的 run 卡片；没有标签的 run 只出现在侧栏（`jijm.chats` 到达前，为兼容旧行为，活动 chat 临时纳入无标签 run）。卡片由 hc 事件更新，切 tab 不丢。
- **消息**：只在内存，不写 doc（同 8.4）。编排器及其 transcript 始终在本机，重启后从本机 Claude transcript 回放：目录按该 chat 的 sidecar cwd 编码（本机项目用项目 path，远端项目或无项目用 jijm 的 cwd），只读尾部 8 MiB。回放只对还没有对话行的 chat 生效，run 卡片与失败提示不算行；编码、失败分类与重试见 4.10。
- **管理**：侧栏 chat 列表、Runs 和项目共用顶部过滤框；空白分词，所有词都命中才显示，Esc 清空。chat 双击或右键菜单重命名，名称折叠空白、最多 64 字符，空名拒绝。关闭图标或右键删除先弹确认，确认框写明仍在运行的 worker 数量和「消息、草稿和面板将移除」；删除只关闭该 chat 的 sidecar 并从 `jijm.chats` 移除元数据，worker 继续留在 hc。删除活动 chat 后选相邻 chat；列表为空时新建默认 chat。项目删除同理；删除当前项目时若有编排器 turn 在跑则拒绝。
- **自动标题**：`AutoTitle`（JSON `auto_title`）为 true 的 chat 在首轮成功结束后由 sidecar 生成一次标题，之后固定不变；手动重命名永远优先。旧 chat（字段缺省为 false）永不自动改名，不回填、不迁移。
  - 资格随 `jijm.chats` 保存，并经 workspace `doc.ChatMeta` 与 `chat.upsert` 同步；只在用户主动新建 chat 时写一次 true，旧文档补默认标题的路径保持 false。sidecar 的 `start` 带 `auto_title`，为 false 时完全不恢复、不生成，省掉旧 chat 的一次模型调用。
  - sidecar 行为：resume 时从 `getSessionInfo(sessionId, {dir}).customTitle` 恢复已有标题并发 `source:"existing"`；首轮非 error `result` 后异步调用 SDK 内部 `generateSessionTitle(description, {persist:true})`，description 取本进程首条用户文本、否则取会话的 `firstPrompt`（截断 4000 字符），每进程最多 3 次尝试，空或纯空白标题也算失败。生成不阻塞 turn、不推迟 `turn_end`；失败、超时或 SDK 不带该内部方法时只写 stderr，不发 `error` 帧。内部 API 未写进 `sdk.d.ts`，升级 SDK 必须复查并保持 feature-detect。
  - 帧：`{"type":"title","title":"...","session_id":"...","source":"generated"|"existing"}`（4.3 帧列表）。`result` 之后才异步生成，此时 `turn_end` 可能已触发 sidecar 重启；迟到的 title 帧由 generation guard 丢弃，接受偶尔少生成一次、由后续轮次补。
  - Go 应用规则（`internal/app/chat_title.go`）：`AutoTitle` 为 false、`session_id` 与 `c.meta.SessionID` 都非空且不相等、规整（`cleanName` + 64 rune 截断）后为空或与当前标题相同，都忽略。仅当标题仍是默认 `chat N`/空，或仍是首条用户消息的派生标题（第一条 `ChatUser` 且文本非空的行的 `shortChatTitle`；没有这样的行视为不可替换）才替换——其余都按人工命名处理。能从 localDocs 读到 workspace 投影时，两处标题任一不可替换就忽略，避免覆盖尚未到达 `jijm.chats` 的改名。`generated` 把 `Updated` 设为当前毫秒，`existing` 不改。应用后 `saveChats()`，标题变化经 localdocs 的 title diff 生成 `chat.upsert` 进入同步。跨副本的改名 op 仍在同步途中时，LWW 仍可能让生成标题覆盖人工名，接受为已知局限。
- **并行**：tab 切走只换视图，后台 chat 的 sidecar、事件流和 working 状态继续；每个 chat 的 sidecar 只关自己的会话，不触碰其它 chat 或 worker。

### 4.8 Shell（自有终端）

Shell 从 composer 下方独立紧凑行展开内嵌抽屉，参与聊天列布局、不覆盖消息；它不是 worker，不经过编排器，也不占用右侧检查器。

- 一个作用域没有可用会话时在首次需要时启动，目标与 Git 相同：项目优先，没有项目时跟随选中 Run，否则本机默认 cwd；机器和 cwd 取目标的值（`internal/app/shell.go`）。作用域键由 `capabilityScopeFor(活动 chat)` 与解析后的目标（on + cwd）组成，因此每个项目（无项目时每个聊天）各有自己的 Shell，项目路径或选中 Run 目标变化也是新作用域。
- 命令是 `$SHELL`，为空则 `/bin/zsh`；经 hc `terminal.run` 启动，`NoParent` + label `jijm.shell=1` 与 `jijm.shell.scope=<作用域键 sha256 前 16 位 hex>`，因此不进侧栏 Run 列表，也能跨启动识别同一作用域。
- 切聊天、Run 或项目时，旧作用域只关闭本地 attach 流与屏幕（generation 前进、重连定时器和 attach context 取消），终端和地址留在 hc 后台运行，绝不 Kill/Rm；元数据（地址、名称、on/cwd、phase、错误/退出事实）存入 parked 表。新作用域若有 parked 会话，恢复目标与状态：live/reconnecting 的地址经 `terminal.get` 确认后按最后布局尺寸重新 attach，exited/failed 直接恢复状态。没有 parked 会话时，`syncShellScope` 在 hc 的 terminal 投影里查找带同一 `jijm.shell.scope` 的遗留终端（多个时取最新 live；只有 finished 时恢复退出事实），经同一 Get/Attach 路径恢复而不重新 Run；作用域 hash 不同的终端永不匹配。都没有才保持 idle，仅在抽屉打开（包括切换作用域时仍打开）的情况下启动新 Shell。正在启动、尚无可见终端的旧作用域直接取消启动，由其 goroutine 在 hc 应答后结束终端。
- 入口和顶部只描述当前作用域的机器/cwd 与状态，不会显示或操作另一个项目的终端。连接中、已连接、断开/重连由图标、点和 tooltip 表达。
- 顶部显示机器、cwd、连接状态、重启与小叉。再次点击入口或小叉只隐藏抽屉并返回输入框，保留当前作用域的会话、目标、流、屏幕和后台重连；终端内普通 Esc 发送给终端，不收起抽屉。重新打开取得终端焦点，不改变 worker 检查器及其流。
- 要换机器/cwd，显式使用头部重启（tooltip 显示当前作用域目标）：先 `kill` 再 `rm`（各 3s 超时，`rm` 与程序退出竞争时重试一次），然后在当前项目目标启动；重启和关闭只动当前作用域，其它 parked 终端继续运行。删除聊天或项目时清理其作用域的后台终端。
- 退出后保留屏幕与退出码/信号，可一键重启。App 退出时 `stopShell` 只断开本地流并清空内存中的 active/parked 表，不等同于结束：运行中的终端与 parked 终端都不 Kill/Rm，它们带着 scope label 留在 hc，下次启动按 label 找回；退出时正在启动的 Run 也一样保留（标记为 preserve），Stop 只等它落定后返回。hc 客户端重建仍会收集并结束旧 daemon 的全部作用域终端，因为新 daemon 无法接管这些地址。
- attach 流可能先断而 shell 还在：只有 core 的 CLOSE 带退出码/信号才算真正退出。裸 `EOF`、传输错误或没有事实的 CLOSE 一律先用 `terminal.get` 确认；仍 live 就用最后的布局尺寸重连同一地址（新流、新屏幕，地址/目标/cwd 不变），头部转圈表示重连中、屏幕保留、不显示退出栏；确认已结束则显示退出态（有退出码用退出码，否则写「连接已断开」，不显示裸 `EOF`）。parked 作用域没有流，恢复时的 `terminal.get` 会发现期间退出的终端。重连按有上限的退避重试，restart/stop/hc 客户端重建会按 generation 取消，迟到的流被关闭；隐藏抽屉不取消重连，断流本身从不 Kill/Rm 终端。
- 与 Terminal 页的区别：Terminal 跟随选中 Run 的 hc attach 流，切走即断开；Shell 是自己的进程，独立于 Run，并按作用域在 hc 中保活。

### 4.9 文档存储（docstore）

只持久化两个 hc 文档，都是「整份列表 + version」的 CAS，不建别的状态：

- `jijm.projects` 存 `{projects: [...]}`，`jijm.chats` 存 `{chats: [...]}`。文档不存在视为空列表、version 0；单个文档上限 1 MiB。`doc.get` 返回的 version 就是下一次 `doc.set` 必须携带的 CAS token。
- **读取时机**：
  - 首次连接读一次。
  - 每 30s 的 `terminal.list` 对账顺带读一次；只有 version 变了才替换本地列表，避免每 tick 覆盖本地状态。
  - 重连后无条件重读并合并，即使 version 恰好没变：断线期间的写入可能已经落盘，版本号不能证明本地是最新的。
- **写入冲突**：`doc.set` 因版本已变被拒时，以 baseline（上次读到或写成功的列表）为共同祖先做三方合并，再用刚读到的新 version 写回；最多重试 3 次，仍冲突就保留本地列表并报告。
- **合并规则**（项目与 chat 相同）：
  - 双方新增的条目都保留；
  - 同一 id 双方都改：以远端副本为准，累加冲突数，并在侧栏提示一次「…已与远端合并，冲突项以远端为准」；
  - 删除只作用于另一方没改过的条目：远端删掉的条目本地编辑不能复活；本地删掉且远端没改的保持删除；本地删掉但远端改了的，远端胜出（计冲突）。
- 合并结果与远端不同时再写回文档。保存是单飞的：同一时间只允许一个写，期间的改动由下一次写携带（聊天列表标记 dirty，本次完成后立即再写）。
- 读取失败每个失败串只提示一次，下一次 30s 对账继续重试。

### 4.10 历史回放（transcript）

消息不持久化；重启或新 chat 选中后，从本机 Claude Code transcript 回放（4.7）。编排器及其 transcript 始终在本机；远端项目的编排器在 jijm 的 cwd 运行，transcript 也记在该 cwd 的目录下。

- **项目目录编码**：与 Claude Code 一致。每个 UTF-16 code unit 中非 `[A-Za-z0-9]` 的字符都变成 `-`；emoji 在 JavaScript 里是代理对，因此变成两个 `-`。编码名超过 200 个 code unit 时截断为 200 个，再追加 `-` 和完整路径的 base36 hash（31 哈希、32 位回绕）。
- **符号链接**：编码前先 `filepath.EvalSymlinks` 取物理路径（CLI 用物理 cwd；macOS 的 `/tmp` 指向 `/private/tmp`），无法解析时用原路径。
- **读取窗口**：只读本机文件尾部 8 MiB。`ReadAt` 从文件尾读取，切在行中间的第一行丢弃；单行超过窗口时没有完整记录，回放为空。
- **失败分类**：transcript/session 不存在、session 路径非法是永久失败，标记为已尝试并只留一条提示；读取错误（权限、I/O、解析）是瞬时失败，清除 `historyTried`，下次选中 chat 时重试。回放从不调用 hc，也不访问远端文件。
- **live run 不阻塞回放**：run 卡片不算对话行。回放只要求该 chat 还没有 `hist:` 行和失败提示；有 live run 卡片时仍会回放，完成后由 `syncChats` 把卡片重新加回。
- **晚到的回放不丢**：读进行中输入的 live 行不会让结果作废；回放行排在它们之前，transcript 与 live 都有的同 Kind+Text 行只保留 live 一份（保留其 id、图片和未送达标记），默认标题取 transcript 的第一条用户消息。结果仍在 chat 已删除、generation 变化、session/project 已变或已有 `hist:`/失败提示时丢弃。
- **项目列表未到的重试**：跳过回放时记住 `historyPending`；`jijm.projects` 到达后重试，即使期间已经输入。成功或永久失败后清除该标记。
- 失败提示是一条中性 notice，不算「已有对话」，重试不会叠加。

---

## 5. 控制链

### 5.1 启动

1. 解析 `hc` 路径：`JIJM_HC` → settings 里的显式路径 → `PATH` → 固定安装目录（`/opt/homebrew/bin` 等，`hc.Find`）；找不到时把搜索过的位置写进侧栏提示。
2. 解析 Node 与 sidecar（4.3）：Node `JIJM_NODE` → `node_path` → `PATH` → 固定目录 → nvm/fnm；sidecar `JIJM_SIDECAR` → `sidecar_path` → .app Resources → 开发树。启动某个 chat 的 sidecar 时才需要它们。
3. 起 conn A（RPC）、conn B（events）。
4. conn B `events.subscribe` → `{seq, terminals}`，立即渲染。
5. 从 terminal labels 里收集 `jijm.run` / `jijm.chat` / `jijm.project`；run 不写 doc，卡片内容只来自 label 和 hc 快照。
6. 读本地 `settings.json`：`active_chat`、上次选中的 run、窗口尺寸、Browser URL、模型/主题/通知/hc/Node/sidecar 路径；旧文件的 session_id / selected_project 作回退。
7. 连接后读 `jijm.chats`（缺失则创建默认 chat），启动活动 chat 的 sidecar；其它 chat 懒启动。每个 sidecar 用自己 chat 的 session id resume。
8. 之后：事件驱动更新；30s 一次 `terminal.list` 兜底对账，并在 version 变化时重读项目/chat 文档（4.9）。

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
- **结束**：`terminal.kill` + `terminal.rm`，只在人明确操作时。GUI 把它拆成两步：结束只 `kill`，移除才 `rm`，且移除只对非 live 可用。
- **GUI 对应**：run 卡片上的操作只作用于卡片自己的 run。发送弹窗 Enter 发送、Esc 取消；`blocked` 时 hc 的拒绝原文显示在弹窗和卡片上，GUI 不翻译、不代答、永不 `force`。发送、中断、按键、结束、移除后立即 `terminal.list` 对账（10.9）。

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
| 4 | **RPC + events 两条 plain 连接；attach 另开 framed 连接** | 全部走一条 framed 连接 | 普通请求不需要 credit/CLOSE/RESIZE；只有 Terminal 的 attach 流需要，隔离在一条独立连接里。 |
| 5 | **不建数据库；labels + docs 即状态** | GUI 本地 SQLite | hc 是唯一真相；label 能过滤/关联，doc 能原子持久化；GUI 重启零迁移。 |
| 6 | **Claude 用官方 Agent SDK（随包 sidecar）** | Go 直接说 stream-json，不引 Node | 官方 SDK 在权限回调、hooks、会话、协议兼容上更完整，效果优先；多一个随包 sidecar 是接受的代价。 |
| 7 | **v1 只支持 Claude 编排器** | 同时接 Codex App Server | 先把一条链路做透；Codex 以后再加，v1 不预抽多引擎接口。 |
| 8 | **v1 编排器用 hc CLI** | 自建 MCP 工具层 | hc 本来就是 agent-first（`hc --skill`）；零新协议最快跑通。Claude 用 `dontAsk`+`Bash(hc:*)` 已能硬限制。 |
| 9 | **内嵌终端用 mygo terminal + `terminal.attach`** | 只用 `terminal.read` 文本快照 | framed attach 同时给出真实画面和键盘输入；本机与远端是同一路径（`t7` / `box/t7`）。锁定后转为只读 observe 流。 |
| 10 | **worker 一律 `--no-parent`** | 默认父子关系 | 编排器/GUI 不是 hc 终端；不要让 worker 连带退出。父子树留给 worker 自己嵌套时用。 |
| 11 | **状态只认 OSC 7501** | 解析屏幕文字猜状态 | hc 明确不猜；当前 claude/codex/pi 都上报 7501。首次启动用 `hc get` 验证 `reported`，否则显示 unknown。 |
| 12 | **模板交付第一条任务** | `run` 后立刻 `send` | 只有模板会把 task 合进首条消息；直启后再 send 可能丢在启动阶段。 |
| 13 | **Chat 优先，不做仪表盘** | 表格/看板优先 | 编排本质是对话；run 卡片嵌在消息流里，人不用在多个视图间切换。 |
| 14 | **检查器面板只做 hc 投影** | GUI 内建 Git 库 / 文件树 / 浏览器内核 | 当前项目或 Run 的 host/cwd 决定 `--on`/`--cwd`；Git 用 `machine.exec git`，文件用 `file.read`/`machine.exec`；Browser 用 mygo WebView（最多 8 个标签页，MCP 打开复用空白页或新建）。 |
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
You are jijm's supervisor, not a coding agent. You run long-lived agent
terminals ("workers") with hc. Run only hc commands; never use tmux, nohup,
shell '&', sleep or any other command. Answer directly when no worker is
needed.

Start a worker:
  hc run --bg --no-parent --name <unique-name> --cwd <cwd> [--on <machine>] \
    --label jijm.run=<run-id> --label jijm.kind=<claude|codex|pi> \
    jijm-<kind> "<task>"

- <run-id> is a fresh 16 lowercase hex value for every worker. Get it in
  its own `hc exec openssl rand -hex 8` call, then pass the value literally;
  never write `--label jijm.run=$(...)` inside the hc run command.
- Prefer one hc command per call. Do not put command substitutions,
  backticks, redirection or a background `&` inside an hc command: a
  headless host in don't-ask mode refuses the whole command. Only chain
  complete hc commands with `&&`, `;` or a pipe.
- <unique-name> is 1-32 of a-z 0-9 - _ and unique among live terminals.
- Always pass --cwd: hc defaults to its core's directory, not yours.
- Use the jijm-<kind> template: it delivers <task> as the worker's first
  message. The worker never sees this chat, so write <task> as a complete
  brief: exact files and scope, constraints, and what a finished result
  looks like.
- If hc reports the template missing, tell the person to install it; do not
  silently substitute another agent. If they ask you to proceed, start the
  agent directly and `hc wait <address>` before `hc send <address> "<task>"`.
- hc prints JSON when piped. Keep its address (t7 or box/t7) and check
  first_message.sent. If false, read the screen first (a failed send may
  still have arrived), then wait for readiness and send the task.

Drive a worker by address:
  hc send <address> "..."     another instruction
  hc wait <address>           until it stops working or exits
  hc read <address> --lines N screen and history; collect the result here
  hc get <address>            observed state, status and turn
  hc keys <address> ...       press keys (enter, esc, up, ctrl+c)
  hc interrupt <address>      stop its current turn, not the process

Rules:
- Workers cannot message you and you are not an hc terminal, so collect
  results with `hc wait` then `hc read`. Do not poll or sleep.
- hc wait returning reason=timeout is a check-in, not a failure: read the
  screen and wait again.
- Never infer success from an expected outcome. Read the actual screen or
  result before reporting it.
- If a worker is blocked or reports an error, read its screen and report the
  worker's own words. Never answer a question or approve a permission for
  the person.
- Do not let workers start more workers unless the task explicitly allows it.
- When an hc command fails, read its error and correct the command; if you
  cannot, report the exact error instead of retrying blindly.
- Keep chat replies short and in Markdown; quote only the lines that matter,
  never a whole terminal screen.
- End every turn with: what finished, what is still running (addresses), and
  what needs a person.
```

`SupervisorPrompt` 之后先追加 `EnvironmentPrompt(cwd)`：sidecar 的真实 cwd、没有项目时 worker 的 `--cwd`、以及 hc 在本机运行。这样没有项目的 chat 也知道把 worker 放在哪里，不必读 README。

有活动项目时，再追加 `ProjectPrompt(p)`（4.6）：项目名、project machine、project cwd，并要求每个 worker `--cwd <path>`、远端 `--on <machine>`、带 `--label jijm.project=<id>`，不离开 project cwd。

远端项目再追加 Project instructions 段落（4.6）：sidecar 启动时由一次 `machine.exec` 从项目机器读取固定指令文件，单文件 16 KiB、总量 64 KiB 上限并标注截断；hc 未连接、读取失败或没有文件时是一句可读提示，不阻塞 sidecar 启动。读取只发生在 sidecar 启动时，turn 之间不重读。

随后追加 Project memory 段落（4.6）：sidecar 启动时再用两次 `machine.exec` 定位并读取项目机器上的 Claude Code 项目 memory。目录是 `<CLAUDE_CONFIG_DIR 或 ~/.claude>/projects/<encoded-cwd>/memory/`，cwd 用 `pwd -P` 的物理路径；`MEMORY.md` 优先，其余 `*.md` 按文件名排序，单文件 16 KiB、总量 64 KiB 并标注截断与省略。它是只读快照：不回写远端、不监听变化，本 chat 的 memory 更新只写本机项目 memory。hc 未连接、路径解析失败、超时、目录不存在或读取失败都只写入可读提示（读取失败附 `hc exec --on <machine> --cwd <memoryDir> cat MEMORY.md`），不阻塞 sidecar 启动。

每个 chat 的 sidecar 再追加 `ChatPrompt(c)`（4.7）：chat id，要求每个 worker 带 `--label jijm.chat=<id>`，后续追问只使用本 chat 的 run。

sidecar 的 PATH 前置 hc 可执行文件所在目录，Finder 启动、PATH 精简时 agent 的 `hc ...` 仍指向 GUI 实际使用的那一个。

### 7.4 Run 元数据

- run-id：16 位小写 hex（`[a-z0-9]{16}`），短且够用。
- 项目 / chat ID：8 位小写 hex；只做关联，不是秘密。
- label：`jijm.run=<run-id>`, `jijm.kind`, `jijm.project=<project-id>`（有活动项目时）, `jijm.chat=<chat-id>`（有活动 chat 时）, `jijm.parent`（可选）。
- run 不写 doc：它的元数据全部来自 label 和 hc 的终端快照。v1 只写两个文档（4.9）。
- doc：`jijm.projects` 存项目列表 `{projects: [...]}`；这是项目的唯一副本（4.6）。
- doc：`jijm.chats` 存 chat 元数据 `{chats: [{id, title, session_id, project_id, model, effort, mode, created}]}`；不存消息（4.7）。
- 运行态（状态、turn、输出）永远不写 doc；从 hc 实时读。
- 删除 run：先 `kill`/`rm` 终端，run 从 UI 消失。hc 没有 doc.list；v1 不写 run 文档，因此也没有需要枚举的残留 doc。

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

### 8.3 本地 settings 与能力配置

```json
{
  "session_id": "uuid",
  "selected_run": "16-hex",
  "selected_project": "8-hex",
  "active_chat": "8-hex",
  "browser_url": "https://…",
  "browser_tabs": ["https://…", "https://…"],
  "browser_tab": 1,
  "window": {"w": 1200, "h": 800},
  "model": "sonnet",
  "theme": "dark",
  "hc_path": "/opt/homebrew/bin/hc",
  "node_path": "/opt/homebrew/bin/node",
  "sidecar_path": "/Applications/jijm.app/Contents/Resources/sidecar/main.mjs",
  "notifications": false
}
```

- **位置**：`os.UserConfigDir()/jijm/settings.json`（macOS 即 `~/Library/Application Support/jijm/settings.json`）；`JIJM_SETTINGS` 可覆盖路径（开发/测试）。
- **原子写**：同目录临时文件 → 写 JSON → `chmod 0600` → `rename`。一个后台 goroutine 按队列顺序读-改-写，避免后到的补丁被先到的覆盖。不做数据库。文件缺失视为默认；解析失败回退默认并提示一次。
- **默认值**：`model` 空 = 用 CLI 自己配置的模型；`theme` 空 = system；`hc_path` / `node_path` / `sidecar_path` 空 = 自动检测；`notifications` 缺省 = 开（字段用指针，区分「关」和「没写过」）。
- **弹窗**：模型下拉 `default / haiku / sonnet / opus / custom`（custom 另给 model id 输入框）；主题 `system / light / dark`；通知开关；hc / Node / sidecar 路径输入框只读，旁边是文件选择器、自动检测和重置。三者都只能是本机的，选择器直接读本进程文件系统；hc 与 Node 要求可执行文件，sidecar 要求普通文件（`main.mjs`）。
- **字体**：界面（应用内控件）、正文（Markdown / 用户消息，代码与路径保持等宽）、终端（个人 Shell / worker）分别使用可搜索的原生选择器；来自本机字体，终端仅等宽。选择即时应用并按项持久化，可恢复系统默认；mygo 未提供 macOS 系统菜单及原生右键菜单的字体接口，这些菜单继续使用系统字体。
- **生效时机**：主题下一帧生效；模型会替换空闲的 sidecar，正在跑的 turn 保持到 `turn_end`，sidecar 队列非空时延后；通知开关同时约束编排器 turn 结束和 worker 状态通知，保存后立即按新值执行，App 在前台时仍不弹；hc 路径保存后立即重建连接，若在 Start 前或停止中则提示重启后生效；Node/sidecar 是已启动子进程的可执行文件，保存后总是提示「重启 jijm 后生效」，不做热替换。三条路径输入框只读，写入只来自文件选择器、自动检测或重置。
- `active_chat` 是最近活动的 chat；`browser_tabs` / `browser_tab` 是 Browser 的标签页 URL 顺序与当前索引（最多 8 个），下次启动只填地址栏、不自动加载；`browser_url` 是当前标签页 URL，供旧文件回退。每个 chat 的 `session_id` / `project_id` 存在 `jijm.chats`（4.7）；settings 里的 `session_id` / `selected_project` 用于旧文件和 chat 文档到达前的回退。
- **Skills/MCP 配置**：保存于 settings 所在目录的 `capabilities/<scopehash>.json`，按项目 id + machine + path 分作用域，无项目时按 chat id；原子替换、文件权限 0600，revision 冲突要求刷新重试。单配置最多 1 MiB，Skills/MCP 各最多 64 项。Skills 保存导入时的指令快照，MCP 保存显式连接配置；不写 hc doc。
- **Skills/MCP 管理**：右侧检查器的「Skills 与 MCP」页打开原生管理器，作用域跟随当前聊天所属项目（无项目时为当前聊天），不跟随选中的 Run。Skills 从目录选择器选定的 `SKILL.md` 导入（≤128 KiB），只允许有限指令元数据，拒绝 hooks、工具授权、执行型元数据及内联 shell，不复制脚本或资源目录。导入、启停、删除会同步同作用域聊天；技能变更等 turn、发送与队列空闲后，以同一 session resume 重建 sidecar。MCP 支持 stdio/http/sse 配置、启停、状态及重连，但用户 MCP 工具调用仍禁止；唯一例外是内置 `jijm_browser` 的工具（`open`、`read`、`screenshot`、`click`、`type`、`keys`、`scroll`、`wait`、`navigate`、`eval`），用于在 Browser 标签页打开网页并读取、操作当前页面；当前 SDK 0.3.312 没有公开 MCP OAuth 登录 API。

### 8.4 ChatItem（由 Claude SDK 事件映射）

Chat 只渲染 Claude SDK 的流式事件 + hc 的 run 状态，自己不产生业务事件。

```go
type ChatItem struct {
    ID   string
    Kind ChatKind // user / assistant / tool / run / notice / permission
    Text string
    RunID string

    // 只属于用户消息；只在内存，回放时是占位符（没有 Data）。
    Images []ChatImage

    // assistant / tool 的消息来源与有界文件引用投影；只在内存。
    FileOrigin chatFileOrigin
    Files      []chatFileRef

    ToolName, ToolDetail, ToolSummary string
    ToolDone, ToolOK, ToolUnknown     bool
    IsErr bool // 只属于 notice

    // 只属于 permission 卡片，只在内存。
    PermissionID    int    // sidecar permission_request id
    PermissionState string // pending / allowed / denied / expired
    PermissionNote  string // SDK prompt / decision reason
    PermissionError string
}
```

- sidecar 原样转发 SDK 的 assistant / user / result / tool_use / tool_result 消息。
- **流式文本**：`start` 的 `include_partial`（默认 true；显式 false 退回整段到达）让 sidecar 打开 SDK 的 `includePartialMessages`，于是额外透传 `stream_event` 帧（`message_start` / `content_block_start` / `content_block_delta` / `content_block_stop` / `message_delta` / `message_stop`）。`applyStreamEventFor` 只投影 `content_block_delta` 的 `text_delta`：行 id 是 `as:<API message id>:b<块序号>`，随 delta 生长；紧随其后的完整 assistant 消息按同一 (message id, 块序号顺序) 认领同一条行（`claimStreamRowFor`），用完整文本幂等校正，因此不会多出第二条气泡。`content_block_start` 重置该块的累积文本，同一条行只登记一次，重连重放不会翻倍，也不会让后一个块认领到前一个块的行；`content_block_stop` 补一次文件引用与文档写入，delta 本身按 200ms 节流（`streamPersistInterval`），不为每个 token 写文档。thinking 与 tool_use input 的 delta 不投影。
- `permission_request` 不是 SDK 事件，而是 sidecar 的 `canUseTool` 审批帧；Go 为每个 request id 建一张 `ChatPermission` 卡片，`permission_expired` 或 sidecar 生命周期结束把它标记为已失效。输入摘要只保留命令行、文件路径、pattern/path、url 或紧凑 JSON 的单行版本（约 400 rune），不写日志。
- run 卡片由 hc 事件驱动更新，不依赖 SDK 事件。
- **图片**：用户附件在内存里保留字节和解码结果；写进 `settings`、`jijm.chats` 或 transcript 的只有会话文本。回放时 transcript 只告诉「这里有一张图」，所以按数量生成 `Placeholder`，不重新读 base64。assistant 文本里的本地 Markdown 图片另行按路径加载（10.7）。
- **历史归属**：聊天历史不另存。重启后用各 chat 的 session id 从本机 Claude transcript 回放（编排器始终在本机；目录按本机项目 path 或 jijm 的 cwd 编码，只读尾部 8 MiB，编码与失败规则见 4.10）；只回放还没有消息的 chat，run 卡片不阻塞回放，失败留一条提示。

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
- 人在 turn 中插话：当前实现拒绝并提示一次「上一条消息还在处理」，不排成下一个 turn；sidecar 自己报告的队列深度只用于避免重启带队列的 sidecar。以后可用 SDK 的流式输入做立即插入。
- 编排器主动“醒来”不靠定时器：它用 `hc wait` 阻塞等待；真正需要定时的事，交给 worker 自己或人的操作。

### 9.3 通知规则

- 聊天有实际活动的 turn 结束，以及 worker 进入 `blocked` / `error` / `lost` / `removed` 时，通过 mygo `NewNotification(...).ShowContext(...)` 投递。worker 完成不再单独通知（聊天 turn 结束已覆盖，重复一条只是噪音）；聊天完成仍通知。自动通知要求应用在后台、本地开关开启且系统已授权；前台或关闭期间的事件不补发。
- macOS 权限由 `notification_darwin.go` 的原生 `UNUserNotificationCenter` 桥查询；只有设置中显式启用或测试会请求授权，自动投递与刷新只查询。设置提供状态、测试、刷新及系统设置入口，关闭开关取消待发送请求。
- worker 按 `(address, turn, status)` 去重；聊天抑制重复 result/turn_end。首次/重连/missed 快照只更新基线，历史回放、heartbeat、仅 turn 计数变化及重复/旧事件不提醒；去重状态只在内存。
- 点击按通知中的 chat/project/run 定位；冷启动可等待文档与快照，已删除 worker 可返回所属 chat，兼容旧 `run:<id>` 通知。
- macOS 需带 bundle identifier 的 `.app`（`mygo dev` / `mygo build`），`go run` / 裸二进制不支持；“已提交”只代表系统接受请求，横幅仍受系统设置与专注模式影响。真实授权弹窗、横幅与 OS 点击回跳尚未实机验证；通知状态布局与操作由假服务回归测试覆盖。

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
- **操作一律图标按钮**：读取、中断、Enter、Esc、↑、↓、新建、发送、锁定/解锁。按钮用 `Label` 给辅助技术，用 `Tooltip` 给指针；界面上不出现按钮文字。
- **分区靠布局**：间距、分隔线、图标本身区分 Runs / Machines / 连接；不用 “RUNS / MACHINES” 标题。
- **空状态只放一个淡色图标**，不写 “暂无数据” 一类的话。
- **只有暂时性反馈（toast）和无法省略的错误**有文字；成功不弹提示，界面自己更新。
- 图标是程序内嵌的 SVG（`ui.MustParseSVG` + `ui.Icon`），不引第三方 UI 库；动态图标用 `Loop` / `Rotate`（如 spinner）。

### 10.1 布局（Chat）

下图里的文字是信息项；实际界面用图标表示，文字只留数据。

```
┌──────────────┬──────────────────────────────────────────────┬──────────────┐
│ jijm         │ [fix-auth] [review] [+]                      │ Inspector    │
│ ▣ app  local │  Chat                          Claude Code   │ Git          │
│ [filter…]    │                                              │ Terminal     │
│ ● fix-auth   │  You: 修复登录，跑测试，然后开个 PR            │ Files        │
│   t7 working │                                              │ Browser      │
│ ● review     │  jijm: 好，我先起两个 worker。                 │              │
│   box/t8     │  ┌─ run: fix-auth ─────────────────────────┐  │              │
│   blocked    │  │ box/t7 · claude · working · turn 2      │  │ (跟随当前    │
│ ○ docs       │  │ [刷新] [发送] [中断] [结束] [移除]       │  │  项目或 Run) │
│   t9 done    │  └─────────────────────────────────────────┘  │              │
│              │  ┌─ run: review ───────────────────────────┐  │              │
│ Machines     │  │ box/t8 · codex · BLOCKED · 需要授权      │  │              │
│ local ●      │  │ [刷新] [发送] [Enter] [Esc] [打开终端]   │  │              │
│ box ●        │  └─────────────────────────────────────────┘  │              │
│ gpu ○        │                                              │              │
│              │  [ 输入消息…                              ]  │              │
│              │  [图] [粘贴] [Shell] [发送] [中断] [+ 新 worker] │              │
└──────────────┴──────────────────────────────────────────────┴──────────────┘
```

- **Chat 是主视图**：顶部是 chat tab 行（会话标题 + 关闭图标，右侧新建图标）；切 tab 只换视图，后台 chat 的 sidecar 继续运行。编排器的文本、工具活动、run 卡片按时间顺序流动。人发的消息显示为右侧气泡；一条消息只对应一个动作，worker 的状态更新只改它自己的卡片。
- **Chat 管理**：tab 或侧栏 chat 行单击切换，双击/右键重命名（≤64 字符，空名拒绝），右键或关闭图标删除。删除先弹确认，写明仍在运行的 worker 数量与「消息、草稿和面板将移除」；删除只关该 chat 的 sidecar，worker 留在 hc。最后一个 chat 删除后自动新建默认 chat。
- **侧栏过滤**：顶部过滤框同时收窄 Bots、项目列表和 chat 列表。空白分词、大小写不敏感，所有词都命中才显示（bot 名/项目名/host/路径；chat 标题；run 的地址/名称/id/cwd）；Esc 清空；过滤不写 settings。
- **chat 头部**：`claude` 名称、编排器状态图标，右侧是检查器开关、重启编排器（仅未连接时）、设置齿轮、新建 worker。
- **composer 行**：编排器状态图标 + `claude` + 输入框，右侧是添图、粘贴剪贴板图片、Shell、运行中才出现的中断、发送。Enter 发送，Shift+Enter 换行；输入框内粘贴图片走 `OnPaste`，焦点不在输入框时由窗口 Cmd+V 快捷键兜底（10.7）。原生 `/` 候选来自 SDK，按聊天及项目/机器/运行环境缓存，8 秒超时后可调用 `RefreshCapabilities` 重试，保留已有候选、不打断 turn。`@文件` 仅搜索聊天项目所在机器（需 Python 3），有界扫描路径、不读文件正文；选择后插入 `@"绝对路径"` 或 `@{"machine":"box","path":"/srv/..."}`，不自动发送。Browser 拾取通过 `browserPickComposer` 保留草稿选区。
- **聊天只走编排器**：空对话的第一条消息发给编排器，由它用 `Bash(hc:*)` 决定是否启动 worker；消息本身不直接变成 worker 任务。新建 worker 表单是人的显式操作，和聊天分开。
- run 卡片是内联的；展开后是该终端的 `terminal.read` 快照和操作按钮。
- **一个 run 只有一张卡片**：在 created / blocked / done / error 时更新，不把每条 hc 事件都变成一条聊天消息；否则 Chat 会被状态刷屏。
- Sidebar 只做导航和状态；没有独立的“仪表盘”页面。
- Sidebar 顺序：logo、过滤框、**Bots 区**（每个项目一个 bot 行，副标题是「项目 · 状态」）、**项目行**、chat 列表、Runs、Machines、连接状态。项目行是文件夹图标 + 活动 chat 的项目名 + host；没有选中项目时只显示图标。点开项目弹窗：已加载列表（选中 / 改名 / 删除图标）、新建表单（名称、machine 下拉、路径）。action 全是图标 + tooltip，名称和路径是数据。已有项目的路径可编辑：点路径旁的文件夹图标进入编辑，按项目的机器打开目录选择器，输入框只读、不手填；保存前在该机器上执行 `machine.exec test -d <path>` 验证，通过后经 `saveProjectsList` 的 baseline/CAS 合并写回。路径变更后，cwd 仍在旧路径下的 worker 不再匹配该项目；sidecar 的 cwd 对齐见 4.6。
- 状态颜色只表达语义（working/blocked/done/error/unknown），不玩花活。
- Machines 在 Sidebar 底部：只读列表 + 模板预检 + “在终端里添加机器”的提示。
- 右侧检查器默认收起；打开时回到 Git 页。Git 优先绑定当前项目，Files 普通浏览优先选中的 Run（各自回退到另一方），聊天文件链接绑定消息来源；Terminal 只绑定选中的 Run；Browser 不跟随 Run；Shell 按项目/聊天作用域各自保活（4.8）。

### 10.2 刷新策略

- 主路径：events。状态/标题/labels 事件直接更新。
- run 卡片的输出：在 `turn` / `status` 变化时 `terminal.read` 一次；选中的 run 在 `working` 时 1s 轮询；其它状态只在选中或点刷新图标时读。每个操作结束后也重读一次。
- Terminal 页不轮询：选中 Run 后 attach 一条 framed 流，画面和按键实时；切走或收起时断开。
- 兜底：30s `terminal.list` 对账，防止事件漏掉。

### 10.3 mygo 线程规则

- 所有 hc 调用、sidecar 读取在后台 goroutine；通过 `Window.Update` 提交结果。
- 不跨 build 保存 `ui.Element`；列表用稳定 `Key` / `ItemKey`。
- 后台只持有普通数据和 `c.Services()`，不持有 `*ui.Context`。
- 视图只做绘制；副作用放在 `OnClick` / `OnSubmit` / 显式 job。
- 用 `ui.NewTester` 测视图；用纯 reducer 测事件；`go tool mygo vet .` + `CGO_ENABLED=0 go test ./...`。

### 10.4 真实 TUI

Terminal 页用 mygo 的 `plugins/terminal`（Ghostty VT，自绘，不嵌 WebView），数据来自 `terminal.attach` 的 framed 流：

- 一条独立的 framed 连接，帧类型为 DATA / CREDIT / RESIZE / CLOSE；DATA 进终端，按键经 Write 回 worker，RESIZE 跟随面板尺寸，CREDIT 按消费量返还，CLOSE 表示流结束。
- 本机与远端是同一路径：地址就是 `t7` 或 `box/t7`，远端由本机 core relay；GUI 不写第二套 SSH/PTY。
- 锁图标把面板切成 observe：重新 attach 为只读流，不发送按键、不设置尺寸，只跟随 core 的 RESIZE。
- attach 握手使用独立超时 context；成功后解除握手截止对连接的取消，长连接由调用方 context / Close 管理。Terminal / Shell 重试只重连原地址与机器，保留原进程，不执行 kill/rm/run。
- 传输断线（hc 重启、远端断开）按 1s → 2s → 5s 自动重连，最多 3 次；预算用完停在失败态并显示手动重试。核心 CLOSE（程序退出）不重连，保留最后一屏和退出信息；手动重试立即重连并清零预算。
- 流失败显示错误和重试；没有选中的 Run 时显示空状态。

### 10.5 检查器：Git / Terminal / Files / Browser

四个页都是**当前项目或 Run 的上下文视图**，不是新的数据源；个人 Shell 独立放在 composer 下方抽屉，按项目/聊天作用域各自保活。检查器最大为窗口宽度的 60%，实际宽度达到 480 时使用工作区布局；聊天优先保留 320 宽，小窗口收缩辅助面板。共同规则：

1. 作用对象使用目标的 `host` + `cwd`：Git 优先项目，Files 普通浏览优先 Run，聊天文件链接按消息来源固定目标，Shell 启动时项目优先。
2. 全部走 hc：Git 用 `machine.exec --on <host> --cwd <cwd> git ...`；Files 用 `file.read` / `machine.exec ls`；Terminal 用 `terminal.attach`；Shell 用 `terminal.run` + attach。Browser 是本机 WebView，不经过 hc。
3. 不在 GUI 里引入 Git 库、文件同步或第三方 WebView 内核；面板只是把 hc 的文本/字节投影到 mygo 原生组件上（见 10.6）。
4. 面板失败不影响 Chat 和 worker。

当前限制：**Files 编辑需目标机器 Python 3，仅支持不超过 128 KiB 的 UTF-8 文本；Review 采集也需目标机器 Python 3；Git 只读，写操作交给 worker；Review 关系视图只覆盖快照内 Go/JavaScript/Python 的直接 import 声明，不是调用图；Browser 的页面与原生 DevTools 只在真实窗口里渲染**（无窗口测试使用 fake 验证状态和入口）。真实 AI 分析、真实远端 hc 采集与真实窗口交互尚未验证。

**Browser**

- 单独一页，用 **mygo 自带 WebView**，最多 8 个标签页。窗口创建时只记录 `win.NewWebView` 工厂；标签页首次导航才建页，空白标签页不占 WebView。页内 `ui.WebView` 只放置当前标签页。它用系统已有内核（WKWebView / WebKitGTK / WebView2），不引第三方依赖或前端构建链。
- 标签栏在地址栏上方：显示主机名（去掉开头的 `www.`，无地址时「新标签页」）、每页关闭按钮和固定在最右侧的新建按钮；标签过多时横向滚动，新建按钮不随滚动移出。切换标签恢复其地址栏文本与页面；关闭当前标签页优先选右侧，否则左侧，关完最后一个保留一个空白页；关闭/切换会取消进行中的元素拾取。
- 宽版提供真实 `WebView.Page().OpenDevTools()` 入口，作用于当前标签页，创建页面时显式启用 DevTools；停靠方式由平台 WebView 决定，不承诺自定义内嵌停靠。
- 地址栏是当前标签页的导航输入；Enter 或前往按钮才加载。`localhost` 补 `http://`，其它无 scheme 的地址补 `https://`；后退 / 刷新 / 前往都是图标，只作用于当前标签页。
- 内置 `jijm_browser` 打开网页时复用当前空白标签页，否则新建；达到 8 个上限后在当前标签页打开并提示。标签顺序、各页已提交 URL 和当前标签索引持久化到 settings（`browser_tabs` / `browser_tab`，`browser_url` 保留为当前页 URL），下次启动只恢复不加载。
- 它属于本机：能打开什么取决于本机网络；远端 dev server 需要 Tailscale Serve / `ssh -L`，或由 worker 处理。
- 拾取图标仅选择顶层文档元素，拒绝 iframe / object / embed 内部；可见文字、属性和 selector 均有界，不读输入值或整页 HTML。结果作为不可信引用追加到当前聊天草稿，保留原文、选区与附件，不自动发送。Esc、导航、切聊天、关闭面板或 120 秒超时会取消；chat/token/导航世代检查丢弃迟到结果。Eval 使用 pageWorld，结果不能视为可信 DOM 证据；绑定来源、取消、草稿保留与工具栏边界由回归测试覆盖。
- 不把整个应用变成 WebView：Chat / Git / Files / Terminal / Shell 仍是 `ui` 原生组件；菜单、弹窗、Toast 仍由 mygo 绘制在它之上。
- 让 agent 打开网站是 worker 的能力，不是这个面板。

**Git**

- 只读，绑定当前项目（优先）或选中的 Run；命令经 `machine.exec --on <host> --cwd <cwd>`，统一带 `git --no-pager -c color.ui=false -c core.quotePath=false`。写操作（commit/push/rebase）交给 worker 或 Terminal。
- 面板加载：`status --porcelain=v1 -z -b`、`diff --stat`、log 第一页 20 条。log 底部可「加载更多」，每次 +20，上限 200。
- 三个互斥选择：status 顶部的整工作区行、某个 status 条目、某条 commit。选一个会清掉另外两个。
- **per-file diff**：tracked 文件按 status 的 X/Y 分成 `staged`（`git diff --cached`）和 `working tree`（`git diff`）；两边都改就显示两段。untracked 文件用 `git diff --no-index /dev/null <path>` 显示为 `new file`；untracked 目录 git 无法 diff，只给 note。重命名显示 `旧 → 新`。
- **commit diff**：`git diff <hash>^ <hash>`，即对第一父提交比较，所以 merge commit 显示它带入的改动，而不是 `git show` 默认的空输出。第一父不存在（根提交）时回退 `git show --root --patch`。
- **全部改动**：`git diff --cached` + `git diff` + 每个未跟踪路径的 `--no-index` diff，按文件分段；同一文件 staged/work 各一段。
- **worktree**：`git worktree list --porcelain`；多于一个时头部出现选择器。切换后以该目录重读 status/stat/log，已选文件或 commit 的 patch 也从新目录重读；机器仍由项目/Run 决定。
- 渲染：status/log 用 `ui.Table`；patch 用 `editor.DiffView`（unified + wrap）。二进制、纯重命名/模式变化、untracked 目录显示 note；无法解析但非空的段保留原文。
- **截断**：每次 diff/stat/commit/全部改动读取最多 1 MiB 且最多 2000 行（`internal/git/git.go` 的 `clamp`）；hc 传输截断也计入。被截的段保留能解析的 hunk，尾部不完整内容丢弃，UI 用警告图标提示。status/log 被 hc 截断时同样标记。
- 不做 Git 缓存/索引；每次打开面板现查。
- **Review**：Git 页的 Review 是只读固定快照审查。模式为工作区（HEAD→采集时工作区，含未跟踪）、仅暂存（HEAD→index）、单提交（第一父提交→提交，根提交用空树）与提交范围（共同祖先或两端直接比较，默认直接比较）；仓库、worktree、提交均用现有原生选择器。采集经目标机器 `python3 -I` helper，统一 argv、literal pathspec，禁用外部 diff/textconv，不写 Git 对象或 index；快照记录 owner/machine/repo/worktree、解析后 SHA、文件旧新内容摘要、patch、覆盖范围和未读取原因。
- Review 快照只写用户缓存目录下的 `jijm/git-review` 私有目录，不写仓库：每 owner 最多 3 份、全局 8 份 / 32 MiB，按内容指纹校验身份与不可变性。「检查变化」只更新 current / stale / unknown，不清空旧快照；刷新保存新快照，保存失败保留旧快照并报错。
- Review 视图为 Diff / 讲解 / 问题 / 关系，Diff 用原生 DiffView，证据跳转快照文件与行并可返回来源。分析必须点「分析」显式启动，经独立 sidecar（`review.mjs`）运行：`tools: []`、禁止 MCP/插件/设置源及任何工具调用，只接收冻结快照 JSON 并返回结构化结果；问题一律标待验证，不把模型自报当复现。取消/超时回收整个进程组，迟到结果按 task/generation 身份丢弃。
- 问题只能手动「添加到修复草稿」：把所选问题及证据追加到快照所属聊天的现有草稿，不自动发送、不改图片或待发队列。关系视图只解析快照内 Go / JavaScript / Python 的直接 import / export-from 声明，模块节点是字面量、不解析到文件，明确不是调用图；其他语言只保留文件节点。JS/Python 走有界词法扫描，不是完整解析器：裸 `/`、`<`、模板插值、f-string 等无法识别的语法会使该版本不产出关系，并在限制列表中说明。

**Files**

- 支持文件名/内容搜索与文本编辑；宽版并排显示导航和文档。普通浏览以选中 Run 的 cwd（优先）或项目 path 为根。聊天链接使用 `ChatItem.FileOrigin` 捕获的聊天/项目/机器，不受无关 Run 选择影响；明确链接超出项目时以文件父目录为浏览根，机器不变。目录导航不能向上越过所绑定的根。
- Markdown 文件链接、有限 inline-code 路径和已知 Read/Edit/Write/apply_patch 工具条目可打开 Files；支持绝对/相对路径、带空格的链接及 `path:line` / `#Lxx`，只定位起始行。普通图片链接仍打开图片预览。不从任意 prose、代码块或 Bash 输出猜文件。打开文件与 diff 都经过脏稿保存/丢弃/取消；后台 I/O 有界、请求合并，切聊天与旧请求回包会失效。
- `.md` / `.markdown`（大小写不敏感）默认用 `ui/markdown.View` 渲染只读预览：可滚动、可选择复制，正文用正文字体、代码用等宽字体，主题跟随全局。文档栏的 eye / code 图标在预览与源码编辑器间切换；带行号的请求默认源码以保证跳转，其他打开默认预览，切换文件或重新打开时重置。预览读取当前草稿，所以未保存的修改也会显示。预览内 `#标题` 在文档内滚动；http / https / mailto 交给系统；相对文件链接按当前 Markdown 文件目录解析，只有仍在浏览根内时才经同一个脏稿保存/丢弃/取消流程打开，绝对路径、越界和解析失败不动作。Markdown 内嵌图片不读取，只保留 alt 文本。
- 同文件条目去重；“本次工具改动”从成功工具的可靠 patch / 结构化 hunk 逐次累计 +新增/-删除，“当前工作区差异”从目标机器真实 Git numstat 获取暂存与未暂存之和，未跟踪文件用 no-index。两种范围以独立图标/tooltip 区分，统一 diff 使用原生 DiffView，专用 patch 保留只读原文。没有可靠数据、二进制或历史缺结构化结果时不编造计数；工具累计不等于工作区净差异。
- 目录列表：`machine.exec ls -1Ap -- <dir>`，用 `ui.List`（stable key = path）虚拟化渲染，只构建可见行；`..` 只在根内可用。路径选择器同规则。
- 文本编辑/搜索经目标机器 Python 3 helper；只编辑不含 NUL、最多 128 KiB 的 UTF-8 文本，超限或非文本只读。草稿只在内存；保存做版本检查、锁和临时文件替换，但不能完全排除不遵守锁的外部写入 TOCTOU。
- 搜索最多扫描 5000 项 / 16 MiB，返回 200 命中；固定排除 `.git`、`node_modules`、`vendor`、`.venv`、`dist`、`build`，不读取 `.gitignore`。
- 图片：PNG/JPEG/GIF/WebP 直接预览。本机读文件；远端用 `machine.exec base64 <path>`（argv，不经 shell）取回字节再解码。超过 5 MB、输出被截断、解码失败或宽×高超过 40 MP 时保留二进制占位并说明原因。
- 不做文件同步或实时监听；超出编辑/搜索边界的操作仍使用 worker 或 Terminal。

**Shell**

见 4.8：composer 下方内嵌抽屉中的自有交互 shell，每个项目（无项目时每个聊天）连同解析后的 machine + cwd 拥有独立会话；切换选择只断开旧作用域的本地流，回到该作用域时重新 attach。入口/小叉只隐藏并保留会话与目标，普通 Esc 进入终端。显式重启才 kill + rm 并改用当前目标；退出 jijm 只断开本地流，终端留在 hc，下次启动按 `jijm.shell.scope` label 找回。

### 10.6 原生组件映射（mygo first）

规则：**先查 mygo，再写代码。** 下表是当前已确认存在的组件；实现时如果 mygo 新增了更合适的组件，替换掉手写版本。

| 界面 / 功能 | mygo 组件 | 备注 |
|---|---|---|
| Chat 消息（含流式输出） | `ui/markdown.View` | 直接渲染 SDK 文本；代码块、表格、链接由它处理，本地图片在文字下方另绘缩略图 |
| 聊天输入 | `ui.TextArea` + `ui.Button` | Enter 提交、Shift+Enter 换行；不引富文本编辑器 |
| 图片附件 / 缩略图 | `ui.Image` + `ui.ImageSource` | composer chips、已发送气泡、assistant 与工具产物的缩略图；字节在内存 |
| 粘贴剪贴板图片 | `mygo.Clipboard.ReadImage` | 无图时降级到 `osascript` / `pngpaste`（macOS） |
| run 卡片 | `ui.Collapsible` + `ui.Badge` + `ui.Spinner` / `ui.Progress` | 一个 run 一张卡片；状态只改徽标，不重建列表 |
| Run 列表 | `ui.List` | 稳定 `Key` / `ItemKey`，不跨 build 存 Element |
| Files / 目录选择器 | `ui.List`（虚拟化） | stable key = 完整路径，只构建可见行；图标行，路径和名称是数据 |
| 表格（Git status/log、机器列表） | `ui.Table` + `ui.ListState` | 文本来自 `machine.exec` |
| run 卡片的输出 | `ui.Text` / `ui.Scroll` | `terminal.read` 的文本快照 |
| Terminal 页 | `plugins/terminal`（Ghostty VT） | 接 `terminal.attach` framed 流；不自己写 VT 解析 |
| Shell 页 | `plugins/terminal` + hc `terminal.run` | 自己的进程，独立于选中 Run；同样不写 VT 解析 |
| 文本文件（Files） | 原生编辑器 / `ui.TextArea` + 等宽字体 | 有界 UTF-8 编辑与保存；不支持的文件只读 |
| Markdown 文件（Files） | `ui/markdown.View` + `ui.Scroll` / 原生编辑器 | 默认渲染预览，文档栏切换源码；行号请求默认源码；内嵌图片不加载，保留 alt |
| 布局 | `ui.Split` / `ui.Tabs` / `ui.Scroll` | Chat 主区 + Sidebar + 右侧检查器 |
| 确认 / 选择 | `ui.Modal` / `ui.Popover` / `ui.Combobox` | 例如结束 / 移除的确认、选择模板 |
| 通知 | `ui.Context.AddToast` + 原生通知 | 去重规则见 9.3 |
| Browser | `mygo.Window.NewWebView` + `ui.WebView` | 用 mygo 自带 WebView，不是第三方组件；见上文 Browser |

约束：

- 不引第三方 Go UI 库、不引前端框架、不写 HTML/JS 界面。
- 不自己实现已有组件（Markdown、diff、编辑器、终端、列表虚拟化）。
- 只有 Browser 可以例外；例外必须隔离在一个面板里，失败不影响其他面板。

### 10.7 图片

**附件与粘贴**（`internal/app/images.go`、`clipboard_image.go`）

- composer 右侧两个图标：添加图片（本机多选文件对话框）、粘贴剪贴板图片。两者在编排器未就绪或发送中禁用。
- 文件选择器只收 PNG/JPEG/GIF/WebP；单张 ≤5 MB，composer 总计 ≤10 MB，超限逐张 toast 并跳过。解码前先读图片头检查像素数，宽×高 > 40 MP 直接拒绝：压缩后很小、解码却巨大的 PNG 不会分配内存。选中后解码成缩略图 chip 排在输入框上方，可逐个移除。
- 输入框的 `OnPaste` 先尝试 mygo 的剪贴板读图：读到图片就附加，即使剪贴板同时有文字；没有图片且带文字则走普通文本粘贴；没有文字才进入异步后备链。
- 后备链只在 macOS 生效：mygo → `osascript`（先 PNG，再 TIFF 经 `sips` 转 PNG）→ `pngpaste`。每个后备 3 秒超时，临时目录返回前删除；同一时间只跑一次读取，结果只装回发起时的活动 chat。
- 焦点不在输入框时，窗口级 Cmd+V 快捷键兜底附加图片；剪贴板只有文字时静默结束（没有可粘贴的目标）。显式点粘贴按钮时，若没有图片会提示一次。
- 图片格式按字节嗅探，只接受 Messages API 的 PNG/JPEG/GIF/WebP。发送时转成 `claude.Image` base64；占位图片没有字节，会被跳过。字节不写 settings、`jijm.chats` 或 transcript。

**聊天内显示**（`internal/app/chat_images.go`）

- assistant 文本里的本地 Markdown 图片（`![…](path)`）在文字下方显示；`http(s)://`、`data:` 和其它 scheme 不读。相对路径按消息捕获的聊天/项目目录解析，绝对路径保留原目标机器，不依赖当前选中的无关 Run。普通图片链接打开原生图片预览，远端经 hc 取回字节；请求绑定聊天与世代，迟到结果丢弃。
- 每条回复最多解析 8 个图片；缩略图框 320×240，小图不放大。解码在后台 goroutine；结果按路径 + 文件大小 + mtime 缓存，LRU 上限 64 项 / 256 MiB（按压缩文件字节计），超出逐出最久未用。失败后 1 秒再试，方便 worker 正在写文件的情况；超像素的失败永久忽略，不反复报错。
- 活动项目在远端时，Markdown 图片只显示图标 + 路径，不在本机读文件。
- 工具行显示它命令或结果里第一个绝对图片路径的缩略图（各只扫前 8 KiB，命令优先），框 160×120；路径不存在或解码失败时静默不显示。
- 历史回放中的用户图片是占位图标：transcript 只记录「有图片」，不保留 base64；assistant 文本里的本地图片仍可能按上述规则显示。

### 10.8 聊天折叠与队列/错误可见性

- 每帧用 `chatRowsAndKeys` 一次遍历同时生成行与 key，折叠组状态也在这遍收集；List 的 key 查询是 O(1)，行数变化后的锚点查找不再从行首重算。
- 连续 ≥2 条工具调用折叠成一行；单条保持普通行。分组键是第一条的 ID，展开状态在切 chat 和 history replay 后保留；没有任何 chat 再引用该组时清理（`chat_rows.go`）。
- 组标题显示状态图标、工具数和最后一条命令。状态优先级：**任一条失败 > 运行中 > 未知（回放调用没有结果） > 全部成功**（`toolGroupStatus`）。单条工具行同规则：失败、运行中、未知点、成功。
- 展开组后每条调用仍按单条样式显示，包括工具产物图片缩略图。
- **队列**：sidecar 未就绪时发送的内容立即作为用户气泡出现，消息进入该 chat 的 `pending`，sidecar 就绪后按序发送。有 turn 在跑时再次发送会被拒绝，并只提示一次「上一条消息还在处理，稍后再发送」；UI 不显示 sidecar 的队列深度，它只用于避免重启带队列的 sidecar。
- **错误**：sidecar `error`、非正常 `closed`、历史回放失败都会在对话里留下 notice 行（sidecar 错误为错误样式，历史失败为中性样式）；发送失败用 toast。编排器未连接时状态图标的 tooltip 显示 `orchErr`。

### 10.9 run 卡片的人工操作

卡片的每个控件只作用于卡片自己的 run（不是侧栏当前选中的 run）；实现在 `internal/app/worker_actions.go`。

- **刷新屏幕**：重读一次 `terminal.read` 快照。
- **发送消息**：弹窗里 Enter 发送、Esc 取消。发送始终 `force=false`；`blocked` 时 hc 的拒绝原文显示在弹窗和卡片上，人读屏后自己按 Enter/Esc 或回复。GUI 不代答、不自动审批。
- **中断**：`terminal.interrupt`（不是 kill）；`still_working` 如实显示。
- **结束**：`terminal.kill`，先内联确认。
- **移除**：`terminal.rm`，先内联确认，且只对非 live 可用；live 时按钮禁用，旁边用锁图标说明「先结束再移除」。
- **打开终端**：选中该 run 并切到检查器 Terminal 页，由该页的 attach 流接管。
- **Enter / Esc**：`terminal.keys`，等同人在终端里按键。
- 每个会改变终端的操作（发送、中断、按键、结束、移除）完成后立即 `terminal.list` 对账，和 30s 兜底走同一条快照路径；卡片不会停在 hc 已经离开的状态。读取屏幕和打开终端不改变终端状态，只重读或挂接。
- 同一个 run 同时只允许一个操作在跑，期间它的按钮禁用；失败原文留在卡片上，直到下一次操作替换。

### 10.10 聊天内搜索

实现在 `internal/app/chat_search.go`。搜索的是当前 chat 的对话内容，和侧栏过滤框（10.1）是两套东西。

- **打开**：Cmd+F 在窗口层注册，焦点在输入框、按钮或终端时都能打开；查找栏在 chat 头部下方，输入框自动取得焦点。查找栏已打开时再按 Cmd+F 只把焦点拉回输入框，查询不变。
- **匹配范围**：只匹配活动 chat 当前渲染的行——用户 / assistant / notice 的文本，工具行的命令 detail（`ToolDetail`；结果摘要 `ToolSummary` 只作为悬浮提示，不参与匹配）；折叠组只要任一调用命中就算命中（10.8）。查询去首尾空白后做大小写不敏感的纯子串匹配；没有正则，不搜图片，不跨 chat。
- **计数与导航**：右侧显示 n/m；查询为空时不显示计数，无匹配显示 0/0。Enter 或 ↓ 按钮下一个、↑ 按钮上一个，两端循环，并把列表滚到匹配行中间。
- **重算**：行每帧重建（流式回复、折叠组展开），匹配在画查找栏时按当帧的行重算。行位置变化时按行 key 跟随已选匹配；该行消失则把 cursor 夹进新列表范围。
- **跨 chat**：查找栏保持打开时切换 chat，查询保留，匹配重算成该 chat 的行并滚到它记住的那一行；每个 chat 的选择按行 key 记，不退回第一个。输入新查询会清掉所有 chat 的记住项，从当前 chat 的第一个匹配开始。
- **关闭**：Esc 在输入框和窗口 overlay 都接，焦点停在哪都能关。关闭后匹配与计数清空，查询保留供下次 Cmd+F；关闭后再打开从第一个匹配开始。关闭时把焦点交回 composer。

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
- 远端 `cwd` 用绝对路径（GUI 不展开 `~`，路径来自目录选择器）；远端模板在该机器的 config 目录。
- 模板安装（可选，需用户点击）：GUI 用 `file.write --on box ~/.config/herdr-core/templates/jijm-claude.md` 写入内置模板；绝不静默改远端配置。

### 11.1 远程能力矩阵

核心原则：**本机 core 是唯一入口，远端能力都通过 `on` / `box/t7` 复用同一套 hc API。** Git 优先绑定当前项目、Files 优先绑定选中的 Run，都用目标的 `host` + `cwd`；Terminal 绑定选中的 Run；Shell 在启动时按项目（优先）或 Run 定目标；Browser 属于本机。

```
Git / Files 面板 ──hc connect──▶ 本机 core ──SSH/Tailscale──▶ 远端 core ──exec/file──▶ 远端仓库/文件
终端面板       ──hc connect──▶ 本机 core ──relay──────────▶ 远端 core ──attach──────▶ 远端 TUI
Shell 面板     ──hc connect──▶ 本机 core ──relay──────────▶ 远端 core ──run/attach──▶ 远端 shell
Browser(本地)  ──mygo WebView───────────────────────────────────────────────────▶ 本地网络
Browser(远端)  ──Tailscale Serve / ssh -L─────────────────────────────────────────▶ 远端 dev server
远程投屏       ──VNC / OS 屏幕共享 / CDP（独立传输，不经 hc）──────────────────────▶ 远端桌面
```

| 能力 | 状态 | 机制 | 限制 |
|---|---|---|---|
| 远程终端 send / read / keys / interrupt / wait | v1 | `terminal.*` + `box/t7` | 依赖本机 core 与远端 core 的连接 |
| 内嵌真实远程 TUI | v1 面板 | `terminal.attach` framed stream；本机 core relay | 与本地同一路径；有延迟/带宽成本 |
| Shell（自有终端） | v1 面板 | `terminal.run` + `terminal.attach`；label `jijm.shell=1` + `jijm.shell.scope` | 每个项目/聊天作用域一个，绑定解析后的 machine + cwd；quit 时保留，下次启动按 scope label 找回，显式重启/关闭才 kill + rm |
| Git status / diff --stat / log | v1 面板 | `machine.exec --on box --cwd <cwd> git --no-pager ...` | 只读；写操作交给 worker |
| 文件浏览（列目录） | v1 面板 | `machine.exec --on box ls -1Ap -- <dir>` | 只读；不能越过 Run 的 cwd / 项目根 |
| 文本文件显示 | v1 面板 | `file.read --on box <path>` | 只读；预览 512 KB，含 NUL 视为二进制 |
| 文本文件编辑 | 已实现 | 目标机器 Python 3 helper | UTF-8、≤128 KiB；内存草稿，版本检查后保存；不同步，外部不守锁写入仍可能竞争 |
| Claude transcript 回放 | v1 | 本机只读尾部 8 MiB（`ReadAt`）；目录按 sidecar cwd 编码 | 失败留一条提示；瞬时错误可重试 |
| Browser（外部网站） | v1 面板 | mygo `ui.WebView`（本机内核） | 与远端无关；页面只在真实窗口渲染 |
| Browser（远端 dev server） | 需额外通路 | Tailscale Serve / `ssh -L` 转发，或远端 headless + CDP | hc 不做端口转发；GUI 不管 Tailscale |
| 远程投屏 / 远程桌面 | M6 | VNC / OS 屏幕共享 / CDP | 独立认证与加密，不塞进 hc |
| 远程文件实时监听 | 可选 | 轮询 `machine.exec` / worker | hc 没有 file watch API |

**Browser 的边界**：Browser 面板永远是**本地**的：内核是本机系统 WebView（mygo `ui.WebView`），不是远端浏览器。它能打开什么，取决于本机网络能到达什么；远端 dev server 要么由 Tailscale Serve / SSH 转发暴露，要么用远端 headless browser 做截图流。GUI 不接管端口转发，也不把 hc 当浏览器协议。

**远程终端的边界**：`terminal.attach` 的地址就是 `box/t7`；本机 core 负责 relay，GUI 不写第二套 SSH/PTY。远端终端和本机终端在同一个 `terminal.list` / `events.subscribe` 里，接 attach 只是多一条 framed 流。

### 11.2 iOS 伴生应用：QUIC + 端到端加密

桌面 jijm 仍是唯一的状态所有者；iPhone 只是一块**活的投影**。桌面进程内嵌 `internal/remote` QUIC 服务端（默认关闭，端口 47800），手机通过 QUIC 连回桌面，看到并操作同一批聊天、审批、运行和终端。手机不缓存业务状态，也不重放 hc 逻辑。

**组件**

- `internal/remote`：监听、配对、TLS、`Backend` 接口、协议循环、版本化推送。
- `internal/app/mobile.go`：`*App` 实现 `Backend`；所有方法经 `post` 在 UI 线程执行，只读内存或启动异步工作，绝不在 UI 线程做 hc/网络/文件 I/O。终端文本走 `RequestTerminal` + 缓存，慢速远端不冻结桌面 UI。
- `ios/JijmMobile/Net/`：`NWProtocolQUIC` 传输、证书固定、PSK 握手、加密帧、请求/响应与事件流。

**传输与安全**

- QUIC，ALPN `jijm/1`，TLS 1.3；服务端用自签 ECDSA P-256 证书，手机固定证书 DER 的 SHA-256 指纹，不依赖系统信任链。每条连接一条双向流；最多 16 条并发连接，空闲 120s、keepalive 10s、握手 5s。
- 配对链接 `jijm://pair?...` 携带设备 id、主机、端口、证书指纹和每设备 32 字节 PSK；桌面设置里显示二维码，也可复制链接。PSK 只存在于桌面 `mobile.json`（0600）和手机 Keychain，**从不上线**。
- 握手：客户端 `hello` 带 nonce 和 HMAC-SHA256 证明；服务端 `welcome` 带回 nonce 和证明。双方用 HKDF-SHA256 派生 `c2s` / `s2c` 两把会话密钥。
- 握手后每个帧是 `[u32 LE 长度][ChaCha20-Poly1305 密文+tag]`；nonce 由方向字节 + 11 字节大端计数器组成，AAD 是方向字节。乱序、重放、篡改、超长帧一律断开。这就是 TLS 之上的应用层端到端加密：即使将来加入中继或 TLS 终止点，内容仍不可读。
- 已知限制：PSK 是静态的，不提供前向保密；v1 接受。握手失败立即关闭且不解释原因；每 IP 每分钟最多 10 次握手。

**协议**

- 手机 → 桌面：`chat.open/close/send/new`、`approval.resolve`、`run.interrupt`、`terminal.watch/unwatch`、`shell.status/start/restart/watch/unwatch/input/keys`、`shell.attach/raw/resize/detach`、`ping`。
- `chat.send` 可带 0–4 张图片（`images: [{name, media_type, data}]`，`data` 为 base64）；只接受 PNG/JPEG/GIF/WebP，单轮解码后总计 ≤600 KiB，base64 后仍装进一个加密帧。文字可为空，但文字与图片不能同时为空；桌面把字节留在内存，用户行再通过 `chat.image` 取回。
- 桌面 → 手机：`chats`、`runs`、`projects`、`chat`、`terminal`、`shell`、`shell.frame`、`hello`、`notice`，均带版本；`chat.open` 后立即回一条聊天全量快照。
- 快照上限：聊天最近 200 条、文本 16 KiB、工具摘要 2 KiB、终端 64 KiB、Shell 文本 64 KiB、单帧 1 MiB。
- **个人 Shell（桌面“open shell”抽屉）**：`shell.status` 返回 `{state, status, host, cwd, running}`；`state` 为 `none|starting|connected|reconnecting|exited|failed`，`status` 是桌面原有的中文状态句，`running` 只在 `connected` 时为 true。`shell.start` / `shell.restart` 分别等同桌面启动和重启（`shell.start` 幂等），返回同一状态投影。`shell.watch` 返回同一投影再加 `text`、`at_ms`，并把这个连接标记为 Shell 镜像；之后服务端推送 `shell` 事件 `{state, status, host, cwd, running, text, at_ms}`，最多每 500ms 一次，只在文本或状态变化（或 resync）时发。`text` 来自桌面模拟器的纯文本 `Text()`，最多 64 KiB、保留尾部。
- **个人 Shell 的终端串流（`shell.attach`）**：`shell.attach {cols, rows}` 让这个连接改收 VT 帧；`{0, 0}` 表示沿用桌面屏幕当前尺寸。桌面用 `terminal.Mirror` 把抽屉自己的模拟器映射成 VT 序列，返回 `{cols, rows}`（帧绘制时的尺寸），之后按发布节拍（≤10Hz，且两次之间至少 50ms）推送 `shell.frame {data, cols, rows, at_ms}`：`data` 是 base64 的原始字节，超过 192 KiB 的帧（首次附着或尺寸变化时要重画整个回滚缓冲）拆成连续多条事件，客户端终端按一个字节流读入，只有第一条带尺寸。因此客户端看到的是桌面模拟器的同一屏幕：颜色、光标、回滚、全屏程序的备用屏幕和程序设置的模式。`shell.raw {data}` 把终端产生的字节（按键序列、括号粘贴）写进 Shell 的 pty，单条 ≤4 KiB；`shell.resize {cols, rows}` 让桌面屏幕（连带 pty 的 SIGWINCH）取客户端布局的尺寸；`shell.detach` 释放该连接的镜像，连接断开时服务端也会释放。附着期间服务端不再读取模拟器文本，只推状态投影（`text` 为空），所以老客户端不受影响。`shell.attach` 由 `internal/remote.ShellBackend` 这个可选接口提供，没有它的宿主（旧版本、`cmd/jijm-remote-fixture` 之类的假宿主）返回 `unsupported`，客户端继续用 `shell.watch` 的纯文本投影。
- `shell.input {text, enter}` 把 UTF-8 文字写进 Shell 的 pty（`enter` 追加 `\r`），单次文字 ≤4 KiB；`shell.keys {keys}` 复用 `terminal.keys` 的具名键（≤8 个，`enter`/`esc`/`tab`/方向键/`ctrl+*`），由桌面映射成 ANSI 字节。Shell 不在 `connected` 时两者都返回 `not_ready`。
- **Shell 兼容边界**：桌面自己的远端聊天（抽屉和 Terminal 标签页里的宿主 Shell）附着 `shell.attach`，画的是真正的终端：颜色、光标、回滚、全屏程序和尺寸协商都在。旧客户端看不到 `shell.attach`，继续收到纯文本投影；旧宿主或无法镜像的屏幕返回 `unsupported`，客户端退回同一份纯文本投影，所以两个方向都能互通。手机端 v1 仍只显示纯文本屏幕（`shell.input` 与具名键）。`shell.input` 等于以该机器登录 shell 的权限执行文字，只有已配对设备能调用，权限与桌面抽屉本身相同。
- 服务端每 100ms（最多 10Hz）比较 JSON 字节后只推变化；每连接 256 帧有界队列，溢出丢旧帧并置 `resync`，下一次推全量。

**重连与生命周期**

- 手机状态机 `unpaired → connecting → authenticating → ready → reconnecting → failed`；断线按 0.5/1/2/4/8s 指数退避加抖动，回到前台立即重试，成功后重新 `chat.open` / `terminal.watch`。
- 断线期间保留缓存，顶部显示 `未连接 · 正在重试`；桌面退出或服务端重启后自动恢复，不重复消息。
- 桌面设置开关关闭、App 退出或重置配对都会 `Stop` 服务端并断开旧连接；证书和设备列表持久化，重启桌面后手机可自动重连。

**v1 边界**：终端只读；不含 Git / Files / Browser / 推送；图片字节不进快照，只按需传输：`chat.image` 单张取回、`chat.send` 单轮最多 4 张且解码后总计 ≤600 KiB，两者都不经过版本化推送；一次只订阅一个聊天；默认不监听公网，需要同一局域网或 Tailscale；桌面 App 必须在运行。iOS 端零第三方依赖，Go 端只新增 quic-go 与 go-qrcode。

**测试夹具**：`cmd/jijm-remote-fixture` 用真实的 `internal/remote` 服务端、配对和加密提供固定的聊天/运行/终端/审批/个人 Shell 内容，打印一条配对 URI；它的假 Shell 会回显输入并给出 `ran: <command>` 的固定输出，具名键留下 `^C` 一类可见标记。`ios/Scripts/sim-use-smoke.sh` 启动它、用 `simctl openurl` 注入配对，断言真实 QUIC 路径上的聊天、发送、审批、终端、Shell 输入、离线横幅和重连。它不依赖 hc，也不影响桌面状态。

---

## 12. 行为边界与已知限制

这些是当前已合并代码的真实边界，不是路线图。

- **图片**
  - 只接受 PNG/JPEG/GIF/WebP；单张 5 MB、composer 总计 10 MB，宽×高最多 40 MP。超限逐张提示并跳过。
  - 聊天里的图片解码结果按 LRU 缓存，最多 64 项 / 256 MiB；超像素的文件不再重试。
  - 剪贴板后备链只在 macOS 生效（`osascript`，再 `pngpaste`）；每个后备 3 秒。没装 `pngpaste` 时链路到此为止。
  - 无焦点的 Cmd+V 只附加图片；剪贴板只有文字时没有可粘贴的目标，静默结束。
  - assistant 回复最多解析 8 个本地 Markdown 图片；`http(s)` / `data:` 不读。远端项目只显示图标与路径。
  - 工具图片只扫命令与结果的前 8 KiB，取第一个绝对路径；远端 Run 的路径在本机不存在，因此不显示。
  - 历史回放中的用户图片是占位图标，不能再次发送；transcript 不保留字节。
  - 图片字节只在内存和发往编排器的消息里，不写 settings、`jijm.chats` 或 transcript。
- **Chat**
  - 消息不持久化，只有 `jijm.chats` 元数据；删除 chat 会丢掉内存消息与草稿。
  - 历史回放只对还没有 `hist:` 行和失败提示的 chat 生效，run 卡片不算行；读期间输入的 live 行不阻塞回放，回放行排在它们之前并去重。只读本机文件尾部 8 MiB，被切掉的第一行丢弃。瞬时失败可重试，transcript 缺失不再重试。
  - 编排器及其 transcript 始终在本机；项目目录名按 Claude Code 的 UTF-16 code unit 规则编码，编码前先解析符号链接。远端项目的 sidecar 用 jijm 的 cwd，transcript 也记在该 cwd 的目录下，不从远端读取。
  - 有 turn 在跑时发送会被拒绝（一次 toast），不会排队成下一 turn。
  - chat/项目名称最多 64 字符；空名拒绝。
  - 聊天内搜索只搜活动 chat 已渲染的行，纯子串、大小写不敏感，不搜图片、不跨 chat；查询不写 settings，关闭后只保留查询、不保留匹配。
- **Git**
  - 只读。每次 diff/stat/commit/全部改动最多 1 MiB 与 2000 行；hc 自身的 stdout 截断也会标记。
  - status/log 不套这两个限制，但受 hc 截断标记；log 最多 200 条。
  - untracked 目录无法 diff，只显示 note；二进制、纯重命名/模式变化也只显示 note。
  - commit diff 固定对第一父提交；根提交回退 `git show --root`。
  - worktree 选择器只在仓库有多个 worktree 时出现。
- **Files**：编辑依赖目标机器 Python 3，限不含 NUL、≤128 KiB 的 UTF-8 文本；草稿只存内存。搜索限 5000 项 / 16 MiB / 200 命中，固定排除、不读取 `.gitignore`。保存有版本检查、锁和临时替换，仍存在不守锁外部写入的 TOCTOU 边界（见 10.5）。图片预览上限 5 MB / 40 MP；远端图片经 `machine.exec base64` 读取，失败或截断保留二进制占位。目录列表与路径选择器只构建可见行。
- **Shell**：每个 App 一个，启动时固定 machine + cwd；切换项目/Run 不会改目标，必须重启。它不是 worker，不经过编排器。
- **设置**
  - 只写本地 `settings.json`；hc / Node 路径必须是本机可执行文件，sidecar 路径必须是本机文件，只能通过选择器或自动检测写入，不能手填。
  - 启动前或停止中改 hc 路径要重启；运行中改路径立即重连。Node/sidecar 路径始终要重启后生效。
  - 模型变化只替换空闲 sidecar；正在跑的 turn 到 `turn_end` 才换，sidecar 队列非空时延后。
  - 通知开关同时约束编排器 turn 结束和 worker `blocked/error/lost/removed` 通知；App 在前台时都不弹。
- **文档**：`jijm.projects` / `jijm.chats` 单个文档上限 1 MiB；CAS 冲突最多合并重试 3 次，同一 id 双方都改以远端为准，远端已删的条目不会因本地编辑复活。
- **Terminal**：传输断线自动重连 3 次（1s/2s/5s），之后需手动重试；程序退出不自动重连。
- **run 卡片**：操作只作用于卡片自己的 run；移除只对非 live 可用，结束与移除都要内联确认；发送永不 `force`。
- **Browser**：永远是本机 WebView，不跟随远端；页面只在真实窗口渲染。
- **队列**：UI 不显示 sidecar 队列深度；`pending` 只用于 sidecar 就绪前的消息。

---

## 13. 安全边界

- **hc API 等于该账户的 shell 权限**（官方文档明确）。不要暴露 socket，不要把 `hc connect` 转发到不可信网络。
- GUI 只连本机 core；远端走 hc 的 SSH machine 层。Tailscale 不替代 SSH 认证。
- 编排器是最高权限组件：
  - Claude：每个 chat 可选 `dontAsk` / `default` / `acceptEdits` / `plan` / `auto`；无论哪种模式，预授权集合都只有 `Bash(hc:*)`、`Bash(hc *)` 和 `jijm_browser` 的 `open`/`read`/`screenshot`/`click`/`type`/`keys`/`scroll`/`wait`/`navigate`/`eval` 工具，其它能力只能通过聊天内的一次性审批获得，用户 MCP 工具始终硬拒绝。不提供 `bypassPermissions`。
  - 审批由 `permissionPrompts: "host"` + `canUseTool` 实现；批准返回 `user_temporary` 且不写 `updatedPermissions`，拒绝返回 `user_reject`。GUI 不自动批准；只有人在卡片上明确点「允许一次」才放行当次调用。
  - 后续 `jijm mcp` 可把能力面收窄到固定工具集。
- worker 的权限由 worker 自己决定（claude/codex/pi 的配置）。GUI **不自动审批**任何 `blocked`；只展示、只转发人的明确操作。
- `force` 发送、`kill`、`rm`、`workspace/machine` 变更都必须是显式用户动作。
- hc 的 state 可能含密钥/输出；按私有目录对待。

---

## 14. 失败模式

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

## 15. 里程碑与验收

### M0 — Chat 壳 + 只读观察

- `hc connect` 客户端（RPC + events），`terminal.list` / `events.subscribe`。
- mygo Chat 壳：Sidebar Runs 列表 + 空对话区；状态以卡片形式呈现。
- 验收：打开 GUI 看到本机 + 远端终端；worker 状态变化 2s 内反映；GUI 重启后列表一致。

### M1 — 手动控制

- `terminal.read` / `send` / `keys` / `interrupt`；从新建 worker 表单用模板启动一个 worker；label 正确。
- 验收：启动 `claude`/`codex`/`pi` 任一 worker，发任务，观察 `working → done`；`blocked` 显示且不自动处理。

### M2 — Claude 编排器（官方 SDK sidecar）

- Claude sidecar；一个长 turn 启动 2 个 worker、等待、读取、汇总；通知；resume。
- 验收：turn 中杀掉 GUI，worker 继续；重启后 resume 并能看到同一批终端。

### M3 — 远程 Machine + 远程面板数据通路

- `machine.list`；远端模板预检/安装；Git / Files 面板用 `--on` 指向远端。
- 验收：在 `box` 上跑一个 worker；`machine.exec --on box git diff --stat` 和 `file.read --on box` 在面板里正确显示；远程断网恢复后状态对账正确。

### M4 — 真实 TUI（已实现）

- `terminal.attach` framed 流 + mygo terminal 插件，Terminal 页可输入；锁定为 observe 只读；远端同样走本机 core 的 relay。
- 未做：`jijm mcp`（把 hc 收窄成固定工具集）；编排器“自动醒来”的监督器（事件 → 注入新 turn），必须带去重和显式开关。

### M5 — 检查器面板（已实现）

- 右侧检查器：Git / Terminal / Files / Browser / 记忆 六个图标页；Git 优先项目，Files 优先选中的 Run，Shell 启动时项目优先。
- Git 只读（status / diff --stat / log / per-file / commit / 全部改动 / worktree，渲染用 `ui.Table` / `editor.DiffView`）；Files 只读浏览（`ls -1Ap` / `file.read`）；Browser 用 mygo WebView，只在真实窗口渲染；Shell 是自己的 hc 终端。
- 验收：面板只读不落库；断开远端时面板失败但 Chat/worker 不受影响。

### M5.1 — 图片、设置与 chat 工作流（已实现）

- composer 图片附件（本机选择器、剪贴板粘贴、无焦点 Cmd+V 后备链）；消息气泡、assistant Markdown 图片与工具产物缩略图；历史回放用户图片占位。
- 设置弹窗：模型、主题、通知开关、hc / Node / sidecar 路径（只读 + 选择器 + 自动检测）；原子写本地 `settings.json`。
- chat 重命名、删除确认与影响说明、侧栏过滤；Git 的 per-file / commit / 全部改动 / worktree 选择。
- 验收：图片不落盘；设置在下次启动保留；删除 chat 不杀 worker；远端项目不尝试加载本机图片。

### M6（可选，独立传输）

- 远程投屏 / 远程桌面：不经过 hc；用 VNC / OS 屏幕共享 / CDP 等独立传输，GUI 只做查看器。
- 前提：该传输自己解决认证和加密（Tailscale 只提供网络）；不在 hc 的 terminal 模型里硬塞桌面流。

---

## 16. 每个新功能的自检示例

| 需求 | 极简答案 | 不做什么 |
|---|---|---|
| 聊天式 UI | Chat 主视图 + 内联 run 卡片；chat tab 只切换会话 | 不做仪表盘、不做多页面路由 |
| 浏览器 | mygo WebView 放在单独的检查器页 | 不为浏览器把整个应用变成 WebView |
| Git | `machine.exec --on ... git ...`，只读；用 `ui.Table` / `ui.Text` | 不引 Git 库、不在 GUI 做交互式 rebase |
| 文件浏览 | `file.read` + `machine.exec ls`；只读预览 | 不做文件同步、本地缓存、远端监听、写文件 |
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
| 真实终端 | `terminal.attach` framed 流（本机/远端同一接口）+ mygo terminal | 不重造终端 |
| 多编排器并行 | v1 不支持（只有 Claude） | 不做多引擎会话路由 |

---

## 17. 一句话总结

**Chat 是入口；hc 负责“活得久、看得见、够得着”；mygo 负责“看得懂、点得到”；Claude 负责“决定下一步”。三者之间只有一条契约：hc 的 terminal + events + labels/docs。**
