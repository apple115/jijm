# 一个 host、一个共享 transport、两个逻辑 Client 的 Quint 模型

本目录只有建模产物，不改动任何产品代码、测试、`ios/`、`cmd/` 或 `relay/`。

- `TransportSharing.qnt` —— 模型（1 个配对 host、1 个共享 transport、
  sync/chat 两个逻辑 Client、direct/relay 两种 carrier、relay 槽位计数）
- `run.sh` —— 可重复执行：typecheck、脚本化可达性场景、两种模式的随机模拟、
  三条「期望被违反」的探针、六条变异检验、Apalache 有界验证
- 本 README —— 建模范围、每个不变量的含义、真实输出摘要、反例与偏差

模型来自下面这份（本轮工作树快照）：

| 文件 | 用到的部分 |
|---|---|
| `internal/remote/transport.go` | `Transport` 接口；`relayTransport`（`closed` 标志、relay 候选追加） |
| `internal/remote/quic_transport.go` | 一条 QUIC 连接/多流、`retire`、第一个 Client 成功后才发布 transport、旧 host 回退 |
| `internal/remote/client.go` | `Client` 独立 `sendMu`/预算/事件通道、`quicClientStream.Close` 的 `ownsConn` 分支、`finish` 的 closeOnce |
| `internal/remote/server.go` | `acceptLoop`、`serveQUICConn`（每条流一个 `conn` 记录）、`MaxIncomingStreams: 2`、`Connected`/`QUICConnections` |
| `relay/src/index.js` | `MAX_DEVICES = 8`、`link` 分组、`deviceSlots()`、分组 socket 绕过上限、`webSocketClose` 删除条目 |
| `internal/app/remotehosts.go` | worker 状态机、1s→30s 退避、`transportFor`/`transportOrWait`、`dropTransport` |
| `internal/app/remotechat.go` | link 的 `gen`、`postOpen`/`handleEvent` 的代次守卫、120s 预算、`openClient` 的 transport→自拨回退 |

## 0. 结论速览

1. **I1–I8 在模型里全部成立**：随机模拟（direct/relay 各 20000 traces × 40
   steps，`quint run`）没有反例；Apalache 有界验证（`quint verify`，两种模式
   depth 6，direct 另跑过 depth 8）也没有反例。这只说明**模型内**没有反例，
   不是证明（见 §5）。
2. **三条「期望」不成立，而且都是代码的既有行为**，不是模型错误。它们被写成
   单独的探针（`Expect_*`），`run.sh` 里以「必须违反」的方式运行，并打印反例：
   - `Expect_OneCarrier`：直连模式下同一个 host 可以同时存在两条 QUIC 连接
     （启动竞态 / `retire` 后重拨），所以「一个 host 一条连接」只是 best effort。
   - `Expect_SyncRetireKeepsChat`：sync worker 的**失败路径**会关掉共享
     transport，直连下这会连带杀掉 chat 的流。`Client.Close` 层面 I2 成立，
     worker 层面不成立。
   - `Expect_RetireOfflinesBoth`：relay 模式 retire transport 只拒绝新 socket，
     已开的 chat socket 继续在线 —— 所以「transport 断开两个 Client 都离线」
     只在 direct 模式、且 chat 确实骑在那条连接上时成立。
3. relay 槽位（I5）在模型里是**严格**成立的：同组两个 socket 只占 1 槽，
   分组 socket 可以在满员房间里加入，最后一个 socket 关闭后槽位归零。

## 1. 模型概要

状态是一个记录 `sys`，分五块（`Cl`、`W`、`L`、`Room`、`Net`）。两个主模块用
不同常量实例化它：`DirectShare`（`MODE = "direct"`）和 `RelayShare`
（`MODE = "relay"`）。

| 变量 | 取值 | 含义 | 代码对应 |
|---|---|---|---|
| `cls[c].online` | bool | 这个逻辑连接是否被报告为可用 | `RemoteHostState.Connected`；`remoteChatLink.state == remoteChatOnline` |
| `cls[c].carrier` | int | 它骑的字节载体（QUIC 连接 / relay socket），0 = 无 | `*quic.Conn` / relay 设备 WebSocket 的隐式身份 |
| `cls[c].onT` | int | 通过哪个 transport 打开的，0 = 自己拨的 | `Transport` 实例；`remoteChatLink.openClient` 的两条路径 |
| `cls[c].gen` | int | 连接代次 | `remotechat.go` 的 `l.gen` / 循环里的 `gen` |
| `cls[c].closes` | int | 这个 Client 实例被 Close 的次数（应 ≤ 1） | `Client.Close` + `finish` 的 `closeOnce` |
| `cls[c].sd` | bool | 该 Client 自己的 `sendMu` 是否被一次 Call 持有 | `Client.sendMu` |
| `cls[c].req/elapsed` | str / int | 请求阶段与该请求已等待的 tick | `Client.Call` 的 `pending` + ctx 超时 |
| `w.phase/dials/backoff` | str / int / int | worker 状态机、在飞拨号数、退避剩余 tick | `remoteHostWorker.run` / `nextRemoteHostBackoff` |
| `w.curT/pub/accept/live/retired` | int / int / bool / Set / Set | transport 的创建、发布、是否还接新 Client、live/退役集合 | `w.transport`、`transportFor`、`quicTransport.closed`、`relayTransport.closed` |
| `w.connCarrier` | int | direct transport 拥有的那条 QUIC 连接 | `quicTransport.conn` |
| `w.connected` | bool | host 行是否显示已连接 | `w.setConnected` |
| `l.phase/dials/backoff` | str / int / int | chat link 自己的连接循环 | `remoteChatLink.run` |
| `l.watch/pendingGen` | str / int | 想看的 chat；等待 `postOpen` 的连接代次 | `desired`/`chatID`；`gen++` 之后 `postOpen` |
| `l.projChat/projGen` | str / int | 已安装投影属于哪个 chat、哪个代次 | `projectedChatID` / `version` / `snapshot` |
| `l.evGen/evChat/queued` | int / str / bool | reader goroutine 排队的事件及其代次/chat id | `serve` 里 `l.app.submit(func(){ l.handleEvent(gen, ev) })` |
| `l.staleDrops/staleOpens/delivered` | int | 被代次守卫丢掉的事件/`postOpen`、已并入投影的事件 | `handleEvent` 的 `gen != l.gen` 早返；`postOpen` 的 `gen < l.gen` |
| `room.sockets/other/refused` | Set / int / int | 我们这组 link 的 socket、房间里别人的 socket、因满被拒次数 | relay `devices` / `deviceSlots()` / `room full` |
| `net.carriers` | Set | 到该 host 的活载体集合 | QUIC 连接集合 / relay socket 集合 |

### 动作（`step` 的 33 个分支）

| 动作 | 守卫 | 效果 | 代码 |
|---|---|---|---|
| `workerDialStart` | 不在拨号、退避已走完 | 一个拨号在飞 | `run` 里 `openTransport` + `OpenClient` 的开头 |
| `workerDialOk` | 拨号中、relay 槽位可加入 | 新建 transport（live，未发布）、新载体、sync Client 上线 | `transport.OpenClient` 成功；`w.transport` 还没写 |
| `workerDialFail` / `workerBackoffTick` | 拨号中 / 退避 > 0 | 进退避、退避递减 | 失败分支 + `waitFor(backoff)` |
| `workerPublish` | worker online、未发布 | `pub := curT`，开始接新 Client | `w.setTransport(transport)` |
| `syncSessionFails` | worker online、已发布 | 关 sync Client、retire transport；direct 下连 chat 的流一起没 | `dropTransport()`（`client.Close()` + `transport.Close()`） |
| `transportBreaks` | direct、已发布 | 共享 QUIC 连接断：所有骑它的 Client 离线 | 连接被网络/对端关闭 |
| `syncSocketBreaks` | relay、已发布 | sync 的 socket 断；transport 退役；chat socket 不受影响 | relay socket 断开 + `dropTransport()` |
| `chatOpenShared` | direct、已发布且 accepting、流数 < `MAX_STREAMS` | chat 在同一 QUIC 连接上开第二条流 | `quicTransport.OpenClient` 的 `conn.OpenStreamSync` 分支 |
| `chatDialStart` / `chatDialOk` / `chatDialFail` / `chatDialRefused` | 没有载体、退避走完 | 自己拨一条（relay 下必然自拨、按 link 分组；满了就是 `room full`） | `openClient` 的回退分支 + `relayTransport.OpenClient` |
| `chatSocketBreaks` | chat 有载体且不是共享那条 | 只掉 chat 自己 | `serve` 收到 `Done`，link 进退避 |
| `chatPostOpenAt(g)` / `chatPostOpen` | 有连接在 opening | 代次新鲜的 `postOpen` 才上线并清投影；旧的只记 `staleOpens` | `postOpen`（`gen < l.gen` 早返） |
| `chatWatch(c)` / `chatUnwatch` | link 未关闭 | 换观察目标并清投影 | `watch`/`unwatch` + `postWatchReset` |
| `chatEventQueuedAt(g,c)` / `chatEventQueued` | 队列空 | reader 排队一个带代次和 chat id 的事件 | `serve` 的 `<-events` 分支 |
| `chatEventApply` | 有排队事件 | 满足 `eventMatches`（未关闭 + 代次相同 + chat 相同）才并入投影，否则记 `staleDrops` | `handleEvent` |
| `requestStart/Tick/Succeeds/Expires(c)` | 各自 Client 在线、自己的锁 | 只用**自己的**预算推进 | `Client.Call` + `RequestTimeout` |
| `chatCloseClient` | chat 有载体、未关过 | 只释放 chat 的载体；有兄弟骑着就不释放 | `quicClientStream.Close`（`ownsConn == false` → 只 cancel 本流） |
| `linkClose` | link 未关闭 | 关 link：之后不再上线、不再投递 | `closeRemoteChatLink` / `stopRemoteChatLinks` |
| `roomOtherJoin/roomOtherLeave` | relay | 房间里其他设备进出 | relay `MAX_DEVICES` 竞争 |

`init` 让两个 Client 都离线、worker idle、link connecting、房间空。模型没有
「时间」：退避与请求预算都是 tick，`MAX_BACKOFF = 8`、`BUDGET_SYNC = 3`、
`BUDGET_CHAT = 5` 是 1s/30s、10s/120s 的抽象刻度（比例保留，绝对值不重要）。

### 抽象掉了什么

- 字节、TLS、PSK 握手本身：模型只保留「OpenClient 成功/失败」。
- `sync.hello/plan/pull/push` 的协议内容：一个「长请求」就是一个占着预算的
  `req = "inflight"`，不区分它是 sync 会话还是 blob 分块。
- **QUIC 的连接级流控（MAX_DATA）**：模型里两条流完全独立，所以 I7 只覆盖
  「没有共享 Go 锁、没有共享流」。真实 QUIC 的连接级窗口是共享的，一条流的
  慢读者理论上能占满连接窗口、拖慢另一条流（见 §6）。
- goroutine 级调度、`app.submit` 队列的具体实现：只保留「reader 捕获代次 →
  UI 循环稍后应用」这一条时序，以及 `postOpen` 的代次比较。
- `postState`（offline/connecting）没有代次守卫这一点没有建模（它只会把状态
  往低处改，且同一 link 的循环是串行的）。
- 多 host、多 chat、`chat.settings`/`chats` 事件、blob 传输的锁：不在范围内。
- relay 的 host 侧多路复用（`relay.go` 的 `relayStream`）只按「每组 1 槽」的
  结论参与 I5，没有建帧级模型。
- 房间里**别的设备的分组**被折叠成「未分组的其他 socket」（`room.other`）：
  它们是否分组不影响「我们的组占 1 槽」和「总量 ≤ 上限」这两条结论。
- `MAX_SLOTS = 3`（真实 `MAX_DEVICES = 8`）、`MAX_STREAMS = 2`（真实值）、
  `BUDGET_SYNC = 3`/`BUDGET_CHAT = 5`（真实 10s/120s）、`MAX_BACKOFF = 8`
  （真实 30s）：只保留比例和单调性，槽位/预算的算术与具体常数无关。

## 2. 不变量：含义与结果

25 条不变量都在 `run.sh` 的主模拟里一起检查；`quint verify` 用同样的清单做
有界验证。全部通过（没有反例）。

| # | Quint 名 | 含义 | 代码依据 |
|---|---|---|---|
| I1 | `I1_SingleLiveTransport` | 同一 host 同时最多一个 live `Transport` 对象 | `w.transport` 单字段；chat 从不新建 transport |
| I1 | `I1_NoTransportReuse` | 退役过的 transport id 不会再 live，也不会被重新发布 | `retire()` 只清空；下次 `openTransport` 建新的 |
| I1 | `I1_PublishedIsLive` / `I1_DirectAttachLive` | 已发布的一定在 live 里且还接新 Client；direct 下在线的 Client 只能挂在 live transport 上 | `transportFor` 返回 nil 后不再可用；`quicTransport.OpenClient` 的 `closed` 检查 |
| I1 | `I1_StreamCap` | 一条共享连接上打开的流数 ≤ `MaxIncomingStreams`（2） | `server.go:821` 与「两个逻辑 Client」正好相等 |
| I2 | `I2_LiveCarrier` | 任何在线的逻辑 Client 都有一个活的载体；关掉一个不会释放兄弟还在骑的那条 | `quicClientStream.Close` 的 `ownsConn` 分支；`TestQUICTransportSharesOneConnection` 的「关一个，另一个还能 Call」 |
| I3 | `I3_HostConnectedImpliesSyncOnline` | `Connected` 只在 sync Client 真的在线时为真 | `setConnected(true)` 紧跟 `OpenClient` 成功，失败/断开立刻 false |
| I3 | `I3_ChatOnlineNeedsCarrier` | 不会在载体已死时还报 chat 在线 | `postOpen` 只在开着连接时调用；`postState(offline)` 清 `hostChats` |
| I4 | `I4_ProjectionCurrent` | 投影只能来自**当前**连接代次 | `handleEvent` 的 `gen != l.gen` 早返；`postOpen` 装新 gen 时清投影 |
| I4 | `I4_ProjectionWatched` | 投影只能属于当前观察的 chat | `applyChatData` 的 `chatID != l.chatID` 早返 |
| I4 | `I4_ProjectionNotFuture` | 投影代次不会超过当前代次 | 同上（事件按到达顺序处理） |
| I5 | `I5_SlotCap` | 房间占用槽位 ≤ `MAX_DEVICES` | `deviceSlots() >= MAX_DEVICES` 拒绝 |
| I5 | `I5_GroupOneSlot` | 同一 link 组无论几个 socket 只算 1 槽 | `deviceSlots()` 用 `Set(link)` + 未分组计数 |
| I5 | `I5_NoSlotLeak` | 组里没有 socket 时该组不占槽 | `webSocketClose` 从 `devices` 删除；槽位每次重算，没有独立计数可泄漏 |
| I5 | `I5_SocketsMatchClients` | relay 下「有几个载体」与「有几个我们的 socket」一致 | 每个 relay Client 一条 socket；retire 时 sync socket 关掉 |
| I6 | `I6_SingleClose` | 一个 Client 实例最多 Close 一次 | `Client.finish` 的 `closeOnce` |
| I6 | `I6_LiveClientNotClosed` / `I6_LinkClosedOffline` | 活着的 Client 不是已关的；link 关闭后立刻 offline | `close()` 里 `state = remoteChatOffline`、`client.Store(nil)` |
| I6 | `I6_NoDeliveryAfterClose` | 关闭之后不再有事件并入投影 | `handleEvent` 的 `l.closed` 早返 |
| I6 | `I6_SendLockImpliesInflight` | 只有一次 Call 在飞时才持有 `sendMu` | `Call` 的 `sendMu.Lock/defer` 区间 |
| I7 | `I7_ElapsedWithinBudget` / `I7_ExpiredOnlyAtBudget` | 等待不超过该 Client 的预算；只有花完预算才会过期 | sync 用 10s 默认、chat link 显式 120s；`Call` 里 `context.WithTimeout` |
| I8 | `I8_OneWorkerDial` / `I8_NoDialDuringBackoff` | worker 同时最多一个拨号，退避期间不拨 | `run` 串行循环 + `waitFor(backoff)` |
| I8 | `I8_OneChatDial` | chat link 同时最多一个拨号 | `run` 串行循环 |

「通过」的判据是 `quint run` 报 `No violation found` + `quint verify` 报
`No error`。为了让「通过」不等于「什么都没发生」，`run.sh` 还跑：

- 7 条脚本化 `run` 场景（`quint test`），把关键状态**确定性地**走一遍：
  - direct：`i7_chatCallCompletesWhileSyncWaits`（sync 长请求在飞时 chat 请求
    完成，且两者共用一条连接）、`i8_launchRaceTwoCarriers`（启动竞态产生两条
    连接）、`i2_syncRetireKillsChat`（worker retire 连带杀掉 chat）、
    `i6_stalePostOpenDropped`（旧代次 `postOpen` 被丢）
  - relay：`i5_groupedSocketsOneSlot`（满员房间里同组加入，两 socket 一槽）、
    `i3_chatSurvivesSyncSocketBreak`（sync socket 断了 chat 仍在线、仍占组槽）、
    `i7_chatCallCompletesWhileSyncWaits`（各自 socket、各自预算）
- 17 条 witness 的覆盖统计（见 §4）。
- 6 条变异检验（见 §5）。

## 3. 如何运行

```sh
cd docs/formal/transport-sharing
bash -n run.sh
./run.sh                 # 约 3 分钟（含 depth-6 的 Apalache）
SKIP_VERIFY=1 ./run.sh   # 约 25 秒，只做 quint run/test + 探针 + 变异
VERIFY_STEPS=8 ./run.sh  # 更深的 Apalache；direct 8 层单跑约 4.5 分钟
```

`run.sh` 全程 `set -euo pipefail`；quint 通过
`npm exec --yes --package=@informalsystems/quint@0.33.1` 运行（包在
`~/.npm/_npx`，**仓库里不产生 node_modules**），所有调用都清掉本机失效的代理
变量。Apalache 首次会下载到 `~/.quint`；变异副本和 ITF 轨迹写到 `mktemp -d`
目录并在退出时删除。

也可以单独跑：

```sh
Q() { env -u http_proxy -u https_proxy -u HTTP_PROXY -u HTTPS_PROXY \
      -u all_proxy -u ALL_PROXY \
      npm exec --yes --package=@informalsystems/quint@0.33.1 -- quint "$@"; }
Q typecheck TransportSharing.qnt
Q run TransportSharing.qnt --main=DirectShare --max-samples=20000 --max-steps=40 \
  --invariants I1_SingleLiveTransport I2_LiveCarrier I5_SlotCap
Q test TransportSharing.qnt --main=DirectShare --match='i[0-9]_'
Q verify TransportSharing.qnt --main=RelayShare --max-steps=6 \
  --invariant="I1_SingleLiveTransport,I2_LiveCarrier,I5_SlotCap"
```

注意：quint 0.33.1 的 `quint verify --invariants a b c`（数组形式）会拼成
`a b c` 传给解析器而崩溃；`quint verify` 要用逗号形式的 `--invariant="a,b,c"`。
`quint test` 需要 `--match` 才会跑 `run`。

### 真实输出摘要（本机，quint 0.33.1、Rust evaluator、Apalache 0.62.4、OpenJDK 26）

typecheck 与脚本场景：

```
== quint typecheck
typecheck ok

== scripted reachability scenarios (quint test)
  DirectShare
    ok i7_chatCallCompletesWhileSyncWaits passed 1 test(s)
    ok i8_launchRaceTwoCarriers passed 1 test(s)
    ok i2_syncRetireKillsChat passed 1 test(s)
    ok i6_stalePostOpenDropped passed 1 test(s)
  4 passing (101ms)
  RelayShare
    ok i5_groupedSocketsOneSlot passed 1 test(s)
    ok i3_chatSurvivesSyncSocketBreak passed 1 test(s)
    ok i7_chatCallCompletesWhileSyncWaits passed 1 test(s)
  3 passing (78ms)
```

随机模拟（两种模式，同一份 25 条不变量）：

```
== random simulation: DirectShare, 20000 samples x 40 steps
[ok] No violation found (4570ms at 4376 traces/second).

== random simulation: RelayShare, 20000 samples x 40 steps
[ok] No violation found (4087ms at 4894 traces/second).
```

（每次运行的耗时与 witness 百分比都不同：随机种子不同。）

witness 覆盖（节选；一次真实运行，`DirectShare` / `RelayShare`。witness 命中率
随 seed 浮动，脚本每次输出新的百分比；脚本化场景才是关键状态可达的确定性证据）：

```
w_BothOnline                    0.84% / 0.70%
w_SharedOneConn                 0.19% / 0.00%      (direct: 两个 Client 共用一条连接)
w_TwoCarriers                   3.67% / 3.93%      (同时两条载体)
w_BothInFlight                  0.10% / 0.04%      (两个请求同时在飞)
w_ChatDoneWhileSyncInflight     0.03% / 0.00%      (I7 的关键状态；场景里确定性到达)
w_SyncExpired                   3.93% / 2.13%      (sync 预算耗尽)
w_StaleEventDropped            99.92% / 99.34%     (旧代次事件被丢)
w_StaleOpenDropped              2.38% / 2.23%      (旧代次 postOpen 被丢)
w_ProjectionInstalled           8.48% / 8.13%
w_TwoSocketsOneSlot             0.00% / 3.93%      (relay: 两 socket 一槽)
w_GroupedJoinAtCap              0.00% / 59.24%     (满员房间同组加入)
w_RelayRefused                  0.00% / 1.21%      (room full 被拒)
w_SyncSurvivesChatClose        17.99% / 13.62%     (关 chat 后 sync 仍持载体)
w_ChatSurvivedRetire            0.00% / 0.11%
w_RetireKilledChat              0.64% / 0.00%
```

`w_ChatDoneWhileSyncInflight` 在随机模拟里命中率很低（0.0x%），所以 I7 的
可达性由 `quint test` 的 `i7_chatCallCompletesWhileSyncWaits` 场景确定性给出，
witness 只作为「随机模拟确实也走到过」的旁证。

有界验证（耗时随机器负载浮动；几次真实运行在 50–70s 之间）：

```
== apalache bounded verification (quint verify, depth 6)
-- quint verify DirectShare --max-steps=6
[ok] No violation found (52750ms).
-- quint verify RelayShare --max-steps=6
[ok] No violation found (70327ms).
```

（另外手工跑过 `--main=DirectShare --max-steps=8`：`No violation found
(266976ms)`。）

## 4. 发现：三条期望不成立（附反例）

三条探针写成 `Expect_*`，语义是「不区分模式时我们希望它为真」。`run.sh` 断言
它们**必须**被违反；如果哪天代码改成让它们成立，脚本会报
`!! UNEXPECTED`，正好是回归信号。

### 4.1 `Expect_OneCarrier`（direct）：一个 host 可能出现两条 QUIC 连接

`TransportSharing.qnt` 的反例（`quint run --main=DirectShare
--invariant=Expect_OneCarrier`，解码后的状态）：

```
step 4: w=online/dials=0/backoff=0/pub=0/live=1/retired=  connected=true carriers=1
        sync: on=true carrier=1 onT=1 gen=1 req=idle/0 sd=false
        chat: on=false carrier=0 onT=0 gen=0 req=idle/0 closes=0
        link: phase=dialing/dials=1/backoff=0 closed=false pendingGen=0
step 5: w=online/dials=0/backoff=0/pub=0/live=1/retired=  connected=true carriers=1
        sync: on=true carrier=1 onT=1 gen=1 req=inflight/0 sd=true
        link: phase=dialing/dials=1/backoff=0
step 6: w=online/dials=0/backoff=0/pub=0/live=1/retired=  connected=true carriers=1+2
        chat: on=false carrier=2 onT=0 gen=0
        link: phase=opening/dials=0/pendingGen=1
```

语义：worker 的 transport 还没 `setTransport`（`pub=0`），chat link 的
`transportOrWait` 等满 1.5s 后拿到 nil，于是自己拨了一条（carrier 2）。两条
连接于是在同一 host 上并存；而且 chat 之后不会「迁移」到共享那条，直到它自己
的连接坏掉。这与 `remotechat.go` 的注释一致（"the two connections would never
merge until something reconnected"），所以它是**有意的兜底**，但它说明
I1 的准确表述是「最多一个 `Transport` 对象」，不是「最多一条 QUIC 连接」。

相关代码路径（除启动竞态外还有一条）：`quicTransport.OpenClient` 的
`OpenStreamSync` 失败时只 `retire(conn)`（清 `t.conn`，**不关**连接），下一次
OpenClient 会再拨一条，而原连接上的 Client 还活着 —— 同样是两条连接并存。
模型把这一条抽象成「`chatDialStart` 在 `pub == 0` 或 `accept == false` 时允许」。

### 4.2 `Expect_SyncRetireKeepsChat`（direct）：sync 的失败会连带杀掉 chat

反例（`quint run --main=DirectShare --invariant=Expect_SyncRetireKeepsChat`）：

```
step 4: w=online/pub=1/live=1  connected=true carriers=1
        sync: on=true carrier=1 onT=1
        chat: on=false carrier=1 onT=1 gen=0     <- chat 的流已开在共享连接上
        link: phase=opening/pendingGen=1
step 5: w=backoff/backoff=1/pub=0/live=/retired=1  connected=false carriers=
        sync: on=false carrier=0 closes=1
        chat: on=false carrier=0 closes=1
        link: phase=backoff   probes: killedChat=true
```

语义：sync 会话一失败，`run` 就 `client.Close()` + `dropTransport()`，
`dropTransport` 调 `transport.Close()` → `quicTransport.Close()` →
`conn.CloseWithError`，于是 chat 那条流一起死。`remotehosts.go` 的注释说得很
直白（"the chat link notices its next OpenClient fails and dials on its own"）。

所以 I2 要分两层读：

- **Client 层成立**：`quicClientStream.Close` 在 `ownsConn == false` 时只
  `CancelRead/CancelWrite` 本流，`TestQUICTransportSharesOneConnection` 也钉住
  了「关一个，另一个还能 Call」。
- **worker 层不成立**：任何 sync 会话错误（包括一次 10s 请求超时、一次
  `workspace_mismatch`）都会关掉共享连接，chat 的活连接被牵连，只能退避重连。
  反方向不对称：chat 自己掉线从不 retire transport（它只自拨/自退避）。

### 4.3 `Expect_RetireOfflinesBoth`（relay）：relay retire 不关已有 socket

反例（`quint run --main=RelayShare --invariant=Expect_RetireOfflinesBoth`）：

```
step 10: w=online/pub=1/live=1  carriers=1+2
         sync: on=true carrier=2 onT=1
         chat: on=true carrier=1 onT=0
         relay: sockets=chat+sync other=0 | probes: survivedRetire=false
step 11: w=backoff/pub=0/live=/retired=1  carriers=1
         sync: on=false carrier=0 closes=1
         chat: on=true  carrier=1
         relay: sockets=chat other=0 | probes: survivedRetire=true
```

语义：`relayTransport` 根本没有 client 列表，`Close()` 只置 `closed = true`
（拒绝新 `OpenClient`），已经开的设备 socket 由各自的 Client 负责。所以
sync 的 socket 断了、transport 退役了，chat 的 socket 照旧在线，而且它仍然占着
这个 link 组的 1 个槽位（`sockets=chat`，槽位从 2 变成 1，没有泄漏）。

这不是 bug，而是两种 transport 的语义差：direct 的 transport 是**一条连接**，
relay 的 transport 是**一个分组策略**。I3 的准确表述应当是「共享 QUIC 连接断开
⇒ 骑在它上面的 Client 全部离线」；relay 下每条 socket 的存活是独立的。

## 5. 随机模拟 ≠ 证明；变异检验

- `quint run` 是**随机模拟**：20000 条随机 trace（每条 ≤ 40 步）里没找到反例，
  不等于不存在反例，也不覆盖长 trace（比如需要连续多次退避/重连才能触发的
  交错）。
- `quint verify`（Apalache）是**有界**验证：对「≤ N 步」的所有 trace 做符号
  检查，等价于「深度 N 的穷尽搜索」，仍不是对无界系统的证明；本模型的
  `nextT`/`nextC`/`elapsed`/`delivered` 等计数器无界，Apalache 用整数符号化
  处理，深度一深状态空间就爆（`--backend=tlc` 会直接跑不完）。
- 为了让「通过」有意义，`run.sh` 做了 6 个**故意破坏**的副本（在
  `$TMPDIR`，仓库文件不动），每个都必须触发指定的不变量：

| 变异 | 改法 | 结果 |
|---|---|---|
| `m1_slotCapIgnored` | `canJoinGroup` 恒真（分组无限加入） | `I5_SlotCap` 违反 |
| `m2_slotPerSocket` | 槽位数按 socket 数而不是组数算 | `I5_GroupOneSlot` 违反 |
| `m3_eventGenGuardRemoved` | 去掉 `handleEvent` 的代次守卫 | `I4_ProjectionCurrent` 违反 |
| `m4_closedGuardRemoved` | 去掉「关闭后不投递」的检查 | `I6_NoDeliveryAfterClose` 违反 |
| `m5_siblingCarrierFreed` | 关 chat 时无条件释放载体 | `I2_LiveCarrier` 违反 |
| `m6_dialsKeptAcrossRetire` | retire 后不清 `dials` | `I8_NoDialDuringBackoff` 违反 |

真实输出：

```
   ok: m1_slotCapIgnored trips I5_SlotCap
   ok: m2_slotPerSocket trips I5_GroupOneSlot
   ok: m3_eventGenGuardRemoved trips I4_ProjectionCurrent
   ok: m4_closedGuardRemoved trips I6_NoDeliveryAfterClose
   ok: m5_siblingCarrierFreed trips I2_LiveCarrier
   ok: m6_dialsKeptAcrossRetire trips I8_NoDialDuringBackoff
```

## 6. 模型与代码的偏差 / 需要注意的地方

按重要性排：

1. **sync 失败会关掉共享连接（direct）**，chat 被牵连（§4.2）。如果希望
   「sync 的失败完全不影响 chat」，`dropTransport` 不能在每次会话错误时调用
   `transport.Close()`；只能 retire（拒绝新 Client）而不能关闭已有连接，或者
   把「共享连接还活着」与「sync 会话失败」分开。现在的语义是：chat 的可用性
   受 sync 会话成功率影响。
2. **启动竞态 / `retire` 后重拨会产生第二条 QUIC 连接**（§4.1）。共享是
   best effort：`transportOrWait` 只等 1.5s，`OpenStreamSync` 失败后也不重试
   合并；chat 一旦自拨就不会迁回。若「一条连接」很重要，需要显式的
   single-flight + 迁移，而不是等「下次重连再说」。
3. **`MaxIncomingStreams: 2` 正好等于逻辑 Client 数**。模型里
   `I1_StreamCap` 成立，但实现没有为「第三个逻辑连接」或「重连重叠」留余量：
   第三条流会在 `OpenStreamSync` 上阻塞直到一条旧流结束（`server.go:821`、
   `quic_transport.go` 的注释）。当前只有两个 Client，所以没问题，但这是一个
   零余量的常数。
4. **relay 的 `relayTransport.Close()` 不关闭已有 socket**（§4.3）。模型按此
   建模，因此 relay 下「transport 断开」不是全局事件。槽位不泄漏（socket 关闭
   时 `webSocketClose` 会从 `devices` 删除、槽位每次重算）。
5. **连接级流控没有建模**。模型里的 I7 是「没有共享 sendMu、没有共享流、
   预算各自独立」。真实 QUIC 有连接级 `MAX_DATA`：一条下载大 blob 的流把连接
   窗口占满时，另一条流（包括 chat 的请求帧）会被连接级流控拖住。这是有界的
   延迟而不是死锁，但「流独立」在物理上不是绝对的。
6. **事件投递只建模了 `postOpen` 和 `handleEvent` 的代次守卫**。`postState`
   （offline/connecting）没有代次守卫，它依赖「同一 link 的循环串行 + submit
   保序」；模型没有建模 submit 队列的保序性，只把这两个有守卫的点显式化了。
7. **`remotehosts.go` 的 `transportFor` 返回的是「当前 live transport」**，
   没有「代次」概念；模型用 transport id + `retired` 集合补上了这层，以便检查
   「退役后不复用」。代码里「不复用」是由 `openTransport` 每次新建实例保证的
   （`relayTransport.closed` / `quicTransport.closed`），没有显式的 id。

## 7. 这个结果支持当前架构吗？

支持，但要带上限定语：

- **共享是对的**：I1/I5/I7 在两种模式下都成立 —— 一个 host 一个 `Transport`
  对象、一组 relay socket 一个槽位、两个 Client 的请求预算与事件通道互不串扰。
  `quicClientStream` 的 `ownsConn` 设计（只 cancel 本流）是 I2 在 Client 层成立
  的关键，relay 的 `link` 分组是 I5 成立的关键。
- **「独立关闭」只在 Client 层成立**：worker 的失败路径（`dropTransport`）
  会把 direct 的共享连接一起关掉，chat 被牵连；这是当前架构里最值得再想一下
  的一点。它不会造成状态错误（模型里 I3/I4/I6 仍然成立），代价是 chat 的可用性
  与 sync 会话成功率耦合。
- **「一个 host 一条连接」是设计目标而不是保证**：启动竞态和 `retire` 后重拨
  都会产生第二条连接，直到其中一条坏掉才合并。relay 侧没有这个问题（槽位按
  link 分组，不按 socket）。
- **relay 的 I3 是模式相关的**：retire 不等于断开，这是两种 transport 的
  固有差异，文档里应当分开写。

## 8. 已知边界（再列一次，避免误读）

模型没有覆盖：字节流/TLS/PSK、sync 协议内容、blob 分块、QUIC 连接级流控、
goroutine 调度与 `app.submit` 队列实现、多 host 并发、`chat.settings`/`chats`
事件、`postState` 的代次、worker 的 `wake()`/文档变更触发、`hosts.json` 的
替换语义、relay 的 host 侧帧多路复用。I1–I8 的「通过」只针对上面 §1 的抽象
模型，真实代码的符合性由 `internal/remote`、`internal/app` 的现有测试与
`docs/remote-hosts.md` 的对照承担。
