# iOS 真实连接：QUIC + 端到端加密

日期：2026-11-07
状态：待确认

## 1. 意图与原因

iOS 伴生应用目前完全由 `SampleDataSource` 供数，没有任何网络层：不能看真实聊天，不能发消息，不能审批，也不能看运行中的 worker。桌面端 jijm 是编排器和 hc 状态的唯一所有者，因此手机要“能看能操作”，只能连回正在运行的桌面 jijm。

传输协议由使用者指定为 **QUIC**，并要求 **端到端加密**。选择 QUIC 的实际理由：

- 手机在 Wi-Fi 与蜂窝之间切换时，QUIC 连接迁移可以不断线；重连时 0-RTT 恢复更快。
- 独立流：终端输出和聊天事件互不阻塞（v1 只用一条流，但协议按多流设计）。
- TLS 1.3 内建；自签证书 + 指纹固定可做，不需要 ATS 例外或公共 CA。
- UDP 上跑，避开 TCP 队头阻塞；Tailscale 场景下也工作良好。

“端到端加密”在直连场景里 TLS 已经提供；本设计在其上再加一层 **应用层 PSK 加密**，让配对密钥从不上线，即使将来加入中继或 TLS 终止点也读不到内容。

## 2. 目标

1. 桌面 jijm 内嵌移动端服务端，设置里可开关；默认关闭。
2. 手机扫码（系统相机打开 `jijm://` 链接）或粘贴配对链接完成配对，凭据存 Keychain。
3. 手机实时看到：聊天列表、聊天消息（含工具行、运行卡片、审批卡）、运行列表、运行状态、终端输出（只读）。
4. 手机可以：发消息、允许/拒绝审批、新建聊天、中断运行。
5. 断线自动重连；前后台切换、Wi-Fi/蜂窝切换后恢复订阅。
6. 应用层端到端加密：配对后所有帧使用每设备 PSK 派生密钥加密，PSK 不上线。
7. 保持 iOS 端零第三方依赖（只用 Apple 框架）；Go 端新增依赖保持在必要范围。

## 3. 非目标（v1 不做）

- 终端键盘输入、尺寸同步（只读观察；下一版再做）。
- Git / Files / Browser / Skills 面板、图片附件与图片显示、语音、推送通知。
- 公网暴露、中继、Bonjour 发现、无桌面 daemon 的独立服务。
- 手机同时打开多个聊天（一次一个订阅）。
- 多用户、按设备细分权限（只有配对/移除设备）。
- 聊天图片：v1 只显示“含图片”占位，不传图片字节。

## 4. 反目标

- 不把明文放进传输层：握手完成后所有帧必须加密。
- 不自定义密码学原语：只用 HMAC-SHA256、HKDF-SHA256、ChaChaPoly（CryptoKit / Go x/crypto 现成实现）。
- 不重新实现 hc：终端文本仍来自 `terminal.read`，运行状态仍来自 hc 快照。
- 不引入第三方 iOS 包。
- 不在默认配置下监听网络：必须显式打开开关。
- 不把移动端状态做成第二份业务状态：服务端只做投影，状态仍在桌面 App 与 hc。

## 5. 约束

- iOS 部署目标保持 17.0；QUIC 用 `NWProtocolQUIC`（iOS 15+），不用 iOS 26 的新 `Network.QUIC` 多路 API。
- 桌面 App 关闭 = 服务端关闭；App 必须在运行。
- 手机与 Mac 需在同一局域网，或双方安装 Tailscale。
- macOS 首次监听会触发“允许 jijm 接受传入连接”的系统提示。
- iOS 需要 `NSLocalNetworkUsageDescription`；首次连接局域网会弹本地网络权限。
- 项目现有原则：UI 线程拥有 App 状态；后台 goroutine 只经 `submit` / `Window.Update` 回 UI 线程；终端输出是 hc 的真值投影。

## 6. 已由使用者决定

- 传输协议：QUIC。
- 端到端加密：需要。
- v1 范围：能看能操作——实时聊天、发消息、允许/拒绝审批、运行状态、终端输出只读；终端输入下一版。

## 7. 总体架构

```
iPhone (SwiftUI)
  JijmClient ── QUIC (TLS 1.3 + 证书固定) ──┐
      │  one bidirectional stream            │
      │  PSK 加密的 JSON 帧                   │
      ▼                                       ▼
桌面 jijm (Go)                         internal/remote
  App (UI 线程, 状态所有者)  ←submit→   Server (socket goroutines)
      │                                   │
      ├─ claude sidecar（聊天发送/审批）      ├─ Backend 接口（UI 线程回调）
      └─ hc（runs / terminal.read）          └─ 发布循环（100ms 合并）
```

- 服务端只在桌面进程内运行；聊天发送、审批、终端读取都调用现有 App 方法，不复制业务逻辑。
- 手机端只保留投影：`AppModel` 仍是视图唯一数据源，由 `JijmClient` 收到的事件更新。

## 8. 桌面端设计

### 8.1 新包 `internal/remote`

文件与职责：

- `server.go`：`Server`、监听/关闭、连接数限制、每连接生命周期。
- `config.go`：`Config{Port, ALPN, CertPEM, KeyPEM, Devices}`；默认端口 **47800**，范围 1024–65535。
- `tls.go`：ECDSA P-256 自签证书生成/加载；证书 SHA-256 指纹；TLS 1.3 only。
- `pair.go`：配对 URI 生成/解析、QR PNG（`github.com/skip2/go-qrcode`）、每设备 PSK、待配对项过期（10 分钟）。
- `crypto.go`：PSK 握手校验、HKDF、ChaChaPoly 帧编解码、计数器与重放检查。
- `proto.go`：请求/响应/事件类型、JSON 编解码、错误码。
- `server_test.go` / `crypto_test.go` / `tls_test.go` / `pair_test.go`。

公开 API：

```go
type Snapshot struct {
    Version  uint64
    Chats    []ChatSummary
    Runs     []RunSummary
    Projects []ProjectSummary
}

type ChatSnapshot struct {
    Version   uint64
    Items     []ChatItem
    Truncated bool
}

type Backend interface {
    // UI-thread, in-memory only. Never performs I/O.
    Snapshot() Snapshot
    Chat(chatID string) (ChatSnapshot, error)
    SubscribeChat(chatID string) error
    Send(chatID, text string) error
    NewChat(projectID string) (string, error)
    ResolveApproval(chatID string, permissionID int, allow bool) error
    // Interrupt validates on the UI thread and starts the hc call in a
    // goroutine; failure is reported as a notice event.
    Interrupt(runID string) error
    // Terminal returns the latest cached projection and whether a refresh is
    // in flight. RequestTerminal schedules a background terminal.read (at most
    // one per address) that updates the cache through submit.
    Terminal(runID string) (TerminalText, bool)
    RequestTerminal(runID string)
}

func New(cfg Config, backend Backend, post func(func())) *Server
func (s *Server) Start() error
func (s *Server) Stop()
func (s *Server) Publish()           // 在 UI 线程调用，最多 10Hz
func (s *Server) SetDevices([]Device)
func (s *Server) PairingURI(deviceID, deviceName string, hosts []string) (uri string, err error)
func (s *Server) Devices() []Device
```

- `Backend` 的 UI-thread 方法必须只读内存或启动异步工作，绝不能在 UI 线程上做 hc / 网络 / 文件 I/O。socket goroutine 通过 `post(fn)` 投递闭包并等待结果（10 秒超时）。
- `Terminal` 不直接调用 hc：App 维护 `remoteTerminal map[address]terminalCache`，后台 `terminal.read` 完成后经 `submit` 写入；服务端订阅循环调用 `RequestTerminal` 后读取缓存。这与现有 `readLater` / `outputs` 投影一致，慢速远端不会冻结桌面 UI。

### 8.2 App 侧接线（`internal/app/mobile.go`）

- 新字段：`mobile remote.Config`、`mobileServer *remote.Server`、`mobileDevices []remote.Device`、`mobileLastError string`、`mobilePublishTick *time.Ticker`。
- `*App` 实现 `remote.Backend`：
  - `Snapshot()` 组装聊天摘要（`a.chats` + `a.runs` + `a.projects`），聊天预览取最后一条可显示文本的前 120 字。
  - `ChatSummary.updated_ms` 来自 `Chat` 新增的 `Updated int64` 字段（unix ms）：在 appendChatItem、发送成功和标题变化时更新，随现有 `jijm.chats` 保存与 CAS 合并持久化；旧文档缺少该字段时回退到 `created`。
  - `Chat(id)` 返回该 `chatState.items` 的最后 200 条；`Text` 截断 16 KiB，`ToolSummary` 截断 2 KiB，`Images` 只输出 `HasImages` 占位；`FileOrigin/Files` 不输出。
  - `SubscribeChat(id)`：若该聊天尚未回放历史，调用现有 `replayChatHistory(c)`（后台读 transcript，不需要选中聊天）。
  - `Send(chatID, text)`：重构 `send()`，抽出 `sendToChat(c *chatState, text string) error`；桌面入口仍走 `send()`，远程入口不写草稿、不动 `a.draft`。聊天忙/编排器未就绪时返回 `busy` / `not_ready`。
  - `NewChat(projectID)`：调用 `newChatForProject`，返回新 ID。备注：桌面会同步切到新聊天（同一个人操作，可接受）。
  - `ResolveApproval`：按 `PermissionID` 找到 pending 的 `ChatPermission` 项，调用现有 `decidePermission`；找不到返回 `stale`。
  - `Interrupt(runID)`：调用现有 worker 中断路径（`hcWorker.Interrupt`），并做一次 `terminal.list` 对账。
  - `Terminal(runID)`：用当前 `a.hc` 调 `terminal.read` 200 行，`stripANSI`，单次 64 KiB 上限；hc 为空返回 `not_ready`。
- 发布循环：启用时每 100ms 调一次 `a.submit(server.Publish)`。`Publish` 在 UI 线程：
  - 聊天列表、运行列表、项目列表做 JSON 编码后与上次字节比较，变化才推送（列表小，成本可控）。
  - 打开中的聊天比较 `itemsRev` + 元数据，变化才推送。
  - 终端订阅每秒读一次，文本哈希变化才推送。
  - 每个连接一个 256 条的有界发送队列；满了丢旧帧并置 `resync`，下一次推送全量快照。
- 生命周期：设置开关打开时 `Start`，关闭/退出时 `Stop`。监听端口变更时先 `Stop` 再 `Start`。

### 8.3 持久化

- `~/Library/Application Support/jijm/mobile.json`，权限 0600：

```json
{"enabled":false,"port":47800,"cert_pem":"...","key_pem":"...",
 "devices":[{"id":"...","name":"iPhone","psk":"<b64url>","paired_at":0,"last_seen":0}]}
```

- 证书与每设备 PSK 只在首次启用/配对时生成。`重置配对` 删除全部设备；旧连接立即关闭。
- 设置里的“允许移动端连接”与端口也写入该文件。首次默认关闭；一旦使用者打开并保存，之后每次启动 jijm 自动恢复监听（证书、端口、设备都在文件里），这样桌面重启后手机能自动重连。
- 配对链接包含 PSK，视为秘密：不写日志、不出现在通知文案里。

### 8.4 设置 UI（`internal/app/settings_ui.go`）

在“程序位置”之后新增“移动端”一节：

- 开关：`允许移动端连接`。打开时生成/加载证书并监听；失败（端口占用等）时保持关闭并显示错误。
- 状态行：`未启用` / `监听中 · 192.168.1.10:47800` / `已连接 1 台`。状态点用现有颜色角色。
- 端口：数字输入 + 应用；校验 1024–65535。已有配对设备时端口锁定（输入置灰，tooltip 说明先移除全部配对设备），避免手机按旧端口无限重试；没有设备时运行中修改会重启监听。
- `配对设备…` 打开配对弹窗：
  - 大二维码（PNG → `ui.Image`）。
  - 配对链接文本（可选中、复制按钮）。
  - 设备名输入（默认 `iPhone`）；`新建设备` 生成设备 id 与 PSK，并重新生成二维码（id、PSK 都写在链接里，服务端在手机连上前就已有记录）。
  - 已配对设备列表：名称、最近连接时间、移除按钮。
  - `重置配对`（二次确认）。
  - 说明文字：手机用系统相机扫码；需同一局域网或 Tailscale；jijm 退出后断开。
- 图标沿用现有 `icons.go` 的线性风格；文案保持简短，状态用图标 + 颜色 + tooltip。

## 9. 传输与协议

### 9.1 连接

- QUIC，ALPN `jijm/1`，TLS 1.3，服务端自签 ECDSA P-256 证书。
- 客户端固定证书 SHA-256（DER）指纹；不依赖系统信任链，不做主机名校验。
- 手机每条连接只开 **一条双向流**（iOS 17 的 `NWProtocolQUIC` 经 `NWConnection` 使用；v1 不需要多流）。终端文本在同一流上推送。
- 空闲超时 30s，keepalive 10s；最多 8 条并发连接；握手 5s 超时。
- 配对链接：`jijm://pair?v=1&device_id=<id>&name=<b64url>&host=<ip>&host=<ip2>&port=47800&fp=<sha256-hex>&psk=<b64url32>`；`host` 可重复，手机按顺序尝试，最后回退到 `127.0.0.1`（模拟器）。

### 9.2 握手（TLS 内明文 JSON 行，不含 PSK 本身；应用握手 v2）

配对链接仍是 `v=1`：PSK 仍是配对凭据，不因本版本改变。连接建好后双方各生成一对临时 X25519 密钥，用静态 PSK 认证完整握手 transcript；临时密钥为每条连接提供前向保密。

1. 客户端 → 服务端：

```json
{"t":"hello","v":1,"hv":2,"device_id":"<uuid>","device_name":"iPhone",
 "c_nonce":"<b64url 32B>","eph":"<b64url 32B X25519 公钥>",
 "proof":"<b64url HMAC-SHA256(psk, \"jijm/2 hello\" || hv || device_id || c_nonce || client_eph)>"}
```

2. `device_id` 是配对链接里由桌面生成的 id；服务端按它找设备 PSK 校验，失败直接关闭（无重试提示）。
3. 服务端必须看到 `hv=2`；缺失或不同即显式拒绝（回一条带 `error` 的 welcome 后关闭），不降级到 v1。客户端同样拒绝没有 `hv`/`eph` 的 welcome。
4. 服务端 → 客户端：

```json
{"t":"welcome","v":1,"hv":2,"s_nonce":"<b64url 32B>","eph":"<b64url 32B X25519 公钥>",
 "proof":"<b64url HMAC-SHA256(psk, \"jijm/2 welcome\" || hv || device_id || c_nonce || s_nonce || client_eph || server_eph)>"}
```

5. 双方计算：

```
shared = X25519(自己的临时私钥, 对方临时公钥)   // 全零/低阶点直接拒绝
salt   = SHA-256("jijm/1 key" || hv || device_id || c_nonce || s_nonce || client_eph || server_eph || shared)
keyC2S = HKDF-SHA256(psk, salt, "jijm/1 c2s", 32)
keyS2C = HKDF-SHA256(psk, salt, "jijm/1 s2c", 32)
```

6. 握手行上限 4 KiB；版本不一致关闭连接。临时公钥必须是 32 字节 base64url；共享密钥不能全零。

### 9.3 加密帧

- 握手后每个帧：`[u32 LE 长度][ChaChaPoly 密文+tag]`。
- nonce = 1 字节方向（0=C2S，1=S2C）+ 11 字节大端计数器，从 0 开始。
- AAD = 方向字节；长度上限 1 MiB。
- 接收端按流顺序递增计数器；解密失败、长度越界、计数器溢出都立即关闭连接。
- 明文是 UTF-8 JSON（无换行要求，按长度切分）。
- 断线重连使用新 nonce，密钥全新派生。

### 9.4 消息

客户端 → 服务端：

```json
{"id":1,"method":"chat.send","params":{"chat_id":"...","text":"..."}}
```

服务端 → 客户端（响应）：

```json
{"id":1,"ok":true,"result":{}}
{"id":1,"ok":false,"error":{"code":"busy","message":"上一条消息还在处理"}}
```

服务端 → 客户端（推送）：

```json
{"event":"chats","data":{"version":12,"chats":[...]}}
{"event":"runs","data":{"version":7,"runs":[...]}}
{"event":"projects","data":{"version":3,"projects":[...]}}
{"event":"chat","data":{"chat_id":"...","version":31,"items":[...],"truncated":false}}
{"event":"chat.settings","data":{"chat_id":"...","settings":{"model":"...","model_name":"...","models_loaded":true,"models":[{"value":"","name":"默认"}],"effort":"high","effort_name":"high","efforts":[...],"mode":"default","mode_name":"询问","modes":[...],"model_pending":false,"model_error":"","effort_pending":false,"effort_error":"","mode_pending":false,"mode_error":""}}}
{"event":"terminal","data":{"run_id":"...","text":"...","complete":true,"at_ms":0}}
{"event":"hello","data":{"server_version":"dev","device_name":"iPhone"}}
{"event":"notice","data":{"text":"...","is_error":false}}
```

方法：

| method | params | result | 错误 |
|---|---|---|---|
| `chat.open` | `chat_id` | `{}` | `unknown_chat` |
| `chat.close` | — | `{}` | — |
| `chat.send` | `chat_id`, `text` | `{}` | `busy` `not_ready` `unknown_chat` |
| `chat.settings` | `chat_id` | `ChatSettings` | `unknown_chat` |
| `chat.set_model` | `chat_id`, `value` | `ChatSettings` | `unknown_chat` |
| `chat.set_effort` | `chat_id`, `value` | `ChatSettings` | `unknown_chat` `bad_request` |
| `chat.set_permission` | `chat_id`, `value` | `ChatSettings` | `unknown_chat` `bad_request` |
| `chat.new` | `project_id?` | `chat_id` | `not_ready` |
| `approval.resolve` | `chat_id`, `permission_id`, `allow` | `{}` | `stale` `unsupported` |
| `run.interrupt` | `run_id` | `{}` | `unknown_run` `not_ready` |
| `terminal.watch` | `run_id` | `address` | `unknown_run` `not_ready` |
| `terminal.unwatch` | — | `{}` | — |
| `git.status` | `project_id` | `GitStatusResult` | `unknown_project` `not_ready` |
| `git.diff` | `project_id`, `entry{x,y,path,orig}` | `GitFileDiffResult` | `unknown_project` `not_ready` |
| `ping` | — | `server_ms` | — |

`chat.open` 会替换当前订阅；服务端立刻回一条 `chat` 全量快照，然后按变化推送。

### 9.5 快照形状

`chats`：

```json
{"id","title","project_id","project_name","updated_ms","preview",
 "status":"running|blocked|idle|done","needs_approval":true,"run_ids":["..."]}
```

`runs`：

```json
{"id","terminal","kind":"claude|codex|pi","project_id","chat_id","host","name","cwd",
 "state":"live|finished|lost|removed","status":"idle|working|done|blocked|error|unknown",
 "status_kind","status_msg","turn","created_ms","finished_ms"}
```

`projects`：

```json
{"id","name","machine","path"}
```

`chat.items`：

```json
{"id","kind":"user|assistant|tool|notice|run|permission","text","run_id",
 "tool_name","tool_detail","tool_summary","tool_done","tool_ok","tool_unknown",
 "permission_id","permission_state","permission_note","permission_error",
 "has_images":false}
```

- 聊天项最多 200 条；`truncated=true` 表示更早的消息未发送。
- `notice.is_err` 保留错误样式。
- `permission_state` 取值 `pending|allowed|denied|expired`。

## 10. iOS 端设计

### 10.1 新目录 `ios/JijmMobile/Net/`

- `Pairing.swift`：`JijmPairing`（deviceID、hosts、port、certFingerprint、psk、deviceName）；解析 `jijm://pair?...`；Keychain 存取（`kSecClassGenericPassword`，service `dev.jijm.mobile.pairing`，account `default`）。
- `QUICTransport.swift`：`NWConnection` + `NWProtocolQUIC.Options(alpn:["jijm/1"])`；`sec_protocol_options_set_verify_block` 固定证书指纹；长度前缀读写；async/await 封装。
- `JijmCrypto.swift`：HMAC/HKDF/ChaChaPoly（CryptoKit）；nonce 计数；与 Go 测试共享测试向量。
- `JijmClient.swift`：actor；状态机 `unpaired → connecting → authenticating → ready → reconnecting → failed`；请求 id、响应配对、事件 AsyncStream；指数退避 0.5/1/2/4/8s + 抖动；前台立即重试。
- `JijmProtocol.swift`：Codable 消息与快照类型。

### 10.2 AppModel 改造

- 保留 `JijmDataSource` 与 `SampleDataSource` **仅用于 SwiftUI Preview**；运行时的 `AppModel` 由 `JijmClient` 驱动。
- 新增：

```swift
private(set) var connection: ConnectionState
private(set) var lastSync: Date?
private(set) var cachedChats: [ChatSummary]
private(set) var cachedRuns: [Run]
private(set) var cachedThreads: [String: [ChatMessage]]
```

- 事件处理：
  - `chats` → 合并为 `[ChatSummary]`（时间/日期在客户端由 `updated_ms` 格式化）。
  - `projects` → 更新筛选栏与新建聊天的项目选择；不再使用硬编码的 `ChatFilter` 枚举。
  - `runs` → `[Run]`；`elapsed` 客户端按 `created_ms` 计算。
  - `chat` → 当前打开聊天的 `[ChatMessage]`。
  - `terminal` → 更新当前 RunView 的终端文本缓冲（上限 200 KiB）。
  - `hello` → 标记 ready，记录设备名。
  - `notice` → toast / 系统提示行。
- 发送：`send(text, chatID)` 调 `chat.send`；成功后清空草稿，用户消息随下一次 `chat` 快照出现；失败保留草稿并提示。不使用乐观消息，避免与快照重复。
- 审批：`resolveApproval(chatID:permissionID:allow:)` 调 `approval.resolve`；成功后等快照更新卡片；失败恢复按钮并提示。
- 新建聊天：`startNewChat(projectID:)` 调 `chat.new`，成功后打开返回的 id。
- 中断运行：RunView 的按钮调 `run.interrupt`，带二次确认。

### 10.3 视图改动

- `SettingsView` 的“连接”卡片改为真实状态：已连接/连接中/未连接、服务器地址、最近同步、`重新连接`、`取消配对`、`粘贴配对链接`。
- 新增 `ConnectionSheet.swift`（或复用设置页）：未连接时的全屏/弹窗引导；说明“用系统相机扫描 Mac 设置里的二维码”。
- `ChatsView`：未连接且无缓存时显示空状态 + `连接到 Mac`；有缓存时显示旧数据并在顶部显示 `未连接 · 正在重试` 细条。
- `ChatsView` 的筛选栏改为由 `projects` 快照动态生成（全部 + 各项目）；`ChatFilter` 从枚举改为数据驱动。
- `ChatView`：审批卡按钮在未连接时禁用并说明原因；composer 未连接时占位文案为 `未连接`；工具行/运行卡直接映射服务端字段。
- `RunView`：v1 只显示“终端”段，隐藏“变更/浏览器”段（没有数据就不显示，不做死按钮）；终端只读，顶部标注“只读”，自动跟随底部，用户上滑后停止跟随。
- `RunsView`：实时分组；状态映射：
  - `state=live && status=working` → 运行中
  - `state=live && status=blocked`（或聊天有待审批）→ 待审批
  - `state=finished` → 已完成
  - 其他 → 运行中/未知的现有样式。
- 应用入口 `JijmMobileApp`：注册 `jijm` URL scheme；`onOpenURL` 保存配对并连接；`scenePhase` 变化时重连。
- `project.yml` 增加 `INFOPLIST_KEY_NSLocalNetworkUsageDescription` 与 `CFBundleURLTypes`（scheme `jijm`）。

### 10.4 视觉方向

不新开视觉方向。新界面沿用既有 iOS artboard 的设计系统（`Theme.swift`：中性背景/表面、0.5pt 细线、13pt 卡片圆角、SF Mono 地址与终端、克制状态色）。连接页使用原生 `List`/`Form` 行与现有 `PanelCard`，不加新的品牌元素或装饰。新增状态只用现有颜色角色与图标。

## 11. 安全模型

- 服务器身份：配对二维码携带证书指纹；客户端只接受该证书。
- 客户端身份：每设备 32 字节随机 PSK，仅存在于桌面 `mobile.json`（0600）和手机 Keychain；握手用 HMAC 证明持有，PSK 不上线。PSK 仍是配对凭据，配对 URI 不变。
- 前向保密：每条连接交换临时 X25519 密钥，HMAC 覆盖完整 transcript（版本、设备 id、双方 nonce、双方临时公钥），共享密钥进入 HKDF salt。之后即使 PSK 泄漏，录下的旧流量也无法解密；全零/低阶共享密钥被拒绝。
- 应用层加密：ChaChaPoly，独立方向密钥，计数器 nonce；重放/乱序/篡改即断开。
- 授权：连接成功后只能操作已配对设备的聊天与运行；没有匿名模式。
- 失败处理：握手失败立即关闭；每 IP 每分钟最多 10 次握手尝试；不返回“token 错误”细节。
- 密钥轮换：移除设备或重置配对后旧 PSK 失效；连接立即断开。临时 X25519 密钥只活一条连接。
- 已知限制：应用握手 v2 要求两端都升级，缺少 `hv`/`eph` 的对端被明确拒绝，不回退 v1。配对链接仍是 `v=1`。
- 不记录消息内容、PSK、配对链接到任何日志。

## 12. 可靠性与重连

- 服务端：连接断开即清理订阅与终端轮询；不保留跨连接状态。
- 客户端：断线进入 `reconnecting`，指数退避 + 抖动；成功后重新 `chat.open` 与 `terminal.watch`。
- 前台恢复：`scenePhase == .active` 时立即重连；若 QUIC 连接仍活（路径切换/短暂后台），继续使用。
- 快照幂等：所有事件带版本；客户端忽略旧版本。发送队列溢出时服务端置 `resync` 并推全量。
- 服务端重启/桌面退出：手机显示未连接与最后同步时间，不清空缓存。

## 13. 测试与验收

### 13.1 先做 spike（动手主体前）

最小验证，丢弃式代码：

1. Go 起 `quic-go` 服务端，自签证书，ALPN `jijm/1`。
2. iOS 模拟器里一个最小 `NWConnection` + `NWProtocolQUIC` 连接：固定证书指纹、发送一行 JSON、收到回显。
3. 杀掉服务端再启动，客户端重连成功。

验收：模拟器日志显示 `connected → echo → reconnect ok`。若 Apple QUIC 与 quic-go 不互通，按顺序尝试：调整 quic-go 的 TLS/传输参数 → 提高部署目标用 iOS 26 `Network.QUIC` → 回到设计讨论（不静默换协议）。spike 结果写入本文档“验证记录”。

### 13.2 Go 测试

- `crypto_test.go`：HMAC/HKDF/ChaCha 测试向量；计数器 nonce；篡改、重放、超长帧被拒。
- `pair_test.go`：配对 URI 编解码；PSK 长度；待配对过期。
- `tls_test.go`：证书生成、指纹稳定、TLS 1.3。
- `server_test.go`：loopback quic-go 客户端；错误 PSK 被拒；hello 成功；`chat.send` 到达 fake Backend；快照推送；断线后订阅清理。
- App 侧：`mobile_test.go` 用 fake remote 验证字段映射、截断、审批查找、重构后的 `sendToChat` 不影响桌面草稿。
- `go test ./...` 全绿。

### 13.3 iOS 自动化

新增 `cmd/jijm-remote-fixture`（测试夹具，Go）：不依赖 hc，内存后端，固定端口，启动时打印配对链接。扩展 `ios/Scripts/sim-use-smoke.sh`：

1. 启动 fixture，读取配对链接。
2. 启动 App，`xcrun simctl openurl <udid> "jijm://pair?..."` 注入配对。
3. 断言聊天列表来自 fixture、打开聊天、看到消息与工具行。
4. 发消息，断言 fixture 回显；审批允许/拒绝，断言状态。
5. 打开 Run，断言终端文本；断言“变更/浏览器”段不存在。
6. 杀掉 fixture → 断言未连接细条；重启 fixture → 断言恢复。
7. 退出 0 仅当全部通过。

### 13.4 手工验收（需要真实设备）

- Mac + iPhone 同 Wi-Fi：系统相机扫码配对，连接成功。
- Tailscale：关闭 Wi-Fi 走蜂窝，QUIC 迁移或重连后聊天仍可操作。
- 锁屏/解锁、切后台再回来：恢复订阅，不重复消息。
- 桌面开关关闭/退出：手机显示未连接；重开后自动恢复。
- 记录日期、设备、iOS 版本与结果到 `ios/README.md`。

## 14. 需要改动的文件（预估）

桌面：

- `go.mod` / `go.sum`：`github.com/quic-go/quic-go`、`github.com/skip2/go-qrcode`。
- `internal/remote/*`（新）。
- `internal/app/mobile.go`（新）：Backend 实现、发布循环、设置读写。
- `internal/app/app.go`：字段、启动加载、退出停止、`send()` 重构。
- `internal/app/settings_ui.go`：移动端设置与配对弹窗。
- `internal/app/icons.go`：需要时补一个手机/二维码图标。
- `docs/architecture.md`：新增移动端一节（实现完成后）。

iOS：

- `ios/JijmMobile/Net/*`（新）。
- `ios/JijmMobile/Model/AppModel.swift`、`Models.swift`、`LiveDataSource` 改造。
- `ios/JijmMobile/Views/SettingsView.swift`、`ChatsView.swift`、`ChatView.swift`、`RunView.swift`、`RunsView.swift`，新增连接页。
- `ios/JijmMobile/App/JijmMobileApp.swift`：URL scheme、scenePhase。
- `ios/project.yml`：URL scheme、本地网络说明。
- `ios/Scripts/sim-use-smoke.sh`、`ios/README.md`。
- `cmd/jijm-remote-fixture/main.go`（新，测试夹具）。

## 15. 风险与缓解

| 风险 | 缓解 |
|---|---|
| Apple QUIC 与 quic-go 不互通 | 先 spike；备选参数、iOS 26 API；失败则回到设计讨论 |
| iOS 17 NWProtocolQUIC 限制（单流/无服务端） | v1 单流足够；服务端在 Go |
| UDP 被网络屏蔽 | 只支持局域网/Tailscale；文档写明；后续可加 TCP 回退 |
| 应用层加密实现错误 | 只用标准原语；Go/Swift 共享测试向量；篡改/重放测试 |
| 手机在后台被挂起 | 前台恢复立即重连；快照幂等 |
| 桌面状态在 UI 线程 | 所有 Backend 调用经 `submit`；socket 线程不碰 App 字段 |
| 端口占用/防火墙提示 | 设置里显示错误；文档说明 macOS 提示 |
| 内容过大拖慢手机 | 聊天 200 条、文本截断、终端 64 KiB、帧 1 MiB |

## 16. 留给构建者的决定

- 具体 UI 文案与图标选择（沿用现有语气与线性图标）。
- fixture 的示例聊天/运行内容（需覆盖工具行、审批卡、运行卡、终端文本）。
- 精确的重连抖动参数与发送队列清理细节（在本文范围内自行取值）。
- Go/Swift 测试向量的固定字节内容。
- 配对弹窗的布局细节（在现有设置弹窗风格内）。

## 17. 验证记录

2026-11-07: macOS 26.5.1 arm64, Go 1.27.3, Swift 6.3.2. macOS Network.framework `NWConnection` + `NWProtocolQUIC` interoperates with quic-go v0.65.0 out of the box; ALPN `jijm/1` negotiated, TLS 1.3, ECDSA P-256 self-signed cert pinned by SHA-256 (no SAN required), one NWConnection = one bidirectional stream. Correct-pin echo passed; wrong-pin rejected with `-9808: bad certificate format` (state `.waiting` — connect timeout must treat waiting as failure); kill/restart/reconnect passed 3/3. quic-go server must not `CloseWithError` immediately after the last write (2 s drain grace). Product must persist the cert/key so the pairing fingerprint survives restarts. Evidence: `wt/quic-spike/RESULT.md`.
