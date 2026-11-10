# 移动端 Cloudflare 中转（Worker + Durable Object）

日期：2026-11-10
状态：待确认
关联：[iOS QUIC 传输](2026-11-07-ios-quic-transport-design.md)、[iOS Computer](2026-11-08-ios-computer-design.md)

## 1. 意图与原因

手机现在只有在同一局域网或双方都装了 Tailscale 时才能连回桌面。离开 Wi-Fi、又没有 Tailscale 时，QUIC 的 UDP 47800 穿不过 NAT。

Cloudflare 免费 Tunnel 只代理 HTTP/HTTPS/WebSocket，不转发任意 UDP；Spectrum 能原样转发 UDP/QUIC，但需要企业版。因此不改 QUIC 本身，而是给移动端协议增加一条 WSS 传输：桌面 jijm 主动连 Cloudflare Worker，手机也连同一个 Worker，Durable Object 只做字节透传。现有的应用层 AEAD 加密保持不变，Cloudflare 看不到聊天内容。

## 2. 目标

1. Mac 只发起出站 WSS，不新增公网监听或端口映射。
2. 手机在蜂窝网络、无 Tailscale 时能完成配对、看聊天、发消息、审批、看终端和 Shell。
3. 直连（局域网 / Tailscale）仍是首选；中继是回退。
4. 多台手机可同时通过一个中继连接同一台 Mac。
5. 中继看不到明文；PSK 不上线；中继不能伪造 Mac 或手机。
6. 复用现有握手、帧协议、发布循环和 iOS 重连逻辑；不引入第二套业务协议。
7. iOS 仍零第三方依赖；Go 新增一个 WebSocket 库。

## 3. 非目标

- 不做公共中继服务；每个用户部署自己的 Worker。
- 不中继 QUIC/UDP；不改现有 QUIC 协议。
- 不做推送唤醒；Mac 睡眠或 jijm 退出时手机只显示未连接。
- 不做多用户、团队共享或账户体系。
- 不把 Worker 做成聊天数据存储；DO 不落盘消息。
- 不做 Worker 自动部署。
- 不做中继模式下的 Computer 高帧率镜像。

## 4. 反目标

- 不让中继成为信任根：所有帧必须继续是 PSK 派生的 AEAD 密文。
- 不在 Mac 上开公网监听。
- 不让 host_key、PSK、配对链接进入日志。
- 不让一个设备的流读到另一个设备的流。
- 不因为中继失败而影响直连路径。

## 5. 约束

- iOS 17+；`URLSessionWebSocketTask`；不使用第三方包。
- Go 侧 WebSocket 库：`github.com/coder/websocket`（MIT，依赖小）。
- Worker 需要 Cloudflare 账户；Durable Object 使用 SQLite 后端（免费计划可用）。
- Mac 必须运行 jijm 且不睡眠。
- 手机与 Mac 都只需出站 443。
- 现有 `maxConnections=16`、`sendQueueSize=256` 等上限保持。
- 配对链接新增字段必须向后兼容：老手机忽略即可，老链接仍可直连。

## 6. 已由使用者决定

- 使用 Cloudflare Worker + Durable Object 中转，而不是 cloudflared Tunnel 或 Spectrum。
- Mac 主动连 Worker，手机也连 Worker。
- 保留直连 QUIC。
- 每个用户部署自己的 Worker。

## 7. 总体架构

```
iPhone (JijmClient)
  ├─ QUICTransport ── UDP 47800 ──▶ 桌面 jijm (LAN / Tailscale)
  └─ RelayTransport ─ WSS ──▶ Cloudflare Worker ──▶ Durable Object (room)
                                                          ▲
                                         WSS (host) ──────┘
                                                          │
                                                  桌面 jijm (relay client)
                                                          │
                                              serveStream ◀── 复用现有 conn / 握手 / 帧
```

- 手机端两条传输实现同一个 `JijmTransport`（`ios/JijmMobile/Net/QUICTransport.swift:8`）。
- 桌面端 `serveConn`（`internal/remote/server.go:923`）的流来源从 `quic.Stream` 抽象成 `streamConn`；QUIC 和中继虚拟流走同一套握手、帧和发布逻辑。
- Worker/DO 不认识 jijm 协议，只转发二进制。

## 8. 中继协议

### 8.1 端点

- 主机：`wss://<worker>/v1/host?room=<room>`，`Authorization: Bearer <host_key>`。
- 设备：`wss://<worker>/v1/device?room=<room>`。
- 只接受 WebSocket upgrade；其他请求返回 426。
- room：32 位小写 hex（16 字节随机），Worker 校验格式。
- 每个 room 一个 Durable Object。最多 8 个设备、1 个主机。

### 8.2 鉴权

- 首次主机连接时，DO 把 `SHA-256(host_key)` 存入 storage（TOFU）。之后 host_key 不匹配返回 403。
- 同一 host_key 的新连接替换旧主机连接，旧 socket 以 1013 关闭；所有设备连接也关闭，由手机重新握手。
- 设备不需要额外凭证；room 本身是秘密，随配对链接传递。设备连接不校验 PSK（PSK 校验在端到端握手）。
- 没有主机时，设备连接立即以 1013 关闭。
- TOFU 的代价：知道 room 的人可以在 Mac 离线时抢占 host 槽。room 是 128 位秘密；真的发生就重新生成房间（§9.5）。

### 8.3 复用帧

DO 在同一条主机 WSS 上复用多台设备：

- 设备 → DO：二进制消息就是字节流分片，无信封。
- DO → 主机：`[u32 BE conn_id][payload]`。
- 主机 → DO：`[u32 BE conn_id][payload]`。
- DO → 设备：只发 `payload`。
- 控制帧（文本 JSON）：
  - DO → 主机：`{"t":"open","id":1,"ip":"1.2.3.4"}`
  - DO → 主机：`{"t":"close","id":1,"code":1006}`
  - 主机 → DO：`{"t":"close","id":1}`
- conn_id 由 DO 分配，单调递增；回绕时跳过仍在用的 id。
- DO 不解析 payload，不记录 payload。
- 设备的显示名不传给 DO：它在加密握手内，DO 看不到。

### 8.4 字节流与分片

- 每条 WS 二进制消息 ≤ 64 KiB。
- Mac 端把同一 conn 的连续写合并：最多 64 KiB 或 50ms，先到先发。
- 接收端把消息当字节流拼接；手机端的 `JijmByteReader`（`ios/JijmMobile/Net/QUICTransport.swift:315`）本来就按字节缓冲，无需改动。
- WS 保序；不做重传（TCP 已保证）。

## 9. 桌面端设计

### 9.1 流抽象与 server 重构

新增：

```go
// streamConn is the byte stream serveConn needs, independent of QUIC.
type streamConn interface {
	io.ReadWriteCloser
	SetReadDeadline(time.Time) error
	SetWriteDeadline(time.Time) error
}
```

- `*quic.Stream` 已满足该接口。
- 中继虚拟流实现同样接口；deadline 用定时器实现，到点让 Read/Write 返回超时。
- `conn`（`internal/remote/server.go:863`）字段 `qconn *quic.Conn` / `stream *quic.Stream` 改为 `stream streamConn`、`remoteAddr string`、`closeFn func()`。
- `serveConn(qconn)` 拆成：
  - `serveQUICConn(qconn)`：admit、`AcceptStream`、然后 `serveStream`。
  - `ServeStream(stream streamConn, remoteAddr string, closeFn func())`：公开给 relay 客户端；同一个 admit、连接上限、握手和帧循环。
- `conn.close()` 调用 `closeFn`；QUIC 路径是 `qconn.CloseWithError`，中继路径是关闭虚拟流。
- 速率限制：QUIC 按远端 IP；中继按 DO 传回的设备 IP（`CF-Connecting-IP`）。`open` 控制帧带 `ip`，为空时用 conn id 作为桶键。

### 9.2 relay 客户端

新文件 `internal/remote/relay.go`：

```go
type RelayConfig struct {
	URL     string // https://relay.example.workers.dev
	Room    string
	HostKey string
}

type Relay struct { /* ... */ }

func NewRelay(cfg RelayConfig, logf func(string, ...any)) *Relay
func (r *Relay) Start(serve func(stream streamConn, remoteAddr string, closeFn func())) error
func (r *Relay) Stop()
func (r *Relay) Connected() bool
func (r *Relay) LastError() string
```

- Start 后后台 goroutine 连 `wss://<host>/v1/host?room=...`，带 Bearer。
- 读循环：
  - 文本控制：`open` 创建虚拟流并调用 `serve`；`close` 关闭虚拟流。
  - 二进制：按 `[u32 id][payload]` 解复用，写入对应虚拟流的接收缓冲。
- 虚拟流：
  - `Read` 阻塞在有界缓冲；缓冲上限 1 MiB，超出关闭该流。
  - `Write` 进入该 conn 的发送队列（256 项）；队列满关闭该流，不影响其他设备。
  - `Close` 发送 `{"t":"close","id":...}` 并从 map 移除。
- 发送器：单个 goroutine 从全局队列取消息，合并同一 conn 的连续片段（≤64 KiB / 50ms），写 WSS；写超时 10s。
- 重连：0.5s → 1s → 2s → 5s → 10s → 30s，带抖动；重连后所有虚拟流结束，手机重新握手。
- 日志：只记录 room 前缀（前 8 位）、连接数、错误；不记录 host_key 或 payload。

### 9.3 配置与持久化

`mobileConfig`（`internal/app/mobile.go:649`）新增：

```go
type mobileRelayConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`      // https://...workers.dev
	Room    string `json:"room"`     // 32 hex
	HostKey string `json:"host_key"` // base64url 32B
}

type mobileConfig struct {
	// 现有字段...
	Relay mobileRelayConfig `json:"relay"`
}
```

- 首次启用且 Room/HostKey 为空时生成。
- `mobile.json` 仍为 0600。
- `Relay.URL` 为空时不允许启用。
- 修改 URL 或重新生成房间会重启 relay 客户端；已有 QUIC 连接不受影响。
- 配对链接（`internal/remote/pair.go:109`）增加可选 `relay`（`wss://` base）和 `room`；两者都为空时链接与现在完全相同。
- `hello` 事件增加 `relay`、`room`，供已配对手机在中继地址变化后更新。
- 配对校验放宽：有 relay 时允许 `hosts` 为空（纯中继场景）；没有 relay 时仍要求至少一个 host。
- iOS 的 `JijmPairing`（`ios/JijmMobile/Net/Pairing.swift:16`）同步放宽同样的规则。

### 9.4 生命周期

- `startMobile`：现有 QUIC 监听保持；如果 `Relay.Enabled` 且 URL/room 完整，同时 `relay.Start`。
- `stopMobile`：先 `relay.Stop()`，再停止 QUIC。
- 设置保存：URL/开关变化时先停后起；失败保留旧配置并显示错误。
- 发布循环不变：中继连接的 `conn` 和其他连接一样由 `Publish` 推送。

### 9.5 设置 UI

移动端设置节新增“中转”子节（沿用图标 + 数据的语言）：

- 开关：`Cloudflare 中转`。
- URL 输入：粘贴 `https://<name>.workers.dev`；保存时校验 scheme 为 https、主机非空。
- 状态行：`未启用` / `连接中` / `已连接` / `连接失败` + 错误 tooltip。
- room：只读数据 + 复制图标。
- `重新生成房间`：二次确认，轮换 room/host_key，旧配对失效。
- 配对弹窗里的二维码和链接自动带 `relay` + `room`。

## 10. iOS 端设计

### 10.1 RelayTransport

新文件 `ios/JijmMobile/Net/RelayTransport.swift`，实现 `JijmTransport`：

- `URLSessionWebSocketTask` 连 `wss://.../v1/device?room=...`。
- `connect(timeout:)`：等待 `task.resume()` 后的首个 `receive` 成功或超时；TLS 用系统信任链，不做证书固定。
- `chunks`：接收循环把 `.data` / `.string` 转成 `Data` 追加；`.string` 按 UTF-8。
- `sendLine`：线 + `\n` 作为一条二进制消息。
- `sendFrame`：按 ≤64 KiB 分片发送，保持顺序。
- `close`：`task.cancel(with: .goingAway, reason: nil)`，结束 chunks。
- 保活：每 25s `sendPing`；连续两次失败或 receive 报错则结束流。
- 错误映射：`URLError` → `.connectionFailed` / `.connectionUnavailable`，复用现有重连逻辑。

### 10.2 候选与回退

- `JijmPairing` 增加 `relay: String?`、`room: String?`。
- 解析/生成 URI 时带上；老链接没有这两个字段仍然有效。
- `candidateHosts`（`ios/JijmMobile/Net/JijmClient.swift:620`）不变；`attemptConnection`（`ios/JijmMobile/Net/JijmClient.swift:635`）改为候选列表 `[(label, transport factory)]`：
  - 直连候选立即并发（现有行为）。
  - 中继候选延迟 1.2s 加入；如果直连已胜出则不加入。
  - 蜂窝/高费用路径（`lastPathSignature.isExpensive`）时中继候选不延迟。
  - 中继失败不影响直连候选。
- 竞速、认证、提交、重连全部复用现有代码；`host` 字段用于日志，中继候选用 `relay:<host>`。
- `certFingerprint` 只用于 QUIC 候选；RelayTransport 忽略它。
- 只有中继、没有 host 的配对也能工作：直连候选为空，中继候选直接参与。

### 10.3 配对与存储

- Keychain 里保存的 `JijmPairing` 带上 relay/room。
- 收到 `hello` 事件里的 `relay`/`room` 时更新内存和 Keychain（只在值变化时写），这样中继地址变化后无需重新扫码。
- 设置页显示当前路径：直连 / 中继；未连接时不显示。

### 10.4 界面

- 连接状态仍用现有状态机；新增一个可选字段告诉 UI 当前传输是中继。
- Settings/ConnectionView 增加一行 `中转：<host>`，不写解释句。
- 不新增页面，不加品牌元素。

## 11. Worker 与 Durable Object

### 11.1 部署

新增 `relay/`：

```
relay/
├─ wrangler.toml
├─ src/index.js
└─ README.md
```

`wrangler.toml`：

```toml
name = "jijm-relay"
main = "src/index.js"
compatibility_date = "2026-11-01"

[[durable_objects.bindings]]
name = "ROOMS"
class_name = "RelayRoom"

[[migrations]]
tag = "v1"
new_sqlite_classes = ["RelayRoom"]
```

部署：`cd relay && npx wrangler deploy`。README 写清账户、`workers.dev` 子域和把 URL 填到哪里。

### 11.2 DO 行为

- `fetch`：校验 upgrade、room 格式、host key；把请求转发给 `ROOMS.idFromName(room)`。
- 维护 `host` 和 `devices: Map<id, WebSocket>`；用 `state.acceptWebSocket(server)`。
- `webSocketMessage`：按 attachment 的 role 转发（§8.3）。
- `webSocketClose`：设备关闭时通知主机；主机关闭时关闭所有设备并清空设备表。
- 限制：
  - 设备数 8；超出以 1013 关闭。
  - 单条消息 ≤64 KiB；超出关闭该 socket。
  - 设备发送背压交给 Cloudflare，不在 DO 里另建队列。
- 不写消息到 storage；只存 host hash。

### 11.3 Hibernation 与状态重建

- 使用 WebSocket Hibernation：空闲 socket 不保持 DO 活跃。
- `serializeAttachment({role, id})` 保存每条 socket 的身份。
- 构造函数里 `blockConcurrencyWhile` 读取 host hash；每次 `fetch` / `webSocketMessage` 先 `ensureMaps()`：
  - `this.host` / `this.devices` 为空时从 `state.getWebSockets()` 按 attachment 重建。
  - host hash 从 storage 读。
- 不依赖内存状态跨唤醒存活。

### 11.4 限额

- 免费计划按 DO 请求（含 WebSocket 消息）计数。正常聊天和终端足够；Computer 镜像会放大（§12.5）。
- 具体额度以 Cloudflare 当前套餐为准；README 给出用 `wrangler tail` 观察的方法。
- 单 room 单 DO，天然限速；Worker 侧不加额外队列。

## 12. 安全模型

### 12.1 中继能看到什么

- 能看到：room、设备 IP、连接时间、消息大小和频率、握手明文（device_id、nonces、HMAC 证明）、握手后的密文。
- 看不到：PSK、聊天/终端明文、文件、图片。
- 能做的攻击：丢包、断开、延迟、在拿到 host_key 时抢占 host 槽、重放 hello。
- 不能做：伪造 welcome、伪造帧、解密、跨设备读流。

### 12.2 主机与房间

- room：16 字节随机，视为秘密；只在配对链接、Keychain、`mobile.json` 中出现。
- host_key：32 字节随机，只存在 Mac 与 DO storage hash 中；不进配对链接。
- 重新生成房间会轮换两者；旧手机必须重新配对。
- DO 只允许一个主机；同 key 的新连接替换旧连接。

### 12.3 握手与重放

- 中继路径没有证书固定；手机用 `welcome` 的 PSK HMAC 验证 Mac，Mac 用 `hello` 的 PSK HMAC 验证手机。
- 服务器为每个 device id 保存最近 64 个 `c_nonce`（TTL 10 分钟）；重复的 hello 直接拒绝。手机每次连接生成新的 32 字节随机 nonce，不会误伤。
- 该检查对 QUIC 直连同样生效。
- 不在 hello 里加时间戳；nonce 缓存是实际防线，时间戳可以以后再加。

### 12.4 限流

- Cloudflare 吸收大部分网络层流量；应用层仍有现有握手速率限制。
- 中继路径按 `CF-Connecting-IP` 做桶；为空时按 conn id。
- 单 room 设备上限 8；超出直接关闭。

### 12.5 Computer 镜像

- 中继模式下默认关闭 Computer 画面（设置项 `中转时允许电脑画面`，默认关）。
- 理由：每帧都是一条 DO 请求，免费额度会被快速消耗；移动网络带宽也有限。
- 聊天、终端、Shell 文本不受影响。

## 13. 可靠性与重连

- 手机：现有退避 0.5/1/2/4/8s；路径变化立即重试；前台 ping 健康检查不变。
- Mac relay 客户端：0.5→30s 退避 + 抖动；重连后重新注册主机。
- 主机连接断开时，所有虚拟流关闭；手机看到 EOF，进入重连并重新握手。
- DO 被驱逐/唤醒：socket 仍在，映射重建，消息继续转发。
- Worker 故障：手机显示未连接；直连（局域网 / Tailscale）仍可用。
- Mac 睡眠：host socket 断开；醒来后 relay 客户端重连；手机在后台恢复时重连。

## 14. 测试与验收

### 14.1 Go

- `serveStream` 用内存流测试握手、帧和关闭；现有 server 测试保持。
- relay 客户端用本地 `httptest` + `coder/websocket` 假 DO：主机连接、两个设备、复用帧、隔离、队列溢出、重连。
- 配对 URI 增加 relay/room 的编解码与校验；纯中继（无 host）链接有效。
- nonce 缓存：重复 hello 被拒；不同设备互不影响。
- `go test ./...` 全绿。

### 14.2 iOS

- `RelayTransportTests`：本地 WS echo；分片/拼接；ping 失败结束流；连接超时。
- `JijmClient` 候选测试：直连失败后中继胜出；直连胜出时中继取消；蜂窝路径不延迟。
- 配对解析：带/不带 relay 字段；纯中继配对。
- `sim-use-smoke.sh` 扩展：fixture 增加 WS 中继端点，模拟器通过 `ws://127.0.0.1:<port>/v1/device?room=...` 连接；断言聊天、发送、审批、终端。

### 14.3 Worker

- `wrangler dev` + 一个脚本：host/device 各连一条 WS，断言双向转发、多设备隔离、host 断开、错误 key 403、房间满 1013。
- 部署后手工验收。

### 14.4 手工验收

1. 家里 Wi-Fi 配对，确认走直连。
2. 关闭 Wi-Fi，仅蜂窝，确认自动落到中继，聊天/审批/终端可用。
3. 切换飞行模式再恢复，确认重连。
4. Mac 睡眠/唤醒，确认手机显示未连接后恢复。
5. 错误 host_key 无法成为 host；旧 room 无法连接。
6. 两台手机同时连接，互不串流。
7. 开启 Computer 中继，观察请求量与帧率；确认默认关闭。

## 15. 需要改动的文件

桌面端：

- `internal/remote/server.go`：streamConn 抽象、`ServeStream`、nonce 缓存。
- `internal/remote/relay.go`（新）：relay 客户端、虚拟流、重连。
- `internal/remote/relay_test.go`（新）。
- `internal/remote/pair.go`：relay/room 字段。
- `internal/remote/proto.go`：hello 事件字段。
- `internal/app/mobile.go`：`mobileConfig`、启动/停止、状态。
- `internal/app/settings_ui.go`：中转子节。
- `internal/app/icons.go`：需要时加云图标。
- `cmd/jijm-remote-fixture/main.go`：WS 中继端点。
- `go.mod` / `go.sum`：`github.com/coder/websocket`。
- `docs/architecture.md`：移动端中继一节 + ADR + 非目标更新。

iOS：

- `ios/JijmMobile/Net/RelayTransport.swift`（新）。
- `ios/JijmMobile/Net/Pairing.swift`：relay/room。
- `ios/JijmMobile/Net/JijmClient.swift`：候选与传输选择。
- `ios/JijmMobile/Net/JijmProtocol.swift`：hello relay。
- `ios/JijmMobile/Views/SettingsView.swift`、`ConnectionView.swift`：状态。
- `ios/JijmMobileTests/...`：RelayTransport、候选、配对测试。
- `ios/Scripts/sim-use-smoke.sh`、`ios/README.md`。

Cloudflare：

- `relay/wrangler.toml`、`relay/src/index.js`、`relay/README.md`、`relay/test/*`。

## 16. 风险与缓解

| 风险 | 缓解 |
|---|---|
| 免费额度不够（尤其 Computer 镜像） | 默认关闭中继镜像；批量发送；必要时用 $5/月 Workers 付费计划 |
| WS 单消息上限 | 64 KiB 分片；接收端按字节流拼接 |
| DO 休眠丢内存状态 | attachment + `getWebSockets()` 重建；测试覆盖 |
| 中继被当成信任根 | 帧始终 AEAD；welcome/hello HMAC；nonce 缓存 |
| host_key 泄漏 | 只在 `mobile.json`；0600；不进二维码；可轮换 |
| room 被抢占（TOFU） | room 是 128 位秘密；提供“重新生成房间”；日志不打印完整 room |
| 手机网络切换断流 | 现有重连 + 退避；路径变化立即重试 |
| Mac 睡眠 | 明确显示未连接；醒来重连；不做推送唤醒 |
| Worker 故障 | 直连路径不受影响；只影响外网访问 |
| 中继增加延迟 | 只在中继路径；聊天/终端可接受；不承诺实时性 |
| Cloudflare 终止 TLS 的隐私顾虑 | 应用层 E2E；文档写明中继可见的元数据 |

## 17. 留给构建者的决定

- 批量发送窗口（50ms）与单消息上限（64 KiB）的具体取值。
- 中继镜像的默认档位与设置项文案。
- 中继候选延迟（1.2s）的具体值。
- nonce 缓存的容量/TTL（64 / 10 分钟）。
- Worker README 的部署步骤与 `wrangler` 版本。
- UI 图标与 tooltip 文案（沿用现有线性图标）。
- 是否在 hello 中下发 relay（v1 建议下发）。
