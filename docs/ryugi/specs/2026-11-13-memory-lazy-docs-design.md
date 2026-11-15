# 聊天文档懒加载与图片缓存瘦身

日期：2026-11-13
状态：已批准

## 一、背景

2026-11-13 15:20 到 15:38 对运行中的 jijm（PID 22521）实测：

- jijm 主进程 footprint：481 MB 涨到 666 MB（20 分钟增长 185 MB）
- 匿名 VM_ALLOCATE（Go 堆为主）：312 MB 涨到 490 MB
- 图形（IOSurface、graphics、IOAccelerator）：118 MB 涨到 126 MB
- MALLOC_SMALL：34 MB

Go 堆的两个已知大头：

1. 所有聊天文档常驻：`localDocsService.load()`（internal/app/localdocs.go:181）在启动时把 workspace 和 docs 下每一个聊天快照都读进 `s.chats`，之后只有聊天被删除才移除。当前 docs 目录 61 MB，最大单个快照 15 MB、4745 行；JSON 物化成 Go 结构通常再放大 2 到 4 倍。打开过的聊天还会在 `chatState.items` 再留一份投影。
2. 图片 LRU 预算过大：本地图片缓存上限 256 MiB（internal/app/chat_images.go:40），文档 blob 图片缓存上限 128 MiB（internal/app/images.go:43），两者都按压缩字节加解码像素计费，最坏可占约 384 MiB。

同一次测量里 13 个聊天 sidecar 共约 2.2 GB，那是另一个议题（P0），不在本设计内。

## 二、目标

1. 启动后不再让全部聊天文档常驻：服务最多保留 `maxLoadedChatDocs`（3）个已加载文档，最近使用的留在内存，其余按 LRU 驱逐；当前显示的聊天固定保留。
2. 保留启动时的崩溃恢复（running 改成 interrupted）和执行队列扫描，但内存峰值只与保留数量有关，不与聊天总数有关。
3. 同步、执行、blob 等待链路在文档被驱逐后仍然正确：所有访问按需加载，`waiting_blob` 项在文档不在内存时也能被新的 blob 唤醒。
4. 图片缓存预算降到本地 64 MiB、blob 32 MiB；切换显示的聊天时释放已解码图片。

## 三、非目标

- 不改 sidecar 生命周期（P0，空闲聊天回收）。
- 不驱逐 `chatState.items` 投影、`rowsMemo` 或 terminal 的 2 MB scrollback。
- 不引入 pprof、内存面板或新指标。
- 不改同步协议、文档 schema、压缩阈值或 `jijm.chats` 形状。
- 不改手机端和远端主机行为。

## 四、约束与现有不变量

- `localDocsService` 的所有状态在 `s.mu` 下访问；App 状态只由 UI 线程改。
- 本地优先同步：每个变更先落 op log 再返回；压缩（`CompactChat`）先写快照再截断 op log。因此按需重新加载看到的磁盘状态是权威的。
- 聊天文档的 id 来自 `localChatDocIDs(dir)`（快照或 op log 任一存在即算）。
- 工作区行（`workspace.Chats`）先于聊天文档存在；墓碑聊天不再加载。
- `execChatIDs`、`SyncSnapshot`、`SyncOpsSince`、`SyncApply`、`SyncImportSnapshot`、`LoadChatItems`、`AppendChatItem`、`SetChatItem` 系列已经通过 `chatDocLocked`（localdocs.go:1280）按需加载；本设计沿用这个入口。

## 五、P1：聊天文档懒加载与 LRU 驱逐

### 5.1 服务状态

`localDocsService` 增加：

```go
const maxLoadedChatDocs = 3 // 当前聊天 + 最近 2 个

docUse      map[string]uint64          // chatID 到最近使用序号
docUseSeq   uint64
activeChat  string                     // UI 当前显示的聊天，驱逐时跳过
blobWaiters map[string]map[string]bool // blobID 到等待它的 chatID 集合
```

### 5.2 load() 不再读聊天文档

localdocs.go:181 的 `load()` 保留：

- workspace 快照与 workspace op log 的读取、重放、主机行刷新；
- 用 `localChatDocIDs(s.dir)` 找出墓碑聊天并 `store.DeleteChat`；
- `s.workspace`、`s.revisions`、HLC 观察。

删除（或改为不执行）：对每个聊天 `store.LoadChat` 加 `ReadChatOps` 的循环（localdocs.go:216-242）。`s.chats` 从空开始，`chatOps` 和 `chatBytes` 在 `chatDocLocked` 加载时补算（它已经这么做了）。

`LoadWarning` 不再由 `load()` 产生，改由 5.3 的启动扫描填写。

### 5.3 启动扫描：恢复加执行候选

新增 `localDocsService.StartupChatExecScan() ([]string, error)`（放在 chat_exec_docs.go），`s.mu` 内按 id 顺序执行：

1. `localChatDocIDs(s.dir)` 取全部聊天文档 id。
2. 对每个 id：
   - workspace 行存在且 `Deleted` 则跳过；
   - not `chatExecRecoverableLocked(id)` 则跳过（另一台主机负责执行）；
   - `chatDocLocked(id)` 加载；失败则记入 unreadable 列表并继续；
   - 把该文档里所有 `item.Exec.State` 等于 `"running"` 的项写成 interrupted（`appendChatOpLocked`，保留 attempt），与现有 `MarkRunningItemsInterrupted` 完全一致；
   - 若 `chatExecBoundLocked(id)` 且存在可执行项（`execUserItemLocked` 且 exec 状态为 `""` 或 `queued` 或 `waiting_blob`），把 chatID 加入返回值。这段判定抽成 `chatExecCandidatesLocked(chatID)`，与现有 `chatExecCandidates` 共用，避免两套逻辑。
3. 有 unreadable 文档时按现有文案填 `s.loadWarning`（`app: unreadable chat documents: ...`）。
4. 返回非 nil 的候选切片（没有候选时返回空切片，不能返回 nil）。

`MarkRunningItemsInterrupted()` 保留为薄包装：`_, err := s.StartupChatExecScan(); return err`，现有测试（mobile_itemid_test.go:189、multihost_e2e_test.go:327）不受影响。

逐文档加载使 LRU 自然生效：扫描峰值是 `maxLoadedChatDocs` 个文档，而不是全部。

### 5.4 chatDocLocked 与驱逐

`chatDocLocked`（localdocs.go:1280）改为：

- 命中：`touchChatDocLocked(id)` 后返回；
- 未命中：加载、`observeChat`、补 `chatOps` 和 `chatBytes`、注册进 `s.chats`、touch、再 `evictChatDocsLocked()`。

`evictChatDocsLocked()`：

- 当 `len(s.chats)` 大于 `maxLoadedChatDocs` 时，挑 `docUse` 最小的文档删除 `s.chats[id]` 与 `docUse[id]`；
- 跳过 `activeChat`；若只剩它一个则停止；
- 不写快照、不压缩。驱逐的安全性来自第四部分：状态已在 op log 或快照里。

新增 `SetActiveChatDoc(chatID string)`：加锁设置 `activeChat` 并立即驱逐到上限。`loadActiveMirror`（internal/app/chat_ui.go:66）在切换时调用 `a.localDocs.SetActiveChatDoc(c.meta.ID)`（远端聊天也传，钉住无害）。

`syncImportChatLocked` 里 `s.chats[chatID]` 的直接赋值（syncstore.go:480）改走同一个注册函数，确保 touch 加驱逐。

### 5.5 blob 等待索引

`chatsReferencingBlob`（localdocs.go:1673）现在只遍历已加载文档，懒加载后会漏掉被驱逐的聊天。因此维护 `blobWaiters`：blobID 到等待它的 chatID 集合，只在内存，不落盘。

重建函数 `reindexChatBlobWaitsLocked(chatID)`：先删掉该 chatID 在所有条目里的记录，再遍历该文档 entries，对每个 `item.Exec.State` 等于 `waiting_blob` 的项，若 `item.BlobID` 非空则把 chatID 加入对应集合。

调用点：

- `chatDocLocked` 注册文档后调用一次；
- `syncImportChatLocked` 替换文档后调用；
- `appendChatOpLocked` 当 `op.Kind` 是 `item.exec` 或 `item.retry` 时，对该 chatID 重新索引（此时文档已在内存）；
- `syncApplyChatLocked` 应用一批 op 后，若批内有 `item.exec` 或 `item.retry` 或该 chat 之前有 pending 缓冲，重新索引；
- `ImportChatOps` 结束后重新索引；
- `pruneDeletedChatsLocked` 删除聊天时，从所有索引条目里移除该 chatID。

`chatsReferencingBlob(blobID)` 直接读 `blobWaiters`，不再遍历 `s.chats`。

注意：索引只覆盖"文档在内存时观察到的 waiting_blob 项"。由于 5.3 启动扫描会逐个加载全部文档并重新索引，启动后索引是全量的；之后每个文档变更都会更新它。

### 5.6 openLocalDocuments 顺序

internal/app/localdocs.go:1450 的 `openLocalDocuments`：

1. `store.Open` 与 `load()`（只 workspace）；
2. `RepairChatProjectBindings`；
3. `candidates, err := svc.StartupChatExecScan()`（此时 `LoadWarning` 已填好，候选已收集）；
4. `installChatExecutorAtStart(svc, candidates)`，把 `setDocumentChangeHook`、`setChatPrunedHook` 与 5.3 收集到的候选一次性提交给执行泵，不再做第二次全量扫描；
5. 返回前若 `svc.LoadWarning` 非空照旧通知界面。

`installChatExecutor` 保留原签名（测试在用），内部改为调用 `installChatExecutorAtStart(svc, svc.execChatIDs())`——`execChatIDs` 只遍历 workspace 行，对懒加载安全。

### 5.7 可观察的行为变化

- 单独调用 `openLocalDocs` 不再立即报聊天文档损坏；损坏会在启动扫描后通过 `LoadWarning` 报出。测试改动见第七部分。
- Go 堆常驻文档从"全部聊天"降到最多 3 个；启动扫描仍逐文档读取，启动耗时基本不变（磁盘 IO 相同，省的是之后的常驻）。

## 六、P2：图片缓存预算与切换释放

1. chat_images.go:40 的 `chatImageCacheMaxBytes` 从 256 MiB 改为 64 MiB。
2. images.go:43 的 `chatBlobImageCacheMaxBytes` 从 128 MiB 改为 32 MiB。
3. 新增 `App.releaseChatImageCaches()`：清空 `chatImageCache`、`chatImageOrder`、`chatImageBytes`、`chatImageLoading`，以及 `chatBlobImages`、`chatBlobImageOrder`、`chatBlobImageBytes`、`chatBlobImageLoading`、`chatBlobImageWaiting`；保留 `chatBlobImageFailed`（失败重试节流不应因切换重置）。释放后把 `chatImageGen` 与 `chatBlobImageGen` 各加一。
4. app.go 增加 `chatImageGen uint64` 字段，与 `chatBlobImageGen` 同用法：`startChatImageLoad` 发起解码时捕获 gen，submit 安装结果时若 gen 已变则丢弃结果，不写入缓存。
5. `loadActiveMirror` 在确实切换到另一个聊天时（`switched` 为真）调用 `a.releaseChatImageCaches()`；同一聊天刷新不释放。

## 七、测试计划

新增 internal/app/localdocs_lazy_test.go，覆盖：

1. `openLocalDocs` 后 `s.chats` 为空或只剩启动扫描触及的文档；连续访问 5 个聊天后 `len(s.chats)` 不超过 `maxLoadedChatDocs`，且最近访问的仍在。
2. `SetActiveChatDoc` 钉住当前聊天：访问超过上限后 `activeChat` 的文档仍在。
3. 被驱逐的聊天再次读取（`LoadChatItems` / `SetChatItem`）结果与未驱逐时一致，op 写入后重新加载能读回。
4. `StartupChatExecScan` 返回有可执行项的 chatID，并把 running 改成 interrupted；同时 `MarkRunningItemsInterrupted` 行为不变。
5. blob 索引：聊天 A 有 `waiting_blob` 项，A 被驱逐后 `chatsReferencingBlob` 仍返回 A；A 的该 item 变成其他状态后索引移除 A。
6. 启动扫描遇到损坏文档：其余文档仍被扫描，`LoadWarning` 非空。为制造损坏，写一个非法快照文件到 docs 目录。
7. 图片缓存：`releaseChatImageCaches` 后两个缓存与计数字节归零，`chatBlobImageFailed` 保留；gen 自增后旧结果被丢弃（用已捕获 gen 直接调用安装路径验证）。

更新现有测试：

- localdocs_test.go:930 附近与 syncstore_test.go:949 附近断言 `openLocalDocs` 后立即有 `LoadWarning` 的用例，改成再调用 `StartupChatExecScan` 后断言。
- 涉及 blob 等待的测试（例如 blob_handler_test.go）若依赖全量 `s.chats`，按新索引语义调整。

## 八、验证

1. `/opt/homebrew/bin/go test ./...`（至少 ./internal/app/... ./internal/doc/...）。
2. `/opt/homebrew/bin/go vet ./...`。
3. 构建并安装，命令见任务说明。
4. 内存对比基线：主进程 footprint 481 到 666 MB（20 分钟），匿名 VM_ALLOCATE 490 MB，graphics 126 MB，图片缓存最坏约 384 MiB。本次目标：图片缓存上限降到 96 MiB 总量；常驻聊天文档从 61 MB 磁盘量级降到最多 3 个。测量方式：重启新构建后运行一段时间，ps 看 RSS 与 footprint，不强制要求特定数值，报告实际观察。
5. 回归：切换聊天后历史、图片、执行队列、blob 唤醒、同步均正常（由测试与一次手动切换覆盖）。

## 九、留给实现者的判断项

- `reindexChatBlobWaitsLocked` 放在 localdocs.go 或 blob 相关文件均可，保持就近。
- `installChatExecutorAtStart` 的候选去重、顺序保持 chatID 升序，与现有提交顺序一致。
- `evictChatDocsLocked` 的挑选用线性扫描即可（上限 3，规模小），不引入额外数据结构。
- 若发现某调用点 `deepEqual` 依赖完整 `s.chats`（例如测试辅助函数），优先修调用点，不改接口语义。

## 十、我已做的决定（有异议在报告里提出，不要擅自扩大范围）

- `maxLoadedChatDocs` 取 3：当前聊天加最近两个，覆盖聊天左右切换的常见距离。
- 启动仍做一次全量扫描：崩溃恢复与执行队列不能省，但扫描逐文档进行并受 LRU 约束。
- blob 等待索引用内存索引而不是启动时把文档都留着：内存与正确性解耦。
- 切换聊天整表清空图片缓存，而不是逐个聊天标注：实现简单，回收确定。
- 不引入 GOMEMLIMIT 或 runtime 调参：先把结构性占用降下来，再评估。
- 不驱逐 `chatState.items` 投影、`rowsMemo`、terminal scrollback：不在本次范围。

## 十一、交付

- 设计文档写入 docs/ryugi/specs/2026-11-13-memory-lazy-docs-design.md，用以上内容原文。
- 代码改动、测试、构建安装按任务说明执行并报告。
