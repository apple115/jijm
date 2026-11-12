# Local-first 多端同步设计（手机 + 电脑 + 多 host）

日期：2026-11-10
状态：已批准
关联：[iOS QUIC 传输](2026-11-07-ios-quic-transport-design.md)、[Cloudflare 中转](2026-11-10-cloudflare-relay-design.md)、`docs/architecture.md`

## 1. 意图与原因

jijm 现在是“桌面唯一真相 + 手机实时投影”：消息在桌面内存里，历史靠 Claude transcript 回放，手机离开桌面就只剩缓存。这满足不了三个需求：

1. 手机在桌面离线时仍能读全部历史、新建/改名/删除会话、写消息。
2. 桌面和手机各自有完整数据副本，连上后增量合并，不靠某台机器独占数据。
3. 执行端不再绑死 Mac：macOS、Linux、VPS 都可以是 host；iPhone 只当客户端。

设计目标是把用户数据改成“每端本地 CRDT 文档 + 点对点增量同步”，执行仍然发生在会话绑定的 host。传输可替换，v1 复用现有 QUIC 直连和 Cloudflare WSS 中继。

## 2. 目标

- 手机在 host 完全离线时可读全部历史并写消息；恢复后自动同步。
- 每端本地文档是完整副本；同步是增量、幂等、可乱序、断线可重来。
- 纯 Go 引擎，`CGO_ENABLED=0` 可构建；Swift 侧同构实现，共享测试向量。
- 任意能跑 hc + Claude 的机器都可以是 host；iPhone 只当客户端。
- 会话创建时绑定 host；host 离线时消息排队，host 上线后按顺序自动执行。
- 图片/附件按内容寻址，按需拉取；host 执行前必须拿到附件。
- 复用现有配对、PSK、证书固定、AEAD、QUIC 和 Cloudflare relay。
- 实时状态（run、终端、审批、Computer、Git、Files、Shell）继续走现有实时通道，不写 CRDT。

## 3. 非目标

- v1 不做 workspace 合并；不做会话迁移。
- v1 不做多用户/团队共享/账户体系。
- v1 不做应用层静态加密；依赖 OS 文件保护。
- v1 不做二进制 op 编码；JSON op log。
- v1 不让 iPhone 本地执行 hc/Claude。
- v1 不把 Cloudflare relay 做成数据存储或同步服务。
- v1 不做自动重试；崩溃后的 running turn 标 interrupted，等人点重试。

## 4. 反目标

- 不让 relay 成为信任根：所有同步帧必须在现有 AEAD 之内。
- 不让任何一端因为离线而丢本地未同步写入。
- 不让陈旧客户端用整行覆盖回退其他字段。
- 不让 host 在缺附件时静默执行。
- 不让删除的会话被晚到的 item 复活。
- 不引入 cgo/Rust 工具链。

## 5. 角色与数据所有权

| 角色 | 运行什么 | 数据 |
|---|---|---|
| macOS 客户端 / Host | mygo App + hc + Claude sidecar；可关闭 host 角色 | 本机 workspace + 绑定会话 + 其他 host 的会话元数据；本机 blob |
| Linux / VPS Host | `jijm-host` 无窗口二进制 + hc + Node sidecar | 本机 workspace + 绑定会话；本机 blob |
| iPhone 客户端 | SwiftUI App | 已同步的 workspace + 会话文档；blob LRU 缓存；不执行 |
| Cloudflare Relay | Worker + Durable Object | 只转发 AEAD 密文；不落消息 |

- 每个 host 有稳定 `host_id`；每个设备有稳定 `device_id`。
- 每个会话绑定一个 host，创建后不可变；v1 不做迁移。
- 项目归属 host：`project.host_id` 指向路径所在的执行端；`chat.project_id` 非空时 `chat.host_id` 必须等于 `project.host_id`。
- 客户端持有它同步过的所有 chat 文档；host 只持有绑定到自己的 chat 文档。
- Workspace 文档在所有已配对设备之间同步，通过客户端在 host 之间传递。

## 6. 架构

```mermaid
flowchart LR
  subgraph Clients["客户端"]
    IP["iPhone<br/>只读/写本地文档<br/>不执行"]
    MC["macOS 客户端<br/>本地文档 + UI"]
  end
  subgraph Hosts["执行端 Host"]
    MH["macOS Host<br/>hc + Claude sidecar"]
    LH["Linux Host<br/>jijm-host + hc"]
    VH["VPS Host<br/>jijm-host + hc"]
  end
  subgraph Sync["同步层"]
    Q["QUIC 直连<br/>LAN / Tailscale"]
    R["Cloudflare Worker + DO<br/>WSS 字节透传"]
  end
  IP ---|"拉取 / 推送"| Q
  MC ---|"拉取 / 推送"| Q
  IP ---|"拉取 / 推送"| R
  MC ---|"拉取 / 推送"| R
  Q --- MH
  Q --- LH
  Q --- VH
  R --- MH
  R --- LH
  R --- VH
  MH -. "执行 / 实时状态" .- MC
  LH -. "执行 / 实时状态" .- IP
```

- 同步层不是中央服务：每个客户端和 host 都有自己的本地文档，交换的是缺失的 op。
- 中继只转发 AEAD 密文；每个 host 一个 room，手机按会话的 host 选择对应 room。
- 直连（局域网 / Tailscale）优先；relay 是回退。
- 大 blob 优先直连；relay 只做兜底，免费计划按 DO 请求计费，Computer 镜像默认关闭。

## 7. 数据模型

### 7.1 文档划分

- **Workspace 文档**：项目、会话元数据、host 列表、schema 版本。所有设备同步，体积小。
- **Chat 文档**：一个会话的消息、工具行、notice、附件引用、执行状态。按会话分文件、按会话同步。
- **Blob**：图片/附件的不可变字节，按 SHA-256 寻址；不进 CRDT，走单独的 blob 拉取/推送。

### 7.2 Workspace 生命周期

- 第一个设备创建 workspace，`workspace_id` 创建时生成，之后不变。
- 后续设备/主机通过配对链接加入已有 workspace；链接携带 `workspace_id`。
- 新加入者必须是空文档（没有 chats/projects/未同步 op），否则拒绝加入。v1 不做 workspace 合并。
- 新 host 首次启动生成自己的空 workspace；被配对到已有 workspace 时，如果它是空的，接受对方的 workspace 并丢弃自己的空文档；如果已有 chats/projects/未同步 op，拒绝加入，提示“这台机器已有工作区，v1 不支持合并；请先导出/重置，或把它作为独立工作区”。
- 手机可以作为 workspace 的携带者：先与 Mac 配对拿到 workspace 快照，再把 VPS 配对到手机，手机把 workspace 推给 VPS。host 之间不直接合并 workspace。

### 7.3 Workspace 文档

```json
{
  "schema": 1,
  "workspace_id": "8f3a1c2d4e5f6071",
  "created_at": 1762764000000,
  "projects": {
    "1a2b3c4d": {
      "name": "jijm",
      "host_id": "host-7c1e...",
      "path": "/Users/apple115/Develop/jijm",
      "created_at": 1762764000000,
      "deleted": false
    }
  },
  "chats": {
    "9f8e7d6c": {
      "title": "refine workspace",
      "project_id": "1a2b3c4d",
      "host_id": "host-7c1e...",
      "model": "",
      "effort": "",
      "mode": "",
      "session_id": "claude-session-uuid",
      "created_at": 1762764000000,
      "updated_at": 1762764000000,
      "deleted": false
    }
  },
  "hosts": {
    "host-7c1e...": {
      "name": "MacBook",
      "kind": "macos",
      "last_seen_ms": 1762764000000
    }
  }
}
```

- 字段是 LWW 寄存器；`deleted` 是只增不减的墓碑。删除一旦写入，就永远隐藏；之后到达的字段更新不复活。
- `host_id` 在创建时写入，v1 不可变；`session_id` 只由 host 写。
- Snapshot 还保存每个字段的 `(hlc, device)` 元数据和删除墓碑的 HLC；上面的 JSON 只展示材料化值。没有这些元数据，压缩掉 ops 后新 op 无法做 LWW 比较。

### 7.4 Chat 文档

```json
{
  "schema": 1,
  "chat_id": "9f8e7d6c",
  "vv": {"device-a": 42, "device-b": 17},
  "items": {
    "item-5f3a...": {
      "kind": "user",
      "author": "device-a",
      "hlc": {"ms": 1762764000123, "counter": 0},
      "created_ms": 1762764000123,
      "text": [
        {"device": "device-a", "seq": 41, "hlc": {"ms": 1762764000123, "counter": 0}, "text": "帮我修登录"}
      ],
      "fields": {},
      "blobs": [],
      "exec": {"state": "done", "host_id": "host-7c1e...", "attempt": 1}
    },
    "item-a1b2...": {
      "kind": "assistant",
      "author": "host-7c1e...",
      "hlc": {"ms": 1762764002000, "counter": 0},
      "created_ms": 1762764002000,
      "text": [
        {"device": "host-7c1e...", "seq": 3, "hlc": {"ms": 1762764002000, "counter": 0}, "text": "我先起一个 worker。"}
      ],
      "fields": {"final": true},
      "blobs": [],
      "exec": null
    }
  }
}
```

- 一条 item 的正文是只追加的文本块列表：材料化时按 `(hlc.ms, hlc.counter, device, seq)` 排序后拼接。
- 助手流式输出不断追加块；用户消息通常只有一个块。工具行是独立 item，字段用 LWW 更新；不要在助手文本里内联工具结果。
- 每个 field 和 text 块都带 HLC；snapshot 保留这些元数据。

### 7.5 Op 包络

```json
{
  "v": 1,
  "doc": "chat-9f8e7d6c",
  "device": "device-a",
  "seq": 42,
  "hlc": {"ms": 1762764000123, "counter": 0},
  "type": "item.add",
  "payload": {"id": "item-5f3a...", "kind": "user", "text": "帮我修登录"}
}
```

- `(device, seq)` 唯一标识一个 op；重复应用是 no-op。每个设备在每个文档里维护自己的递增 `seq`。
- `hlc` 是混合逻辑时钟：作者取 `ms = max(now_ms, last_ms)`，同毫秒则 `counter+1`；收到更高 HLC 时推进本地时钟。排序用 `(ms, counter, device)`。
- 版本向量 `vv` 记录每个设备已连续应用到的 `seq`；乱序 op 先缓冲，缺口补齐后推进；缓冲区溢出时丢弃并从 vv 重新拉取。
- LWW 字段比较 `(hlc, device)`，高者胜，平局按 device 字典序；删除墓碑是 grow-only，不参与 LWW 复活。
- `project.upsert` / `chat.upsert` 只携带本次变更的字段，op 的 HLC 只作用于这些字段；创建时携带全量。禁止用整行覆盖，否则陈旧客户端会把未改字段回退。

### 7.6 Op 类型

| type | payload | 谁写 | 语义 |
|---|---|---|---|
| `project.upsert` | id, host_id, name, path, created_at（仅变更字段；创建时全量） | host / Mac 客户端 | 字段 LWW；新项目插入 |
| `project.delete` | id | host / Mac 客户端 | grow-only 墓碑 |
| `chat.upsert` | id, title, project_id, model, effort, mode, updated_at（仅变更字段；创建时全量 + host_id） | 客户端 / host | 字段 LWW；`host_id` 创建后不可变 |
| `chat.delete` | id | 客户端 / host | grow-only 墓碑；删除优先 |
| `chat.session` | id, session_id | host | host 专属；resume 用 |
| `item.add` | id, kind, author, hlc, created_ms | 作者设备 / host | 创建 item；重复 id 合并 |
| `item.text` | id, device, seq, hlc, text | 作者设备 / host | 追加文本块；只增不改 |
| `item.field` | id, field, value, hlc | host（工具行） | LWW 字段更新 |
| `item.blob` | id, blob_id, name, media_type, w, h | 作者设备 / host | 追加附件引用；按 blob_id 去重 |
| `item.exec` | item_id, state, host_id, attempt, error | host | LWW；消息执行状态 |
| `item.retry` | item_id, attempt | 客户端 / host | 显式重试；host 据此重新排队 |

### 7.7 字段归属

| 字段 | 可写者 | 说明 |
|---|---|---|
| chat.title / project_id / model / effort / mode | 客户端 + host | LWW；host 空闲时应用到 sidecar，正在跑的 turn 结束后再换 |
| chat.host_id | 创建者一次写入 | v1 不可变 |
| chat.session_id | 仅 host | resume 用 |
| project.name / path | host / Mac 客户端 | 路径只在 host 上有效 |
| project.host_id | 创建者一次写入 | v1 不可变 |
| user item | 作者设备 | 只追加；作者设备是写入时的客户端 |
| assistant / tool / notice item | 仅绑定 host | 客户端只读；保证同一会话只有一个执行者 |
| item.exec.* | 仅绑定 host | 客户端只读；显示排队/运行/完成/失败 |
| chat.delete | 客户端 + host | grow-only；两端都能删 |

### 7.8 排序与 ID

- 会话内 item 按 `(hlc, device, item_id)` 升序渲染；工具行创建后位置固定。
- 助手在工具调用前后的文本分成多个 assistant item，按事件发生顺序创建，避免“文本和工具行谁先谁后”的歧义。
- 同一 item 的流式文本块只追加，不改写；UI 更新最后一条，不重建整个列表。
- chat / project：8 位小写 hex；item：16 位小写 hex；blob：SHA-256；device：16 位小写 hex，安装时生成并持久化。
- 时间：Unix 毫秒；HLC 的 `ms` 是 48 位以内的 int64；显示用记录时间，排序用 HLC。

## 8. 同步协议

协议是点对点的：谁和谁连通，谁就交换 workspace / chat 文档的缺失 op。v1 的默认连接是客户端连 host；两台 host 之间直连可选。传输可替换；v1 复用现有 QUIC 直连和 Cloudflare WSS 中继（Worker + Durable Object），同步帧放在现有 AEAD 帧内。

### 8.1 连接与身份

- 每个 host 有稳定 `host_id`；手机配对时保存 host_id、endpoint、证书指纹和 PSK。
- 配对链接新增 `workspace`、`host`、`kind` 字段；老链接仍可解析。
- `workspace_id` 不是秘密；PSK 仍是每设备 32 字节，只存在 host 的 `mobile.json`（0600）和手机 Keychain。
- 连接后先走现有 PSK 握手和 AEAD；所有 `sync.*` 消息都在加密帧里。
- 手机可以保存多个 host；每个 host 一个配对。新建会话时选择 host；默认上次使用的 host。

### 8.2 方法

| 方法 | 方向 | 作用 |
|---|---|---|
| `sync.hello` | 客户端 → host | workspace_id、device_id、已持有文档及其 vv |
| `sync.plan` | host → 客户端 | host 的 vv、缺失文档、建议 snapshot 还是 updates |
| `sync.pull` | 客户端 → host | 请求某文档从客户端 vv 之后的 op，或 snapshot |
| `sync.snapshot` | 双向 | 完整材料化状态 + vv + per-field HLC 元数据；接收方 vv 被覆盖时才接受，否则先 push 自己的 op |
| `sync.push` | 客户端 → host | 推送 host 缺少的 op |
| `sync.chunk` | 双向 | 分块传输；transfer_id + seq + final |
| `sync.ack` | 双向 | 确认已应用到的新 vv |
| `sync.ops` | 双向事件 | 增量 op 推送（本地新写入） |
| `blob.check / blob.put / blob.get` | 双向 | 附件字节的存在性、上传、下载；分块 |

### 8.3 首次同步与增量同步

```mermaid
sequenceDiagram
  participant C as 客户端（手机）
  participant H as Host
  Note over C,H: 传输：QUIC 直连 或 Cloudflare WSS relay（只转发 AEAD 密文）
  C->>H: sync.hello {workspace, device, docs:[id,vv]}
  H->>C: sync.plan {docs:[id, host_vv, mode]}
  C->>H: sync.pull {doc, vv, max_bytes}
  H->>C: sync.chunk {transfer, seq, data} × n
  C->>H: sync.push {doc, ops} × n
  H->>C: sync.ack {doc, vv}
  Note over C,H: 之后只推增量
  C->>H: sync.push {doc, ops}（离线消息）
  H->>C: sync.ops {doc, ops}（host 回复）
```

- **空文档**：有文档的一侧发 snapshot；空的一侧直接接受。快照包含材料化状态 + 当时的 vv + per-field HLC 元数据，之后补发快照 vv 之后的 op。
- **双方都有 op**：交换 vv，各发缺失 op；应用是幂等、可交换的，顺序不影响最终状态。
- **快照不是可合并状态**：快照是某一 vv 下的完整材料化状态（含 per-field HLC 元数据），不是增量。接收方只有在自己的 vv 被快照 vv 覆盖时才接受；否则先 push 自己的 op，发送方合并后再生成包含这些 op 的新快照。压缩可以截断 ops；落后 peer 走这个握手，避免丢本地未同步写入。
- **分块**：单块上限 512 KiB；快照和大 op 批次都分块；经 relay 时由 transport 按 ≤64 KiB 的 WS 消息分片，接收端按字节流拼回；断线后从 vv 重新开始，不续传半块。
- **Cloudflare relay**：Worker + Durable Object 只做 WSS 字节透传，不解析 sync 帧；host 主动连出，手机连入；每个 host 一个 room，手机按会话的 host 选择对应 room；直连优先，relay 是回退。relay 断线不影响本地文档，恢复后从 vv 继续。
- **防抖**：本地写入 150–250 ms 合并推送；助手流式文本每 500 ms 合并一次；终态立即推。
- **重连**：每次连接重新 `sync.hello`；不需要记住上次的半截传输。连接可靠时增量推送即可；每 30 s 可做一次 vv 对账兜底。
- **新会话**：客户端创建会话文档后推给绑定的 host；host 收到后按需启动 sidecar。host 创建会话时反向拉取。
- **删除**：workspace 的 `chat.delete` 先同步；各端隐藏会话，删除本地 chat 文档，忽略之后到达的 item。host 中断当前 turn、关闭 sidecar，worker 留在 hc。
- **schema**：`sync.hello` 带 schema 版本；主版本不兼容时拒绝同步并提示升级，不做静默降级。

### 8.4 同步范围

- Workspace 文档：所有已配对设备之间同步；通过客户端在 host 之间传递。
- Chat 文档：绑定 host + 持有该会话的客户端；不推给未绑定的 host。
- Blob：按需；客户端在写带图消息时把字节推给绑定 host，host 在执行前必须拿到该消息的 blob。
- 实时状态：`run.*`、`terminal.*`、`approval.*`、`computer.*`、`git.*`、`files.*`、`shell.*` 继续走现有实时通道，不写文档。

## 9. 执行模型

执行只发生在会话绑定的 host。客户端写一条 user item，host 观察到后按 HLC 顺序排队执行；host 自己 UI 发的消息也走同一条路径。

```mermaid
stateDiagram-v2
  [*] --> Pending: 客户端写入本地
  Pending --> Queued: host 同步并接管
  Queued --> WaitingBlob: 附件未到齐
  Queued --> Running: host 启动 turn
  WaitingBlob --> Running: blob 到齐
  WaitingBlob --> Error: 超时/无来源
  Running --> Done: turn_end
  Running --> Error: sidecar 错误
  Running --> Interrupted: host 崩溃或重启
  Error --> Queued: 人点重试
  Interrupted --> Queued: 人点重试
  Done --> [*]
```

- **Pending** 是客户端本地状态（尚未同步到 host）；**Queued** 之后才是文档里的 `item.exec.state`。手机用“等待 host / 排队中 / 等待附件 / 运行中 / 完成 / 失败 / 已中断”区分。
- host 对每个绑定会话最多一个活动 turn；其余消息排队，不再像现在这样拒绝。队列按 item HLC 升序。
- 执行前检查消息引用的 blob：缺附件时进入 `waiting_blob`，向作者设备和其他客户端拉取；30 s 无来源则 `error`（`blob_missing`）并提供重试。绝不在缺图时静默执行。
- 执行前写 `state=running`、`host_id`、`attempt`；`turn_end` 写 `done` 或 `error`。host 崩溃后重启，所有 running 改成 `interrupted`，不自动重跑；人点重试才写 `item.retry` 并重新排队。
- 只有绑定的 host 会执行；其他 host 即使持有同一文档（例如它同时是客户端）也不执行。执行器每轮开始前再检查 `host_id`，防止迁移/冲突时误跑。
- 删除会话时，host 中断当前 turn（如果有），关闭 sidecar，worker 留在 hc；之后到达的消息忽略并在作者端提示“会话已删除”。
- 模型/推理强度/权限模式是 chat 字段：客户端可改；host 在空闲时应用，正在跑的 turn 结束后再换。失败保留旧状态并写 notice。
- 通知：turn 结束、审批、worker 状态仍按现有规则；离线排队的消息在 host 执行前不发通知。手机离线时，host 的结果等下次同步可见。

## 10. 存储与迁移

### 10.1 文件布局

```text
~/Library/Application Support/jijm/          # macOS
  docs/
    workspace.snapshot.json
    workspace.ops.jsonl
    chat-9f8e7d6c.snapshot.json
    chat-9f8e7d6c.ops.jsonl
  blobs/<sha256>
  settings.json
  mobile.json

$XDG_DATA_HOME/jijm/                         # Linux host
  docs/ ...
  blobs/ ...
```

- Snapshot 是材料化状态 + vv + per-field HLC 元数据 + schema；ops 是每行一个 op 的 JSONL。启动时读 snapshot，再应用 ops；尾部半行截断。
- 写入原子：临时文件 → fsync → rename；ops 追加后 fsync。snapshot 保留上一份 `.bak`；损坏时回退并从 ops 重建。
- 压缩：ops 超过 4 MiB 或 4096 条时写新 snapshot，截断 ops；peer 落后于 snapshot vv 时走 snapshot 握手。快照是完整状态 + vv + per-field HLC 元数据，不是可合并增量；接收方 vv 未被覆盖时先 push 自己的 op。v1 不做二进制编码。
- Blob 耐久性：绑定 host 对未删除会话的 blob 是耐久副本，不按 LRU 淘汰；客户端可以 LRU。host 磁盘不足时停止接收新 blob 并报 `storage_full`，不删除在用 blob。
- 文档服务是唯一写者：Go 侧每个进程一个 doc goroutine/actor；UI、sidecar、同步服务都提交命令，变更经回调回到 UI 线程；Swift 侧用一个 actor 持有文档，AppModel 只读投影。
- 文件权限 0600；iOS 使用 Application Support + Data Protection；blob 与文档同样对待。

### 10.2 从现有版本迁移

1. 桌面首次启动，如果没有 workspace 文档：读一次 `jijm.projects` / `jijm.chats`，生成 workspace 文档；`host_id` 取本机 device id；所有现有 project 和 chat 都写 `host_id=本机`。
2. 为每个 chat 建 chat 文档；流式读取完整 transcript（逐行，不整文件进内存），导入 user/assistant/tool/notice 行。单会话上限 256 MiB；超过时导入最新部分并在顶部写 notice。导入 id 优先用 transcript 的 `uuid`，缺失时用 `sha256(session_id + 绝对字节偏移 + 行哈希)`，保证重跑幂等；图片生成占位，不导入字节。迁移标记记录最后导入的 uuid/offset，追加的 transcript 可续导。
3. 迁移标记写进 workspace / chat 文档；迁移完成后不再写 hc doc。hc doc 保留一个版本作为只读回退，但不参与同步。
4. 手机升级后丢弃旧 `cache.json` 的业务数据；首次连 host 拉 workspace + chat 文档。旧缓存文件保留一个版本以便回滚，但新 UI 不再投影它。
5. transcript 之后只用于 Claude session resume 和一次性迁移，不再是历史来源。回放逻辑从“启动时读文件”改成“迁移时导入一次”。

### 10.3 不采用的方案

| 方案 | 为什么不用 |
|---|---|
| 继续用 hc doc | 1 MiB 上限、整份 CAS，装不下消息历史；且手机不可达 |
| 本地 SQLite | Go 侧纯 Go 的 SQLite 驱动不成熟/要 cgo；op log + snapshot 更小更可测 |
| Loro / Automerge | Rust 核心，Go 进程内必须 cgo；iOS 还要另接一层 |
| 消息只存 transcript | 手机离线读不到；远端 host 也不一定有同一份 transcript |

## 11. UI 行为

### 11.1 手机

- 启动先读本地文档，聊天列表和历史立即可见；没有连接时顶部是“离线 · 本地可用”，不是空白。
- 每个会话显示绑定的 host 名称和在线状态；host 离线时消息显示“等待 host”，不阻塞继续写。
- 消息状态：待同步、排队、等待附件、运行、完成、失败、已中断；失败和中断提供“重试”。重试不会复制消息。
- 新建会话必须选 host（默认上次使用）；会话创建后绑定，切换 host 需要显式迁移（v1 不提供 UI）。
- 删除会话先确认；删除优先，未同步消息丢弃并显示一条本地提示。host 上的 worker 不会被杀。
- run 卡片、终端、审批、Computer 仍然实时；host 离线时显示不可用，不展示过期状态。审批只能在线处理。
- 图片按需拉取；缓存淘汰后再次打开会从 host 或作者设备重新拉取，失败显示占位。

### 11.2 macOS 客户端 / Host

- 同一套文档投影：本机 host 的会话和其他 host 的会话都在侧栏；每个会话标 host。
- 本机是 host 时默认显示本机；可以关掉 host，只连远端 host。关闭前提示绑定本机的会话会变成 host 离线：这些会话仍可读写、消息排队，重新开启即恢复；v1 不提供迁移。远端 host 的 live 面板走同一实时协议。
- Git / Files / Shell / Terminal / Computer 只对当前会话的 host 可见；host 离线时面板提示不可用。
- 项目新建/改路径/删除仍需要 host 的文件系统选择器；手机只选择已有项目。改名可以跨端（LWW）。
- 设置、主题、字体、窗口尺寸仍然本机；模型/推理强度/权限模式按 chat 同步。

UI 仍然只用 mygo / SwiftUI 原生组件；不引入新的 UI 库。图标和布局语言沿用现有 jijm：状态用图标 + 颜色，文字只留数据。

## 12. 安全与隐私

- 配对仍是每设备 PSK + 证书固定；同步帧在现有 AEAD 之内。中继只转发密文，不参与信任。
- Workspace id 不是密钥；PSK、配对链接、session id 不写文档、不进日志。
- Host 的 `mobile.json`（设备列表/PSK）0600；手机 PSK 在 Keychain。撤销设备只停止后续同步，不能收回已同步的数据；UI 要说明这一点。
- 静态数据依赖 OS：macOS 文件权限、iOS Data Protection。v1 不做应用层加密；如果手机丢失，未解锁的设备仍受系统保护。
- 一个 workspace 的 host 不接受另一个 workspace 的 device；`sync.hello` 校验 workspace_id、device_id 和配对记录。
- 已知限制：PSK 静态、无前向保密；中继仍能看到连接元数据；这些沿用现有移动端设计，v1 接受。

## 13. 失败模式

| 现象 | 检测 | 处理 |
|---|---|---|
| host 离线 | 同步/实时连接断开 | 客户端本地可读写；消息标“等待 host”；live 面板不可用；恢复后自动同步并执行 |
| 手机离线 | 连接断开 | host 继续；手机本地写；恢复后 vv 对账 |
| host 崩溃在 turn 中 | 重启时 exec.state=running | 改 interrupted；不自动重跑；人点重试 |
| 附件缺失 | 执行前 blob 检查 | waiting_blob；向作者/其他客户端拉取；30 s 无来源则 error(blob_missing)，可重试；不静默缺图执行 |
| sidecar 启动/恢复失败 | sidecar 错误帧 | 写 error 状态和 notice；消息不丢；可重试 |
| 文档损坏 | snapshot 校验失败 / JSON 解析失败 | 回退 .bak，再从 ops 重建；仍失败则保留只读并提示 |
| op 乱序/重复 | seq/vv 检查 | 缓冲或丢弃重复；幂等应用 |
| 同步半截断线 | chunk 不完整 | 不应用半截快照；重连后从 vv 重来 |
| schema 不兼容 | sync.hello 版本 | 拒绝同步并提示升级；不改写本地文档 |
| 删除与写入并发 | workspace 墓碑 | 删除优先；丢弃晚到 item，作者端提示 |
| 时钟严重偏差 | HLC 排序异常 | 接受；显示记录时间；不做服务器校时 |
| 中继不可用 | 连接失败 | 回退直连；都不可用则离线；不影响本地文档 |
| 设备被撤销 | host 设备列表 | 断开并拒绝新连接；已同步数据留在设备上 |

## 14. 测试与验收

- **一致性向量**：一份 JSON 场景集（op 顺序、重复、乱序、快照、删除、冲突），Go 和 Swift 测试都读同一份，断言材料化状态完全一致。
- **属性测试**：随机 op、随机同步顺序、随机重连；最终 vv 相同、材料化结果相同、重复应用无变化。
- **存储测试**：snapshot + ops 往返、尾部半行、损坏回退、压缩后旧 vv 的握手；落后 peer 有本地 op 时先 push 再接受新快照。
- **迁移测试**：hc doc + transcript 夹具，断言导入条数、顺序、幂等、旧 hc doc 不再写；完整流式导入、uuid/offset 稳定 id、256 MiB 截断 notice。
- **同步边界**：两个客户端同时改不同字段不互相回退；workspace join（空 host 接受、非空 host 拒绝）；blob 缺失时 waiting_blob/error。
- **Relay 路径**：本地 WS 假 DO 上跑 sync + blob，断言 64 KiB 分片/拼回、断线重连、直连回退；Cloudflare Worker 仍只转发密文。
- **端到端**：host 夹具 + iOS 模拟器；两端离线写、重连、收敛；手机离线发消息，host 上线后执行一次；删除冲突提示；图片按需拉取。
- **安全**：同步帧仍是 AEAD 密文；错误 workspace/device 被拒；撤销后不能重连。
- **构建**：`CGO_ENABLED=0 go test ./...`；iOS 不依赖 Rust 工具链；现有 `sim-use-smoke.sh` 继续绿。

验收标准：手机在 host 完全离线时可读全部历史并写消息；host 上线后按顺序执行且崩溃不重复；两端离线改名/删除收敛；旧历史迁移后可读；图片能在两端显示；live 面板离线时明确不可用。

## 15. 分阶段实现

| 阶段 | 范围 | 验收 |
|---|---|---|
| M1 文档核心 | op 格式、HLC、LWW、墓碑、vv、snapshot + op log；Go + Swift 两套 apply；共享测试向量 | 同一批向量两端通过；快照/日志往返 |
| M2 桌面文档层 | workspace/chat 文档、doc service、UI 投影、消息持久化、hc doc + transcript 迁移 | 重启从文档出历史；迁移夹具；不再写 hc doc |
| M3 同步协议 | sync.hello/plan/pull/snapshot/push/chunk/ack、分块、重连、快照握手；两个桌面实例/夹具 | 两端离线写后重连收敛；重复/乱序安全 |
| M4 手机本地层 | Swift 文档存储、替换 cache、离线读写、排队/执行状态 UI | host 关闭时手机可读可写；重连后同步 |
| M5 Host 与多 host | `jijm-host` 无窗口、host 列表/配对、chat 绑定、host picker、自动执行 | Mac + Linux/VPS；离线 host 排队；不重复执行 |
| M6 附件与清理 | blob 存储/拉取/淘汰、旧协议与 hc doc 清理、文档与迁移说明 | 图片两端可见；旧路径退役 |

每个阶段都可独立验收；M1–M3 不触碰 UI 行为，M4 之后手机才切到本地优先。M5 是 host 角色的关键，可以提前和 M3 并行。

## 16. 我的判断（可推翻）

| 判断 | 理由 | 如果不同意 |
|---|---|---|
| 草稿不跨端同步 | 未发送的半句话同步容易产生意外覆盖；v1 先保持简单 | 以后可以把草稿作为 chat 字段加文本 CRDT |
| 手机不管理项目路径 | 路径必须在 host 的机器上选择和校验；手机只选已有项目 | 可以加“在 host 上新建项目”的表单，但需要 host 在线 |
| 手机保留全部文本历史 | local-first 的核心承诺；文本体积可控 | 可以改成最近 N 天 + 按需拉取 |
| 客户端 Blob 用 LRU 上限 | 防止图片把手机撑爆；文本仍然完整；host 对绑定会话不淘汰 | 上限可以调，或改成手动清理 |
| 每个 host 单独配对 | 复用现有 PSK/二维码；没有账户系统 | 以后可以做 workspace 级配对/发现 |
| 崩溃后不自动重试 | 避免同一任务产生两次副作用 | 可以按“只读任务自动重试”细分 |
| Host 只持有绑定会话 | VPS 不必存全部历史；客户端才是完整副本 | 如果希望 host 之间互为备份，可以改 |
| v1 不做会话迁移 | 迁移涉及旧 host 停写、session 交接和 worker 处理，单独设计更稳 | 可以提前到 v1，但会显著变大 |
| v1 用 JSON op log | 跨语言、可读、好测试；文本本身占大头 | 以后加二进制编码和压缩 |
| 不做应用层静态加密 | 依赖 OS 文件保护；与现有 transcript 的暴露面一致 | 可以加每设备密钥和加密 snapshot |
| 快照是完整状态，不是可合并增量 | 实现简单；接收方 vv 被覆盖才接受，否则先 push 自己的 op | 要状态级合并就改成 per-field HLC + 快照合并 |
| Workspace 不做合并 | v1 避免 id/绑定冲突；只有空 host 能加入 | 以后做 workspace 导入/合并 |
| 项目按 host 归属 | 路径只在 host 上有效；chat.host 必须等于 project.host | 要跨 host 共享项目就加 host 列表 |
| Host 保留绑定会话的 blob | 执行需要附件；客户端 LRU 只影响本地缓存 | 可以改成 host 也 LRU + 失败重试 |
| 关闭本机 host 不迁移 | 关闭后排队，重开恢复；v1 不做会话迁移 | 要关掉就迁移，需单独设计 |
| Cloudflare relay 只做 transport | Worker/DO 只转发密文；大 blob 优先直连 | 要 R2 存 blob 或 Worker 做同步服务就另设计 |
| upsert 只带变更字段 | 避免陈旧整行覆盖 | 如果坚持整行，需要 per-field 版本 |

## 17. 构建者检查的处理

1. **压缩/分叉**：快照是完整状态 + vv + per-field HLC 元数据，不是可合并增量；接收方 vv 被覆盖才接受，否则先 push 自己的 op。压缩可以截断 ops。
2. **Workspace 创建/加入**：第一个设备创建；后来者必须空文档才能加入；v1 不做合并；手机可以携带 workspace 给空 host。
3. **项目归属**：项目按 `host_id` 归属；chat 的 host 必须等于 project 的 host；选择器按 host 过滤。
4. **Transcript 迁移**：完整流式导入，单会话 256 MiB 上限；id 优先 uuid，缺失用 session + 绝对偏移 + 行哈希；可续导。
5. **Blob 耐久性**：绑定 host 保留未删除会话的 blob，不 LRU；缺 blob 时 `waiting_blob`，30 s 后 `blob_missing`；不缺图执行。
6. **Upsert 字段**：只携带变更字段；op 的 HLC 只作用于这些字段；创建时全量。
7. **关闭本机 host**：允许；绑定会话变 host 离线、消息排队；重开恢复；v1 不迁移。

## 18. 与现有架构的关系

- **取代** `docs/architecture.md` 4.9 的 hc doc 存储：项目/会话元数据改由 workspace 文档承载；hc doc 只用于迁移。
- **取代** 11.2 的“手机只是实时投影”：手机变成带本地文档的客户端；实时投影只保留 run/终端/审批/Computer 等执行状态。
- **取代** 4.7 / 8.4 的“消息只在内存 + transcript 回放”：消息写入 chat 文档；transcript 只用于 session resume 和一次性迁移。
- **保留** hc 的执行/终端真相、Claude sidecar、worker 模板与 label、mygo 原生 UI、现有配对/加密/中继、通知规则。
- **复用** `docs/ryugi/specs/2026-11-10-cloudflare-relay-design.md` 的 Cloudflare Worker + Durable Object 中转：sync 和 blob 走同一条 WSS 字节流，relay 只转发 AEAD 密文，不是数据源。
- **改写**“无本地数据库”公理：每端多一个应用私有文档目录；它不是服务器、不是守护进程，hc 仍是运行态真相。

## 19. 设计材料

- 设计文档 artifact：`document/local-first-sync`，路径 `.ryugi/artifacts/document/local-first-sync/`，链接 <http://localhost:27319/document/A3arXRxsqfg9MZsiw6G0B>。
- 现有架构：`docs/architecture.md`（4.9 docstore、4.7 chats、8.4 ChatItem、11.2 iOS 投影）。
- 现有 iOS 设计：`docs/ryugi/specs/2026-11-07-ios-quic-transport-design.md`、`2026-11-10-cloudflare-relay-design.md`；传输和配对沿用，不重写。
