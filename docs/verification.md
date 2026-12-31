# 验证体系

按投入产出比分四层验证；越往上越贵，只放在关键逻辑和关键状态模型上。PR 门禁在 [`.github/workflows/ci.yml`](../.github/workflows/ci.yml)，放大批次在 [`.github/workflows/verify-nightly.yml`](../.github/workflows/verify-nightly.yml)，本地总入口是 `make verify`。

| 层级 | 验证方式 | 使用策略 | 在 jijm 的落点 |
|---|---|---|---|
| L1 | 单元测试、集成测试 | 常规覆盖，每次 PR | `make test`、`make chat-e2e`、`make vet`、`make archcheck`；`make test-race` 在 nightly |
| L2 | 属性测试、模糊测试、差分 oracle | 只放纯函数、编解码、边界与同步 delta | 见「L2 清单」；确定性属性随 `go test` 在 PR 跑，真实 fuzz 在 nightly |
| L3 | Z3 / SMT 证明 | 只打关键代数 | `docs/formal/merge-algebra/`：workspace merge 的墓碑吸收、归档 LWW、交换/幂等 |
| L4 | TLA+ / TLC、Quint / Apalache | 关键架构与状态模型 | `docs/formal/chat-interrupt/`、`local-first-offline/`、`transport-sharing/` |

## L1：常规覆盖

- `make test`：`go test -count=1 -timeout=10m ./...`，CI 的 `checks` job 在 macOS runner 上每次 push / PR 跑。
- `make chat-e2e`：`-tags=e2e` 的真实 host 端到端测试，CI 通过可复用的 `chat-e2e.yml` 跑。
- `make vet`、`make archcheck`、`make fmt-check`：静态检查。
- `make test-race`：对同步、存储与并发相关包跑 `go test -race`（`internal/doc`、`localsync`、`localstore`、`blobstore`、`cron`、`remote`、`hostcore`、`app`、`model`、`core`、`schedule`），放 nightly，不占 PR 时间。2026-12-25 修掉了阻止 `hostcore`/`app` 纳入 race 的问题：`internal/app` 的测试 UI loop 与 `ui.Tester` 帧分流（`Tester` 帧改经 `f.ui.do` 在测试 UI loop 上跑）、`startMobileTestApp` 清理顺序（先停 loop 再 `Stop`）、截图粘贴测试超时；`internal/hostcore` 的 `ChatRuntime.stopped` 改原子读写、`startRuntimeSession` 测试钩子加锁、共享的 starts/fakes 记录改为带锁日志；`hostgit_test.go` 的 `hostGitRunner` 假实现加锁。随后 `remoteChatLink.parseEvent` 把 JSON 解析移出 UI 线程后仍在 serve goroutine 读 `l.gen`/`l.closed`，代次守卫已移进提交到 UI loop 的闭包（`hello` 的原子写在闭包里执行）；远程测试的 QUIC 握手在 `make test-race` 并行负载下会撞 5s 默认超时，测试服务器改用 20s `Server.handshakeTimeout` 窗口（生产仍是 5s）。`composer_effective_model_test.go`、`settings_event_host_test.go`、`chat_restart_test.go`、`remote_chat_models_test.go`、`workbench_test.go` 里剩余的 `ui.Tester` 帧与就绪断言（目录/主机设置加载、hello/restart caps）也移进 `f.ui.do` 并改为等待条件；截图粘贴与 Git 实时测试的固定超时按 race 下的 CPU 开销放宽；`hostcore` 的假会话事件发送改为与 `Close` 共用锁；`make test-race` 以 `-p 2` 限制包级并行，避免多包 race 进程互相饿死触发超时假失败。重新跑 `make test-race` 全绿。

## L2：属性、fuzz 与差分

所有确定性属性测试用固定种子的 `math/rand`，不引入新依赖，随 `make test` 在 PR 跑；文件里不含解释性注释（仓库规则）。每个新定律都要先能变红：写完先临时改坏被测逻辑，确认测试失败，再恢复。

| 目标 | 文件 | 守住的定律 |
|---|---|---|
| `overlayChat` / `localFieldWins` / `mergeTombstone`（`internal/doc/workspace.go`） | `internal/doc/workspace_merge_property_test.go`（既有） | 墓碑吸收、归档 LWW、幂等、交换（带已知不对称性的刻画）；`FuzzWorkspaceMerge` 种子在 PR 跑，真 fuzz 在 nightly |
| workspace 快照编解码（`Workspace.UnmarshalJSON`、`NormalizeWorkspace`、`encodeSnapshot`/`decodeSnapshot`） | `internal/doc/snapshot_property_test.go` | 快照往返后行 id 与字段 stamp 不丢；空/墓碑/压缩阈值边界；短载荷恰好以 `JIJMZ1\n` 开头时也必须压缩并原样往返（修复 `encodeSnapshot` 的透传碰撞）；`FuzzWorkspaceSnapshotJSON` 任意字节不 panic 且二次解码稳定；`FuzzWorkspaceOpApply` 任意 op payload 走 `ValidateWorkspaceOp` + `Apply` 不 panic、成功后仍可编解码 |
| `SplitChunks` / `Reassembler`（`internal/localsync/chunk.go`） | `internal/localsync/chunk_property_test.go` | 任意 payload 分片后按序还原 = 原 payload；任意乱序/重复被 `ErrChunkOrder` 拒绝且不污染其他 transfer；`FuzzReassemblerChunks` 任意输入不 panic 且错误只落在已定义 sentinel |
| `selectSyncOps`（`internal/localstore/service_sync.go`） | `internal/localstore/service_sync_property_test.go` | 选出的 op 恰好是 peer VV 之后、按 `(Device, Seq)` 排序的全部 op；`complete=false` 当且仅当 `localVV > peerVV` 之间缺 seq；`doc.VV.Union`/`Covers` 定律 |
| `blobstore.Store`（`internal/blobstore/store.go`） | `internal/blobstore/store_property_test.go` | `Put`/`Get`/`Size`/`Has`/`ID` 往返；`GetRange` 任意偏移/长度的分片拼接 = 原内容；限额与重复 Put 去重；`Prune` 只删 `keep` 之外且满足 `minAge` 的 blob、返回值与实际一致、二次调用幂等 |
| `cron.Parse` / `Cron.Next`（`internal/cron/cron.go`） | `internal/cron/cron_property_test.go` | 非法字段/时区拒绝；`Next` 与独立逐分钟暴力 oracle 对照（含 America/New_York、Europe/London、Australia/Lord_Howe 的 DST 缺失/重复分钟，周/月字段的 OR 规则，每日本地 `(hour, minute)` 只取第一次出现） |

差分方向：`selectSyncOps` 的暴力 oracle、`Cron.Next` 的逐分钟 oracle、以及 `Reassembler` 对照「直接拼接 payload」都是独立实现互相比对，而不是拿实现自己的输出当期望。

## L3：SMT 证明

[`docs/formal/merge-algebra/`](formal/merge-algebra/) 用 Z3 对 `localFieldWins`、`mergeTombstone` 与 `overlayChat` 的归档字段做符号证明：墓碑吸收、归档 LWW、交换性（在文档化的合法副本前置条件下）、幂等、带 stamp 一侧压过缺失 stamp 一侧。`run.sh` 用 `mktemp` 里的变异副本证明定律不是空洞的；没有 `z3` 时明确打印 skipped 并 exit 0。它证明的是**代数模型**对无限输入的成立；Go 代码与模型的符合性仍由 L2 的属性和 fuzz、以及既有 conformance vectors 承担。

## L4：协议与状态模型

- `docs/formal/chat-interrupt/`：TLA+ + TLC，`chat.interrupt` 的接受/拒绝与投影滞后（`InterruptChat`、`postState` 等实现锚点）。
- `docs/formal/local-first-offline/`：Quint + Apalache，单机文档库、墓碑传播、离线排队至多执行一次、归档 LWW（`mergeTombstone`、`localFieldWins` 等锚点）。
- `docs/formal/transport-sharing/`：Quint + Apalache，共享 transport 的生命周期、relay 槽位与连接代次。

每个模型的 `run.sh` 都可重复执行（脚本化场景 + 随机模拟 + 变异检验 + 有界验证），README 写明「证明了什么、没有证明什么」。模型与代码的对照靠每个目录里的 `anchors.txt`（`<目录> <Go 符号>`）维系：`make formal` 先跑 `scripts/formal-anchors.sh`，符号被改名或删除时立即失败，提醒更新模型、README 或锚点。

## 历史 bug 与守门

| 历史修复 | 新/既有守门 |
|---|---|
| `78e15426` 快照解码恢复 workspace 行 id | `snapshot_property_test.go` 往返属性 + `FuzzWorkspaceSnapshotJSON` |
| `f994afa1` 有损快照导入保留 bot 名、`30230725` 归档时间落文档、`e5da9144` retry 印章并列 | `workspace_merge_property_test.go` + `docs/formal/merge-algebra/`（等 stamp、空 vs 非空的 tie 规则） |
| `f4756d9d` 超大文档/快照条目存活 | `snapshot_property_test.go` 的 codec 边界；`internal/remote/trim_test.go` 既有 |
| `9f326594` 绑 op 作者、epoch 与时钟偏斜 | `internal/localsync/auth_test.go` 既有 + `selectSyncOps` oracle（delta 完整性是 epoch/author 校验之后的下游） |
| `9edfe547` relay 拨号补配对密钥 | 既有 `pairedhosts_test.go`（配置管线，不属于 L2 纯逻辑） |

## 命令与频次

```sh
make check          # vet + archcheck + go test（PR checks 的同款）
make test-race      # race detector（nightly race job）
make fuzz           # FUZZ_TIME=30s make fuzz；nightly 用 FUZZ_TIME=5m
make formal         # formal-anchors + 四个模型（本地需 Java 21、node/npm、jq、z3）
make verify         # check + formal
make chat-e2e       # 真实 host 端到端
```

- PR / push：`ci.yml` 的 lint、checks、formal（仅受影响路径）与 chat-e2e。
- Nightly：`verify-nightly.yml` 跑 race、限时 fuzz、`VERIFY_STEPS=8 make formal`；不进入 preview / host 的发布门禁。

## Windows 双环境主机

验收标准与逐项判定见 [`docs/windows-host-acceptance.md`](windows-host-acceptance.md)；本机可复跑门禁为 `sh scripts/verify-windows-host.sh`（G0–G6 与反目标静态审计，`--full` 追加全量 `go test ./...` / `go vet ./...`）。Windows 实机与 4K 投屏量化项（`B`/`C` 级）在该文档中单列，未在实机测量前不得记为通过。

## 已知发现与边界

- 2026-12-25 的 L2 工作发现并处理了两处问题：`encodeSnapshot` 在 `len(data) < snapshotCompressMin` 时原样透传，导致小于 32 KiB 且恰好以 `JIJMZ1\n` 开头的载荷在 `decodeSnapshot` 被当作 zstd 帧（`JIJMZ1\n` 静默解成空、`JIJMZ1\n...` 报解压错误）；已让带 magic 前缀的短载荷同样走压缩，并在 `snapshot_property_test.go` 加回归用例。另一处是 `internal/remote/hostgit_test.go` 测试假实现的并发读写，已加锁。
- 快照 JSON 往返对有损但语义无关的表示不做严格恒等：空的非 nil `Bots`/`Skills`/`HostCommands`（`omitempty` 会丢）与 `BotMemoryRecord.Data` 的空白排版（`RawMessage` 会被压缩）。`FuzzWorkspaceSnapshotJSON` 在比较前做这三类规范化；随机往返测试只生成无歧义值。
- `internal/app` 与 `internal/hostcore` 的 `-race` 已在 2026-12-25 修绿并纳入 `make test-race`；同一轮还修了 `internal/remote/hostgit_test.go` 测试假实现的并发读写与 `internal/cron` 等属性测试的稳定性问题。`internal/hostcore` 的 Pi 目录测试改为不依赖 pi 版本是否附带内置模型（按 `fixture/<id>` 查找），workspace monitor 测试去掉固定 `time.Sleep` 断言并等待异步持久化。

## 新增一条验证时

- 新的纯逻辑不变量 → 在对应包写确定性属性测试（固定种子 + 独立 oracle）；需要打任意输入的再写 `Fuzz*` 并把它加进 `Makefile` 的 `fuzz` target。
- 新的状态机或协议模型 → 在 `docs/formal/<name>/` 放 `run.sh`、`README.md`、`anchors.txt` 与模型文件，加进 `Makefile` 的 `formal` target。
- 代码移动或改名 → 更新 `anchors.txt`（或模型与 README）；`make formal-anchors` 应当通过。
- 定律被证伪时不要只改生成器缩小输入范围：先确认是代码 bug 还是模型/前置条件写错，再决定修哪边。
