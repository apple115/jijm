# 文档同步传输（M3 wire）

状态：M3 协议已接到手机监听器；执行仍走现有 `chat.send` 实时链路。
设计来源：[local-first-sync §8](../ryugi/specs/2026-11-10-local-first-sync-design.md)。

## 方法

传输复用现有的 PSK 握手、证书固定、AEAD 帧和 `request` 响应包络，只增加一个方法：

```json
{"id": 1, "method": "sync", "params": {"messages": [ ... ]}}
```

```json
{"id": 1, "ok": true, "result": {"messages": [ ... ]}}
```

- `messages` 是 `internal/localsync.Message` 的数组，每项都是
  `{"type": "...", "payload": {...}}`；顺序即处理顺序，响应保持同样包络。
- 消息类型只有：`sync.hello`、`sync.plan`、`sync.pull`、`sync.snapshot`、
  `sync.push`、`sync.chunk`、`sync.ack`、`sync.ops`。payload 的 JSON 字段与
  `internal/localsync` 的结构体一致，不新增类型。
- 一个请求里的消息按顺序交给同一台引擎；任一消息出错则整批返回错误，已应用
  的 op 保持幂等，客户端可安全重发。
- 大消息由发送方拆成 `sync.chunk`（每块 ≤ 512 KiB），接收方重组后再处理。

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

- 打开文档和每次成功处理一批同步消息后，host 用既有的 `host.upsert` op 刷新
  自己在 workspace 文档里的行：机器名、`kind`（macOS 为 `macos`，其它为
  `linux`）、`last_seen_ms = now`。
- 因此手机同步后能在 `workspace.Hosts` 里看到这台 host。

## 当前限制

- 绑定的 host 已会执行同步进来的 user item：文档变化（`sync.apply`、快照导入、
  打开文档、图片落盘）触发重扫，每个 chat 同时只跑一个 turn，按
  `(hlc, device, item_id)` 排序排队；开跑前写 `item.exec=running` 认领，结束写
  `done`/`error`。绑定到其它 host 的 chat 不排队、不执行；启动时把本机
  `running` 的 item 改为 `interrupted`，之后由 `item.retry` 重跑。
- blob 的 `blob.check/put/get` 分块协议尚未接到这条路径，也没有 `blob_missing`
  超时：引用缺失 blob 的 item 先写 `waiting_blob` 等待，字节经现有图片路径到达
  后重扫执行。图片仍随 `chat.send` 内联传输，文档只保存内容地址。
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
