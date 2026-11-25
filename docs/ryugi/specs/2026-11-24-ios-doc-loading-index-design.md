# iOS 文档加载优化设计：摘要索引与按需物化（v2）

状态：proposed 2026-11-24（已根据代码走查修订）

## 1. 问题

`LocalDocs` 启动时会把本机文档目录下所有 `chat-*.snapshot.json` 和 `chat-*.ops.jsonl` 全部解析并重放到内存。当前手机实测数据：

- 总大小 127 MB
- 100+ 个会话快照、120+ 个操作日志
- 单个最大会话 12.2 MB

在模拟器导入该副本复现，打开 `LocalDocs` 同步耗时 9.1 秒。此前将 `loadAllChats` 挪到首帧之后的补丁只隐藏了白屏，但并没有改变加载模型，且连接建立后仍有 **4 条常规路径** 会重新把会话文档全部或高频物化：

1. `SyncSession.transferBlobs`：`fetchMissingBlobs` 和 `uploadQueuedBlobs` 各自调用 `boundChats`，把该 host 绑定的每个会话都加载一遍。
2. `AppModel.applyConnectionState(.ready)`：触发无范围 `flushQueuedMessages(chatIDs: nil)`，扫描所有在线 host 的存活会话。
3. `AppModel.queuedBlobIDs`：离线发送和每次拉取远程图片触发 `blobs.trim` 时，无范围扫描全部会话。
4. `AppModel.queuedLocalMessages`：`applyChat` / `applyChatDelta(reset: true)` 收到未加载会话的事件时，在主线程调用 `docs.loadChatItems(chatID)` 检查是否有未消费的本地消息。

核心根因在于架构把**“文档存在”**和**“文档驻留内存”**混为一谈：列表只需要 workspace 行和预览，sync hello 只需要每个会话的 VV，附件传输和缓存淘汰只需要 blob ID 集合——它们都不需要把完整 `ChatDoc` 物化到内存里。

## 2. 目标

- 打开文档库和渲染首帧不读任何会话文档：127 MB 样本下 `LocalDocs` 打开耗时 < 100 ms，首帧前会话文件读取次数为 0。
- 启动、连接、同步、缓存淘汰路径不物化无关会话：VV 交换、附件同步、排队消息发现、blob 固定、主线程 `queuedLocalMessages` 均由索引（或已加载内存）直接回答。
- 首次升级建索引过程**低内存、可中断续建**：冷索引扫描不将未打开的 `ChatDoc` 驻留内存，避免 127 MB 全量反序列化引发 iOS Jetsam OOM。
- 保持现有同步协议、snapshot/op 文件格式和离线发送语义不变。
- 安全性底线：**过期的索引绝不能多报（over-advertise）磁盘文件中尚不存在的状态**；崩溃只会“少报”，不会丢失或破坏同步一致性。

## 3. 非目标（留给 Phase 2）

- 部分同步（手机仍保留全量会话，与现状一致）。
- 更改 snapshot/op 的线协议或磁盘文件格式（或迁移 SQLite）。
- 未打开会话的远端 op 延迟物化（Phase 2：直接追加到 ops 日志并推进索引 VV）。
- 已打开会话的 LRU 内存驱逐（Phase 2；但本阶段冷建索引本身不驻留内存）。
- 普通会话点开时的异步加载与 loading 态（Phase 2；本阶段保留有限预热，确保高频会话秒开；如需要可单独前置）。

## 4. 详细设计

### 4.1 本地摘要索引 `docs/chat-index.json`

本地专用文件，原子替换写入（权限 `0o600`），永不参与同步：

```json
{
  "version": 1,
  "chats": {
    "<chatID>": {
      "vv": {"<device>": 123},
      "max_hlc": {"ms": 1760000000000, "counter": 3},
      "snapshot": {
        "ino": 12345678,
        "bytes": 123456,
        "mtime_sec": 1760000000,
        "mtime_nsec": 123456789
      },
      "ops": {
        "ino": 12345679,
        "bytes": 456,
        "mtime_sec": 1760000000,
        "mtime_nsec": 123456789
      },
      "has_pending_ops": false,
      "pending_local": 1,
      "pending_blob_ids": ["<blobID>"],
      "blob_ids": ["<blobID>"]
    }
  }
}
```

字段与校验规则：

- **文件戳（`FileStamp`）**：使用 POSIX `stat()` 读取 `(ino, bytes, mtime_sec, mtime_nsec)`，不使用 `FileManager.attributesOfItem`（避免 `Date` 精度损失和性能开销；加入 `st_ino` 可识别原子 rename 替换的同大小/同 tick 文件）。
- **缺失文件与 `.bak` 保护**：
  - `snapshot` 或 `ops` 为 `null` 表示该文件不存在，校验时必须匹配“文件不存在”，而非 0 字节文件。
  - **`.bak` 回退保护**：若 `chat-<id>.snapshot.json` 不存在但 `chat-<id>.snapshot.json.bak` 存在，说明处于备份恢复态，该条索引**永不信任**（视为失效，走 `DocStore.loadChat` 的 `.bak` 恢复路径）。
- **`has_pending_ops`**：该文档是否存在乱序 gap 缓存的 `pendingOps()`，用于保护 `syncOpsSince` 快路径。
- **`pending_local`**：`kind == "user" && author == deviceID && exec == nil` 的本地未消费用户消息数。
- **`pending_blob_ids`**：`kind == "user" && author == deviceID && isQueuedExecState(exec?.state)`（即 `exec == nil` 或 `state` 为 `""` / `"queued"` / `"waiting_blob"`）的消息所引用的去重 blob ID 列表。
  - 与 `SyncSession.uploadQueuedBlobs` 的筛选口径严格一致，防止 host 已将消息标为 `waiting_blob` 后断线重连时漏传附件或被 `blobs.trim` 误删。
- **`blob_ids`**：该会话所有消息引用的去重 blob ID 列表。当前手机 100 个会话合计仅 ~40 条 blob 引用，整份索引文件只有几十 KB。
- **容错**：`LocalDocs.init` 读取 `chat-index.json`；文件缺失、版本不匹配或 JSON 损坏时直接视为空索引，绝不阻断打开。同时用 `max_hlc` 预热本地 HLC 时钟。
- **清理**：
  - 删除会话、清除 retained copy、workspace reset/repair 时同步移除对应索引项。
  - `LocalDocs.init` 启动时做一次**仅扫描文件名**（`contentsOfDirectory`，不读文件内容）的轻量清理：对 workspace 中已标记 `deleted` 且不在 `retained` 中的会话，删除磁盘残留文件及索引项（补齐删掉 `loadChats()` 后的孤儿文件清理）。

### 4.2 统一查询规则：内存优先，已校验索引兜底

**所有元数据查询**（`syncVV`、`blobIDs`、`pendingBlobIDs`、`pendingLocalChatIDs`、`hasPendingLocal`）必须统一遵循三级优先级：

1. **已加载内存优先**：若 `self.chats[chatID]` 已在内存中，直接从内存文档计算并返回。
   - 关键意义：`SyncSession` 中 `exchange()`、`restorePendingAdoption()` 或实时写入刚刚修改了会话但尚未 `flushChatIndex()` 时，紧随其后的 `transferBlobs()`、`flushQueuedMessages()`、`queuedBlobIDs()` 仍能立即可见最新的 `blob_ids` / `pending_blob_ids` / `pending_local`，不会漏同步刚拉下或刚恢复的图片。
2. **已校验索引兜底**：若不在内存中，对磁盘文件做 POSIX `stat()`（含 `.bak` 保护）校验索引项；匹配则直接用索引回答，不加载文档。
3. **缺失或过期**：按调用方语义处理（见 4.4 / 4.5 / 4.6）。

### 4.3 索引生命周期、锁顺序与持久化安全

- **脏标记**：任何文档写入路径都将该会话标为 dirty（`appendChatOp`、`applyRemoteChatOps`、`syncImportSnapshot`、`compactChat`、exec/field/blob 更新）。
- **派生字段计算**：写入路径不做逐 op 增量维护；查询已加载文档时直接读内存，落盘索引时从已加载文档一次性重算 `vv`、`max_hlc`、`has_pending_ops`、`pending_local`、`pending_blob_ids`、`blob_ids`。
- **消除 TOCTOU 的持久化闸门**：
  - `flushChatIndex()` 持有 `LocalDocs.lock`，收集需要持久化的索引快照，然后调用 `DocStore.saveChatIndex(...)`。
  - **`stat()` 必须在 `DocStore.batchLock` 内部执行**（不可在拿 `batchLock` 前提前 `stat`！因为 `withBatchedWrites` 调用 `store.endBatch()` 时不持有 `LocalDocs.lock`）：
    1. `DocStore` 获取 `batchLock`。
    2. 若 `batchActive == true` 或 `!batchedOps.isEmpty`，立即拒绝写入并返回 `false`；`LocalDocs` 保留 dirty 集合并置 `indexFlushPending = true`。
    3. 确认无活跃批次且无残留缓冲 op 后，在 `batchLock` 内对脏会话逐一执行 POSIX `stat()` 生成最新文件戳；对非驻留扫描条目（见 4.4）复核其扫描前后的文件戳是否一致，不一致则丢弃该条不写入。
    4. 原子写入 `chat-index.json` 并返回 `true`；`LocalDocs` 清空 dirty 集合并复位 `indexFlushPending = false`。
  - **安全性保证**：
    - `endBatch` 失败时缓冲 op 仍在 `batchedOps` 中，索引拒绝落盘，不会把未落盘的 VV 写进索引。
    - 索引落盘一定发生在 doc 文件已经 `fsync` 落盘且无缓冲 op 之后。
    - 若在 doc 写入与索引落盘之间崩溃，重启后文件戳不匹配，该会话自动退化为重新加载，只会“少报”。
- **Flush 时机**：
  1. 首次冷索引扫描期间每新增 16 个索引条目 checkpoint 一次，以及每次 sync session 结束时（`defer`，即使中途报错也保留已建好的索引）。
  2. 有限预热（bot + 最近 3 个会话）结束后。
  3. `sendOffline()` 离线入队写盘成功后（单次用户操作、无 batch，立即落盘索引）。
  4. `withBatchedWrites` 中 `store.endBatch()` 成功后，**若 `indexFlushPending == true`** 则立即补刷一次（防止 sync 结束时恰逢实时写入 batch 导致索引被拒后长期悬空）。
  5. `flushPendingWrites()`（App 退后台）在 `endBatch()` 成功后。
  6. `close()` 中：**必须在 `saveChat` 循环全部完成后**再调用 `flushChatIndex()`（否则 `saveChat` 重写快照会立刻让刚写的索引失效）。

### 4.4 非驻留冷扫描（解决首次建索引 OOM 与主线程锁阻塞）

当 `syncVV(docID:)` 遇到未加载且索引缺失/过期的会话时，不调用常规 `chatDocument(chatID)`（不把 `ChatDoc` 塞进 `self.chats`）：

1. 在 `DocStore.batchLock` 下检查无该会话缓冲 op，并先采集磁盘 `FileStamp`（若处于 `.bak` 回退态则允许加载但不缓存为有效索引）。
2. **释放 `LocalDocs.lock`**，在锁外读取并解码该会话文档，一次性提取出 `ChatIndexEntry`（`vv`、`max_hlc`、`has_pending_ops`、`pending_local`、`pending_blob_ids`、`blob_ids`）后，**立即释放 `ChatDoc` 内存**。
3. 重新获取 `LocalDocs.lock`：
   - 合并 `max_hlc` 到本地 HLC；
   - 若期间并发操作已将该会话加载进 `self.chats`，直接以 `self.chats[chatID]!.vv` 为准，不覆盖；
   - 否则写入内存索引 `chatIndex[chatID]`（附带步骤 1 采集的 stamp），供后续 `flushChatIndex()` 校验落盘。
4. 效果：首次升级全库建索引期间，峰值内存为 **O(单个最大会话)**（~12 MB），不再把 127 MB 全量对象常驻堆内存；且解析 12.2 MB 文件不阻塞主线程访问 `LocalDocs`。
5. 顺手修复 `DocStore.loadChat` + `LocalDocs.chatDocument` 重复读两次 `ops.jsonl` 的旧问题：让 `DocStore.loadChatWithStats` 一次返回 `(chat, opCount, opBytes)`。

### 4.5 同步路径（Sync）

- `syncVV`：按 4.2 规则（内存 -> 有效索引 -> 4.4 非驻留扫描）。索引温热时，hello 阶段 0 次会话文件读取；升级后首次同步在后台非驻留扫描并分段 checkpoint 落盘，全库只扫这一次。
- `syncOpsSince`：
  - 优先取内存或有效索引的 `(localVV, hasPendingOps)`。
  - 当 `!hasPendingOps && peerVV.covers(localVV)` 时，直接返回 `([], true)`，不读 op log 也不加载快照。
  - 当索引有效但 `peerVV` 未覆盖 `localVV` 时，**只读 `store.readChatOps(chatID)` 配合索引 `localVV`** 筛选增量 op，**不加载 snapshot**。
  - 仅在索引缺失/过期时回退加载文档。
- `syncSnapshot` / `syncApply` / `syncImportSnapshot` 语义不变，仅对 plan 点名的变化文档物化。
- `boundChats` 改为 `boundChatIDs`（只读 workspace 行，不加载会话）。
- `fetchMissingBlobs` / `uploadQueuedBlobs`：通过 `LocalDocs` 统一接口查询 `blob_ids` / `pending_blob_ids`（遵循 4.2 内存优先 + 索引兜底）。未命中有效索引的会话跳过本次附件传输（正常会话在 hello 阶段已全部建完索引，且本次 sync 改动的会话已在内存中，不会遗漏）。

### 4.6 离线排队发送、主线程检查与 Blob 淘汰保护

- **持久化的 `pendingSendChatIDs` 登记表**：
  - `sendOffline` 在 `appendChatItem` **之前**将 `chatID` 加入 `pendingSendChatIDs`，并**同步刷盘**（`localCache?.flush()`，避免 `LocalCache` 的 0.5 秒防抖导致崩溃窗口失效）；`appendChatItem` 成功后立即调一次 `flushChatIndex()`。
  - **自动清理**：`flushQueuedMessages` 扫描某个会话后，若确认其中已不存在 `kind == "user" && author == deviceID && exec == nil` 的条目，将其从 `pendingSendChatIDs` 移出并调度缓存保存，避免历史发过离线消息的会话每次重连都被永久加载。
- **`flushQueuedMessages(chatIDs: nil)`**：
  - 候选集 = `pendingSendChatIDs` ∪ `LocalDocs` 中 `pending_local > 0` 的会话（内存优先 + 有效索引）。
  - 仅加载候选集里的会话；常规无离线消息时开销为 O(0)。
  - 升级后冷索引场景下，本版本新排队的离线消息由 `pendingSendChatIDs` 立即覆盖；升级前遗留的离线消息在首次 sync 建完索引后由 `jijmSyncSessionCompleted` 触发的 flush 自动送出。
- **`queuedLocalMessages(chatID:excluding:)`**：
  - 未加载会话先查 `pendingSendChatIDs.contains(chatID)` 和 `docs.hasPendingLocal(chatID)`；若确定无未消费本地消息，直接返回 `[]`，不再在主线程 `loadChatItems`。
- **`queuedBlobIDs` 与 `blobs.trim` 安全保护**：
  - `queuedBlobIDs` 始终汇总**全库**所有会话的 `pending_blob_ids`（内存优先 + 索引，微秒级，不再只传单个 `chatID` 造成其他会话排队图片未被 pin）。
  - 在 `BlobStore.trim` 真正需要驱逐（`totalBytes > limitBytes`）时：若存在任何存活会话既不在内存中又无有效索引条目（如升级后冷索引尚未完成），先跳过本次驱逐（或在后台完成索引后再驱逐），**绝不在信息不全时误删待上传的离线图片**。

### 4.7 启动、预热与打开会话

- 移除 `loadAllChats()` 及全量 preview 后台预热。
- 生产环境 `LocalDocs` 打开时不加载任何会话文档。
- 首帧渲染后执行有限预热：bot 会话（现有逻辑）+ `LocalCache.recentChatIDs` 中最近打开的 3 个会话（不足时按 `updatedAt` 补齐最近活跃的非 bot 会话）。
- 在打开会话时更新并保存 `recentChatIDs`（目前只解码未写入）。
- 有限预热结束后调用 `flushChatIndex()`。
- 列表预览继续留在 `LocalCache.previews`，由 host 的 `chats` 事件刷新。
- 打开其他未预热会话时按需加载单会话（Phase 1 保持同步加载以兼容现有视图与单测；Phase 2 扩展 `prewarmThread` 骨架实现异步加载 + loading 态）。

## 5. 按文件改动清单

- [ios/JijmMobile/Doc/DocStore.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Doc/DocStore.swift)
  - POSIX `stat()` 文件戳（`ino` / `bytes` / `mtime_sec` / `mtime_nsec`）与 `.bak` 检测；
  - `loadChatWithStats(_:)` 消除重复读 ops；
  - `loadChatIndex()` / `saveChatIndex(...)`：在 `batchLock` 内校验无活跃 batch 与缓冲 op、执行 `stat()`、原子写 `chat-index.json`。
- [ios/JijmMobile/Doc/LocalDocs.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Doc/LocalDocs.swift)
  - 索引数据结构、加载与 HLC 预热、启动期纯文件名清理已删会话；
  - 统一“内存优先 + 校验索引”查询接口（`syncVV`、`syncOpsSince`、`blobIDs`、`pendingBlobIDs`、`pendingLocalChatIDs`、`hasPendingLocal`、`hasIncompleteIndex`）；
  - 非驻留冷扫描路径、dirty 追踪、`indexFlushPending` 补偿机制、`flushChatIndex()`、`close()` 顺序修正；
  - 删除 `loadAllChats()`。
- [ios/JijmMobile/Doc/SyncSession.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Doc/SyncSession.swift)
  - `localHelloDocs()` 冷扫描分段 checkpoint；
  - `boundChatIDs` + 索引驱动的 `fetchMissingBlobs` / `uploadQueuedBlobs`；
  - session 结束 `defer` flush 索引。
- [ios/JijmMobile/Model/AppModel.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Model/AppModel.swift)
  - 移除全量预热，改为 bot + 最近 3 个会话的有限预热；
  - 维护 `recentChatIDs` 与 `pendingSendChatIDs`（写入前同步 flush，清空后自动移出）；
  - `flushQueuedMessages`、`queuedLocalMessages`、`queuedBlobIDs` 与 `blobs.trim` 接入索引与完整性保护；
  - `sendOffline` 成功后 flush 索引。
- [ios/JijmMobile/Model/LocalCache.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Model/LocalCache.swift)
  - 持久化 `recentChatIDs` 和 `pendingSendChatIDs`。
- [ios/JijmMobile/Views/ChatView.swift](file:///Users/apple115/Develop/jijm/ios/JijmMobile/Views/ChatView.swift) 及 iPad 会话切换入口
  - 记录打开的会话到 `recentChatIDs`。
- `ios/JijmMobileTests`
  - 索引、并发竞态、同步、离线发送与启动路径测试。

## 6. 验证计划

### 单元测试
- **索引基础**：序列化往返、原子替换、缺失/损坏容忍、缺失 snapshot/ops 文件、`.bak` 存在时拒绝信任索引。
- **零物化断言**：索引有效时，`syncVV`、`syncOpsSince`（相等与被覆盖且无 pending op）、`pendingLocalChatIDs`、`blobIDs`、`pendingBlobIDs`、`queuedLocalMessages` 均不加载文档（断言 `chats` 内存字典保持为空）。
- **内存优先**：文档刚被 `syncApply` / `restorePendingAdoption` / `appendChatItem` 修改但尚未 `flushChatIndex` 时，`blobIDs` / `pendingBlobIDs` / `pendingLocal` 立刻反映新数据。
- **`pending_blob_ids` 口径**：`exec == nil`、`"queued"`、`"waiting_blob"` 均包含；终端状态不包含。
- **非驻留冷扫描**：冷索引调 `syncVV` 后返回正确 VV、写入索引，但 `self.chats` 仍为空（不常驻内存）。
- **批处理闸门与补偿**：打开 batch 追加 op 后调 `flushChatIndex` 被拒绝并置 `indexFlushPending`；`endBatch` 成功后自动补刷并写入最新文件戳；`endBatch` 失败时索引不落盘，重开从文件读出真实 VV。
- **`close()` 顺序**：已修改文档 `close()` 后重开，索引校验仍全部命中（不会因为 `saveChat` 导致失效）。
- **`syncOpsSince` 边界**：存在 gap `pendingOps` 时不走空返回快路径；需要推增量 op 时只读 ops 日志不加载 snapshot。
- **离线发送与清理**：`pendingSendChatIDs` 同步落盘覆盖崩溃窗口，消息执行完后自动移出登记表；冷索引超 256 MiB 时 `blobs.trim` 不误删未建索引会话的排队附件。
- **HLC 预热与删档清理**：从索引预热 `max_hlc`；重启后已删除会话的孤儿磁盘文件与索引项被清理。

### 性能与真机/模拟器回归（127 MB 样本）
- `LocalDocs` 打开 < 100 ms，首帧前会话文件读取为 0。
- 首次连接（冷索引）：后台非驻留扫全库一次，峰值内存不出现 300+ MB 暴涨，索引分段落盘。
- 二次启动 + 连接（热索引）：首帧前 0 读取，连接后 sync hello + `transferBlobs` + `flushQueuedMessages` 均 0 次会话文档物化。
- 全套 iOS 单测通过；列表、预览、Bot Tab、12.2 MB 大会话打开与离线发图收发均正常。

## 7. Phase 2 后续演进

- **会话打开异步化**：复用 `prewarmThread` 骨架为普通会话提供后台解码 + 轻 loading 态，彻底消除点开 12.2 MB 老会话时的主线程卡顿。
- **未打开会话远端 op 免物化追加**：同步拉到的增量 op 直接追加日志并推进索引 VV，打开时再重放。
- **已加载文档 LRU 驱逐**：限制常驻内存中的 `ChatDoc` 数量或总字节数。
- **外发快照流式/直读磁盘**：无需反序列化再重新编码即可发送 snapshot。
- **存储瘦身**：取消 `DocStore` 快照的 `.prettyPrinted` 缩进（可立省 30–50% 体积和解析耗时），或评估按需部分同步。
