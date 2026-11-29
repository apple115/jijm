# jijm 架构

> **状态：2026-11-29 重写。本文只保留仍被代码和 `tools/archcheck` 强制执行的约束。**
>
> 原文 1250 行描述的是「Claude 编排器跑在随 .app 分发的 Node/Bun sidecar 里，用官方
> Agent SDK」。这个实现已经不存在了：`internal/claude` 直接驱动
> `claude -p --input-format stream-json`，**没有 sidecar，没有 Agent SDK**。
> 旧文其余章节（系统图、组件清单、接口契约、数据模型、长任务模型、里程碑）描述的都是
> 那个已经消失的系统，已整体删除。
>
> 代码注释里仍能看到 `architecture.md §5` / `§8.4` / `§9.3` / `§10.2` 这类引用：
> 那些是历史记录，指向已删除的章节，不要再去查。本文只保证 **§0** 和 **§4.1** 两节
> 有效，因为 `tools/archcheck` 的 `archaxiom` 和 `uithread` 两个分析器按这两节工作。

jijm 是一个 Chat 形式的 mygo 原生 GUI：对话是主线程，worker 的启动、状态变化、结果和
审批请求作为卡片嵌在对话里。右侧检查器里的 Git / Terminal / Files / Browser 是跟随当前
项目或 Run 的辅助面板，不是另一个应用。

---

## 0. 极简公理

每加一个功能，先回答这 5 个问题。答不上来就不要加。

1. **hc 已经能做的，不重写。** 终端生命周期、状态、事件、远程机器、文件读写、模板、持久化，hc 都有。
2. **能用 CLI 做完的，不加 GUI 代码。** 编排逻辑是 agent 的事，不是 UI 的事。
3. **需要真实 TUI 交互的，接 `hc attach` 的 framed 流，用 mygo 的终端组件渲染。** 不重造终端。
4. **新增状态存储 / 守护进程 / 网络监听 / WebView 之前，必须先证明现有 label + doc + 文档服务不够。**
5. **UI 只用 mygo 原生组件。** 已有的（Chat 文本/Markdown、列表、表格、输入框、编辑器、
   DiffView、终端、Tree、Split、WebView…）一律直接用；不引第三方 UI 库、不写 HTML/JS 界面。

### 0.1 被 `archaxiom` 强制的两条（改这两条要同步改 `tools/archcheck/rules`）

- **无本地数据库引擎。** 不 import `database/sql`、sqlite、bolt、badger、pebble 等。
  运行态的唯一真相是文档（`internal/doc`）与宿主上的文件；本地只存窗口偏好、选中项、
  会话 id 这类可直接丢弃的东西。
- **无未授权的网络监听。** 只有 `internal/remote`、`internal/sshlogs`、
  `cmd/jijm-remote-fixture` 三个包可以 `net.Listen`。新增监听入口必须往
  `rules.ListenAllowedPackages` 里显式登记，并且是真的需要。

---

## 4. 组件

### 4.1 线程规则（被 `uithread` 强制）

mygo 的 UI 元素、handle、以及除 `Window.Update` 以外的 Window 方法**只能在 UI 线程用**。

- 所有 I/O 在 goroutine；结果通过 `Window.Update` 回到 UI 线程。
- 不在 goroutine 里持有或修改 `ui.Element` / `ui.Handle`；只传普通数据和 `Services`。
- 列表项用稳定 key（`ItemKey`），保证重绘不丢选中和滚动。
- 消息列表用稳定 ID（turn / 序号），流式输出只更新最后一条，不重建整个列表。

### 4.2 真实的分层

`tools/archcheck` 的 `layerdep` 与 `forbidimp` 按这张表检查，新增包必须登记到
`rules.PackageLayers`，否则架构边界会被静默绕过。

| 层 | 包 | 职责 |
|---|---|---|
| L0 domain | `internal/doc`、`internal/localsync`、`internal/transcript`、`internal/review`、`internal/bot`、`internal/memory`、`internal/blobstore`、`internal/migrate`、`internal/model` | 纯模型与存储格式，不碰 mygo、不起进程 |
| L1 usecase | `internal/core` | mygo-free 的业务核心：项目、聊天、bot 运行时、看板 |
| L2 infra | `internal/chatengine`、`internal/claude`、`internal/host`、`internal/remote`、`internal/localstore`、`internal/hc`、`internal/git`、`internal/github`、`internal/mobilehost`、`internal/fsutil`、`internal/platform`、`internal/layerfs`、`internal/screencast`、`internal/sshlogs`、`internal/workflow` | 子进程、传输、外部 CLI、宿主接口 |
| L3 delivery | `internal/app`、`cmd/*`、根包 | GUI 外壳与接线 |

### 4.3 一次聊天 turn 的实际路径

```text
app/chat_executor.go
  ├─ chatengine.Claude ──▶ internal/claude  (claude -p --input-format stream-json)
  └─ 其他引擎      ──▶ internal/chatengine (codex app-server / pi rpc / agy acp)
        │
        ▼  chatengine.Event / claude.Message
app/chat_exec.go  ──▶ localstore ──▶ doc.ChatDoc（HLC + 只追加 TextChunk）
        │
        ▼
端侧（桌面 / jijm-host / iOS）按文档版本 tail
```

已知问题：**Claude 走的是独立的一条驱动路径**，`chatengine.Find` 明确拒绝
`Claude` 这个 id，所以每个引擎特性（流式、resume、图片、模型、effort、审批）目前
各写了两遍。收敛成单一 Engine 接口是待办，不在本文描述范围内。

### 4.4 项目 Bot

`core.BotRuntime` 是生命周期层，`internal/bot` 是原语层（durable inbox、follow-up
timers、串行 run 调度、quiet outbox）。两者都不拥有 goroutine，由调用方用
`Enqueue` / `Tick` / `DispatchOutbox` 驱动，所以「事件活过重启，但应用关掉就不干活」。

`internal/mobilehost/bot_runtime.go` 只是 `core.BotRuntime` 的 wrapper，不是重写。

已知问题：12 个 bot 工具写了两份 —— `internal/app/bot_tools.go`（2249 行）与
`internal/mobilehost/bot_tools.go`（1866 行），差异只在工具作用域的数据源
（GUI 内存 / localstore）。下沉成一份 + 两个 `ScopeResolver` 是待办。

### 4.5 宿主抽象

`internal/host` 是 interface，`local.go` 与 `remote.go` 两个实现；`internal/remote`
把同一套接口搬到加密连接上（`hostfiles.go` / `hostgit.go` / `hostgithub.go` /
`hostprojectterminals.go` 是 wire 侧的 handler）。这一层的形状是对的，新增能力应该
加在 interface 上，而不是在 `internal/app` 里再写一条本地/远程分支。
