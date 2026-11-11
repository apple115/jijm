# 桌面端作为远端 host 的客户端

状态：已实现（`internal/app/remotehosts.go`、`internal/app/remotesync.go`）。
设计来源：[local-first-sync §5、§8.1–8.4、§9、§11.2](../ryugi/specs/2026-11-10-local-first-sync-design.md)。
传输层：[sync-wire.md](sync-wire.md)（QUIC 直连 + 现有 PSK 握手 + AEAD 帧）。

## 1. 一句话

桌面 jijm 可以同时是若干台远端 host 的**客户端**：持久化配对记录，每台 host
一条独立会话，双向同步 workspace 文档和 chat 文档，并在设置界面暴露连接状态。
本机自己的 host 角色不受影响；没有配对过 host 时不建连接、不起 goroutine。

## 2. 文件位置

配对记录在配置目录下的 `hosts.json`，与 `mobile.json` 同目录（macOS 即
`~/Library/Application Support/Jijm/`）：

- 权限 `0600`：每条记录都带 PSK。
- 写入是原子的：同目录临时文件 → `fsync` → `rename`；崩溃不会留下半个文件。
- `JIJM_SETTINGS` 改变设置文件位置时，`hosts.json` 跟着走；`JIJM_HOSTS`
  可以直接指定整个路径（测试和多实例用）。
- 文件不存在 = 没有配对；文件损坏 = 一条 notice，管理器保持可用（空列表），
  原文件**不被改写**，方便人工恢复。

## 3. hosts.json 格式

```json
{
  "version": 1,
  "hosts": [
    {
      "host_id": "8f3a1c2d4e5f6071",
      "name": "",
      "kind": "linux",
      "addrs": ["192.0.2.10:47800"],
      "cert_fingerprint": "<sha-256 hex>",
      "psk": "<base64url>",
      "relay_url": "wss://relay.example/sync",
      "room": "<32 hex>",
      "workspace_id": "8f3a1c2d4e5f6071",
      "device_id": "0d1e2f3a-4455-4678-9abc-def012345678",
      "paired_at_ms": 1762764000000,
      "last_seen_ms": 1762764999000
    }
  ]
}
```

| 字段 | 含义 |
|---|---|
| `host_id` | host 的稳定文档 id（16 位小写 hex） |
| `kind` | `macos`、`linux` 或 `vps` |
| `addrs` | 直连端点（`host:port`），由配对链接的 `host` 列表 + `port` 展开 |
| `cert_fingerprint` | host 证书的 sha-256，连接时固定校验 |
| `psk` | 每设备 32 字节密钥，base64url（与配对链接一致） |
| `relay_url` / `room` | relay 回退信息；只能两个都空或两个都有；直连全部失败后才使用 |
| `workspace_id` | 加入的 workspace 文档 id；与本地不一致时不同步 |
| `device_id` | host 在配对时分配给本客户端的身份，**重连必需**（见 Ledger） |
| `paired_at_ms` / `last_seen_ms` | 配对与最近一次成功接触的时间 |

记录写入前校验：host id / room 为 hex，指纹 32 字节，PSK 32 字节，kind 枚举，
workspace 与 device id 非空，**至少有一个直连地址或完整 relay 信息**——两者
都没有的 host 永远连不上，直接拒绝。

同一 `host_id` 再次配对是**整体替换**：地址、指纹、workspace、尤其是 PSK 全部
以新链接为准。旧密钥不会在重新配对后残留。

## 4. 配对

`App.AddRemoteHost(uri)` 接收 host 生成的 `jijm://pair?...` 链接：

- 走 `remote.ParsePairingURI`；缺少 `workspace` / `host` / `kind` 的旧链接
  直接拒绝，并提示「这个配对链接来自旧版本……请在 host 上重新生成配对链接后
  再添加」——不猜测、不迁移、不落盘。
- 链接里的 host 列表是裸主机名，平台端口补在配对链接的 `port` 上；已经带端口
  的值原样保留。
- 链接里没有 host 显示名，`name` 先留空，界面回退显示 `host_id`。

新增/删除 host 后立即生效：新 host 立刻开始第一条会话，删除会先停掉它的
worker 再删记录。

## 5. 客户端会话

每台 host 一个 worker，同一时刻最多一条 QUIC 连接：

1. **本机检查**：本机文档层必须已打开，且 `WorkspaceID` 已确定。记录里的
   workspace 与本机不同则不拨号，记 `LastError`，每次运行只发**一条** notice
   （设置行一直保留错误），之后按 30 s 重试等待人工重新配对。
2. **连接**：`remote.Dial` 按 `addrs` 顺序直连，固定证书指纹，PSK 握手，
   `device_id` 取自记录。记录带 `relay_url` / `room` 时，relay 作为**最后
   一个候选**追加在直连地址之后：所有直连都失败才打开
   `wss://<relay>/v1/device?room=<room>` 设备 WebSocket。失败按 1 s → 2 s
   → 4 s → …… → 30 s 退避重拨；成功后立即跑第一条会话，退避复位到 1 s。
3. **同步**：每次会话新建一个 `localsync.Engine`，store 是 `clientSyncStore`
   ——客户端持有**全部**未删除且可读的 chat 文档加 workspace（workspace 排
   第一，聊天行先到）。流程：
   - `sync.hello` → 读 `sync.plan`；host 完全没有的文档直接推完整 snapshot；
   - 其余文档 `sync.pull`，按回复是 `sync.ops` 还是 `sync.snapshot` 应用；
     snapshot 只有在**覆盖本机 vv** 时才导入，否则先 push 本地 op 再重拉，
     最多 3 轮——超过 3 轮说明双方持续分叉，本会话报错；
   - 应用完再 `sync.push` host 缺少的 op（本地日志已不能证明连续性时改发
     完整 snapshot），读 `sync.ack`；
   - 客户端发出的消息超过 512 KiB 时自动拆成 `sync.chunk` 帧，接收端重组。
4. **增量与对账**：会话成功结束后保持连接，每 30 s 再跑一次；本地文档写入
   经现有 `setDocumentChangeHook` 汇聚，200 ms 防抖后触发一次会话。同步本身
   应用远端 op 时会给 apply 包一层抑制计数，不会自触发空转。
5. **失败**：拨号失败或连接断开 → 关连接、记 `LastError`、按退避重拨；
   host 在线上回 `workspace_mismatch` 与本地 workspace 不符同路径处理：每
   次运行一条 notice，不写任何文档。

### 附件通道（与文档会话同一条连接）

- **事件 pump**：连接建立后每个 host 起一个 goroutine 消费 `blob.wanted`，
  只处理该事件；本机持有的 id 逐个上传，同一连接内按 id 去重（`uploaded`），
  正在传输的 id 不重入（`inFlight`）。一个附件失败只记 `lastErr`，pump 继续
  读下一条。
- **会话后 pass**：每次完整会话成功后按顺序跑一次。先按
  `clientSyncStore.Docs()`（本 host 绑定的 chat）扫描文档里的 blob 引用，把
  本机缺失的字节用 `blob.get` 按 256 KiB 分页取回并校验 SHA-256；再筛出
  `kind=user`、作者是本机 device、exec 为 `""`/`queued`/`waiting_blob` 的行，
  按 ≤256 个 id 一批发 `blob.check`，只上传 host 报告缺失且本机仍持有的 id。
  这补齐了连接断开期间错过的 `blob.wanted`（行仍未被判超时的前提下）。
- pump 与 pass 共用该连接的 `remoteBlobTransfer` 锁，同一 host 的 blob RPC
  依次执行；不同 host 各有一把锁。失败不返回给会话循环：同步照常算成功，
  `LastSync` 在 pass 结束后才更新，下一次 `blob.wanted` 或下一次会话重试。

执行（item.exec）不在这里：客户端的会话只搬文档和附件，host 上现有的
executor 负责跑。

## 6. 状态与 API

`RemoteHostState` 同时来自持久化记录和 worker 实时状态：

| 字段 | 来源 |
|---|---|
| `HostID`、`Name`、`Kind`、`Addrs`、`WorkspaceID`、`PairedAt` | hosts.json |
| `Connected` | 当前是否持有可用连接 |
| `LastError` | 最近一次拨号/会话失败；下一次完整会话成功时清空 |
| `LastSync` | 最近一次完整会话结束时间 |
| `LastSeen` | 最近一次 host 接受连接的时间（也会写回 `last_seen_ms`） |
| `DocsExchanged` | 最近一次完整会话处理的文档数 |

App 接口（都在应用状态循环上执行，与 `MobileState` 一致）：

- `RemoteHosts() []RemoteHostState`：按名称、host id 排序；
- `AddRemoteHost(uri string) (RemoteHostState, error)`；
- `RemoveRemoteHost(hostID string) error`；未知 id 报错而不是假装删掉；
- `RemoteHostSyncNow(hostID string) error`：跳过 30 s 对账立刻跑一次。

生命周期：`Start` 在 `openLocalDocuments` 之后启动管理器；`Stop` 在关文档
之前停掉所有会话并等待 worker 退出。文档层没打开时不创建管理器。

## 7. 限制

- **直连优先，relay 兜底**。每个直连候选按顺序尝试，全部失败后才拨 relay；
  relay 成功同样是一次普通会话，退避与错误处理不变。只有 relay 信息的记录
  也能连上。relay 不并行抢连：直连可用时不会为 relay 建立第二条连接。
- **客户端只向每台 host 宣告绑定它的 chat**（§5、§8.4）。`clientSyncStore.Docs()`
  用该 host 的 id 过滤 workspace 行：空 host（本机）和绑定到其它 host 的会话
  都不出现在 hello 里，其它 host 的 chat 文档不会跨连接传输。`Apply` 不过滤，
  以免拒绝 host 先于 workspace 行到达的合法快照；绑定仍以 workspace 行的
  `host_id` 为唯一来源。
- **远端会话的右栏只有归属提示。** Git、终端、文件、电脑四个本机面板在远端
  会话里不显示实时数据，而是「此会话在 <host> 上运行」和 host 离线状态
  （`inspector.go`）；Browser、Capabilities、Memory 仍是本机状态。
- **审批/提问只有文档投影，没有实时回传。** 卡片和 `permission_state` /
  `question_answers` 都属于 chat 文档；远端会话没有本地 sidecar，桌面端在
  远端会话上点允许/拒绝会提示「当前 sidecar 不支持权限决定」，手机端对应的
  `ResolveApproval` / `AnswerQuestion` 返回 `unsupported`，决定不会送达 host。
- **失败的远端行没有手动重试。** 桌面端只显示「失败」/「已中断」和错误
  tooltip，不写 `item.retry`；远端行的重试入口目前只在手机端
  （`AppModel.retryMessage`）。
- **配对链接不带 host 显示名**，`name` 只能留空；要名字得等到 host 端把名字
  写进链接或在 host 身份里交换。
- 多个 jijm 进程同时写 `hosts.json` 时是最后写入者获胜；`rename` 保证文件
  完整，但进程间不合并。
- host 回的 `sync.ack` 只用于更新本地记账：`localsync.Handle` 对 ack 不产生
  外发状态，push 本身就带客户端的 vv，因此不回 ack。
- 会话级错误只影响该 host；其他 host 的 worker 不受影响。

## 8. Ledger（本任务的取舍记录）

1. **记录多出 `device_id` 字段。** 约定形状里没有它，但 host 的 PSK 握手按
   配对时分配的 device 记录认证；不持久化 device id 就无法在没有新链接时重连。
   它写在文档和 `docs` 里，属于对既定 schema 的唯一扩展。
2. **重新配对整体替换记录，含 PSK。** 旧密钥必须在换链接时消失，否则撤销语义
   失效。
3. **文档变更钩子是链式的。** `localDocsService` 只有一个回调槽，executor 已经
   占用；`installRemoteHostsDocHook` 在自己的文件里包一层，先调
   `onLocalDocumentChanged` 再调 `mgr.documentChanged`，不改 executor 的文件。
4. **apply 抑制用计数而非全局开关。** `SyncApply`/`SyncImportSnapshot` 期间
   `applying > 0`，写入回调被忽略，避免远端 op 落地后马上又触发一轮会话。
5. **relay 是最后一个候选，不是并行路径。** 带 `relay_url` / `room` 的记录
   在 `clientConfig()` 里用 `remote.ClientConfigWithRelay` 把
   `remote.RelayCandidateAddr` 追加到 `addrs` 末尾，前面的直连候选仍旧走
   原来的拨号器；全部直连失败后才打开 `/v1/device` WebSocket。退避、状态机
   和会话代码都不变，relay 连上就是一次普通会话，relay-only 的记录因此也能
   工作。没有 relay 信息时 `clientConfig()` 产出的配置与之前逐字段一致。
6. **宣告范围按 host 收窄。** `clientSyncStore` 持有目标 host id，`Docs()` 只列
   workspace 和该 host 绑定的 chat；`hostID` 为空时一台 chat 都不宣告，避免错误
   构造的 store 泄漏本机会话。`Apply`/`ImportSnapshot` 不做第二道过滤：host 的
   第一份快照可能先于 workspace 行到达本地。
7. **workspace 不匹配的 notice 每次运行一条。** 重试保持安静，设置行持续显示
   `LastError`，避免离线期间每个退避周期刷屏。
8. **客户端自己拼 chunk，而不是依赖引擎。** 引擎的 respond 会分块，但客户端
   push 的是完整 op 批次；超过 512 KiB 的帧在传输层是 1 MiB 上限，不拆就不可
   用。分块逻辑与 iOS `chunkOutbound` 一致：整条消息编码后跨帧切分，接收端按
   transfer id 重组。
