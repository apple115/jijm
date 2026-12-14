# 远程预览隧道（remote preview tunnel）设计

- 日期：2026-11-20
- 状态：已批准（2026-11-20，v1 只做直连）
- 范围：`internal/remote` 隧道流协议、`internal/host` 能力版本、`internal/app` 的链接右键菜单与本地监听、host 端升级
- 不在范围：`ios/`、A 方案（改绑定地址）、B 方案（Tailscale Serve）

> **一句话** 远程 host 上的助手回复给出 `http://localhost:5173/...` 时，右键链接选「通过 workspace 打开」，jijm 在 Mac 的 `127.0.0.1` 上开一个本地监听，把浏览器的 TCP 字节经现有已认证 host 连接送到远端，由 host 在本机 dial 那个端口。服务只绑 localhost 也能用，不依赖 Tailscale CLI、`tailscale serve` 或防火墙改动。

> **更新（2026-12-14）** 直连 host 的预览改为优先镜像到客户端 `127.0.0.1`：浏览器的 origin 是 localhost（可信上下文，`crypto.randomUUID`、Web Crypto、Clipboard 可用），请求经隧道送达，`Host`/`Origin`/`Referer`/`Location` 仍按 host 自己的 loopback 权威重写——Artideck 这类校验权威的 app 才不会回 403。端口空闲时沿用 host 的端口号，被占用时换端口并靠重写纠正。实测 Artideck 画板、文档、`/index.js` 与原始 origin 逐字节一致。relay-only host 与旧 host 仍走本文的 host 端反向代理。

## 1. 背景与意图

- 截图里的助手消息在 WSL host 上跑了一个预览服务，列出 `http://localhost:5173/zh_CN/seamless-wallet` 等地址，并注明「Windows 浏览器直接打开 localhost 即可」。jijm 在 Mac 上，`localhost:5173` 指向 Mac 自己，链接点开必然打不开。
- 已讨论并放弃的两个方案：
  - **A. 地址替换**：把 `localhost` 换成 host 的 Tailscale 地址。改动最小，但要求服务监听 `0.0.0.0` 或 Tailscale 接口；Vite 默认只绑 `127.0.0.1`。
  - **B. Tailscale Serve**：右键时让 host 执行 `tailscale serve`。兼容 localhost 绑定，但要求 host 上有 tailscale CLI、operator 权限，并会改动 host 的 serve 配置。
- 用户选择 **C：应用内隧道**。理由：不改变服务启动方式，不需要 host 网络配置（v1 只走直连），两个 Tailscale 地址（`100.127.29.42` / `100.85.189.110`）到底哪个是 WSL 也不再需要猜。
- 现状：mygo 的 Markdown 链接支持右键菜单（`markdown.Options.LinkMenu`，`ui/markdown/view.go:607`），但 jijm 还没用；链接 chip 已有右键菜单（`internal/app/chat_link_chips.go:122`）。这两处都是入口。

## 2. 目标与非目标

### 目标

1. 远程 chat 的助手消息里，`http://localhost|127.0.0.1|::1:<port>/...` 的链接右键出现「通过 <host 名> 打开」；链接 chip 的右键菜单同样出现。
2. 点击后在**该 chat 的内置 Browser** 打开一个本地地址；页面里的 HTML、JS、WebSocket（Vite HMR）都能工作。
3. 不要求远端服务改绑定、不要求 Tailscale 配置、不要求 host 防火墙改动；v1 只走直连（relay 见 §14）。
4. 不持久化、不改 chatdoc / `ChatItem` / `ChatItem.Files` schema。
5. 本地 chat、非 loopback 链接、非配对 host 的 chat 不出现该菜单项。

### 非目标

- 不做通用正向代理：host 端只允许 dial loopback，且只允许 1024–65535 端口。
- 不支持 `https://` 的 loopback 地址（本轮只做 http；https 回源涉及证书与 SNI，收益低）。
- 不改写远端服务的绑定地址，不集成 Tailscale Serve。
- 不覆盖 hc machine 项目（`Project.Machine` 那类）；只做配对 jijm host（`Chat.HostID` / `Project.HostID`）。
- 不把隧道地址提供给其他应用或局域网使用；本地监听只绑 `127.0.0.1`。
- 不在重启后恢复隧道；重启后旧本地地址失效。

## 3. 约束

- host 与桌面同仓、锁步发布，但线上 host 可能落后：能力通过 `HostAPIVersion` 协商，旧 host 上菜单项直接不出现。
- 隧道流必须在现有 QUIC/relay 传输上工作；不能新开监听端口，不能要求用户做端口映射。
- 所有网络与文件 I/O 不在 UI 线程执行；沿用现有 `a.post` / goroutine 模式。
- 保持现有协议兼容：普通桌面连接、sync、live chat link、手机端不受影响。
- 实施遵守：master、不 push、不动 `ios/`、不重启运行中的 jijm；host 升级由用户在 WSL 侧单独完成。

## 4. 方案总览

```
右键 http://localhost:5173/zh_CN/...
        │
        ▼
┌─ Mac / jijm ──────────────────────────────────────────────┐
│ 本地监听 127.0.0.1:5173（占用则随机端口）                  │
│ 浏览器打开 http://127.0.0.1:5173/zh_CN/...                 │
│     │ 每个浏览器 TCP 连接 = 一条隧道流                     │
│     ▼                                                      │
│ remote.Transport.OpenTunnel(hostID, "127.0.0.1", 5173)     │
│     │ 现有已认证 QUIC 直连                                 │
└─────┼──────────────────────────────────────────────────────┘
      ▼
┌─ WSL / jijm host ─────────────────────────────────────────┐
│ 校验 PSK proof（含 host+port）+ 目标必须是 loopback         │
│ dial 127.0.0.1:5173，双向 io.Copy，流关闭即关连接            │
└────────────────────────────────────────────────────────────┘
```

- 浏览器看到的是一个普通的本地 HTTP 服务；隧道对页面透明。
- 每条浏览器 TCP 连接对应一条独立的隧道流（直连 QUIC stream），不复用、不做多路复用。QUIC 自身负责流控；关闭语义简单。

## 5. 协议（`internal/remote`）

### 5.1 能力协商

- `internal/host/host.go:22`：`HostAPIVersion` 从 5 升到 6；新增
  ```go
  // HostTunnelAPIVersion is the version that added preview tunnels.
  const HostTunnelAPIVersion = 6
  func (c Caps) HasTunnel() bool { return c.Version >= HostTunnelAPIVersion }
  ```
- host 端 remote server 的 `cfg.HostAPI` 已经通过 hello event 广播（`internal/remote/proto.go:1153` 的 `helloEvent.HostAPI`）。客户端用 `remote.Client.Hello()`（`internal/remote/client.go:448`）读到 `ServerHello.HostAPI`（`internal/remote/client.go:123`），现有 `a.remoteHostCaps()`（`internal/app/host_git.go:219`）已经把它变成 `host.Caps`。
- **不升** `ProtocolVersion`：隧道流用独立 proof，旧 host 校验不过直接断流；菜单是否出现由 `Caps.HasTunnel()` 决定。

### 5.2 隧道流握手

`helloMessage`（`internal/remote/proto.go:1183`）新增可选字段：

```go
// Tunnel, when set, asks this stream to become a raw byte tunnel instead of
// a frame connection. The proof covers host and port.
Tunnel *tunnelHello `json:"tunnel,omitempty"`

type tunnelHello struct {
    Host string `json:"host"` // always "127.0.0.1" from this client
    Port int    `json:"port"`
}
```

新增 `TunnelProof`（`internal/remote/crypto.go`，与 `HelloProof` 并列，域名分离）：

```go
// TunnelProof binds one tunnel hello to its loopback target, so a PSK proof
// for port 5173 cannot be replayed for another port.
func TunnelProof(psk []byte, version int, deviceID, cNonce, host string, port int) []byte
```

HMAC 输入加固定标签 `"jijm-tunnel-hello/1"`，再拼 version、deviceID、cNonce、host、`strconv.Itoa(port)`。普通连接的 `HelloProof` 保持不变。

握手时序（隧道流）：

1. 客户端写一行 hello JSON：`{"t":"hello","v":1,"device_id":...,"c_nonce":...,"proof":<TunnelProof>,"tunnel":{"host":"127.0.0.1","port":5173}}`。
2. host 校验 device、nonce、TunnelProof、nonce 重放缓存（`acceptNonce`，与普通连接同一套）；再校验 `Tunnel.Host` 是 `127.0.0.1` / `localhost` / `::1`，端口 1024–65535。
3. host 尝试 dial。成功写一行 `{"t":"tunnel","ok":true}`；失败写 `{"t":"tunnel","ok":false,"error":"..."}` 后关流。
4. 之后该 stream 进入**原始字节模式**：没有 FrameCodec，没有 JSON 帧，没有请求 id。两边 `io.Copy`，任一端关闭就关闭另一端。

加密与认证按路径区分：

- **直连 QUIC**：TLS 1.3 + pinning 已经提供端到端加密和 host 认证，原始字节安全。
- **relay**：relay 是明文 WebSocket 字节管道（`internal/remote/relay.go`），Cloudflare 可以读到内容；现有 relay 流量靠 PSK 派生的 FrameCodec 保护，relay 不是信任根。**因此 v1 不允许 relay 承载隧道**；若后续要支持，必须给隧道加 AEAD 记录层，并在 ack 中带回 server nonce/proof（与普通连接同一安全等级）。这个决定见 §14。

### 5.3 服务端分支（`internal/remote/server.go`）

- `serveStream`（当前 `internal/remote/server.go:1786` 附近）解析 hello 后先分支：
  - `hello.Tunnel != nil` → 走隧道校验、dial、ack、字节转发；**不**创建普通 `conn`、不启动 `computerInputLoop`/`writeLoop`、不注册到 `s.conns` 的帧循环集合。
  - 否则保持现有路径，零改动。
- 隧道流要登记到一个独立的 `tunnels` 集合，`Server.Stop` 时全部关闭（与 `s.conns` 分开，避免帧循环误处理）。`SetDevices` 撤销设备时，除了现有的 `s.conns` 清扫，也要关闭该设备的隧道流。
- `MaxIncomingStreams` 从 2 升到 64（`internal/remote/server.go:857` 附近）。理由：一个桌面本来就占 sync + live chat 两条流；预览页的浏览器连接池通常 6 条左右，多个预览 tab 共用同一条 QUIC 连接，64 留足余量。每条流仍有自己的 PSK 握手，多开流不等于多信任。同一 host 的并发隧道流另有上限 64，超出的 hello 直接回 ack 错误。
- **准入与限速**：现在 `admit()` 在 hello 之前执行（每 QUIC 连接 `server.go:1369`、每条额外流 `:1416`、每条 relay 流 `:1735`），限制是每 IP 每分钟 10 次握手、全局 16 条连接。一个预览页 6 条连接 + HMR 就会打满。处理方式：
  - 先把 hello 读出来再准入；hello 未声明 `tunnel` 的流走原有路径，行为完全不变。
  - 声明 `tunnel` 且 device + proof 校验通过的流，使用独立的预算：每设备每分钟 120 次握手、并发隧道流 64；不占用普通连接的 10 次/分钟额度。
  - proof 校验失败的 tunnel hello 仍计入普通严格额度，暴力猜测不会被豁免。
  - 隧道不进入全局 16 条连接的上限（它们不是帧连接）。
- 隧道目标限制：只允许 loopback 字面量（`localhost` / `127.0.0.1` / `::1` / `0.0.0.0`），端口 1024–65535。host 端按 hello 里的 target dial（`localhost` 交给 Go 解析器尝试 v4/v6），不做任意 DNS，不允许空 host。**不做**任意地址代理。

### 5.4 旧 host 与失败语义

- 旧 host 收到带 `Tunnel` 的 hello：会忽略未知字段，用 `HelloProof` 校验我们发出的 `TunnelProof` → 不匹配 → 直接断流。客户端在 10s 内收到 EOF，本地连接回 502。
- 菜单项本身由 `Caps.HasTunnel()` 隐藏，所以正常情况下不会走到这条路径。
- 隧道流中途断开：本地连接随之关闭；浏览器对该请求显示错误，下一次连接重新开隧道。

## 6. 客户端传输层

新增可选接口（`internal/remote/transport.go`）：

```go
// TunnelOpener is implemented by transports that can carry a raw preview
// tunnel stream. The returned stream is the host's loopback connection.
type TunnelOpener interface {
    OpenTunnel(ctx context.Context, cfg ClientConfig, host string, port int) (StreamConn, error)
}
```

- `quicTransport.OpenTunnel`（v1 唯一实现）：
  - 如果 transport 已有共享的**直连** QUIC 连接（现有 `t.conn`），直接 `conn.OpenStreamSync`；流关闭只取消自己，不断共享连接。
  - 否则从 `remoteHostRecord.Addrs` 里按顺序挑直连候选（跳过 `127.0.0.1` 这种 host 本机地址），每个候选 3s；记住最近一次成功的地址 10 分钟，避免每次浏览器连接都重付失败候选的 3s。
  - 该流拥有连接时，关闭时一并关闭（沿用 `quicClientStream.ownsConn` 语义）。
  - 写隧道 hello、读 ack；`OpenTunnel` 总预算 20s（直连候选 + 余量），返回 `StreamConn`。
- `relayTransport.OpenTunnel`：v1 返回 `ErrTunnelNeedsDirect`，不打开 WebSocket。原因见 §5.2 与 §14：relay 是明文管道，原始字节模式不安全。等 AEAD 记录层落地后再实现。
- 路径判断：host 只经 relay 可达时，点击后本地连接得到 502，文案说明「预览隧道需要直连（Tailscale/局域网），当前只有中继」；菜单项是否隐藏取决于 §14 的选择。
- 统一由 `remoteHostManager` 暴露：
  ```go
  // OpenTunnel opens one raw direct stream to the host's loopback target.
  func (m *remoteHostManager) OpenTunnel(ctx context.Context, hostID, target string, port int) (remote.StreamConn, error)
  ```
  实现取该 host 的 worker、`clientConfig()`（PSK/device id）与 `hostTransport`（`internal/app/remotehosts.go:1028` 已有）；若该 transport 是 `relayTransport`，按上面的直连候选逻辑另开一条直连 QUIC 连接。

## 7. 桌面应用层

新增 `internal/app/chat_preview_tunnel.go`（实现 + 测试同目录）。

### 7.1 入口与菜单

- `chatMarkdownForItem`（`internal/app/chat_image_links.go:30`）设置：

  ```go
  o.LinkMenu = func(m *ui.Menu, dest string) {
      if a.chatPreviewMenu(m, dest, origin.chatID) { return }
      if m.Item("复制链接").Chosen() { c.WriteClipboard(dest) }
  }
  ```

  - 可隧道时第一项是「通过 <host 名> 打开」，分隔线，然后「复制链接」。
  - 不可隧道时只留「复制链接」，避免 mygo 弹出空菜单（`build` 不添加任何 item 会得到空 popup）。
- 链接 chip 的右键菜单（`internal/app/chat_link_chips.go:122`）在「在浏览器打开」之前插入同一项；chip 已有「复制链接」。
- host 名取 `a.hostDisplayName(chat.meta.HostID)`（`internal/app/chat_ui.go:1029`），拿不到就退回「远程主机」。
- Bot chat 保持不画 chip；正文链接的右键菜单对 bot chat 也可用（没有视觉噪音），但同样只在远程 host + 能力满足时出现。

### 7.2 目标判定

`chatPreviewTarget(chatID, rawURL) (target, ok)`：

1. `url.Parse` 成功，scheme 必须是 `http`（`https` 本轮不支持）。
2. host 是 `localhost` / `127.0.0.1` / `[::1]` / `0.0.0.0`（复用 `browser_panel.go` 的 `isLocalHost` 语义，但按 URL 的 Host 判断）。
   - 隧道目标规范化：`0.0.0.0` → `127.0.0.1`；`[::1]` → `::1`；`localhost` 保留，交给 host 侧 Go 解析器按 v4/v6 尝试；`127.0.0.1` 原样。proof 绑定规范化后的 target。
   - 本地监听和打开给浏览器的 URL 一律用 `127.0.0.1`，避免 macOS 把 `localhost` 优先解析到 `::1` 而本地 listener 只绑了 v4。
3. 端口：`u.Port()`；为空按 80。端口必须在 1024–65535。
4. chat 存在且 `a.chatIsRemote(chat)`（`internal/app/chat_ui.go:1009`）。
5. 该 host 的 worker 在线（`remoteHostStateFor(hostID).Connected`）。
6. `a.remoteHostCaps()` 已收到 hello 且 `Caps.HasTunnel()`。

任一不满足 → 不出现菜单项。以上判断都是纯内存读，可在渲染期同步执行。

### 7.3 本地监听

每条隧道按 `(hostID, remotePort)` 复用：

```go
type previewTunnel struct {
    key        string // hostID + "\x00" + port
    hostID     string
    remotePort int
    ln         net.Listener
    localPort  int
    refs       map[string]bool // chatID + "\x00" + tabID
}
```

- 绑定顺序：先试 `127.0.0.1:<remotePort>`（让 URL 与消息里一致，Host header 也是 `127.0.0.1:5173`，Vite 默认允许）；被占用则绑 `127.0.0.1:0`。
- 打开 URL = 原 URL 的 scheme+path+query+fragment，host 换成 `127.0.0.1`，端口换成实际绑定端口。
- accept 循环（goroutine）：每个连接 `go` 一个 `servePreviewConn`：
  - 10s 内 `OpenTunnel(ctx, hostID, "127.0.0.1", remotePort)`；
  - 失败：写一个最小 502 HTML（`Content-Type: text/html; charset=utf-8`，`Connection: close`），文案「无法通过 <host 名> 打开：<原因>」，然后关闭；
  - 成功：双向 `io.Copy`，任一方向结束就关闭两边。
- 不缓存、不解析 HTTP；不要试图改写 Host 或重写响应。

### 7.4 生命周期

- `openRemotePreview(chatID, rawURL)`：在 goroutine 里拿/建 listener，成功后 `a.post` 回 UI，调用 `a.openBrowserURLFor(chatID, localURL)`，并记录 `tab.previewKey`。
- 引用计数：同一个 listener 被多个 tab 共用时，新增 `refs[chatID+tabID]`。
- 释放：
  - `closeBrowserTabFor`（`internal/app/browser_panel.go:947`）与 `closeBrowserTabsFor`（`:968`）调用 `releasePreviewTunnel`；refs 为空时关闭 listener。
  - chat 删除时同样释放该 chat 的全部 refs。
  - `a.Stop()`（`internal/app/app.go:853`）关闭所有 listener。
- 不新增持久化字段；`browserTab` 只加一个内存字段 `previewKey string`。

### 7.5 失败与提示

- host 离线、端口未开、旧 host：Browser tab 显示 502 页面；不额外弹通知（安静，页面本身说明原因）。
- 本地端口被占用而退回随机端口时，地址栏显示 `127.0.0.1:<随机端口>`；这是可接受的可见差异。

## 8. 视觉与交互

- 沿用现有安静风格：右键菜单项与 chip 菜单一致，无新图标、无新颜色。
- 菜单顺序（可隧道）：「通过 workspace 打开」→ 分隔线 →「复制链接」。
- 菜单顺序（不可隧道）：「复制链接」。
- 地址栏：绑定到原端口时与消息里的 URL 一致；否则 `127.0.0.1:<port>`。
- 502 页面：正文居中、系统字体、不用品牌色，标题「无法打开远程预览」，下一行原因，底部一行「确认 host 在线且端口仍在监听」。
- 不新增常驻指示器；隧道只活在该 Browser tab 使用的期间。

## 9. 安全

- 隧道只出现在已配对 host 的已认证连接上；每条隧道流都做 PSK proof（含 host+port）与 nonce 重放检查。
- host 端只 dial loopback 字面量，端口 1024–65535；不接受任意域名（`localhost` 交给系统解析器，只解析本机地址）；不接受空 host。
- 本地监听只绑 `127.0.0.1`，随机端口或原端口；只在该 tab 的生命周期内存在。
- 不做转发代理：一个 listener 固定对应一个 remotePort，不能被用作任意目标跳板。
- 不传输任何新凭据；沿用现有 device id + PSK。
- relay 不承载原始隧道：relay 是明文字节管道，Cloudflare 可读；隧道要么直连（TLS 端到端），要么在后续版本加 AEAD 记录层。见 §14。
- 准入：有效隧道握手走独立预算（120/min/设备，64 并发），无效 proof 仍计入严格额度；设备撤销会关闭其隧道流。

## 10. 测试计划

### 协议 / 传输（`internal/remote`）

- 隧道 hello 的 proof 绑定 host+port：改端口或 target 后校验失败。
- 非 loopback target、端口 <1024 或 >65535 被拒绝。
- nonce 重放被拒绝。
- 隧道流 ack 后原始字节双向 echo；一端关闭另一端收到 EOF。
- 共享 QUIC 连接上开隧道流：关闭流不影响同一连接上的普通 Client。
- `MaxIncomingStreams` 提升后，多条隧道流并发工作。
- relay 路径：`relayTransport.OpenTunnel` 返回 `ErrTunnelNeedsDirect`，不打开 WebSocket（v1 只做直连，见 §14）。
- 旧 host 行为：不带 tunnel 支持的 welcome/hello 下，客户端不会尝试不可用的能力（菜单测试覆盖）。

### 应用（`internal/app`）

- `chatPreviewTarget`：正例（`http://localhost:5173/x`、`http://127.0.0.1:8080/`、`[::1]`），负例（`https`、`mailto:`、非 loopback、端口 80/443/22、非远程 chat、未连接 host、旧 host）。
- 菜单：远程 chat 的正文链接右键出现「通过 workspace 打开」；本地 chat 不出现；链接 chip 同样。
- 点击后：Browser tab 的地址是 `127.0.0.1:<port>/<path>`，`inspector.tab == inspectorBrowser`，`OpenedURLs()` 为空。
- listener：用 fake TunnelOpener 起一个本地 HTTP 服务，经隧道 GET 到响应；关闭 tab 后 listener 关闭，新连接失败。
- 失败：tunnel opener 返回错误时本地连接收到 502 且页面含原因。
- 复用：同一 host+port 的两个 tab 共用一个 listener；端口占用时退回随机端口。
- Bot chat：正文菜单仍可用（无 chip 噪音），判定只依赖 chat 绑定与 host 能力。

### 回归

- `go build ./...`；`go test ./internal/app ./internal/doc ./internal/remote ./internal/memory ./internal/host -count=1`。
- 现有 QUIC/relay/sync/chat link 测试全绿；`MaxIncomingStreams` 变化不影响旧客户端。
- UI 冒烟：工作 chat 里右键截图中的三条 URL，逐条走通；本地 chat 的链接不出现该菜单项。

## 11. 发布与兼容

- 桌面与 host 都需要新构建。host 未升级时 `HostAPIVersion < 6`，菜单项不出现；升级后立即出现，无需重新配对。
- 隧道是传输层能力，不需要 workspace / chatdoc 迁移。
- `ios/` 不受影响；手机端不需要新能力。
- 不 push；实施完成后的构建与安装流程按项目现有 mygo 流程执行（用户确认后再做）。

## 12. 留给 builder 的决定

- `chat_preview_tunnel.go` 内部拆分与命名、日志措辞。
- 502 页面的具体排版与中文文案微调。
- listener 的空闲超时（默认不做；refs 为空即关）。
- `ErrTunnelNeedsDirect` 的用户可见文案措辞（502 页面已给基调）。
- 菜单项在 host 名过长时的截断方式。

## 13. 决策记录（我的默认选择，可被推翻）

| 决策 | 选择 |
|---|---|
| 入口 | 链接右键菜单 + 链接 chip 右键菜单；不做左键默认隧道 |
| 支持协议 | 仅 `http` |
| 端口范围 | 1024–65535 |
| 目标地址 | 只接受 loopback 字面量并规范化；本地 listener 一律 `127.0.0.1` |
| listener 键 | `(hostID, remotePort)`，按 tab 引用计数 |
| 本地绑定 | 优先原端口，占用则随机 |
| 传输 | 每条浏览器 TCP 连接一条隧道流；不做多路复用 |
| 路径 | v1 只走直连 QUIC；relay 隧道不做（用户选择 A，§14） |
| 准入 | 隧道独立预算 120/min/设备、64 并发；不占普通 10/min 与 16 连接上限 |
| 能力协商 | `HostAPIVersion = 6` / `Caps.HasTunnel()`，不升 `ProtocolVersion` |
| 持久化 | 无 |
| 范围 | 只做配对 jijm host；hc machine 项目本轮不做 |
| 空菜单 | 不可隧道时保留「复制链接」，避免空 popup |

## 14. Relay 支持（已决定：v1 只做直连）

builder check 指出的最大分叉：直连 QUIC 的隧道有 TLS 端到端加密与 host 认证；relay 是明文 WebSocket 字节管道，Cloudflare 能读到预览流量（可能带被预览应用自己的 cookie/token）。同时 relay 按 Durable Object 请求计费，Computer 镜像也因此默认不允许走 relay（`AllowComputerOverRelay`，见 `docs/ryugi/specs/2026-11-10-cloudflare-relay-design.md`）。预览页的流量比 chat 帧大几个数量级。

- **选项 A（用户已选，本设计的范围）**：v1 只做直连。菜单项在配对 host 上出现；点击后只尝试直连候选，全部失败时本地连接得到 502，文案说明「预览隧道需要直连（Tailscale/局域网），当前只有中继」。不需要新加密层，不改变 relay 的信任模型，不增加 relay 账单。
- **选项 B（未采用，留作后续项目）**：v1 同时支持 relay。需要给隧道加 AEAD 记录层（复用 PSK 派生密钥，双向帧带 nonce）、ack 中带回 server nonce/proof、独立的 relay 开关（默认关闭，类似 `AllowComputerOverRelay`），并接受 relay 流量计费。工作量与测试面明显变大。

用户的工作区 host 记录是直连（`relay: false`，地址里已有 Tailscale），选项 A 覆盖当前场景。若以后需要在纯 relay 环境预览，再按选项 B 单开一个项目。
