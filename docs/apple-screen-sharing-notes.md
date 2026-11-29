# Apple 高性能屏幕共享（High Performance Screen Sharing）调研备忘

## 1. 状态与结论（2026-11-27）

- **当前决策**：暂不接入或切换。jijm 现有的自研投屏链路已满足当前需求，本文档仅作为技术可行性与后续演进方向的调研备忘保留。
- **核心结论**：
  - **能否使用 & 是否带声音**：可以用，原生支持低延迟、高帧率（最高 4K 60fps、4:4:4 色度采样）以及**音画同步的立体声系统音频**。
  - **是否属于私有 API / 能否上架 App Store**：
    - 直接调用 macOS 的 `ScreenSharing.framework` 确实属于私有框架（依赖私有 entitlements，仅限 macOS 且无法过审 App Store）。
    - 但作为**客户端通过网络协议直连 macOS 自带的 `screensharingd` 不需要任何私有 API**：网络层用公开的 `Network` / `SwiftNIO`，视频硬解用 `VideoToolbox`，音频解码与播放用 `AVFoundation` / `AudioToolbox`，可以正常通过 App Store 审核。

## 2. 协议机制与已有先例

### 2.1 网络与媒体协议概览

macOS 14 Sonoma 在 Apple Silicon 上引入的高性能屏幕共享运行在系统守护进程 `screensharingd` 之上，是一套基于 RFB（VNC）扩展的未公开混合协议：

- **控制通道（TCP 5900）**：RFB 扩展握手、认证（ARD / Apple Diffie-Hellman / Apple SRP 等）、键盘/鼠标/触控手势输入与剪贴板同步。
- **媒体通道（UDP 5900 / 5901 / 5902）**：AES-256 SRTP 加密的媒体流：
  - **视频**：HEVC（H.265）硬件编码，支持动态调整分辨率的虚拟显示器（最大 4K，60fps，支持 4:4:4 与 HDR）。
  - **音频**：立体声 AAC-ELD（音画同步）。

### 2.2 商业与开源参考实现

- **App Store 商业先例**：Screens 5（5.10+）、Rootshell 均已基于协议对接实现高性能模式并通过 App Store 审核。
- **开源实现**：
  - [`kitknox/rootshell-vnc`](https://github.com/kitknox/rootshell-vnc)（MIT 协议，纯 Swift 6，目标为 iOS 18+ / macOS 15+，与 [ios/project.yml](../ios/project.yml) 的 `iOS 18.0` 目标一致）：已实现 Apple High Performance 模式的 HEVC 视频、远程系统音频（AAC-ELD）、动态虚拟显示器、隐私黑屏及触控手势。
  - [`burakgon/OpenScreens`](https://github.com/burakgon/OpenScreens)：基于同类思路的开源 Apple 平台客户端。
  - [`renegadelink/iShareScreen`](https://github.com/renegadelink/iShareScreen)：跨平台 Python 实现（HEVC RExt 4:4:4 over UDP/SRTP）。

## 3. 前提条件与使用限制

1. **宿主机要求**：被控 Mac 必须是 **Apple Silicon（M 系列）+ macOS 14 Sonoma 及以上**，且用户需手动开启「系统设置 → 通用 → 共享 → 屏幕共享」。
2. **认证方式不同**：需要 macOS 本机账号密码（ARD / Apple DH / SRP），无法直接复用 jijm 现有的配对密钥免密直连（优点是锁屏/登录界面也能连入并解锁）。
3. **UDP 通路要求**：必须直通 UDP 5900–5902。局域网直连或 Tailscale P2P 直连可用；纯 TCP 隧道（如 SSH `-L 5900`）或经中继（relay）会退回到传统 VNC（无声音、帧率较低）。
4. **交互形态差异**：
   - **不支持单窗口投屏**：仅支持整机或按客户端屏幕比例动态生成的虚拟显示器，不支持类似 `WindowID` 的单窗口捕获模式。
   - **隐私黑屏**：以当前登录用户连入高性能模式时，macOS 会自动熄灭被控 Mac 的实体显示器（不适合“Mac 亮屏同屏协同”的场景）。
5. **协议维护风险**：虽然客户端无需私有 API，但底层仍依赖苹果未公开的网络协议细节；未来 macOS 大版本更新若调整握手或媒体协商字段，需要跟进适配（可参考或跟随 `rootshell-vnc` 维护）。

## 4. 与当前 jijm 方案的对比与后续备选方向

### 4.1 当前 jijm 自研投屏链路

- Mac 捕获：[`internal/screencast/capture.go`](../internal/screencast/capture.go)、[`internal/screencast/capture_darwin.go`](../internal/screencast/capture_darwin.go)（基于 `ScreenCaptureKit`）
- Mac 编码：[`internal/screencast/h264_darwin.go`](../internal/screencast/h264_darwin.go)（基于 `VideoToolbox` H.264，purego 无 cgo）
- 传输层：[`internal/remote/screencast.go`](../internal/remote/screencast.go)（经 QUIC 传输，已限制局域网/Tailscale 直连、禁用 relay）
- iOS 渲染：[`ios/JijmMobile/Views/ComputerVideoView.swift`](../ios/JijmMobile/Views/ComputerVideoView.swift)（`VideoToolbox` + `AVSampleBufferDisplayLayer`）

### 4.2 方案对比

| 维度 | 接入 Apple High Performance（如 `rootshell-vnc`） | 扩展现有 `ScreenCaptureKit` 管线 |
| :--- | :--- | :--- |
| **系统音频** | 原生自带，开箱即用（AAC-ELD 立体声） | 可自行补齐：`ScreenCaptureKit`（macOS 13+）公开支持系统音频采集（无需 BlackHole 虚拟声卡），编码后走现有 QUIC 即可 |
| **画质与帧率** | 极强（HEVC 4:4:4 / 60fps / 客户端自适配虚拟屏） | 需自行将 `h264_darwin.go` 扩展至 HEVC 与码控调优，无原生动态虚拟屏 |
| **Mac 端权限** | 无需给 jijm 授录屏/辅助功能权限（只需系统开启屏幕共享） | 需要授予 jijm 屏幕录制与辅助功能权限 |
| **连接与使用体验** | 需输入 Mac 系统账号密码；连入后会黑掉 Mac 实体屏幕 | 复用配对密钥免密直连；支持单窗口投屏；不黑本地实体屏 |
| **协议稳定性** | 依赖苹果未公开网络协议，随系统迭代存在适配风险 | 100% 公开 API 与自有传输协议，完全可控 |

### 4.3 后续备选演进路线

- **路线 A（接入 `rootshell-vnc`）**：将 Apple High Performance 作为可选的「全屏高性能远程桌面」模式入口，适合需要 60fps 丝滑体验、无黑边自适应虚拟屏、自带声音、锁屏登录或不想给 jijm 授录屏/辅助功能权限的场景。
- **路线 B（扩展现有 `ScreenCaptureKit` 管线）**：如果核心诉求只是补上系统声音，同时保留免密配对、单窗口投屏与 Mac 亮屏协同，则直接在现有 `ScreenCaptureKit` 捕获中开启音频采集（macOS 13+ 的 `capturesAudio = true` / 音频输出回调，无需第三方虚拟声卡），并按需将编码端从 H.264 升级到 HEVC。
