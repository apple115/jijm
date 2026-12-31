# Windows 双环境 jijm-host 验收与测试标准

本文件是 [Windows 版 jijm-host 设计方案](ryugi/specs/2026-12-30-windows-jijm-host-design.md) 的可执行验收标准：每条都有编号、方法、通过阈值和证据等级。实现、评审与发布都以本表为准，不另设口头标准。

## 1. 判定规则

1. **P0 门禁**：标 `P0` 的条目全部 `PASS` 才可宣称该阶段完成；任一 `FAIL` 阻断。
2. **反目标一票否决**（§4）：任何一条触发即 `FAIL`，无论其它项得分多高。
3. **证据等级**：
   - `A` 本机自动：macOS 开发机上可重复执行的交叉编译、静态检查、单测。
   - `B` Windows 自动：Windows CI（`windows-latest`）或 Windows 实机上的命令行自动检查。
   - `C` 实机测量：Windows 11 4K 高 DPI 实机 + iPhone/iPad 的人工操作与测量。
4. **不得以编译代替运行**：没有实机证据的 `B`/`C` 项只能记 `BLOCKED（需 Windows 实机）`，不得记 `PASS`，也不得在发布说明中宣称已达质量底线。
5. **评分口径**：每项状态只允许 `PASS` / `FAIL` / `BLOCKED`；阶段准出 = 该阶段全部 `P0` 为 `PASS` 且反目标无触发且无未处理 `FAIL`。
6. **默认倾斜**：文档未写明的边界按设计文档「反目标」与「用户体验优先」裁决；与设计冲突时以设计文档为准。

## 2. 自动门禁（本机 / CI 可复跑）

一键入口（本机）：`sh scripts/verify-windows-host.sh`（G0–G6 本机门禁 + §3 静态反目标审计，逐项 `PASS/FAIL`）；加 `--full` 追加 G8.1 全量 `go test ./...` 与 G8.2 `go vet ./...`。因多人共享同一 checkout，本机复跑应在干净 worktree（或干净提交）上执行。

### G0 构建与静态门禁（A，P0）

| ID | 验收项 | 方法 | 通过标准 |
|---|---|---|---|
| G0.1 | Windows host 交叉编译 | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/jijm-host` | 退出码 0，产出 PE 可执行文件 |
| G0.2 | Linux 内嵌执行器编译 | `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build ./cmd/jijm-wsl-exec`（`scripts/build-wsl-exec.sh`） | 退出码 0；gzip 解压后以 ELF 魔数 `\x7fELF` 开头；体积约 2–5 MiB；无 CGO |
| G0.3 | 一体化打包 | `sh scripts/build-windows-host.sh amd64 <out>` | 产出 `jijm-host.exe`；`internal/wslbridge/assets/wsl-exec-linux-amd64.gz` 在脚本退出后恢复为 0 字节占位；嵌入体即同次构建的 Linux 执行器（无版本漂移） |
| G0.4 | Windows 全包 vet | `GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go vet ./...` | 0 条诊断 |
| G0.5 | 本机 gofmt | `gofmt -l` 覆盖全部 Windows 相关 Go 文件 | 输出为空 |
| G0.6 | Rust sidecar Windows 目标检查 | `cargo check --manifest-path tools/jijm-wincast/Cargo.toml --target x86_64-pc-windows-msvc` | 0 error；release 产物体积目标 < 5 MiB（`B` 级验证） |
| G0.7 | Rust 纯逻辑单测（宿主可跑） | `cargo test --manifest-path tools/jijm-wincast/Cargo.toml` | 9/9 通过（`annexb`、`keymap`、`proto`、`png_util`） |
| G0.8 | 架构检查 | `make archcheck` | 通过 |

### G1 主机类型、路径与白名单（A，P0）

| ID | 验收项 | 方法/测试 | 通过标准 |
|---|---|---|---|
| G1.1 | `HostKind` 按平台取值 | `internal/core/paths_test.go` | `windows` → `"windows"`；macOS/Linux 原值不变 |
| G1.2 | 配对与 UI 白名单 | `internal/model/remotewire_windows_test.go`、`internal/hostcore/pairedhosts.go`、`internal/app/settings_hosts.go` | `"windows"` 出现在 `pairingHostKinds`、设置页与展示名 `Windows` |
| G1.3 | 数据/安装/日志目录 | `internal/core/paths.go`、`cmd/jijm-host` 日志路径 | 配置与 `docs/` 在 `%APPDATA%\jijm\`；日志在 `%LOCALAPPDATA%\jijm\logs\`；安装目录 `%LOCALAPPDATA%\jijm\bin\`；Windows 路径不含 `~/Library/Logs` |
| G1.4 | 双环境路径语义 | `internal/model/envpath_test.go`、`internal/core/project_env_test.go` | `wsl:<distro>` 按 POSIX 绝对路径、`windows` 按盘符/UNC 路径校验；`ChatWorkspaceCwd` 两个平台都接受；不混拼分隔符 |

### G2 `Project.Env` 与发现协议（A，P0）

| ID | 验收项 | 方法/测试 | 通过标准 |
|---|---|---|---|
| G2.1 | CRDT 可选 LWW 字段 | `internal/doc/project_env_test.go` | `doc.Project`/`core.Project` 往返保留 `env`；无该字段的旧快照解码为 `""`；`Machine` 保持 `""`、`HostID` 不变 |
| G2.2 | `host.environments` RPC | `internal/remote/hostenv_test.go` | 返回 `[{id,label,kind,default,home,hc_ready}]`；`default=true` 恰有一个（无 WSL 时是 `windows`）；非 Windows 主机可不实现 |
| G2.3 | `dir.list(env)` 派发 | `internal/remote/hostenv_test.go`、`internal/wslbridge/manager_test.go` | `env=wsl:*` 走执行器、`env=windows` 走原生、缺省走 Host 默认环境；缺省 `path` 分别落到 `$HOME` / `%USERPROFILE%`；`windows` 根目录列出盘符；旧客户端不带 `env` 仍正常 |
| G2.4 | 项目选择器环境切换 | `internal/app/path_picker_test.go` 及既有项目 UI 测试 | 收到 >1 环境时显示切换，默认选中 `default=true`；创建项目写入 `Project.Env` |
| G2.5 | 旧客户端向前兼容 | 全量 `go test ./...` | 未升级客户端读取/写入不含 `env` 的项目不报错、不丢字段 |

### G3 内嵌 WSL 执行器与复用通道（A 纯逻辑 + B 实机）

| ID | 验收项 | 方法/测试 | 通过标准 |
|---|---|---|---|
| G3.1 | 嵌入体释放与校验 | `internal/wslbridge/bridge_test.go`（`TestDecodeEmbeddedGZ`）、`embed_windows.go` | gzip 解压得到非空 ELF；12 位 SHA-256 与内容一致；`JIJM_WSL_AGENT_BIN` 可覆盖；空占位给出可操作报错 |
| G3.2 | 释放幂等与清理 | 代码审查 + `B` 实机 | 目标 `~/.cache/jijm/wsl-exec-<hash>` 存在且可执行则复用；缺失时经 stdin 流写临时文件 → `chmod 0700` → `mv` 原子落位；清理旧 hash；重复连接不重复释放 |
| G3.3 | 单管道多路复用 | `internal/wslbridge/bridge_test.go`、`-race` | `[4B len][4B stream][1B type][payload]`；stream 0 控制 RPC；大 blob、半关闭、未读 stderr、EOF 后全部流收敛；`go test -race ./internal/wslbridge` 通过且无 goroutine 泄漏 |
| G3.4 | 调用方式与生命周期 | `internal/wslbridge/embed_windows.go`、`dial_windows.go`、`manager.go`、`wsl_exec_windows_test.go` | `wsl.exe -d <distro> --exec` 直接执行（绕过登录 shell）；`CREATE_NO_WINDOW`；Job Object 随宿主进程回收；`jijm-host` 退出后执行器感知 EOF 并回收引擎退出；WSL 重启后自动重连重建 |
| G3.5 | 控制 RPC 覆盖 | `internal/wslbridge/*_test.go`、`client.go`、`cmd/jijm-wsl-exec/main.go` | Files list/read/save/search、`dir.list`、`LoadChatFile`、`claude.LocalModels`、环境/工具探测、blob 暂存（写入 WSL 内 `~/.cache/jijm/blobs/<sha256>`，不走 `/mnt/c`） |
| G3.6 | 原生 `inotify` 与 hc 隧道 | `internal/gitwatch/git_watcher_linux.go`（WSL 侧复用）、`cmd/jijm-wsl-exec/main.go`、`env_routing.go` | `WatchPaths` 走 inotify 实时推送；`hc connect` 经同一管道隧道，默认环境绑主 `r.client`、其它发行版独立客户端 |
| G3.7 | 引擎启动与反连 MCP | `cmd/jijm-wsl-exec/main.go`、`env_routing_test.go` | 登录 shell PATH、`cwd`、`argv`、按次注入 `engine-env`；Linux `Setpgid` + `SIGINT/SIGKILL` 回收进程树；Board/SSHLogs MCP 经同一管道反向转发，不依赖端口/防火墙 |
| G3.8 | 全局 LLM 与 `engine-env.json` | `cmd/jijm-host/env_routing_test.go` | 无项目上下文的调用（标题、定时解析、全局 BotHome）走 `default_env`；`EngineEnvForEngine` 按引擎隔离、不写全局 `os.Environ()`、日志不输出敏感值 |
| G3.9 | 未装 `hc` 的降级 | 代码审查 + `B` 实机 | 文件、inotify、引擎仍可用；终端/Run 面板给出针对该发行版的 `hc` 安装指引 |
| G3.10 | WSL 实机行为 | `B`：Windows + WSL2 实机执行 `G3.2–G3.7` | 首次连接自动部署；ext4 目录读写与 inotify 响应毫秒级；进程退出无残留；`wsl --shutdown` 后自动恢复 |

### G4 原生 Windows 项目（A 静态 + B 实机，P0）

| ID | 验收项 | 方法/证据 | 通过标准 |
|---|---|---|---|
| G4.1 | 子进程降权 | `internal/wslbridge/deelevate_windows.go`、`env_routing.go` | 原生 `git.exe`、原生引擎、`open_app` 均经 `CreateProcessWithTokenW` 复制 `explorer.exe` 的 medium-integrity 令牌；`CREATE_NO_WINDOW`；不以管理员令牌直接启动 |
| G4.2 | 原生 Files / stat | `internal/host/files_stat_windows.go`、`internal/host/files.go` | `GetFileInformationByHandle` 填充 `dev/ino/mtimeNS/size/nlink`；UID 比较在 Windows 用可写检查替代 `os.Geteuid()` |
| G4.3 | 原生 Git 与 GitWatch | `internal/workflow/proc_windows.go`、`internal/gitwatch/git_watcher_windows.go` | `git.exe -c core.quotepath=false`；`ReadDirectoryChangesW`（或受控轮询）有实际实现，非空桩 |
| G4.4 | 终端边界 | 代码审查 | 不要求原生 `hc`；未检测到时原生项目终端面板给出切换到 WSL 或 Windows Terminal 的提示 |
| G4.5 | 排他文件锁 | `internal/fileutil/flock_windows.go`、`flock_test.go` | `LockFileEx` 非阻塞独占（`LOCKFILE_EXCLUSIVE_LOCK|LOCKFILE_FAIL_IMMEDIATELY`）；冲突立即返回；进程退出自动释放 |
| G4.6 | 子进程树强杀 | `internal/workflow/proc_windows.go` | Job Object + `JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE`；取消/超时回收全部孙进程；`CREATE_NO_WINDOW` |
| G4.7 | 本机控制通道 | `internal/remote/localserver_windows.go`、`localpeer_windows.go` | AF_UNIX 优先，权限按当前用户 SID/ACL（同用户普通+管理员进程互通）；不可用则回退 `127.0.0.1:<ephemeral>` + `host.local.json` 随机 bearer token |

### G5 投屏引擎与协议（A 纯逻辑 + C 实机）

| ID | 验收项 | 方法/证据 | 通过标准 |
|---|---|---|---|
| G5.1 | DPI 感知与物理像素 | `tools/jijm-wincast/jijm-wincast.manifest`、`win_impl.rs` | manifest 声明 `PerMonitorV2` 且入口调用 `SetProcessDpiAwarenessContext(PER_MONITOR_AWARE_V2)`；4K@150% 采集尺寸 = 物理像素（`C` 实机核对） |
| G5.2 | GPU 零拷贝管线 | `tools/jijm-wincast/src/d3d_pipeline.rs` | `ID3D11VideoProcessor` 完成 Viewport 裁切/高质量缩放与 BGRA→NV12；`IMFDXGIDeviceManager` 直喂硬件 MFT；默认路径无 `StagingTexture` 回读 CPU |
| G5.3 | 硬件编码器选择与告警 | `d3d_pipeline.rs`、`win_impl.rs`、`doctor_windows.go` | `MFTEnumEx(... MFT_ENUM_FLAG_HARDWARE|MFT_ENUM_FLAG_SORTANDFILTER)`；HEVC 优先、H.264 回落；无硬件 MFT 时才用软件 H.264 MFT（限 1080p/30）且日志与 `doctor` 明确告警，绝不静默 |
| G5.4 | 低延迟编码参数 | `d3d_pipeline.rs` | `CODECAPI_AVLowLatencyMode=true`、无 B 帧、CBR + 短 VBV、超长 GOP 无周期 IDR、仅首帧/分辨率变化/关键帧请求触发 IDR；支持动态码率与 `ShouldSkipFrame/ShouldEncode` 门控 |
| G5.5 | Annex-B → AVCC 与参数集 | `tools/jijm-wincast/src/annexb.rs`、`internal/screencast/wincast_proto.go`、`internal/iosnative/ioscast/swift/Sources/Ioscast/Ioscast.swift`、`internal/app/screencast_client_test.go` | H.264 关键帧带 SPS/PPS、HEVC 带 VPS/SPS/PPS 的 4 字节大端长度前缀 AVCC；Rust 与 Go 往返测试通过；iOS 端 `ParamSets` 解析两种格式；客户端按 `capability.Codecs` 优先 `hevc` |
| G5.6 | 采集源与回落 | `internal/remote/screencast.go`、`internal/remote/screencast_vdd_fallback_test.go`、`internal/screencast/capture_windows.go`、`vdd.rs` | DXGI Desktop Duplication 事件驱动；`ACCESS_LOST` 500ms 内自动重建；无 VDD 时 `VirtualDisplay=false` 并把 `params.Virtual` 平滑降级为主物理屏、回传真实 `SourceAspect`；VDD 存在时自动识别并经 `ChangeDisplaySettingsExW` 调整/恢复；WGC `CreateForWindow` 路径存在；`show_window` 置前 |
| G5.7 | 窗口/应用枚举 | `tools/jijm-wincast/src/windows_apps.rs`、`capture_windows.go` | 可见、非最小化、非 `DWMWA_CLOAKED`、≥160×90 的顶级窗口（ID=HWND）与 JPEG 缩略图；应用图标 PNG；`open_app` 降权启动 |
| G5.8 | 远控输入与光标 | `tools/jijm-wincast/src/input_cursor.rs`、`keymap.rs`、`internal/screencast/input_windows.go` | 归一化坐标→虚拟桌面绝对坐标（`MOUSEEVENTF_VIRTUALDESK`，处理负原点多屏与 DPI）；`move/down/drag/up/click/click2/double/right/scroll`；`Cmd+A/C/V/Z` 与 `command` 位映射为 `VK_CONTROL`；`text` 走 `KEYEVENTF_UNICODE`（代理对）；30Hz `GetCursorInfo`，仅在变化时推 PNG+热点 |
| G5.9 | 进程隔离与双信道 | `internal/screencast/capture_windows.go`、`wincast_proto.go`、`wincast_proto_test.go`、`tools/jijm-wincast/src/proto.rs` | 按需拉起、空闲 60s 退出、Job Object 绑定无孤儿；NDJSON 控制命令齐全；唯一命名管道 `\\.\pipe\jijm-wincast-<pid>-<nonce>` 仅当前用户 DACL；33 字节定长头布局 Go/Rust 一致；无 base64 膨胀 |
| G5.10 | Go 适配面 | `internal/screencast/*_windows.go`、`cmd/jijm-host/screencast.go` | 实现 `Available/CanControl/Capture/Windows/Applications/NewController/NewDisplayController/WatchCursor/KeepDisplayAwake/NewVirtualDisplay/HasVirtualDisplay` |
| G5.11 | **量化基线（C，需实机）** | Windows 11 + 4K@150% + NVENC/QSV/AMF + 局域网 60fps | 采集+编码端到端 ≤ 20ms；wincast CPU ≤ 8%；持续 60fps 无明显掉帧；无周期性 IDR 卡顿；手机 2x 放大 DBX/浏览器 12px 文本边缘清晰无模糊重影 |
| G5.12 | 故障隔离（C/B） | 实机：锁屏/解锁、UAC、分辨率切换、驱动重置 | `DXGI_ERROR_DEVICE_REMOVED/ACCESS_LOST` 不导致 `jijm-host.exe` 崩溃或残留僵尸 `jijm-wincast.exe`；重连后恢复画面 |

### G6 常驻、托盘、提权、更新与发布（A 纯逻辑 + B 实机）

| ID | 验收项 | 方法/证据 | 通过标准 |
|---|---|---|---|
| G6.1 | 登录自启任务 | `cmd/jijm-host/service_windows.go`、`service_xml.go`、`service_xml_test.go` | `schtasks /Create /XML` 注册当前用户任务：`LogonTrigger`、`RunLevel=HighestAvailable`、允许电池、无运行时限、失败重启；`install/uninstall/start/stop/status` 可用；非 `relay-only` 添加 UDP 47800 私有/域入站规则；**不是** Session 0 Windows Service |
| G6.2 | 一键安装脚本 | `deploy/install-host.ps1` | 下载并校验 `jijm-host-windows-amd64.zip`；落盘 `%LOCALAPPDATA%\jijm\bin\{jijm-host.exe,jijm-wincast.exe}`；要求管理员 PowerShell；v1 不要求商业代码签名 |
| G6.3 | 系统托盘 | `cmd/jijm-host/tray_windows.go`、`tray_other.go` | 默认启用、`--no-tray` 可关；纯 Win32 `Shell_NotifyIconW`（无 WebView）；菜单含在线/设备/投屏/默认环境状态、配对新设备（二维码或复制链接）、切换默认环境、打开日志目录、重启、退出 |
| G6.4 | 自更新 | `cmd/jijm-host/update.go`、`update_windows_install.go`、`update_windows_test.go` | manifest 支持 `windows-amd64` zip 资产（含内嵌执行器的 host 与 wincast）；SHA-256 校验；运行中旧 exe 改名 `.old` 再原子替换；经 `runas`/任务计划提权重启；重启后首次连 WSL 自动同步新执行器；旧 Linux 键兼容 |
| G6.5 | `doctor` 诊断 | `cmd/jijm-host/doctor_windows.go`、`doctor_test.go` | 输出提权/UIPI 状态、WSL 发行版与默认发行版、桥内探测（home、hc、claude、codex、pi、agy、git、inotify）、`jijm-wincast.exe` 与硬件编码器（hevc/h264、encoder、vdd）、UDP 47800 防火墙状态 |
| G6.6 | CI 与发布 | `.github/workflows/ci.yml`、`release.yml`、`scripts/release.sh`、`scripts/build-windows-host.sh` | `windows-latest` job 先编 Linux 执行器再编 Windows host 与 `cargo build --release`；运行 Windows Go 包测试与 `cargo test`；release `targets=windows` 产出 `jijm-host-windows-amd64.zip` 并更新 manifest（不刷新 macOS `host-latest`） |

### G8 回归与兼容（A，P0）

| ID | 验收项 | 方法 | 通过标准 |
|---|---|---|---|
| G8.1 | 既有套件 | `make test`（或至少受影响包 + CI 全量） | 全绿 |
| G8.2 | 静态检查 | `make vet`、`make archcheck`、`make fmt-check`（在干净提交上） | 通过 |
| G8.3 | macOS 功能不退化 | 现有 screencast/rdp/UI 测试 | 全绿；共享代码改动未破坏原平台路径 |

## 3. 反目标审计（任一触发即 FAIL，一票否决）

| 编号 | 反目标 | 审计方法 | 通过标准 |
|---|---|---|---|
| N1 | 投屏发糊或性能劣化 | 静态：`d3d_pipeline.rs` 无 `StagingTexture` 回读、含 `MFT_ENUM_FLAG_HARDWARE`、`wing` manifest/PerMonitorV2；实机：`C` 量图与指标 | 默认管线物理像素 1:1 + GPU VP + 硬件 MFT；无 CPU 整帧缩放；无静默软编 |
| N2 | 用 9P（`\\wsl.localhost` / `\\wsl$` / `/mnt/c`）做 WSL 扫描/监控/高频读写 | 静态：代码路径无 `wsl.localhost`/`\\wsl$`；实机：WSL 路径经执行器而非宿主机文件 API | 0 处命中，实机 inotify 经管道 |
| N3 | 暴露第二套工具/常驻服务 | 静态：无用户可见 wsl-exec 安装/服务入口；文档与命令只有 `jijm-host.exe` | 用户只需一个 `jijm-host.exe` |
| N4 | 注册为 Session 0 Windows Service | 静态：`service_windows.go` 仅用 `schtasks` + Task Scheduler XML（`LogonTrigger`） | 交互桌面会话运行；无 `sc create`/Service 注册 |
| N5 | 以管理员令牌跑原生引擎/`open_app` | 静态：`CreateProcessWithTokenW` + `explorer.exe` medium token；实机：`whoami /groups` 看 Integrity | 原生子进程均为 Medium 完整性 |
| N6 | 重载 `Project.Machine` | 静态/单测：`Project.Env` 字段独立，`Machine` 恒 `""`；`HostID` 保留 | `internal/doc/project_env_test.go` 证明 |
| N7 | 混用 Windows 与 WSL 路径 | 单测：`envpath_test.go`、`project_env_test.go` | 按 env 选分隔符与校验器，跨平台路径被正确接受或拒绝 |
| N8 | sidecar 故障拖垮主进程或留僵尸 | 实机（G5.12）+ 静态 Job Object 绑定、进程隔离 | 主进程存活、无残留子进程 |

## 4. 实机验收步骤（C，Windows 11 管理员账号）

环境要求：Windows 11，管理员账号；WSL2 至少一个发行版（默认发行版为 Ubuntu）；4K 显示器 @150%/200% 缩放；独显或核显支持 NVENC/QSV/AMF；iPhone/iPad 安装现有 jijm 客户端；同一局域网或 relay。

1. **安装**：管理员 PowerShell 运行 `deploy/install-host.ps1`；确认 `%LOCALAPPDATA%\jijm\bin` 下两个 exe；`jijm-host doctor` 输出全部预期行。
2. **常驻**：登出再登录，托盘出现且在线；`schtasks /Query /TN <task>` 显示运行中；关闭 `--tray` 验证 headless。
3. **配对与双环境**：手机/Mac 配对成功；新建项目时环境选择器出现 `WSL · <发行版>`（默认）与 `Windows`；分别创建 WSL 项目与 Windows 项目并核对 `dir.list` 路径。
4. **WSL 链路**：WSL 项目里列目录、读写/搜索文件、打开聊天让引擎修改文件、确认 inotify 下改动毫秒级出现在 Git 面板；检查 WSL 内 `~/.cache/jijm/wsl-exec-<hash>` 与旧 hash 清理；`wsl --shutdown` 后自动重连。
5. **原生链路**：Windows 项目列目录、`git status`/diff、启动引擎，`whoami /groups` 验证 Medium 完整性；`open_app` 启动浏览器/DBX 为普通权限。
6. **投屏清晰度与延迟**：手机/iPad 发起投屏；确认协商到 HEVC（或 H.264 High）且 `doctor` 报告的硬件编码器被使用；以 60fps 持续 60s，记录 `jijm-wincast` 的端到端采集+编码延迟、CPU 占用、帧率；2x 放大查看 DBX 数据表与浏览器 12px 文本截图比对。
7. **Viewport 与输入**：双指/拖拽缩放触发 `set_viewport`，核对文字锐利无重影；测试 move/click/right/double/scroll、键盘输入、中文输入法 `text`、`Cmd→Ctrl` 快捷键、30Hz 光标形态同步。
8. **窗口与回落**：无 VDD 的机器上请求虚拟屏→自动回落主物理屏且不报错；`show_window` 置前最小化窗口；枚举窗口/应用并启动；装 VDD 的机器验证虚拟分辨率切换与断开恢复。
9. **故障注入**：投屏中锁屏/解锁、触发 UAC、切换分辨率、用 `Win+Ctrl+Shift+B` 重启显卡驱动；确认主进程存活、无僵尸 `jijm-wincast.exe`、画面自动恢复。
10. **更新**：用一个更高版本 manifest 触发 `jijm-host update`，确认 `.old` 替换、提权重启、WSL 执行器随版本更新。

记录模板：日期 / Windows 版本 / GPU / 显示器与缩放 / WSL 发行版 / 编码器名称 / 延迟 ms / CPU % / 平均帧率 / 截图附件路径 / 每项 PASS·FAIL。

## 5. 当前判定表

最近一次本机复跑：2026-12-31，干净 worktree（基于 `4407798a`），`sh scripts/verify-windows-host.sh` 20/20 PASS；`go vet ./...` PASS；`go test ./...` 全部包通过（唯一失败 `internal/board/TestRenderPNGAndMCPStdio` 是宿主环境注入的 `JIJM_CHAT_ID=d74f0149` 等变量泄漏进测试所致，剥掉这些变量后通过；脚本 `--full` 已同样剥离）。

| 范围 | 等级 | 状态 | 证据 |
|---|---|---|---|
| G0 构建与静态门禁 | A | PASS（8/8） | `scripts/verify-windows-host.sh`：G0.1–G0.8 |
| G1–G2 主机类型/路径/Env | A | PASS | G1.1、G2.4 及 `internal/core`、`internal/doc`、`internal/model`、`internal/remote` 单测 |
| G3 执行器/通道（纯逻辑） | A | PASS（含 `-race`） | `internal/wslbridge` 测试 + `go test -race ./internal/wslbridge` |
| G3 实机行为 | B | BLOCKED（需 Windows 实机） | — |
| G4 原生 Windows | A/B | 静态 PASS（G4.5、G4.6、N5）；实机 BLOCKED | 单测 + 静态审计；实机待 Windows |
| G5 协议/编码（纯逻辑） | A | PASS | Rust 9/9（`cargo test`）+ `TestWincastBinaryFrameRoundTrip` + iOS `ParamSets` 代码 |
| G5 量化基线/故障隔离 | C | BLOCKED（需 4K Windows 实机 + iPhone/iPad） | — |
| G6 常驻/托盘/更新（纯逻辑） | A | PASS（G0.8、G6.6、N4、N4b） | `cmd/jijm-host` 测试 + 静态审计 |
| G6 实机 | B | BLOCKED（需 Windows 实机） | — |
| G8 回归 | A | PASS（剥离宿主 `JIJM_*` 注入后） | `go vet ./...`、`go test -count=1 ./...`（除 `internal/board` 的环境污染外全部通过；污染剥离后该包通过） |

本次复跑修正的一处测试稳定性问题：`internal/wslbridge/bridge_test.go` 的 `TestMuxUnreadStderrAndHalfCloseAndLargeBlob` 在 `-race` 下 4.5 MiB blob 经 `net.Pipe` 用时约 4.2s，贴近原 5s 上下文超时而偶发超时（非 race 0.05s，无死锁）；将该测试上下文超时放宽到 20s 后连续 3 次 race 通过。
