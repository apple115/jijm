# 文档同步传输（M3 wire）

状态：M3 协议已接到手机监听器；执行仍走现有 `chat.send` 实时链路。
设计来源：[local-first-sync §8](../ryugi/specs/2026-11-10-local-first-sync-design.md)。

## 方法

传输复用现有的 PSK 握手、证书固定、AEAD 帧和 `request` 响应包络，只增加一个方法：

```json
{"id": 1, "method": "sync", "params": {"messages": [ ... ]}}
```

```json
{"id": 1, "ok": true, "result": {"messages": [ ... ], "more": false}}
```

- `messages` 是 `internal/localsync.Message` 的数组，每项都是
  `{"type": "...", "payload": {...}}`；顺序即处理顺序，响应保持同样包络。
- 消息类型只有：`sync.hello`、`sync.plan`、`sync.pull`、`sync.snapshot`、
  `sync.push`、`sync.chunk`、`sync.ack`、`sync.ops`。payload 的 JSON 字段与
  `internal/localsync` 的结构体一致，不新增类型。
- 一个请求里的消息按顺序交给同一台引擎；任一消息出错则整批返回错误，已应用
  的 op 保持幂等，客户端可安全重发。
- 大消息由发送方拆成 `sync.chunk`（每块 ≤ 512 KiB），接收方重组后再处理。

### 回复分页

一个回复可能远大于一帧，因此 `sync` 的响应按整条消息分页：

- host 把后端回复切成每页编码后约 ≤ 384 KiB 的 JSON；单条消息超过预算时独占
  一页（`sync.chunk` 编码后约 683 KiB，仍在单帧上限内）。`more: true` 表示
  该连接还有未取走的排队尾页。
- 客户端看到 `more: true` 后必须再发一次 `sync`，`messages` 为显式空数组
  `[]`；host 不再调用后端，直接返回下一页。没有排队页时返回空数组和
  `more: false`。
- 尾页按连接排队，最多 64 MiB 编码字节；超过时返回错误码 `sync_backlog`，
  不会继续占用内存。
- 客户端发送方向按同样的规则分页，预算约 512 KiB 编码 JSON；一条消息不跨页，
  分块后的 `sync.chunk` 独占一次请求。一个逻辑批次的所有请求和回复页按顺序
  拼接，hello/plan、pull 的 ops+ack 仍作为一个逻辑回复数组交给调用方。
- 请求完全省略 `messages` 字段仍按旧的空批次处理（调用后端）；只有显式 `[]`
  是排空信号。不识别 `more` 的旧客户端在小回复上不受影响，大于一帧的回复
  需要新版客户端排空尾页。

### Blob 方法

附件字节不走 `sync` 消息，走同一连接上的三个普通方法（设计 §8.2/§8.4）。
请求和响应都是既有加密帧里的 `request`/`response` 包络；设备身份同样来自
PSK 握手，请求体里的任何 device id 都不被采信。

```json
{"id": 2, "method": "blob.check", "params": {"ids": ["<sha256>", "..."]}}
{"id": 2, "ok": true, "result": {"missing": ["<sha256>"]}}
```

- `blob.check`：一次最多 256 个 id；`missing` 按请求顺序列出 host 没有的 id。
- `blob.put`：参数 `{"id","transfer_id","seq","final","data"}`。`data` 是
  base64；单块原始字节 ≤ 512 KiB，整条 blob ≤ 32 MiB。同一连接按
  `transfer_id` 组装：`seq` 可以乱序、可以重复（字节相同则幂等，字节不同报
  `bad_request`），`final` 必须是最高序号且之前的序号齐全。`received` 回显
  `seq`。组装完成后整条交给后端，SHA-256 必须等于 `id` 才原子落盘；重复上传
  同一内容不重复占空间。
- `blob.get`：参数 `{"id","offset","max"}`；`max` 被夹到 256 KiB 原始字节，
  响应 `{"data","next","eof"}`。没有服务端传输状态：客户端用 `next` 继续请求，
  断线或换连接后从任意 offset 重新分页。
- 错误码：`unknown_blob`（get 的 id 不存在）、`storage_full`（host 存储配额
  满）、`bad_request`（id 不是 64 位小写 hex、chunk 超限、final 缺口、重复块
  字节不一致等）。
- host 执行一条 item 前发现附件缺失时，向作者设备推送一次
  `{"event":"blob.wanted","data":{"ids":["<sha256>", "..."]}}`。它是增量事件：
  旧客户端按未知事件忽略，不会断开连接。
- blob id 只接受 64 位小写十六进制 SHA-256；其他 id 在任何方法里都是
  `bad_request`，存储层因此永远读不到 blob 目录之外。

## 身份

### 配对链接

新链接在原有参数之外带上：

| 参数 | 含义 |
|---|---|
| `workspace` | 要加入的 workspace 文档 id（16 位小写 hex） |
| `host` | 本 host 的文档 id（16 位小写 hex） |
| `kind` | `macos`、`linux` 或 `vps` |

`host` 同时是手机直连地址的既有参数（可重复）。为避免破坏旧解析器，新链接把
host id 放在第一个 `host` 值，并额外写一个 `host_id`：

```text
jijm://pair?v=1&...&host=0123456789abcdef&host_id=0123456789abcdef&host=192.168.1.10&workspace=fedcba9876543210&kind=macos
```

解析规则：

- 有 `host_id` 时以它为准，并从地址列表移除同值项。
- 没有 `host_id`、但链接带 `workspace` 或 `kind` 时，第一个 16 位小写 hex 的
  `host` 值视为 host id，其余仍是地址。
- 完全没有 `workspace`/`host`/`kind` 的旧链接照常解析，三个身份字段为空；手机
  遇到旧链接不做文档同步，提示重新配对。
- 三个身份字段必须同时出现、都非空，`kind` 必须是上面三个值之一。workspace
  和 host id 的格式校验由客户端做（16 位小写 hex），Go 侧负责非空与 kind。
- 链接里的 `workspace` 是发链接那一刻的 id。空 host 要到收到 `sync.hello` 后才
  加入 workspace，因此在那之前发出的链接仍带旧 id；手机会话用自己的 LocalDocs
  workspace id 发 `sync.hello`，重新配对时拿到的是加入后的 id。

### 连接

- `sync` 只在握手完成后的加密帧内可用；服务端使用连接握手确定的设备 id，
  忽略请求体里的任何 `device_id`，后端收到的始终是认证过的 id。
- host 为每个认证设备保留一个 `localsync.Engine`（map + mutex）。`Handle` 不是
  并发安全的，所有调用都经 `callUI` 串行到 UI 线程；文档服务自身再加锁，不与
  UI 写入竞争。
- 引擎用本机 workspace id 和本机 device id 构造；手机自己的 device id 只出现在
  `sync.hello` 里。
- `sync.hello` 的 workspace id 不匹配时返回错误码 `workspace_mismatch`，消息里
  带本地和对方的 workspace id。其它引擎错误沿用 Go 类型（例如 schema 不匹配
  仍然是 `*localsync.SchemaError`），错误码为 `internal`，消息保留原因。
- host 只服务绑定到自己的 chat 文档（设计 §5、§8.4）。host 引擎的 store 只列出
  workspace 和 workspace 行 `host_id` 为空或等于本机 device id 的存活会话；绑定到
  另一台 host 的会话不出现在本机 hello 的文档列表，直接按 id 的 pull/push/snapshot
  也只会得到空 ack，不会读取或写入该文档。
- 空 host 会加入 workspace（设计 §7.2）：`sync.hello` 的 workspace id 与本机不同
  时，若本机还没有任何 project/chat 行（墓碑也算历史）且从未加入过别的
  workspace，host 采用对方 id、持久化后照常返回 plan；否则仍返回
  `workspace_mismatch`，本机文档不变。加入只发生一次：成功后的 host 即使文档
  仍为空也拒绝第三个 workspace。
- 未打开本地文档（另一个 jijm 进程占用文档目录）时，`sync` 返回明确的
  `local documents unavailable` 错误，不会 panic。

### Host 列表

- 打开文档时，host 用既有的 `host.upsert` op 立即刷新自己在 workspace 文档里
  的行：机器名、`kind`（macOS 为 `macos`，其它为 `linux`）、
  `last_seen_ms = now`。
- 同步路径最多每 5 分钟刷新一次同一行。手机每篇文档发一批同步消息，若每批都
  写一行，`host.upsert` 会占满 workspace op log（参考日志里 93% 的 op 都是
  它）；`last_seen_ms` 只是信息性字段，host 在线状态来自实时连接。进程名或
  `kind` 变化时立即重写，导入 workspace 快照后也立即重写。
- 因此手机同步后能在 `workspace.Hosts` 里看到这台 host。

## 当前限制

- 绑定的 host 已会执行同步进来的 user item：文档变化（`sync.apply`、快照导入、
  打开文档、图片落盘）触发重扫，每个 chat 同时只跑一个 turn，按
  `(hlc, device, item_id)` 排序排队；开跑前写 `item.exec=running` 认领，结束写
  `done`/`error`。绑定到其它 host 的 chat 不排队、不执行；启动时把本机
  `running` 的 item 改为 `interrupted`，之后由 `item.retry` 重跑。
- host 已实现 `blob.check/put/get` 和 `waiting_blob` 门禁：缺附件的 item 进入
  `waiting_blob`，`blob.put` 落盘后重扫相关 chat；30 s 内没有字节则写
  `error`（`blob_missing`），`item.retry` 把状态改回 `queued` 并重新排队。
  等待开始时间只存在内存里，host 重启会重新计满 30 s。
- 客户端的上传/下载循环已接在两端：手机在 `sync` 会话成功后按本 host 绑定的
  chat 补取缺失附件，并对本机排队的行做 `blob.check`；桌面客户端在每次成功
  会话后跑同样的通道，连接存续期间还消费 `blob.wanted`。手机普通发图仍随
  `chat.send` 内联，blob RPC 是 host 等字节时的补送和丢图补取路径。实现见
  [local-blobs.md](local-blobs.md) 与 [remote-hosts.md](remote-hosts.md)。
- `blob.wanted` 只发给作者设备：server 先按连接握手分配的 device id 匹配，再
  按 `sync.hello` 里宣告的文档 device id 匹配（手机两者不同）。作者离线时事件
  丢失，item 仍按超时变成 `blob_missing`；行在超时前可由下一次成功会话的
  `blob.check` 补查，超时后需要 `item.retry` 重新排队。
- `blob.put` 的 `final` 块一旦交给后端，连接内的组装状态就丢弃；后端失败
  （例如 `storage_full`）后客户端必须从 `seq=0` 重传，不能只重发 final。
- 双方都压缩掉对方缺失的 op 时，引擎返回 `ErrSnapshotDiverged`；v1 不合并，
  需要重置或重新配对。
- `jijm-remote-fixture` 只服务实时投影，不提供文档；它的配对链接不带身份，
  手机不会对 fixture 发起同步。
- relay 只转发加密字节，sync 帧不因 relay 改变。
- host 只持有并服务绑定到自己的 chat 文档（设计 §5）。其它 host 的会话只以
  workspace 行的元数据形式存在；客户端若仍把该文档推给未绑定的 host，host 以
  空 ack 忽略，不会落盘。
- 加入 workspace 后本机 workspace id 不再改变；非空或已加入的 host 拒绝再次
  加入，v1 不做 workspace 合并。加入记录写在文档目录的 `workspace.join`，与
  workspace 快照的 id 不一致（例如写入中途崩溃）时忽略，加入可重试。

## Ledger（blob 传输与等待门禁的取舍）

1. **`blob.get` 用无状态 offset 分页，偏离设计 §8.2 的
   `transfer_id + seq + final` 形状。** 设计把 `sync.chunk` 的分块形状同时
   写给 blob；下载若也维护服务端 transfer 状态，重连、并发拉取和 host 重启
   都要额外记账，而按 offset 分页只需 `{data, next, eof}`，任一客户端在任何
   连接上都能续读。`blob.put` 仍保留设计的 `transfer_id + seq + final`，
   因为上传必须知道“整条何时到齐”。
2. **等待截止时间只存在内存里。** 文档 schema 没有 `wait_since` 字段，加字段
   会牵动 LWW 与快照格式；executor 用 `chat+item` 键记录首次等待并武装 30 s
   定时器。host 重启后从下一次扫描重新计时，最长会多等一个窗口才变
   `blob_missing`。这是有意的：重启后 item 仍在队列里，重跑恢复流程比凭旧
   时间戳立刻判失败更安全。
3. **组装容忍乱序与重复。** 每个连接每个 `transfer_id` 用 `seq → bytes` 的
   map 累积，相同 seq 的相同字节视为重试，不同字节视为协议矛盾并报
   `bad_request`。`final` 必须覆盖 `0..seq` 且不能小于已收到的序号；缺口时
   保留传输让客户端补齐后重发 final，序号矛盾的传输直接丢弃。单连接最多 4
   条并行传输，每条 ≤ 32 MiB，避免一个恶意客户端按传输数量放大内存。
4. **内容校验放在 backend（App），不放在 server。** server 只负责分块与大小
   上限；`App.BlobPut` 在落盘前比较 SHA-256 与 `id`，存储层再做原子写。这样
   fixture、fake backend 和真实 App 共用同一协议，而真实 host 的
   “id 必须等于内容”约束只有一处。
5. **三个 blob 方法走 `callUI`，和现有 Backend 调用一致。** 因此 `blob.put`
   的哈希与原子写发生在 UI 线程；单条 blob 上限 32 MiB，对手机一次一张截图
   的场景足够短。若以后要传大文件，应像 `chat.image` 一样把慢 IO 移到 server
   的 goroutine，并让 backend 自己 post 需要 UI 状态的部分。
6. **`blob.wanted` 是附加事件，不改变任何现有帧。** 旧客户端在
   `handleInbound` 的 `default` 分支忽略未知事件；server 只在有等待 item 时
   推送，且每个等待 item 的每个 id 只推一次（重扫不重复）。
7. **作者设备用两个 id 匹配。** PSK 握手分配的 pairing device id 与手机
   `LocalDocs` 的文档 device id 不同；server 在成功处理含 `sync.hello` 的批次
   后记住后者，`PushBlobWanted` 命中任一即投递。作者离线时不排队，事件丢失，
   由超时兜底。
8. **`blob.put` 完成即丢弃连接内组装状态。** 后端若返回错误（`storage_full`
   等），客户端必须从头重传；QUIC 本身可靠，final 的响应丢失极罕见，为它保留
   已组装字节不值得多占 32 MiB。
9. **`blob.check` 一次最多 256 个 id。** 手机一次会话引用的附件远少于此；
   上限让请求帧和 UI 线程上的扫描都有界。
