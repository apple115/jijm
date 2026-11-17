# chat.interrupt 的 TLA+ 协议模型

本目录只有建模产物，不改动任何产品代码、测试、`ios/` 或 `cmd/`。

- `ChatInterrupt.tla` —— 模型（1 个 host、3 个 client、1 个 chat 的当前轮）
- `ChatInterrupt.cfg` —— 稳定链路配置（`CONSTANT Churn = FALSE`）
- `ChatInterruptChurn.cfg` —— 允许断线/重连的配置（`CONSTANT Churn = TRUE`）
- `run.sh` —— 下载 TLC 并跑完两个配置（可重复执行）
- `.gitignore` —— 忽略 `.bin/`（以及 TLC 的 `states/`）

## 这个验证证明了什么，没有证明什么

TLA+ 验证的是**协议模型**：谁拥有状态、谁能观察什么、请求被接受/拒绝后双方各处于什么状态、投影滞后会带来什么后果。它**不证明** Go/Swift 代码逐行符合模型——模型里没有字节流、没有 JSON、没有锁、没有 Swift 的 actor 调度。代码与模型的符合性由下面第 2、3 节的逐条对照表、以及既有测试承担：`internal/app` 的 `TestRemoteChatComposerStopReady` / `TestRemoteChatComposerDrawsStop` / `TestRemoteChatLiveInterrupt` / `TestRemoteChatReconnectForgetsStaleRuns` / `TestMobileInterruptFailureNotice` / `TestMobileInterruptBusyNotice`、`internal/remote` 的 `TestServerChatInterrupt`、iOS 的 `JijmClientTests.testInterruptChatRequestCarriesChatID` / `testInterruptChatWhileNotReadyThrowsNotConnected`、`AppModelTests.testInterruptChatCallsClientExactlyOnce` / `testInterruptChatOfflineSetsNotice`，以及 `ios/Scripts/sim-use-smoke.sh` 里对 `chat.composer.stop` 的 smoke（点停止 → `中断这次运行？` → 行回到 settled、按钮消失）。

模型的结论：三个客户端用的是**同一个 RPC（`chat.interrupt`，唯一参数 `chat_id`）**，而 host 的接受/拒绝只看**它自己的轮状态**，不看客户端的投影；因此"投影说 running 而 host 已经 idle"这种滞后只会导致 `not_ready`（不改变 host），而"两个客户端几乎同时点"只有先到的那个拿到 `ok`，另一个必然是 `not_ready`。这两条是本模型的主要不变量（`RejectedStaysIdle`、`AtMostOneAcceptedPerTurn`）。

## 1. 模型概要

状态变量（对应实现里的概念）：

| 变量 | 取值 | 含义 | 实现对应 |
| --- | --- | --- | --- |
| `hostTurn` | `idle` / `running` | host 自己的轮状态 | `c.sending` / `c.orchWorking` / `c.orch != nil` |
| `hostRow` | `running` / `done` / `interrupted` | host 发布的聊天文档里 assistant 行的 exec state | `ExecState` / `itemStatus` |
| `view[c]` | `none` / `running` / `done` / `interrupted` | 客户端**投影到**的行（可任意滞后于 `hostRow`） | Mac `link.snapshot.Items[].ExecState`；iOS `messages(for:)[].itemStatus` |
| `online[c]` | `BOOLEAN` | Mac: link 存在且 `remoteChatOnline` 且 `projected()`；iOS: `isChatHostReady` | 见第 2 节 |
| `pending[c]` | `BOOLEAN` | `chat.interrupt` 在途 | `link.Call(...)` / `await client.interruptChat` 未返回 |
| `lastReply[c]` | `none` / `ok` / `not_ready` | 最近一次 RPC 的结果 | `nil` 返回 / `not_ready` 错误码 |
| `phase` | `work` / `quiet` | quiet 之后 host 与网络都不再变化，只剩客户端追投影 | 无代码对应，是观测窗口 |

`Clients == {"mac", "phone", "pad"}`。`phone` 与 `pad` 在模型里是两个独立的 client 实例，仅仅因为**两个客户端可以在同一个 host 上竞争**；它们代表的仍然是**同一份 Swift 实现**（同一个 `ChatView`、同一个 `AppModel`、同一个 `JijmClient`），不是两套代码。

### 动作

| 动作 | 守卫 | 效果 |
| --- | --- | --- |
| `StartTurn` | `phase = "work"`、`hostTurn = "idle"` | `hostTurn`、`hostRow` 都变 `running`；清空所有 `lastReply`（这是让"拒绝发生时的 host 状态"可检查的建模手段） |
| `FinishTurn` | `phase = "work"`、`hostTurn = "running"` | `hostTurn` 变 `idle`、`hostRow` 变 `done`（自然结束） |
| `Tap(c)` | `phase = "work"`、`online[c]`、`view[c] = "running"`、`~pending[c]` | `pending[c] := TRUE`——三个客户端各自的按钮谓词 |
| `RespondOk(c)` | `phase = "work"`、`pending[c]`、`hostTurn = "running"` | `pending[c] := FALSE`、`lastReply[c] := "ok"`、`hostTurn := idle`、`hostRow := interrupted` |
| `RespondNotReady(c)` | `phase = "work"`、`pending[c]`、`hostTurn = "idle"` | `pending[c] := FALSE`、`lastReply[c] := "not_ready"`，host 状态不变 |
| `Sync(c)` | `online[c]`（**不受 `phase` 限制**） | `view[c] := hostRow`，可以发生在任意时刻，也可以长期不发生 |
| `Disconnect(c)` | `phase = "work"`、`online[c]`、`~pending[c]` | `online[c] := FALSE`、`view[c] := "none"`（只在没有 RPC 在途时允许断开） |
| `Reconnect(c)` | `phase = "work"`、`~online[c]` | `online[c] := TRUE`（`view[c]` 仍是 `none`，等 `Sync`） |
| `Quiesce` | `phase = "work"`、没有任何 `pending[c]` | `phase := "quiet"`；此后 host 与网络都不再变化，只剩 `Sync` |

`Init` 让 `view[c]` 取遍 `Views`，所以初始化时投影就已经可以任意滞后（甚至"客户端看到 running、host 其实 idle"）。

公平性：`WF_vars(Quiesce)`、每个 client 的 `WF_vars(RespondOk(c) \/ RespondNotReady(c))`、每个 client 的 `WF_vars(Sync(c))`。

### 检查的性质

不变量（两个配置都检查）：

- `TypeOK`
- `HostRowMatchesTurn`：`hostRow = "running" <=> hostTurn = "running"`
- `AcceptedSettles`：`(\E c : lastReply[c] = "ok") => hostRow /= "running"`（拿到 ok 之后、下一轮 `StartTurn` 之前 host 不会再是 running）
- `RejectedStaysIdle`：`\A c : lastReply[c] = "not_ready" => hostTurn = "idle"`（拒绝只可能来自"轮已经不在了"）
- `AtMostOneAcceptedPerTurn`：`\A c1, c2 : lastReply[c1] = "ok" /\ lastReply[c2] = "ok" => c1 = c2`（同一轮最多一个客户端拿到 ok，另一个必须得到 not_ready）

活性：

- `Convergence`：`phase = "quiet" ~> (\A c : online[c] => view[c] = hostRow)`，靠 `Sync` 的弱公平性
- `PendingGetsReply`：`\A c : pending[c] ~> lastReply[c] /= "none"`，靠 `RespondOk`/`RespondNotReady` 的弱公平性

## 2. 行为 × 实现 对照表

行是行为，列是三端客户端与 host。iPhone 与 iPad 两列逐字相同，因为它们是同一份实现：

- 同一个视图：`ios/JijmMobile/Views/ChatView.swift`（`PadRootView.swift:chatSurface` 只是 `ChatView(chatID:)`，没有第二份 composer）
- 同一个模型层：`ios/JijmMobile/Model/AppModel.swift`
- 同一个网络层：`ios/JijmMobile/Net/JijmClient.swift`

行号取本次工作树快照，同目录另一 worker 正在编辑 iOS 文件，函数名是稳定的锚点。

| 行为 | Mac Go | iPhone Swift | iPad Swift | host Go |
| --- | --- | --- | --- | --- |
| 停止按钮**显示条件** | `internal/app/view.go` `chatComposer`：`if a.orchWorking \|\| a.remoteChatWorking(chat)`；`remoteChatWorking`（`internal/app/remotechat.go`）要求 `l.chatID == c.meta.ID && l.state == remoteChatOnline && l.projected()`，并且 `l.snapshot.Items` 里有 `item.ExecState == "running"` | `ChatView.swift` composer：`if model.chatTurnRunning(chatID) { Button … .accessibilityIdentifier("chat.composer.stop") }`；`AppModel.chatTurnRunning`：`messages(for: chatID).contains { $0.itemStatus == .running }` | 同 iPhone（同一 `ChatView.swift`、同一 `AppModel.chatTurnRunning`），`PadRootView.swift` 的 `chatSurface` 直接 `ChatView(chatID: chatID)` | 不适用：显示是客户端投影，host 只发布 `exec_state`（`running` / `done` / `interrupted`，见 `internal/app/chat_exec_docs.go`、`internal/app/chat_executor.go:511`） |
| 点击前的 **guard** | `internal/app/app.go` `composerStopReady`：`l == nil \|\| l.ChatID() != chat.meta.ID \|\| l.State() != remoteChatOnline` → `"host 未连接，无法中断"`；`!l.projected()` → `"等待 host 同步，无法中断"`；否则 `"中断 host 上正在运行的任务"`。`internal/app/orchestrator.go` `stopOrchestrator`：`if a.chatIsRemote(c) { a.interruptRemoteChatTurn(c); return }` | `AppModel.interruptChat`：`guard isChatHostReady(chatID), let client = chatClient(chatID) else { setNotice("未连接 Mac，无法中断运行"); return }`；按钮本身还要过一次 `confirmationDialog("中断这次运行？")` | 同 iPhone（`isChatHostReady` 在 `AppModel.swift:496`，`pool.state(for: hostID).isReady` 或 `connection.isReady`，同样一次确认弹窗） | 不适用（host 没有客户端侧 guard） |
| **RPC 方法名与参数** | `internal/app/remotechat.go` `interruptRemoteChatTurn`：`link.Call(ctx, "chat.interrupt", map[string]any{"chat_id": chatID}, nil)` | `JijmClient.swift` `interruptChat(chatID:)`：`_ = try await request("chat.interrupt", params: ["chat_id": .string(chatID)])` | 同 iPhone：同一个 `JijmClient.interruptChat`（`chatClient(_:)` 只是从 `HostPool` 里取 `JijmClientProtocol`） | `internal/remote/server.go` `case "chat.interrupt"`：解 `struct { ChatID string "json:\"chat_id\"" }`，`ChatID == ""` → `bad_request "chat_id required"`；否则 `s.backend.InterruptChat(params.ChatID)` |
| **host 拒绝条件** | 三者相同，都是同一个 host：`internal/app/mobile.go` `InterruptChat`（`chatByID` 为 nil → `ErrUnknownChat`；`chatIsRemote(c)` → `ErrUnsupported`；`!c.orchWorking && !c.sending && c.orch == nil` → `ErrNotReady`）。另有服务器层拒绝：`internal/remote/server.go` 中 `if !s.callUI(func() …)` → `respondError(req.ID, "not_ready", "desktop is busy")` | 同左 | 同左 | 唯一真源；`not_ready` 经 `errorCode`（`internal/remote/proto.go`）映射 |
| **成功后的双方状态** | host 侧 `interruptChatTurn`（`internal/app/orchestrator.go`）只 `c.orch.Interrupt(ctx)`，**不写本地行**；客户端什么都不写，等投影回来（`link.snapshot` 里该行变 `interrupted`） | `AppModel.interruptChat` 成功后只 `lastSync = now()`，注释原文："The host settles the row and streams the new exec state back, so nothing is written locally." | 同 iPhone（同一句注释、同一分支） | `hostTurn` 变 idle、`hostRow` 变 `interrupted`；sidecar 被中断，它启动的每个 worker 继续活着（`interruptChatTurn` 注释："The sidecar, and every worker it started, stays alive"） |
| **失败后的 UI** | `interruptRemoteChatTurn` 的 goroutine：`if err := link.Call(...); err != nil { a.submit(func() { a.appendRemoteNotice(c, "中断运行失败："+err.Error(), true) }) }`（notice 行，不写共享聊天文档）；`stopOrchestrator` 的本地分支失败走 `a.notify("中断失败："+err.Error(), true)` | `AppModel.interruptChat` 的 `catch { setNotice(errorText(error)) }`；离线时 `setNotice("未连接 Mac，无法中断运行")` | 同 iPhone（同一 `setNotice` 路径） | 返回错误码（`not_ready` / `unsupported` / `unknown_chat`），由客户端翻译成上面那句 notice |

**对照表结论**：三端（Mac Go 一份 + iOS 一份、iPhone/iPad 共用）走的是同一个方法名 `chat.interrupt`、同一个唯一参数 `chat_id`、同一个 host 判定（只看 `hostTurn`，不看客户端投影）；成功语义一致（host 落 `interrupted`、客户端不落任何本地状态）；失败语义一致（只提示，不改 host、不改本地文档）。差别只在**按钮显示谓词**（Mac 需要 link 在线且 `projected()` 且看到 running 行；iOS 需要 `isChatHostReady` 且看到任一 running 行，且多点一次确认弹窗），这是模型里 `online[c]` + `view[c] = "running"` 的两项守卫，不改变协议语义。

## 3. 模型动作 → 代码映射

| 动作 | 代码 |
| --- | --- |
| `StartTurn` | 人发消息 → `chat.send` 让 `c.sending` / `c.orchWorking` / `c.orch != nil` 变真，文档里 assistant 行进入 `running`（`internal/app/chat_executor.go`） |
| `FinishTurn` | 轮自然结束，exec state 落 `"done"`（`internal/app/chat_executor.go:511 state, errText := "done", ""`） |
| `Tap(c)` | Mac：`view.go` 停止按钮 → `stopOrchestrator` → `interruptRemoteChatTurn`；iOS：`ChatView.swift` `chat.composer.stop` → 确认弹窗 → `AppModel.interruptChat` → `JijmClient.interruptChat` |
| `RespondOk(c)` | `App.InterruptChat` 返回 `nil`：`interruptChatTurn` 中断 sidecar，exec state 落 `"interrupted"`（`internal/app/chat_exec_docs.go`），`chat.interrupt` 回 `{}` |
| `RespondNotReady(c)` | `InterruptChat` 返回 `remote.ErrNotReady`（`!c.orchWorking && !c.sending && c.orch == nil`）→ `errorCode` → `not_ready` |
| `Sync(c)` | Mac：`remoteChatLink` 收到 `chat` 事件/快照更新 `l.snapshot`（`projected()` 此后为真）；iOS：chat delta 写入 `LocalDocs` 再投影成 `messages` 的 `itemStatus`（`AppModel.swift` 里 `"interrupted": return .interrupted`） |
| `Disconnect(c)` / `Reconnect(c)` | Mac：link 掉线 → `l.state != remoteChatOnline`（`composerStopReady` 立刻拒绝，`remoteChatWorking` 返回 false）；iOS：`HostPool` 的 host 状态不再 `isReady`，`isChatHostReady` 为 false |
| `Quiesce` | 无代码对应：它只是把"host 不再变化"这一观测窗口显式化，好让 `Convergence` 不是无条件全时序断言 |

## 4. 如何运行

```sh
cd docs/formal/chat-interrupt
bash -n run.sh      # 语法检查
./run.sh            # 下载 .bin/tla2tools.jar（仅首次）后跑两个配置
```

`run.sh` 是 `set -euo pipefail`；jar 存在就复用；下载用
`env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY -u all_proxy -u ALL_PROXY /usr/bin/curl -fL …`（本机 shell 有失效代理，必须清掉）；TLC 以 `-cleanup` 运行，不会留下 `states/`。

预期输出摘要（本机 Java 26 + TLC 2.19 实测；两个配置的状态数是确定的，耗时随机器在数秒间浮动）：

```
== TLC -config ChatInterrupt.cfg ChatInterrupt
... Finished computing initial states: 128 distinct states generated ...
... Model checking completed. No error has been found.
37308 states generated, 6793 distinct states found, 0 states left on queue.
The depth of the complete state graph search is 15.
Finished in 01s ...

== TLC -config ChatInterruptChurn.cfg ChatInterrupt
... Model checking completed. No error has been found.
93329 states generated, 15135 distinct states found, 0 states left on queue.
The depth of the complete state graph search is 16.
Finished in 02s ...

== done
```

（两个配置的状态数不同，正是 `Churn` 常量的作用：`ChatInterrupt.cfg` 里 `Disconnect`/`Reconnect` 被守卫关掉，`ChatInterruptChurn.cfg` 打开它们。若两个配置报出同样的状态数，说明 `CONSTANT Churn` 没生效。）
### 反例与结论

本轮**没有反例**：两个配置的 5 条不变量与 2 条活性性质全部通过（`No error has been found`）。过程中遇到的两次 TLC 报错都是模型书写错误，已修正，且不是性质问题：

1. `Init`/`TypeOK` 里把 `[Clients -> Views]` 误写成 `[c \in Clients |-> Views]`，TLC 报 `Attempted to check if the value [mac |-> "running", …] is an element of the function …`（函数集 vs 函数构造器）。改成 `->` 后通过。
2. 早期把 `Disconnect/Reconnect` 直接放进 `Next`，导致两个配置其实是同一个模型（都是 15135 个状态）。改成 `CONSTANT Churn` 守卫后两个配置才真正不同。

为了确认性质不是空的（不是为了通过而写的同义反复），另外做了三次**故意破坏模型**的变异检验（在 `/tmp` 的副本里做，仓库里的模型未被改动）：

| 变异 | TLC 结果 |
| --- | --- |
| `RespondNotReady` 的守卫放宽成 `hostTurn \in Turns`（host 还在跑也可能拒绝） | `Error: Invariant RejectedStaysIdle is violated.` |
| `RespondOk` 的守卫放宽成 `hostTurn \in Turns`（idle 之后还能再 ok 一次） | `Error: Invariant AtMostOneAcceptedPerTurn is violated.` |
| 去掉 `WF_vars(Sync(c))` | `Error: Temporal properties were violated.`（`Convergence` 反例） |

## 5. 已知边界

- **网络半连接、请求丢失、重试**都没有建模：`Disconnect` 只在 `~pending[c]` 时允许，等于假设"请求要么到达要么根本没发"。真实的 TCP 掉线可能吞掉在途请求。
- **多 chat 并发**没有建模：模型只有一个 chat 的当前轮（`chat.interrupt` 的 `chat_id` 只是一个常量）。
- **worker 终端**没有建模：`chat.interrupt` 只中断当前轮，不杀 worker（`interruptChatTurn` 注释明确 worker 都还活着），模型里 worker 的生命周期不存在。
- **`Sync` 可任意延迟**，所以模型只保证"最终一致"（quiet 之后所有 online 客户端追平），不保证任何时刻的界面与 host 一致——这正是 `RejectedStaysIdle` 存在的理由：投影滞后只会换来 `not_ready`，不会误中断下一轮。
- **`ErrUnsupported`（remote chat）与 `ErrUnknownChat`** 没有建模：模型里一个 chat 就属于这个 host。
- **`desktop is busy`** 这条拒绝路径（`internal/remote/server.go` 的 `if !s.callUI(...)`）没有单独建模：它是 UI 线程级别的拒绝，可能与"轮正在跑"同时发生。因此 `RejectedStaysIdle` 应当读作"**`InterruptChat` 自己的 chat-idle 拒绝** ⇒ host 是 idle"，而不是"任何 `not_ready` 都意味着 host 空闲"。客户端看到的仍是同一个 `not_ready` notice 路径。
- 模型里的 `lastReply` 只是让"拒绝/接受发生时的 host 状态"可检查的观测变量，代码里对应的是 RPC 的返回值/错误码，不是持久状态。
