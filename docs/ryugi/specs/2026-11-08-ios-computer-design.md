# iOS 电脑：在手机上镜像并操作 Mac 窗口

日期：2026-11-08
状态：已批准（2026-11-08，H.264 主路 + JPEG 兜底）。

## 1. 意图与原因

桌面 jijm 已有「电脑」标签页和 `jijm_computer` MCP 工具：列出 Mac 上的窗口，把一个窗口实时镜像到面板里，并把点击、滚动、输入和按键送回那个窗口。手机端目前只能看聊天、运行、终端、个人 Shell 和只读 Git。

把同样的能力带到 iPhone：出门在外时，用手机看 Mac 上正在发生的事，并完成一次点击、滚动、输入或快捷键。桌面仍然是唯一的状态所有者，手机只做投影和输入转发。

手机和 Mac 之间多了一条持续的画面流。捕获本身已经是 1280 宽、420v NV12 的硬件帧，每帧约 1.5 MB、每秒 10 帧，远大于协议的 1 MiB 帧上限，也远超手机网络能舒适承受的带宽。因此这个功能的核心不只是「加一个页面」，而是**在既有加密协议上做一条有预算、可暂停的画面通道**：用硬件 H.264 把 NV12 直接编码成几百 kbps 到 2 Mbps 的码流，JPEG 只作兼容和降级。

## 2. 目标

- iOS 新增「电脑」标签页：窗口列表、权限状态、实时镜像、点击、双击、右键、滚动、输入文字、少量具名快捷键。
- 手机只在「电脑」页可见且已选择窗口时接收画面；离开页面、切后台或断线即停止。
- 画面以硬件 H.264 为主：NV12 直接进 `VTCompressionSession`，手机用 `VTDecompressionSession` 解码并交给 `AVSampleBufferDisplayLayer`；JPEG 只在 VideoToolbox 不可用时兜底。按档位缩放，静止画面不重复编码，操作后短时提高帧率。
- 画面帧走二进制帧，不走 base64/JSON，避免 33% 的体积和一次无谓的编解码。
- 桌面「电脑」面板、MCP 工具和手机共享同一个 `computer.Manager` 和同一个镜像窗口，状态一致。
- Mac 缺失屏幕录制或辅助功能权限时，手机明确说明缺什么、要在 Mac 上授权，而不是笼统报错。
- 测试覆盖协议、编码器、iOS 状态与手势判定；fixture 和 `sim-use` 冒烟测试覆盖真实 QUIC 上的完整路径。

## 3. 非目标（v1 不做）

- 不做按住拖动（mouse down / move / up），因此不能拖选文本、拖窗口、拖滑块；与桌面端现有 `jijm_computer` 能力保持同一范围。
- 不做浏览器标签页、音频、多窗口同时镜像、多个手机分别看不同窗口。
- 不做 HEVC，不做增量瓦片/分块编码；v1 用 H.264（AVCC 访问单元）+ JPEG 兜底 + 变化检测 + 自适应帧率。
- 不在手机上授予 macOS 权限，也不绕过系统隐私授权。
- 不改变桌面端已有的电脑面板和 MCP 工具行为，只做必要的共享状态接线。
- 不做横屏专属布局改造；只是允许系统旋转，现有页面按原生布局自适应。

## 4. 反目标

- 不能因为镜像让桌面 UI 卡顿：H.264/JPEG 编码与缩放一律不在 UI 线程。
- 不能把画面写进日志、磁盘、缓存或快照；只留在内存里，只发给已配对连接。
- 不能因为手机慢而断开连接：背压时跳过采集/编码，已编码帧（尤其 P 帧）按序完整发送；只有链路持续无法消费时才重启编码会话并强制 IDR。
- 手机可以切换共享镜像（它与桌面面板、MCP 共用同一个捕获），但**不打开、不切换检查器、不抢焦点**；桌面面板如果正开着电脑页，会跟着显示同一个窗口。共享状态必须可解释，桌面与手机都不能让捕获无人拥有地泄漏。

## 5. 约束

- 既有协议：QUIC + TLS + 每设备 PSK，握手后所有帧是 ChaCha20-Poly1305 加密帧，单帧上限 1 MiB（`remote.MaxFrameSize`）。
- 既有消息都是 JSON 信封；新增二进制帧必须与 JSON 帧无歧义地区分。
- 既有 `remote.Backend` 方法大多在 UI 线程执行，只读内存或启动异步工作；电脑的捕获与输入是阻塞/耗时操作，必须放在后台 goroutine。
- iOS 端零第三方依赖；SwiftUI + Observation；沿用现有主题、无障碍标识和 smoke test 风格。
- 桌面端只新增 `golang.org/x/image` 已有依赖内的用法，不新增模块。
- VideoToolbox/CoreVideo 从既有的 purego 原生层动态调用，不引入 cgo、新 Go module 或新 Swift 依赖。
- 默认端口、配对、加密和设备信任模型不变。

## 6. 已由使用者决定

- 把桌面「电脑」功能带到 iOS（原话：「把这个电脑功能也加到 ios 过去」）。
- 预期会有一定数据传输，需要优化（原话：「这个可能需要一点点的数据传输，所以说，可能还是需要优化一下」）。

## 7. 我方决定（构建者可执行，使用者可在批准时推翻）

1. **入口**：新增第四个底部标签「电脑」，图标 `display`，标识 `tab.computer`。电脑是全局能力，不属于某个聊天，所以不放聊天工具栏。
2. **交互**：单击 = 左键单击；双击 = 左键双击；长按 0.55 秒 = 右键单击；单指拖动 = 滚动；双指捏合 = 缩放（1×–4×）；缩放后单指拖动 = 平移画面，双指拖动 = 滚动。单击延迟 220 ms 发送，以便升级为双击。
3. **画面策略**：默认「自动」档——宽 1000 px、H.264 目标 600 kbps、静止 4 fps、操作后 1.2 秒内 8 fps、画面无变化不编码。头部「画质」菜单可选「清晰」（1280 px / 1.2 Mbps / 5–8 fps）和「省流」（720 px / 450 kbps / 2–4 fps），选择记在手机本地。VideoToolbox 不可用时同一档位退回 JPEG（q60/75/45）。若系统报告当前是计费网络（蜂窝）且用户没有手动选过画质，实际发送 `saver`，状态行标注「蜂窝网络 · 省流」。
4. **传输格式**：新增二进制帧；头部仍是 JSON 事件信封，后面直接跟负载字节（默认 H.264，兜底 JPEG）。只有订阅了 `computer.watch` 的连接才会收到二进制帧，因此旧客户端不会被影响，协议版本不变。
5. **横屏**：允许 iPhone 横屏（Info.plist 增加 LandscapeLeft/Right），让镜像在横屏下接近全宽显示；不重做现有页面，原生 TabView/NavigationStack 自行适配。
6. **共享镜像与租约**：手机 `watch` 会像 MCP 一样把共享镜像切到请求的窗口；不打开/切换检查器、不抢焦点。桌面/MCP 之后切换或停止镜像时，手机跟随（显示新窗口或「已停止」），不会偷偷恢复自己的旧选择。捕获在「有手机在观看」或「电脑面板正显示镜像」期间保持；手机停止时如果面板没有在显示，就释放捕获。检查器切换标签/关闭只在没有手机观看时停止捕获（见 10.2）。
7. **权限与信任**：不新增配对或二次确认。已配对设备本来就能发聊天、跑 agent、开个人 Shell；窗口控制不扩大信任边界。画面只在加密连接内传输，不落盘、不写日志。
8. **无新第三方依赖**：Mac 用系统 VideoToolbox（经既有 purego 原生层）+ `image/jpeg`/`golang.org/x/image/draw` 兜底 + `hash/crc32`；iOS 用系统 VideoToolbox/AVFoundation，JPEG 兜底仍用 `UIImage`。

## 8. 总体架构

```
Mac 窗口
  │ ScreenCaptureKit（已有 computer.Manager，10 fps / 1280 px，420v NV12 / BT.709 video range）
  ▼
Manager.LatestFrame()（NV12 平面）
  │ 后台编码 goroutine（仅手机在观看时运行）
  │   CRC32 变化检测 → VTPixelTransferSession 按档位缩放 → CVPixelBuffer
  │   → VTCompressionSession（硬件 H.264，RealTime / 无 B 帧 / 2 s GOP / Main profile / VBR）
  │   → 解析 AVCC 访问单元，关键帧前置 SPS/PPS → 发布到待发队列
  ▼
App.ComputerFrame()  ←— remote.Server.Publish() 每 100 ms 取出
  │ 所有 watching 连接队列都有余量才取下一帧；已编码帧按序发送、不丢
  ▼
加密二进制帧（0x00 + JSON 头 + H.264 AVCC / JPEG 兜底）
  ▼
iOS JijmClient → AppModel → ComputerView
  │ H.264：VTDecompressionSession → AVSampleBufferDisplayLayer（YUV 直接给 GPU）
  │ 兜底：UIImage
  │ 手势 / 文字 / 按键
  ▼
computer.click / scroll / type / keys → Manager → CGEventPostToPid
```

桌面端新增 `internal/app/mobile_computer.go` 作为 `remote.ComputerBackend` 的实现，`internal/computer/native/video.go` 用 purego 封装 VideoToolbox（`VTCompressionSession`、`VTPixelTransferSession`、`CMSampleBuffer` 的 NAL 解析）；协议类型放在 `internal/remote/proto.go`，服务端逻辑放在 `internal/remote/server.go`。iOS 端新增 `Views/ComputerView.swift`、`Net/ComputerVideoDecoder.swift`（VT 解码 + 显示层），协议类型和事件加在 `Net/JijmProtocol.swift`、`Net/JijmClient.swift`，状态与动作加在 `Model/AppModel.swift`。

## 9. 协议

### 9.1 常量

```go
const (
    // 单帧负载原始字节上限（H.264 AVCC 访问单元或 JPEG）；加上 JSON 头、
    // AEAD 标签和 5 字节二进制头后仍远小于 MaxFrameSize。
    MaxComputerFrameBytes = 700 << 10
    // 一次 computer.type 的文字上限，避免一次请求长时间占用输入队列
    // （原生实现约 12 ms/字符）。
    MaxComputerTypeBytes = 512
    // 一次 computer.keys 的组合数上限。
    MaxComputerKeys = 8
)
```

画质档位是协议里的三个字符串：`auto`、`sharp`、`saver`。服务端拒绝其它值。

### 9.2 类型

```go
type ComputerWindow struct {
    ID      uint32  `json:"id"`
    PID     int32   `json:"pid"`
    Owner   string  `json:"owner"`
    Name    string  `json:"name"`
    X       float64 `json:"x"`
    Y       float64 `json:"y"`
    W       float64 `json:"w"`
    H       float64 `json:"h"`
    OnScreen bool   `json:"on_screen"`
}

type ComputerPermissions struct {
    ScreenCapture bool `json:"screen_capture"`
    Accessibility bool `json:"accessibility"`
    PostEvent     bool `json:"post_event"`
}

type ComputerWindowsResult struct {
    Windows     []ComputerWindow    `json:"windows"`
    Permissions ComputerPermissions `json:"permissions"`
    Status      string              `json:"status"`
    Mirrored    *ComputerWindow     `json:"mirrored,omitempty"`
}

// 既是 computer.watch 的返回值，也是 computer.state 推送的内容。
// Watching 由服务器按连接填写：true 表示这个连接正在收画面。
type ComputerStateResult struct {
    Watching    bool               `json:"watching"`
    Mirrored    bool               `json:"mirrored"`
    Window      *ComputerWindow    `json:"window,omitempty"`
    Permissions ComputerPermissions `json:"permissions"`
    Status      string             `json:"status"`
}
```

`ComputerFrame` 只在 Go 进程内使用，不直接 JSON 序列化：

```go
type ComputerFrame struct {
    Seq       uint64
    Width     int
    Height    int
    AtMS      int64
    MediaType string // "video/h264" 或 "image/jpeg"
    Keyframe  bool   // H.264 时表示 IDR 访问单元
    Data      []byte // AVCC 访问单元或 JPEG
}
```

### 9.3 方法

| 方法 | 参数 | 返回 | 执行位置 |
| --- | --- | --- | --- |
| `computer.windows` | 无 | `ComputerWindowsResult` | 后台 goroutine |
| `computer.watch` | `window_id`（必填）、`profile`（可选） | `ComputerStateResult`（Watching=true） | 后台 goroutine |
| `computer.unwatch` | 无 | `{}` | 连接 goroutine |
| `computer.click` | `x`、`y`（0..1）、`button`（`left`/`right`，默认 `left`）、`clicks`（1..2，默认 1） | `{}` | 串行输入 goroutine |
| `computer.scroll` | `x`、`y`（0..1，滚动位置）、`dx`、`dy`（归一化增量，−1..1） | `{}` | 串行输入 goroutine |
| `computer.type` | `text`（≤512 B）、`enter`（可选） | `{}` | 串行输入 goroutine |
| `computer.keys` | `keys`（1..8 个组合字符串） | `{}` | 串行输入 goroutine |

推送：

- `computer.state`：`ComputerStateResult`。当窗口、权限、状态或 watching 变化时推送；新连接 resync 时补一次。每 tick 只在签名变化时发，签名包含 watching、window id/name/bounds、三个权限位和 status。
- `computer.frame`：二进制帧。只发给 watching 的连接；同连接内按 seq 单调，且发送端不丢帧（H.264 的 P 帧依赖完整参考链）。

`computer.watch` 每次调用都会和期望状态对账：换窗口就切共享捕获并重建编码会话；只换 profile 就按新档位重建 VT 会话并强制 IDR；桌面刚刚停止镜像就重新开始。每个连接进入 watching（首次 watch 或重连后的 watch）都强制一个 IDR。连接已经 watching 时再次 watch 不是空操作，也不需要先 unwatch。服务器只在最后一个 watching 连接离开时调用一次 `ComputerUnwatch`。

`computer.keys` 的字符串直接交给 `computer.ParseKeyCombo`，例如 `enter`、`esc`、`tab`、`up`、`down`、`left`、`right`、`space`、`backspace`、`cmd+c`、`cmd+v`、`cmd+z`、`cmd+a`、`cmd+w`、`ctrl+c`、`shift+tab`。解析失败或数量越界返回 `bad_request`。

坐标语义与桌面 MCP 工具一致：`x`、`y` 是捕获窗口的归一化坐标（左上 0,0，右下 1,1）。滚动带位置，因为手机拖动的位置就是用户想滚动的地方；桌面端为此新增 `Manager.ScrollAt`（见 10.2），MCP 的 `Scroll` 仍使用上次点击位置。滚动增量沿用 `Manager.Scroll` 的归一化约定；客户端手势到符号的映射在实现时用真机/模拟器验证，fixture 断言手机发出的数值。

### 9.4 二进制帧格式

JSON 帧的首字节是 `{`（0x7B）。二进制帧：

```
偏移  长度  内容
0     1    0x00（二进制标记；永远不可能是 JSON 文档首字节）
1     4    头部长度 N，大端 uint32
5     N    UTF-8 JSON 事件信封：{"event":"computer.frame","data":{...}}
5+N   ...  原始负载字节（H.264 AVCC 访问单元或 JPEG）
```

`data` 字段：

```json
{"seq":12,"width":1000,"height":625,"at_ms":1762500000000,"media_type":"video/h264","keyframe":true}
```

`media_type` 只有两个值：`video/h264` 和 `image/jpeg`。`keyframe` 只在 H.264 时有意义：IDR 访问单元为 `true`，其余为 `false`；JPEG 恒为 `false`（可省略）。编码器可以在会话中途从 H.264 降级到 JPEG，客户端逐帧按 `media_type` 分派，不需要重协商。

H.264 负载布局：

- **关键帧**：`uint16 大端 SPS 长度 | SPS | uint16 大端 PPS 长度 | PPS | AVCC 访问单元`。SPS/PPS 随每个 IDR 内联携带，新加入或解码失败后的客户端不依赖之前的参数集状态。
- **非关键帧**：AVCC 访问单元（每个 NAL 前是 4 字节大端长度，`lengthSize=4`）。
- **JPEG 兜底**：完整的 JPEG 字节。

单帧负载上限沿用 `MaxComputerFrameBytes`（700 KiB）；负载超过上限时服务端不发送并计数，编码器必须靠码率上限保证不越界，若仍出现超限帧就重建会话、降低码率并强制 IDR。

Go 端在 `conn` 上新增 `pushBinary(name string, header any, payload []byte)`：先 `json.Marshal` 事件信封，再拼 5 字节前缀和负载，最后走既有的 `send`（同一把 `sendMu`，nonce 顺序与队列顺序保持一致）。负载超过 `MaxComputerFrameBytes` 或整帧超过 `MaxFrameSize - aeadTagSize` 时不发送并计数。

iOS 端在 `handleInbound` 里先看首字节：0x00 走二进制解析，否则走现有 JSON 解码。二进制帧只可能是 `computer.frame`；`media_type == "video/h264"` 时把 header 和负载交给 `ComputerVideoDecoder`（见 11.3），`image/jpeg` 时交给 `UIImage(data:)`，都不经过 base64。

### 9.5 错误码

- 未知窗口：`bad_request`（`window_id` 不存在于最近一次列表）。
- 没有镜像窗口时输入：新增 `no_window`。`remote` 包新增 `ErrNoWindow` 哨兵，App 在 `manager.Click/Scroll/Type/Keys` 返回 `computer.ErrNoWindow` 时映射为它。
- 电脑能力不可用（非 macOS 构建或无后端）：`unsupported`。
- 权限缺失：`permission`（新增，映射 `computer.ErrPermission`），消息说明缺屏幕录制或辅助功能。
- 请求过大/参数越界：`bad_request`。

## 10. 桌面端设计

### 10.1 新接口

```go
// remote.ComputerBackend 由实现了电脑能力的 Backend 额外提供。
// 未实现时，所有 computer.* 方法返回 unsupported。
type ComputerBackend interface {
    ComputerWindows() (ComputerWindowsResult, error)
    ComputerWatch(windowID uint32, profile string) (ComputerStateResult, error)
    ComputerUnwatch()
    ComputerState() ComputerStateResult          // UI 线程、廉价、只读
    ComputerFrame() (ComputerFrame, bool)        // UI 线程、非阻塞取出下一帧待发帧
    ComputerClick(x, y float64, button string, clicks int) error
    ComputerScroll(x, y, dx, dy float64) error
    ComputerType(text string, enter bool) error
    ComputerKeys(keys []string) error
}
```

`remote.Backend` 本身不增加方法，避免所有测试假实现被迫补空方法；服务端用类型断言取 `ComputerBackend`。`remote/server.go` 的 Backend 注释补充：电脑的 list/watch/unwatch/输入可以阻塞，由服务端放在后台或连接 goroutine；`ComputerState`/`ComputerFrame` 必须廉价并在 UI 线程调用，`ComputerFrame` 每次调用前移一帧，服务器在背压时停止调用。

### 10.2 App 实现（`internal/app/mobile_computer.go`）

- `ComputerWindows()`：调用 `manager.List(a.computerContext())`，映射成协议窗口；返回权限和 `manager.Status()`；`mirrored` 取 `manager.Window()`。窗口列表过滤掉桌面面板不显示的噪音窗口（复用 `computerVisibleWindows`）。
- `ComputerWatch(windowID, profile)`（每次 watch 都调用，幂等对账）：
  1. 校验 profile，默认 `auto`。
  2. 若 manager 当前没有镜像或镜像的是别的窗口，后台调用 `manager.Mirror(ctx, windowID)`（按需触发屏幕录制授权提示）；同一窗口则跳过捕获重启。
  3. 更新编码器：窗口变了就重建编码会话并重置 seq/CRC 基线；profile 变了就按新档位重建 VT 会话并强制 IDR（即使画面静止，手机也能看到新画质）；重连后的 watch 同样强制 IDR。
  4. `a.submit` 一次：设 `computer.mobileMirror=true`、`wantID=windowID`、`mirroring=true`、清错误/旧帧；**不**打开检查器、不切标签。面板若正开着电脑页，会自然显示同一窗口。
  5. 启动编码器（若未运行；VT 不可用时自动走 JPEG 兜底）。
- `ComputerUnwatch()`：`mobileMirror=false`；停止编码器并销毁 VT 会话；在 UI 线程判断「电脑面板是否正显示镜像」——若没有显示，`manager.ClearMirror()` 释放捕获；若面板正开着电脑页，保留给桌面看。服务器保证只有最后一个 watching 连接离开时才调用。
- **与检查器生命周期的关系**：新增 `a.computerPanelShowingMirror()`（检查器打开、当前是电脑页、`p.mirroring`）。`inspectorView`/`selectInspectorTab`/`resetComputer` 离开电脑页或关闭检查器时调用新的 `a.hideComputerPanel()`：
  - 有手机观看（`p.mobileMirror`）时只清面板的绘制状态（`mirroring=false`、bitmap/view 清空），**不**动 manager；
  - 没有手机观看时才走原来的 `stopComputerMirror()`。
  电脑面板的显式「停止镜像」按钮仍然立即释放共享捕获（人的明确意图）；手机随后看到 `mirrored=false`，可重新选择。这样，手机观看期间切换标签或关闭检查器不会杀掉手机的画面，手机停止时也不会留下无人拥有的捕获。
- `ComputerState()`：读 `manager.Window()` 和权限，填 `Mirrored`/`Window`/`Permissions`；`Status` 由桌面用中文组合（「正在镜像 Owner · Name」「缺少屏幕录制权限」「缺少辅助功能权限」「没有镜像窗口」，无法归类时回退到 `Manager.Status()` 的原文；VT 不可用而走 JPEG 时追加「画面降级：JPEG」），与个人 Shell 的 `Status` 约定一致；`Watching` 留给服务端填。
- `ComputerFrame()`：从编码器的待发队列非阻塞取出下一帧（出队）；没有新帧返回 false。
- 输入方法：直接调用 manager；`computer.ErrNoWindow`/`ErrPermission` 映射为 `remote.ErrNoWindow`/`remote.ErrPermission`。这些方法由服务端放在后台 goroutine 执行，不阻塞 UI。
- 新增 `Manager.ScrollAt(ctx, x, y, dx, dy)`：与 `Scroll` 相同，但滚动位置由调用者给出，并在成功后记住该点（后续 `Scroll` 仍使用它）。`internal/computer/computer.go` 里的 `Scroll` 改为调用 `ScrollAt` 的共享实现，桌面 MCP 行为不变。手机用 `ScrollAt`，所以拖到哪里就滚哪里。
- `stopComputer()`（应用退出）同时停止手机编码器并销毁 VT 会话。

### 10.3 手机编码器（VTCompressionSession）

新增 `mobileComputer` 结构，放在 `App` 上：

```go
type mobileComputer struct {
    mu        sync.Mutex
    watching  int
    profile   string
    stop      chan struct{}
    pending   chan encodedComputerFrame // 容量 4；server 每 tick 取一帧
    lastInput atomic.Int64              // UnixNano，操作后短时提高帧率
    bitrate   int                       // 当前目标码率，450kbps–2Mbps
}

type encodedComputerFrame struct {
    seq       uint64
    width     int
    height    int
    atMS      int64
    mediaType string // "video/h264" 或 "image/jpeg"
    keyframe  bool
    data      []byte
}
```

行为：

1. 第一个 watch 到来时启动一个 goroutine、创建 `VTCompressionSession`，并清空上一会话的 seq/CRC 基线；首帧强制 IDR。最后一个 unwatch 时销毁会话、关闭 goroutine，并丢弃尚未被 server 取走的待发帧（新 watch 从 IDR 重新开始）。
2. 采集输入是 `Manager.LatestFrame()` 的 420v NV12 平面（BT.709、video range）；用 `crc32.ChecksumIEEE`（Y 平面 + 抽样 UV）比较上一帧，相同则跳过，不编码。
3. **会话配置**：`kVTCompressionPropertyKey_RealTime=true`、`AllowFrameReordering=false`（无 B 帧）、`MaxKeyFrameIntervalDuration=2`（2 秒 GOP）、`ProfileLevel=kVTProfileLevel_H264_Main_AutoLevel`、`EnableHardwareAcceleratedVideoEncoder=true`（硬件优先，软件 VT 仍可接受）、`AverageBitRate=`当前目标码率（VBR）；`ColorPrimaries`/`TransferFunction`/`YCbCrMatrix` 显式设为 BT.709、video range。输入前用 `VTPixelTransferSession` 把 NV12 缩放到档位宽度（不放大，总像素 ≤ 1.6 MP），再拷入池化的 `CVPixelBuffer` 交给编码器。
4. **帧率**：goroutine 以 100 ms tick 检查，距上次编码达到当前间隔才继续（`auto` 静止 250 ms、操作后 1.2 s 内 120 ms；`sharp` 200/100 ms；`saver` 500/250 ms）。
5. **背压与不丢帧**：编码前检查 `len(pending)`——server 只在所有 watching 连接队列有余量时才取帧，待发队列积压就说明链路跟不上。此时跳过本 tick，不拉新帧、不编码；跳过输入 tick 是安全的，绝不丢弃已编码帧（尤其 P 帧）。若积压持续超过 2 秒，重建 VT 会话并强制 IDR（客户端从新 IDR 恢复），这是唯一的丢弃路径。
6. **关键帧策略**：首个 watch、每次重连后的 watch、profile 变化、编码器重建后，都在该帧的 `kVTFramePropertyKey_ForceKeyFrame` 上强制 IDR；其余帧按 2 秒 GOP 自然出关键帧。
7. **输出**：从 `CMSampleBuffer` 取 NAL（4 字节长度前缀）。关键帧把 SPS/PPS 按 9.4 的格式前置，非关键帧只发 AVCC 访问单元；构造不可变 `encodedComputerFrame` 后放进 `pending`（`select` 阻塞或 `stop` 退出），server 只读、不加锁。
8. **码率自适应**：每 2 秒调整一次目标码率——发生背压时 ×0.75，完全空闲（无输入、无画面变化）时 ×1.15，夹在 450 kbps–2 Mbps；通过 `kVTCompressionPropertyKey_AverageBitRate` 应用到运行中的会话。档位给出初始码率与上限。
9. **档位映射**：

   | 档位 | 宽度 | 初始 / 上限码率 | 静止 / 操作后帧率 |
   | --- | --- | --- | --- |
   | `auto` | 1000 px | 600 kbps / 1.5 Mbps | 4 / 8 fps |
   | `sharp` | 1280 px | 1.2 Mbps / 2 Mbps | 5 / 8 fps |
   | `saver` | 720 px | 450 kbps / 800 kbps | 2 / 4 fps |

10. **JPEG 兜底**：`VTCompressionSession` 创建失败或编码器报错且重建无效时，同一 goroutine 切到既有的 JPEG 路径（缩放 → `image/jpeg` → 质量/尺寸重试，质量基准 60/75/45），`mediaType="image/jpeg"`、`keyframe=false`；状态行注明降级。
11. 输入方法在成功/失败后都更新 `lastInput`，并尽量 kick 一次编码（非阻塞），让操作结果尽快出现在手机上；kick 同样受背压闸门约束。
12. 编码循环不持有 `Manager` 的锁；`LatestFrame` 返回的平面在该帧后续被替换后仍然有效（`storeFrame` 每次复制）。

### 10.4 服务端（`internal/remote/server.go`）

- `conn` 新增：`computerWatched bool`、`computerSeq uint64`、`lastComputerSig string`。
- `Server` 新增：`computerWatchers int`（`s.mu` 保护），只表示有多少连接在 watching。**每次合法的 `computer.watch` 都调用 `backend.ComputerWatch`**（后端/编码器按 10.2 对账），即使计数已经大于 0；unwatch/连接关闭时 1→0 才调用一次 `backend.ComputerUnwatch`。
- `Publish()` 对每个 ready 连接调用 `publishComputer`：
  - `state := backend.ComputerState()`；填 `Watching`；与 `lastComputerSig` 比较，变化或 resync 时 `pushEvent("computer.state", state)`。
  - 若 watching：先做全局背压闸门——所有 watching 连接都满足 `len(c.queue) < 8` 时，才调用一次 `frame, ok := backend.ComputerFrame()`，并把同一帧 `pushBinary("computer.frame", header, frame.Data)` 给每个 watching 连接（header 带 media_type/keyframe），再更新各连接的 `computerSeq`。任一连接积压就不取帧；App 的待发队列随之积压，编码器暂停采集/编码。绝不发生「只发给部分连接」或「跳过某帧」：H.264 的 P 帧依赖完整参考链。
- `handleRequest`：
  - `computer.windows`：后台 goroutine 调用 `backend.ComputerWindows()`，响应或错误。
  - `computer.watch`：校验 `window_id`、profile；后台 goroutine 调用 `ComputerWatch`，成功后注册连接 watching、更新 Server 计数；响应 `ComputerStateResult{Watching:true,...}`。
  - `computer.unwatch`：注销本连接；若这是最后一个 watcher，调用 `backend.ComputerUnwatch()`；响应 `{}`。重复 unwatch 幂等。
  - 输入方法：每连接一个串行输入队列（带缓冲 channel + 一个消费 goroutine），按请求到达顺序执行点击/滚动/输入，各自完成后再响应；读循环和 Publish 不被阻塞。队列满（例如 32 个待处理输入）时返回 `busy`，防止恶意客户端无限堆积。
  - `computer.keys`：长度 1..8，逐个 `computer.ParseKeyCombo` 校验后再调用 `backend.ComputerKeys`。
- 连接关闭：若该连接 watching，执行与 unwatch 相同的注销和 1→0 释放。
- 所有方法在 `s.backend` 不实现 `ComputerBackend` 时返回 `unsupported`。

## 11. iOS 端设计

### 11.1 标签与页面

- `RootTab` 增加 `.computer`，`RootTabView` 增加 `ComputerTab()`，标签文案「电脑」，SF Symbol `display`，标识 `tab.computer`。
- `ComputerView` 从上到下：
  1. 标题栏：`computer.title`「电脑」；右侧「画质」菜单 `computer.quality`（自动/清晰/省流）；刷新按钮 `computer.refresh`。
  2. 窗口选择行 `computer.picker`：显示当前窗口 `Owner · Name`，点开 sheet 列出 `computer.window.<id>`，每行显示名称、尺寸、不可见标记；空列表显示「没有可镜像的窗口」。sheet 内 `computer.windows.refresh`。
  3. 状态行 `computer.status`：显示桌面组合好的状态句子（中文）；镜像中用绿点。权限缺失时下方出现 `computer.permission` 警告，文案明确「在 Mac 上授予屏幕录制权限 / 辅助功能权限」，不可在手机上操作。走 JPEG 兜底时状态句子带「画面降级：JPEG」。fixture 会在状态句子后附加「已点击 …」「按键 …」，smoke test 用它们证明输入真的到达了 Mac。
  4. 镜像画布 `computer.mirror`：深色背景，按比例适配；H.264 用 `AVSampleBufferDisplayLayer` 直接显示 YUV，JPEG 兜底用 `UIImage`；无障碍 value 为 `frame <w>x<h> seq <n> <h264|jpeg>`，便于 smoke test 断言帧真的到了、走的是哪条路。没有画面时显示「选择一个窗口开始」。
  5. 离线/停止时保留最后一帧并降到 55% 透明度，顶部沿用全局离线横幅。
  6. 键盘条 `computer.key.<token>`：esc、tab、enter、↑、↓、←、→、⌘A、⌘C、⌘V、⌘Z、⌘W、⌃C、⇧Tab、space；横向滚动，与其他输入控件一样在未连接时禁用。
  7. 文字输入行 `computer.input.field` + `computer.input.send`：输入文字后发送（不带回车）；回车由键盘条单独发送。客户端限制 512 B，超出提示。
- 页面生命周期：`onAppear` 拉窗口列表；`onDisappear`、切后台（`scenePhase != .active`）调用 unwatch；重新可见且连接就绪时刷新列表，若之前选择的窗口仍在镜像则重新 watch。未配对/断线时显示「尚未连接 Mac」和现有连接入口（复用 `ConnectionView` 的 sheet），不显示假画面。
- 首次打开且本机没有记住选择时，如果 Mac 已经在镜像某个窗口，只把它显示在窗口行/状态里，并提示「点按开始观看」；**不自动拉流**，避免一进页面就产生流量。用户点按镜像或选择窗口后才 watch。
- 断线：保留最后一帧和窗口选择；重连后若页面可见则重新 watch 并刷新列表。连接状态变化沿用 `AppModel.connection`。

### 11.2 手势

用一个可测试的 `ComputerGestureModel`（Swift 值类型/`@Observable` 小对象）决定动作，视图只负责把位置和位移喂进去：

- `DragGesture(minimumDistance: 0)` 捕获按下位置。
- 按下后 0.55 s 未移动且未抬起 → 右键单击（`right click`），本次手势不再产生左键。
- 位移超过 8 pt → 进入滚动/平移模式：
  - `scale == 1`：单指拖动滚动；每 40 ms 最多发一次 `computer.scroll`，位置取拖动起点，增量按图片显示尺寸归一化。
  - `scale > 1`：单指拖动平移画面；双指拖动滚动（位置取双指中心）。
- 抬起时若从未移动且未触发长按：先记录候选单击。220 ms 内同一位置（±24 pt）出现第二次单击 → 取消候选，发 `clicks=2`；否则候选到期发 `clicks=1`。
- 捏合手势（`MagnifyGesture`）：1×–4×，围绕手势中心缩放；缩放到 1× 时偏移归零。缩放只影响本地显示，不改变传输宽度——传输宽度由画质档位决定，避免每次缩放都重建 VT 会话。
- 点击位置按「本地缩放/平移 → aspect-fit 显示矩形」的逆变换换算成图像坐标，再归一化到 0..1。缩放/平移后仍然转发点击和滚动（放大就是为了点得更准），滚动增量除以当前缩放倍数；逆变换后落在图像外（letterbox 或平移露出的空白）的点按忽略。

### 11.3 协议与状态

`JijmProtocol.swift` 增加：

- `ComputerWindowPayload`、`ComputerPermissionsPayload`、`ComputerStatePayload`、`ComputerWindowsResultPayload`、`ComputerFrameHeaderPayload`（含 `media_type`、`keyframe`）。
- 全部字段用 `decodeIfPresent` + 默认值，和现有 payload 风格一致；`id` 用 `UInt32`，`seq` 用 `UInt64`，`at_ms` 用 `Int64`，`keyframe` 缺省 `false`。

`JijmClient.swift`：

- `ClientEvent` 增加 `.computerState(ComputerStatePayload)`、`.computerFrame(ComputerFrameEvent)`；后者包含 header 和 `Data`。
- `handleInbound` 首字节 0x00 → `handleBinaryInbound`：校验长度、解 JSON 头、截取负载；事件名必须是 `computer.frame`，否则记录并忽略。
- 按 `media_type` 分派：`video/h264` 交给 `ComputerVideoDecoder`，`image/jpeg` 交给 `UIImage`。
- 新增请求方法：`computerWindows()`、`computerWatch(windowID:profile:)`、`computerUnwatch()`、`computerClick(x:y:button:clicks:)`、`computerScroll(x:y:dx:dy:)`、`computerType(text:enter:)`、`computerKeys(_:)`。
- 请求超时沿用现有 `request` 机制；watch 的镜像启动可能需要几秒（权限提示），给 watch 单独的 15 s 超时，其余 10 s。

新增 `Net/ComputerVideoDecoder.swift`：

- `VTDecompressionSession` + `AVSampleBufferDisplayLayer`，显示层由 `ComputerView` 的 `UIViewRepresentable` 承载。解码输出 `CMSampleBuffer` 直接 `enqueue` 到显示层，**不转 UIImage/RGBA**，YUV 直接给 GPU。
- 关键帧：按 9.4 解析 `uint16 SPS 长度 | SPS | uint16 PPS 长度 | PPS`，用 SPS/PPS 构造 `CMVideoFormatDescription`（H.264、AVCC、4 字节长度前缀），再解后面的 AVCC 访问单元；参数集变化时重建 format description。
- 非关键帧：直接作为 AVCC 访问单元解码；没有可用 format description 或处于「等 IDR」状态时丢弃。
- 解码失败（`kVTVideoDecoderMalfunctionErr`、坏数据）：`VTDecompressionSessionWaitForAsynchronousFrames`、flush 会话、标记「等下一个 IDR」，期间丢弃非关键帧；收到关键帧后重建 format description 并恢复。
- 所有压缩帧按到达顺序串行喂入（QUIC 可靠有序），**不按 seq 丢弃**，否则会破坏参考链；JPEG 兜底仍可只保留最新一张。
- 显示层在视图销毁、切后台或 unwatch 时 flush 并清空，避免复用旧的解码状态。

`AppModel.swift`：

- 状态：`computerWindows: [ComputerWindowPayload]`、`computerState: ComputerStatePayload?`、`computerFrame: UIImage?`（仅 JPEG 兜底）、`computerFrameMediaType: String`、`computerVideo: ComputerVideoDecoder`、`computerFrameSeq: UInt64`、`computerSelectedWindowID: UInt32?`、`computerProfile: String`（UserDefaults 持久化，默认 `auto`）。
- `JijmClientProtocol` 增加 `currentNetworkIsExpensive() async -> Bool`，由 `JijmClient` 用已有的 `NWPathMonitor` 快照回答；watch 时若 profile 是 `auto` 且路径计费，发送 `saver`，并在状态行标注。用户手动选择过画质后不再自动切换。
- `applyComputerFrame`：`media_type == "video/h264"` 时把 header + `Data` 交给 `computerVideo.decode`（后台串行队列，不阻塞主线程），主 actor 只更新 seq 和无障碍 value；`image/jpeg` 时沿用 `Task.detached` 解码 `UIImage`，回到主 actor 时用 generation/seq 丢弃过期解码。H.264 帧不丢弃。
- `applyComputerState`：以桌面推送为准更新 `computerSelectedWindowID`（桌面/MCP 换窗口时手机跟着换）；`mirrored=false` 时保留最后一帧并显示「已停止」，不自动恢复旧选择。
- 动作：`refreshComputerWindows()`、`watchComputer(windowID:)`（带 profile）、`unwatchComputer()`、`sendComputerClick/Scroll/Type/Keys`；失败时用现有 `setNotice` 提示，不打断画面。
- 连接断开时清空 `computerState`（像 chatSettings/gitStates 一样），但保留最后一张画面供离线查看；同时重置解码器（flush、清 format description）。重连后的 watch 会强制 IDR，从关键帧重新开始。

### 11.4 横屏

`project.yml` 的 `UISupportedInterfaceOrientations` 增加 `UIInterfaceOrientationLandscapeLeft`、`UIInterfaceOrientationLandscapeRight`。现有页面不写死尺寸，横屏下由原生栈自适应；`ComputerView` 的镜像画布自然变宽。冒烟测试仍以竖屏运行并额外截图一张横屏电脑页（`xcrun simctl io ...` 无法直接旋转，使用 `sim-use` 的旋转能力或 `simctl ui` 若可用；若工具不支持则记入手工验收）。

## 12. 数据预算与优化

| 项目 | 原始 | v1 |
| --- | --- | --- |
| 单帧 | 1280×800 NV12 ≈ 1.5 MB | H.264 关键帧约 20–80 KB、P 帧约 5–40 KB；JPEG 兜底 1000×625 q60 ≈ 60–150 KB |
| 帧率 | 10 fps | 静止 4 fps（无变化时 0 帧编码），操作后 1.2 s 内 8 fps |
| 编码开销 | 无 | 硬件 H.264 编解码 CPU 很低（个位数 %）；JPEG 兜底 4–8 fps 时单核约 5–15% |
| 传输编码 | base64 + JSON（+33%） | 二进制头 + H.264 AVCC / JPEG |
| 静止带宽 | — | 约 150 kbps（无变化时接近 0） |
| 运动上限 | — | 约 2 Mbps（sharp 档） |
| 省流档 | — | 720 px / 450 kbps / 2–4 fps |
| JPEG 兜底 | — | VT 不可用时：1000 px q60 ≈ 0.25–1.2 MB/s |

优化按收益排序：

1. **只在观看时运行**：最后一个 watching 连接离开即停编码器和捕获（若镜像由手机发起）。
2. **变化检测**：CRC32 相同的帧不编码、不发送；静止的桌面几乎不耗流量。
3. **二进制帧**：省掉 base64 的 33% 和 iOS 侧一次 base64+JSON 解码。
4. **NV12 直接编码**：SCK 的 420v 平面直接进 `VTCompressionSession`，不做 RGBA 转换；缩放走 `VTPixelTransferSession`（硬件）。
5. **自适应帧率**：操作后短时加速，静止后回落。
6. **背压不丢帧**：server 在水位以下才取帧；App 待发队列积压即暂停采集/编码，已编码帧按序发送；持续积压才重建会话并强制 IDR。
7. **单帧保留**：解码端只保留当前显示帧和参考帧，不缓存历史画面；JPEG 兜底只保留最新 `UIImage`。

## 13. 权限、安全与隐私

- 画面和输入都只通过已配对的 QUIC + AEAD 连接传输；PSK 不上线，与现有模型一致。
- 不新增配对确认。已配对设备已能发聊天、执行 agent 和打开个人 Shell；窗口控制不扩大权限边界。
- 画面字节不写入日志、不写磁盘、不进聊天快照；fixture 也不落盘。
- 屏幕录制权限缺失：`computer.watch` 会触发一次系统授权提示（`Manager.Mirror` 既有行为）；手机显示 `permission` 错误和「在 Mac 上授权」说明。
- 辅助功能/事件投递权限缺失：画面可能仍能看，但点击/输入返回 `permission`；手机状态行说明缺哪一项。
- macOS 的屏幕录制指示器、锁屏和系统隐私行为保持系统默认，不做规避。

## 14. 可靠性与重连

- 手机网络断开：QUIC 连接关闭，AppModel 进入 `reconnecting`；最后一帧保留并变暗；重连后若电脑页可见且已选窗口，重新 `computer.watch`——**重连即重新 watch，服务端强制 IDR**，解码器从关键帧重新开始，不依赖断线前的参考帧。
- Mac 端窗口关闭或捕获失败：`Manager` 保留最后画面；`computer.state` 的状态字符串说明问题；手机显示该状态，用户可刷新窗口列表重选。
- 桌面用户按「停止镜像」：立即释放共享捕获，手机不再收到新帧，`computer.state` 变为 `mirrored=false`；手机显示「镜像已停止」，用户可重新选择。
- 手机观看期间桌面切换检查器标签或关闭检查器：只停止桌面绘制，不停止捕获（10.2 的租约）；手机继续收到画面。重新打开电脑页时恢复到当前共享镜像。
- 手机观看期间桌面/MCP 切换窗口：手机跟着看到新窗口（`computer.state` + 新帧），不弹选择、不尝试恢复旧窗口。
- 多个手机：服务器按连接分别计数；最后一个离开才释放。后 watch 的手机更新 profile（最后一次 watch 生效），文档化为已知行为。
- QUIC 可靠有序：一条连接内帧不会乱序或丢失。发送端不得丢弃已编码帧（H.264 的 P 帧依赖完整参考链）；背压时暂停采集/编码，而不是丢帧。
- 服务器发送队列积压：所有 watching 连接都有余量才取新帧；积压时 App 待发队列填满、编码器暂停采集/编码，不关闭连接；状态事件仍然发送。持续积压超过 2 秒则重建 VT 会话并强制 IDR。
- iOS 解码失败：flush 解码器、丢弃非关键帧、等下一个 IDR；若长时间等不到（例如编码器卡死），客户端重新 watch，服务端会再次强制 IDR。
- 手机切后台：`scenePhase` 触发 unwatch，销毁 VT 会话；回到前台重新 watch 并强制 IDR。避免在口袋里持续拉流。

## 15. 测试与验收

### 15.1 Go 单元测试

`internal/remote/computer_test.go`（新）：

- `computer.windows` 正常返回、后端未实现时 `unsupported`。
- `computer.watch` 参数校验、profile 接受/拒绝、响应 Watching=true；第二个连接 watch 同一窗口时对账成功；换窗口时请求切到新窗口。
- 重复 watch 的对账：换窗口重启捕获并重置编码基线；只换 profile 重建编码会话并强制 IDR，但不重启捕获；桌面停止镜像后 watch 能重新开始。
- 租约：手机 watch 期间离开电脑页/关闭检查器，manager 仍在镜像；手机 unwatch 且面板不在电脑页时释放；面板正开着电脑页时保留给桌面。
- `computer.unwatch` 幂等；最后一个 watcher 离开调用一次 `ComputerUnwatch`；连接关闭同样释放。
- `computer.frame` 二进制帧布局：首字节 0x00、大端头长度、JSON 头可解码；`media_type`/`keyframe` 正确；关键帧负载解析出 `uint16 SPS 长度 | SPS | uint16 PPS 长度 | PPS` 和 AVCC 访问单元，非关键帧只有 AVCC；JPEG 分支负载逐字节等于输入；超过上限不发送。
- 背压：watcher 连接队列达到水位时，`Publish` 不再调用 `ComputerFrame`；恢复后从下一帧继续。测试断言没有跳帧、没有对部分连接单独发送。
- `computer.state` 只在签名变化或 resync 时推送。
- 输入方法：坐标/按钮/次数/文字长度/按键列表校验；顺序串行；`no_window`、`permission` 映射。
- 未实现 `ComputerBackend` 的后端返回 `unsupported`。

`internal/app/mobile_computer_test.go`（新）：

- 假 `computer.Backend` 产生 NV12（420v）帧；通过编码器 seam（假 VT）断言：首个 watch 的第一帧是 IDR、带 SPS/PPS；重连后的 watch、profile 变化、编码器重建后都强制 IDR；2 秒 GOP 生效。
- AVCC 解析：把 4 字节长度前缀的 NAL 正确拆出；关键帧负载按 9.4 组装 SPS/PPS；非关键帧只有 AVCC。
- 背压不丢帧：待发队列填满时不拉 `LatestFrame`、不编码；恢复后 seq 连续，测试断言没有任何 P 帧被跳过。
- 相同 NV12 像素不重复编码；不同像素产生新 seq。
- 超过 700 KB 时降低码率并强制 IDR；JPEG 兜底时降质量/缩放仍能出帧或安全丢弃。
- VT 会话创建失败（seam 注入错误）时自动切到 JPEG，帧的 `mediaType` 为 `image/jpeg`，状态字符串带降级说明。
- `Manager.ScrollAt` 按给定位置和归一化增量调用后端，并记住位置；`Scroll` 行为保持不变。
- unwatch 停止 goroutine 并销毁 VT 会话；再次 watch 重新开始并从 IDR 起送。
- 面板状态同步：手机 watch 后 `a.computer.mirroring` 为 true；手机 unwatch 且镜像由手机发起时释放；桌面已在镜像时不释放。
- 手机编码器不在 UI 线程编码（通过测试 seam 断言 goAsync/post 的使用）。

### 15.2 iOS 单元测试

`JijmMobileTests/ComputerTests.swift`（新）：

- 解码 `computer.windows` / `computer.state` / `computer.frame` 头 JSON；缺字段回退默认值；`media_type` 缺省按 `image/jpeg`、`keyframe` 缺省 false。
- 二进制帧解析：合法、头长度越界、非 computer.frame、负载截断；关键帧的 SPS/PPS 长度前缀。
- `ComputerVideoDecoder` 用一段小 H.264 样本（`JijmMobileTests/Fixtures/computer-h264-sample.bin`，由 fixture 实时编码生成）：关键帧建立 format description 后 P 帧按序解码；关键帧之前的 P 帧被丢弃；解码失败后 flush 并丢弃非关键帧，遇到下一个 IDR 恢复；新 SPS/PPS 重建 format description。
- `AppModel` 应用 state/frame：H.264 帧全部按序交给解码器、不按 seq 丢弃；JPEG 兜底仍按 seq 丢弃过期解码；断线保留最后一帧并重置解码器、重连清状态。
- `ComputerGestureModel`：单击、双击、长按右键、拖动滚动、缩放后平移、缩放后点击坐标逆变换、画布外点按忽略、坐标映射（aspect-fit letterbox）。
- `JijmClientTests` 增加上述事件的真实 JSON 样本（含 `video/h264` 与 `image/jpeg` 两种头）。

### 15.3 fixture 与 smoke test

`cmd/jijm-remote-fixture`：

- 实现 `remote.ComputerBackend`：两个固定窗口；一张生成的 900×600 420v NV12 画面（纯色背景、标题条、几块内容），点击后在点击位置画标记并递增 seq。
- 用与 App 相同的编码器实时编码 H.264（首个 watch / 重连强制 IDR，之后按 GOP 出 P 帧）；`Status` 文案包含「已点击 x.xxx, y.yyy」「按键 enter」「输入 N 字」，供手机状态行显示。
- `ComputerFrame()` 只在 dirty 时重新编码，模拟真实编码器的缓存行为。
- 提供 `JIJM_FIXTURE_JPEG=1` 强制走 JPEG 兜底，供 smoke 验证降级路径。

`ios/Scripts/sim-use-smoke.sh` 增加：

1. 点 `tab.computer`，断言 `computer.title`「电脑」。
2. 打开 `computer.picker`，断言 `computer.window.1`，选择它，断言 `computer.status` 含「镜像」。
3. 等待 `computer.mirror` 的无障碍 value 匹配 `frame \d+x\d+ seq [1-9] h264`（证明 H.264 二进制帧真的到达、解码并显示）。
4. 点镜像中心，断言 `computer.status` 含「已点击」。
5. 点 `computer.key.enter`，断言状态含「按键 enter」。
6. 截图 `computer.png`。
7. 切回其他标签再回来，断言重新 watch 后 seq 前进且仍为 `h264`；断开 fixture 断言离线横幅和最后一帧仍在。
8. 用 `JIJM_FIXTURE_JPEG=1` 重跑精简路径，断言无障碍 value 以 `jpeg` 结尾、状态行含「画面降级：JPEG」。
9. 若旋转工具可用，横屏截图 `computer-landscape.png`；否则记入手工验收。

### 15.4 手工验收（真实 iPhone + 真实 Mac）

- 屏幕录制/辅助功能授权前后的状态文案。
- 真实窗口上的单击、双击、右键、滚动方向、文字输入、⌘C/⌘V。
- H.264 路径：首次 watch 的首帧是关键帧；文字清晰度、颜色（BT.709 video range，不发灰/过饱和）、拖动时的延迟与卡顿。
- 在 Mac 上同时打开电脑面板，确认两边显示同一窗口且手机停止不会关掉桌面正在看的镜像。
- 手机切后台/锁屏后 Mac 侧 VT 会话与编码停止（CPU 回落）；回前台重新 watch 后画面从 IDR 恢复。
- 断网/重连、Wi-Fi 与蜂窝切换后画面能自行恢复，不需要手动刷新页面。
- 蜂窝/Tailscale 下自动档的流量与延迟；省流档可用性；背压时画面会变慢但不出现花屏或长时间卡死。

## 16. 需要改动的文件（预估）

| 文件 | 改动 |
| --- | --- |
| `internal/remote/proto.go` | 电脑协议类型、常量、`ErrNoWindow`/`ErrPermission` |
| `internal/remote/server.go` | `ComputerBackend`、方法分支、conn 状态、watcher 计数、`publishComputer`、`pushBinary` |
| `internal/remote/computer_test.go` | 新增服务端测试 |
| `internal/computer/computer.go` | 新增 `Manager.ScrollAt`；`Scroll` 复用其实现 |
| `internal/computer/computer_test.go` | `ScrollAt` 位置与增量测试 |
| `internal/computer/native/video.go` | 新增 purego VideoToolbox 封装：`VTCompressionSession`、`VTPixelTransferSession`、`CMSampleBuffer` NAL/AVCC 解析 |
| `internal/computer/native/video_test.go` | NAL/AVCC/SPS/PPS 解析与关键帧负载组装测试 |
| `internal/app/mobile.go` | 编译期确认 `*App` 实现 `remote.ComputerBackend`（无需逻辑） |
| `internal/app/mobile_computer.go` | 新增 App 实现与编码器（H.264 主路、JPEG 兜底、背压/码率自适应） |
| `internal/app/mobile_computer_test.go` | 新增编码器/接线/背压/关键帧测试 |
| `internal/app/computer_panel.go` | 新增 `mobileMirror` 租约、`hideComputerPanel`、面板显示判断 |
| `internal/app/inspector.go` | 离开电脑页/检查器打开时改用 `hideComputerPanel`，尊重手机租约 |
| `internal/app/git_panel.go` | 关闭检查器改走 `hideComputerPanel` |
| `cmd/jijm-remote-fixture/main.go` | 假电脑后端（实时 H.264，`JIJM_FIXTURE_JPEG=1` 走 JPEG 兜底） |
| `ios/JijmMobile/Net/JijmProtocol.swift` | 协议 payload（含 media_type/keyframe） |
| `ios/JijmMobile/Net/JijmClient.swift` | 事件、二进制帧、请求方法 |
| `ios/JijmMobile/Net/ComputerVideoDecoder.swift` | 新增 VTDecompressionSession + AVSampleBufferDisplayLayer |
| `ios/JijmMobile/Model/AppModel.swift` | 状态、动作、生命周期 |
| `ios/JijmMobile/Views/ComputerView.swift` | 新增页面、显示层承载、手势、键盘条 |
| `ios/JijmMobile/App/RootTabView.swift` | 第四个标签 |
| `ios/JijmMobile/Theme/Theme.swift` | 如需要，补充镜像画布颜色 |
| `ios/project.yml` | 横屏方向 |
| `ios/JijmMobileTests/ComputerTests.swift` | 新增 iOS 测试（含 H.264 解码） |
| `ios/JijmMobileTests/Fixtures/computer-h264-sample.bin` | 小段 H.264 样本（关键帧 + P 帧） |
| `ios/JijmMobileTests/JijmClientTests.swift` | 新事件样本 |
| `ios/Scripts/sim-use-smoke.sh` | 电脑页断言与截图 |
| `ios/README.md` | 结构、标识、smoke 说明 |
| `docs/architecture.md` | §11.2 协议与边界更新 |
| 本文件 | 设计记录 |

## 17. 风险与缓解

| 风险 | 缓解 |
| --- | --- |
| 手势冲突（单击/双击/长按/滚动/缩放） | `ComputerGestureModel` 独立可测；单击延迟 220 ms；smoke 覆盖点击和按键；真机手工验收 |
| JPEG 兜底文字发虚 | 兜底才用；默认 1000 px q60，清晰档 1280 px q75 |
| 带宽在蜂窝下过高 | 自动/清晰/省流三档；计费网络自动落到省流；静止不编码；码率自适应夹在 450 kbps–2 Mbps；README 说明 |
| 编码占 CPU | 硬件 H.264 编解码 CPU 很低；仅观看时运行；变化检测；不在 UI 线程；JPEG 兜底时 4–8 fps 约单核 5–15% |
| 硬件编码器不可用（旧 Mac / VT 会话创建失败） | 自动降级 JPEG：逐帧 `media_type` 标注，协议不分叉；状态行提示「画面降级：JPEG」；测试注入创建失败 |
| 关键帧依赖（晚加入或丢了 P 帧就无法解码） | 首个 watch、重连、profile 变化、编码器重建都强制 IDR；SPS/PPS 随 IDR 内联；发送端不丢已编码帧；解码端等 IDR 恢复 |
| 解码器状态（跨 watch 的脏状态、坏数据） | 每次 watch 新建/重置解码器；解码失败 flush 并等下一个 IDR；关键帧重建 format description；切后台/unwatch 清空显示层 |
| 颜色偏移（BT.709 video range 发灰/过饱和） | NV12 本来就标 BT.709；编码会话显式设置 `ColorPrimaries`/`TransferFunction`/`YCbCrMatrix`（写入 SPS VUI），解码输出保留附件；显示层按 video range 渲染；真机比对灰色和彩色内容 |
| 后台/断线导致空转或参考链错位 | 切后台、断开立即 unwatch 并销毁 VT 会话；重连重新 watch、强制 IDR，不依赖旧参考帧 |
| 共享 Manager 的竞态 | 复用现有 `Manager` 的锁与 `ops` 串行化；手机只通过其公开方法操作；测试覆盖 watch/unwatch 与桌面面板的组合 |
| 手机与桌面/MCP 抢同一个镜像 | 共享租约：手机观看或面板显示期间保持捕获；离开标签/关闭检查器不杀手机画面；显式停止/手机离开才释放；测试覆盖 |
| 缩放后点错位置 | 点击/滚动都走同一套逆变换；单元测试覆盖 letterbox + 缩放 + 平移；画布外忽略 |
| 发送队列积压 | 所有 watching 连接队列都有余量才取新帧；App 待发队列积压时暂停采集/编码；已编码帧（尤其 P 帧）绝不丢；持续积压超 2 秒重建会话 + IDR |
| 二进制帧兼容性 | 只在 watch 后发送；JSON 首字节与 0x00 无歧义；不改协议版本 |
| 横屏影响现有页面 | 只放开方向，不重写布局；smoke 竖屏回归；真机横屏检查 |
| 权限提示无人处理 | watch 失败返回明确 `permission` 文案；手机指示到 Mac 上授权 |

## 18. 留给构建者的决定

- 编码器 goroutine 的具体 tick/kick 实现、待发队列结构与字段布局。
- `computer_panel.go` 共享状态辅助函数的命名与最小改动方式。
- VT 会话属性的精确设置、码率采样的窗口、重建阈值与 IDR 触发细节。
- AVCC/NAL 解析与 SPS/PPS 提取的封装方式（purego 侧的 CFRange/CFArray 处理）。
- JPEG 兜底的精确重试参数（在不突破 700 KB 与 1 MiB 的前提下）。
- `ComputerGestureModel` 的内部结构与测试 seam。
- SF Symbol、字号、间距等视觉细节，沿用现有主题与 artboard 语言。
- fixture 生成画面的具体图案（只要可辨识、点击后可见变化）。
- 冒烟测试中等待帧/状态的轮询次数与超时。

## 19. 验证记录

- 待实现后填写：Go 测试、iOS 单元测试、fixture + `sim-use` 冒烟测试、真机手工验收的命令与结果。
