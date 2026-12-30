# 无窗口 host（M5-lite）

`jijm-host` 独立运行核心运行时与服务层（`internal/hostcore`、`internal/host`、`internal/localstore`、
`internal/chatengine`、`internal/core`），不依赖 `internal/app` 或 `mygo`，既不创建窗口也不调用
`mygo.App.Run()`。它读取同一份设置、同一份本地文档，复用同样的 `hc` 客户端和手机监听器；手机发来的
`chat.send` 走与桌面端相同的对话引擎与 bot 运行时。

## 用法

```sh
jijm-host                 # 默认命令：无窗口运行，直到 SIGINT/SIGTERM
jijm-host run             # 同上，显式写法
jijm-host pair --name iPhone
jijm-host relay --url https://…workers.dev --enable --only
jijm-host status
```

| 参数 | 说明 |
|---|---|
| `--settings PATH` | `settings.json`，默认 `$JIJM_SETTINGS`，再退到平台配置目录 |
| `--mobile PATH` | `mobile.json`，默认 `$JIJM_MOBILE`，再退到 `settings.json` 旁边 |
| `--name NAME` | `pair` 配对的设备名，默认 `iPhone` |
| `--qr` / `--no-qr` | `pair` 是否在 stderr 打印终端二维码，默认打开 |
| `--relay-only` | `pair` 配对前先开启仅中转模式（relay 必须已完整配置） |
| `--url` / `--enable` / `--disable` / `--only` | `relay` 命令的配置开关；`--only=false` 关闭仅中转模式 |

`run` 启动后在 stderr 打印一行状态（监听的 UDP 地址/端口、已配对设备数），收到
SIGINT/SIGTERM 后调用 `Stop()` 并以 0 退出。配置里移动端是启用的、但端口被占用
而监听失败时，`run` 打印失败原因、调用 `Stop()` 并以 1 退出；移动端本来就没启用
不算错误，`run` 照常运行。

无窗口运行时没有窗口来显示桌面通知，所有 `notify` 都写成 stderr 上的
`jijm-host: ...` 行（错误是 `jijm-host: error: ...`），不会堆在一个没人读取的
队列里。

`pair` 不启动监听器、relay 或发布循环：它读取 `mobile.json`、按需生成证书、
把新设备写回文件并直接拼出 URI，因此端口被桌面版或别的进程占用时也能配对。
stdout 只有一行 `jijm://pair?...`，stderr 默认打印一个可直接用手机相机扫描的
终端二维码（`--no-qr` 关闭，`--qr` 显式打开）。二维码用 ANSI 黑白底色绘制并带
静默区，在浅色和深色终端里都能扫。设备 PSK 只存在于这条 URI（以及由它生成的
二维码）里，不会出现在日志或 `status` 输出中。

`pair` 会打开配置目录里的本地文档（与 `run` 是同一个文档服务、同一把进程锁；
桌面 GUI 只读取自己的投影缓存，不占这把锁），因为配对链接要带上 workspace
和 host 身份。文档服务一直保持到进程退出；
如果另一个 jijm 进程正在使用这个配置目录，`pair` 会拒绝并提示先退出它，且不会
改动 `mobile.json`——否则对方的整份配置保存会把刚配对的设备覆盖掉。

### 配对时的身份

链接在原有参数之外带上 `workspace=<workspace_id>`、`host=<host_id>` 和
`kind=macos|linux|windows`：

- `workspace` 是本机文档的 workspace id。手机用新链接配对时加入同一个
  workspace，而不是自己再生成一个。
- `host` 是本机的文档 host id，也就是本机 device id；`kind` 在 macOS 上为
  `macos`，Linux/VPS 上为 `linux`，Windows 上为 `windows`。
- `host` 同时是手机直连地址参数。新链接把 host id 放在第一个 `host` 值并另写
  `host_id`，旧解析器仍能读到；地址列表本身不变。
- 旧链接没有这三个参数，仍可解析，但手机不会对这台 host 做文档同步。需要文档
  同步时重新运行 `pair` 生成新链接。
- host 在打开文档时立即刷新 `workspace.Hosts` 里的自己（名称、kind、
  `last_seen_ms`）；同步路径最多每 5 分钟刷新一次（名称/kind 变化或导入
  workspace 快照后立即），避免每篇文档一批的同步把 op log 写满。

`status` 只读配置，不绑定端口、不启动 hc。`listening: false` 表示当前进程没有
在监听（`status` 本身总是这样），不代表配置没有启用；看 `enabled` 和 `run` 的
状态行。

退出码：`0` 正常（含信号退出），`1` 配对/启动失败（包括端口被占用导致监听失败、
配置目录被另一个 jijm 进程占用），`2` 参数错误。

## 机器上需要什么

- `hc` 在 `PATH` 中，或用 `JIJM_HC` / `settings.json` 的 `hc_path` 指定。Run 卡片、
  终端和远端机器仍由 `hc` 管理。
- `claude`（Claude Code CLI）在 `PATH` 或常见安装目录中，或用 `JIJM_CLAUDE` /
  `settings.json` 的 `claude_path` 指定；chatengine 与 git review 直接驱动本地 Claude Code CLI（不依赖随包 Node sidecar）。
- 已登录的 `~/.claude`：Claude Code CLI 使用本机的登录凭据。
- 手机与 host 在同一 LAN 或 Tailscale 内；否则要用 relay（GUI 设置，或无窗口的
  `jijm-host relay` 命令，见「仅中转模式」），配对 URI 会带上 relay 地址和房间。

Linux 只验证了交叉编译（`CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build
./cmd/jijm-host`），没有做运行时验证；上面这些依赖仍需在目标机器上安装。

## 配对步骤

1. 在 host 上运行 `jijm-host pair --name iPhone`。
2. 用手机相机扫描终端里的二维码。不方便扫码时，直接复制 stdout 的
   `jijm://pair?...` 链接即可；`--no-qr` 关闭二维码，stdout 始终只有这一行
   URI，便于脚本读取。
3. 运行 `jijm-host run`（如果还没运行）。
4. 手机连上后，`jijm-host status` 的设备列表会显示最近一次握手时间。

配对链接在手机从未连接过时 10 分钟后失效；重新运行 `pair` 即可。`mobile.json`
里的设备在首次握手后不再过期。

### 仅中转模式（relay-only，只出站 TCP）

目标机器只有 TCP 出站（没有入站端口、UDP 出站被禁、或在 NAT 后面只连得上
443）时，用 relay-only：host 不绑直连的 UDP 监听器，配对链接不带任何直连
地址，手机只能经 Cloudflare relay 连进来；host 只发起出站的 WSS(443) 连接
并自动重连。

```sh
# 1. 先部署 relay Worker（见 relay/README.md），拿到 https://…workers.dev
# 2. 停着 host 时配置 relay 并开启仅中转（room/host_key 缺则自动生成，与 GUI 同一规则）
jijm-host relay --url https://jijm-relay.<你的子域>.workers.dev --enable --only
# 3. 配对（--only 已落盘后，普通 pair 也自动是 relay-only 链接）
jijm-host pair --relay-only
# 4. 启动（systemd 单元同理，重启后生效）
jijm-host run
```

- `relay` 命令只写 `mobile.json`（`relay.only` 等字段）；停服执行、重启后
  生效。运行中的 host 不会热切换监听器。
- relay 配置不完整（缺 url/room/host_key 或未启用）时开启 `--only`、以及带
  这种配置启动 host，都会被拒绝并报错——没有直连兜底时宁可不开。
- `relay` 无参数只打印当前状态（enabled/only/url），不打印 room 和 host_key。
- 仍需能解析 relay 域名：系统解析器通常走 UDP 53；若该也被禁，先配好
  本地解析器或 `/etc/hosts`，再看 `doctor` 的 relay 一行与启动日志。
- Linux 上原本就没有屏幕镜像，且 relay 模式默认关闭画面，不受影响。

### 引擎凭据（engine-env，按机器）

远程机器上没有 magpie 这类本机管理时，Claude Code / Pi / Codex 需要自己的
凭据。凭据按**单台 host** 管理，编辑形态是一份 export 文本：每行一条
`export KEY=值`，`#` 开头停用该条，`[pi]` / `[claude]` / `[codex]` /
`[agy]` 分段表示只对该引擎生效（`[all]` 为全部）。host 按当前行内容判定
启用和适用引擎，适用才注入引擎子进程环境；没有条目就等于没启用，行为与
以前一样（桌面版由其他手段管理的机器不需要它）。

管理方式有两种，写的是同一份结构化条目：

- **client 发起**：手机设置 → 打开某台已配对主机的详情 → 「环境变量」，
  里面是一个多行文本框，直接写 export 行后保存。请求走现有的成对连接
  （`engine.env` RPC 的 `get_text`/`set_text`），值只在这条加密连接上传输。
- **本机 CLI**：`jijm-host env show` 打印当前 export 文本；
  `jijm-host env load` 从 stdin 读整份文本替换；`set`/`list`/`enable`/
  `disable`/`unset` 管理单条。改完对下一个新启动的引擎会话生效，不必
  重启 host。`doctor` 会列出已配置的变量名。

条目存在该 host 的 `engine-env.json`（0600），只在那台机器生效。路径
可用 `--engine-env` 或 `JIJM_ENGINE_ENV` 覆盖，默认在 `settings.json`
旁边。

## 数据位置

- macOS：`~/Library/Application Support/jijm/`
- Linux：`$XDG_CONFIG_HOME/jijm/`（默认 `~/.config/jijm/`）
- Windows：`%APPDATA%\jijm\`（日志写入 `%LOCALAPPDATA%\jijm\logs\`，二进制默认安装到 `%LOCALAPPDATA%\jijm\bin\`）

目录内容：

```text
settings.json        # 桌面设置（hc/node/sidecar 路径等）
mobile.json          # 监听开关、端口、证书、配对设备（0600，含 PSK）
docs/                # 本地工作区与聊天文档
docs/blobs/          # 图片内容地址存储
```

`--settings` / `--mobile` 只改前两项；`JIJM_DOCS` 可单独指定文档目录。诊断日志
写入 `~/Library/Logs/jijm/mobile.log`（当前两个平台都用这个路径）并镜像到
stderr。

## macOS 桌面版

安装包内的 `jijm-host` 在首次打开桌面时由当前 macOS 登录会话的 `launchd` 启动。退出 GUI 后，它继续运行。host 继续使用现有的 `docs/`、工作区 ID、会话和手机配对。GUI 经本机通道读写本机 host 持有的同一份文档库（spec 2026-12-24 §7）：聊天列表、项目、聊天记录都读本机副本；发送先落本机文档库并盖 `queued`，由绑定 host 在同步到达后执行；本机 host 进程不可达时写入进 `gui-cache/` 的 durable 本地队列，恢复后按序重放。Git / Files / Terminal 等实时面板仍走 live 连接，离线不排队。

GUI 通过 Unix socket 同步和控制本机 host。两端用内核返回的用户 ID 验证对方身份。聊天、事件和列表更新与远端连接共用协议和处理逻辑，移动端连接的开关、配对、端口与中转设置通过本机 socket 交给 host 处理。调试可用 `JIJM_LOCAL_SOCKET`、`JIJM_LOCAL_ENDPOINT` 和 `JIJM_GUI_CACHE` 分别指定 socket、发现文件及 GUI 缓存目录位置（旧的 `JIJM_GUI_DOCS` 仍作为缓存目录回退）。打包版 host 日志位于设置目录下的 `host-runtime/host.log`。

## Windows + WSL 双环境与 GPU 投屏

Windows 只需运行**单一进程 `jijm-host.exe`**（放在交互式桌面 Session 1+，默认带轻量 Win32 系统托盘，可用 `--no-tray` 关闭）：

- **内嵌 WSL 执行器**：`jijm-host.exe` 内部通过 `//go:embed` 携带压缩后的 Linux `jijm-wsl-exec`，首次访问 WSL 发行版时自动按内容哈希释放到 `~/.cache/jijm/wsl-exec-<hash>`，经单条多路复用 `wsl.exe` 管道直接走原生 ext4 文件读写、`inotify` Git 监控、WSL 内 `hc` 与引擎进程组，避免 `/mnt` 或 `\\wsl$` 9P 性能瓶颈。
- **双环境项目路由**：每个项目通过可选 `Project.Env` 指定 `wsl:<发行版>` 或 `windows`；未指定时默认走 `settings.json` 的 `default_env`（未配置则自动选中默认 WSL 发行版，无 WSL 时回退 `windows`）。
- **GPU 投屏与远控**：`jijm-host.exe` 同目录附带 Rust 硬件编码 sidecar `jijm-wincast.exe`（`PerMonitorV2` DPI 感知、DXGI Desktop Duplication / WGC、D3D11 VideoProcessor GPU 零拷贝 Viewport 1:1 裁剪 + NV12、Media Foundation 硬件 HEVC/H.264 编码、30Hz 光标同步与 `SendInput` `cmd→Ctrl` 映射）。未安装开源 IddCx 虚拟显示器驱动时自动回退到主物理显示器，无需额外配置。安装了 VirtualDrivers 的 MttVDD（`Root\MttVDD`，官方签名版）后，手机请求的任意虚拟分辨率不在驱动模式列表里时，`jijm-wincast` 会把该分辨率插入 `C:\VirtualDisplayDriver\vdd_settings.xml`（保留其余设置不变）并重启 MttVDD 设备节点（未提权时改走驱动的 `RELOAD_DRIVER` 管道）再切换，效果与 macOS 的自适应虚拟屏一致；jijm 本身不下载、不安装该第三方驱动，需用户先自行安装。
- **常驻与提权**：使用 `jijm-host service install` 注册当前用户的 Task Scheduler 登录任务（`RunLevel=HighestAvailable`），确保远控可以操作管理员窗口；原生 Windows 子进程与 `open_app` 会自动从 `explorer.exe` 降权回标准用户令牌。安装、升级和排查见 [deploy/README.md](../deploy/README.md)。

## 作为 VPS host

Linux/VPS 用 systemd 单元 [deploy/jijm-host.service](../deploy/jijm-host.service)
常驻。纯无窗口的 Mac 可以使用手动配置的
[deploy/com.jijm.host.plist](../deploy/com.jijm.host.plist)。安装、配对、升级、备份和故障排查见
[deploy/README.md](../deploy/README.md)。建议以专用用户运行，并把登录 home
放在数据目录（`/var/lib/jijm`），让 `claude` CLI 的 `~/.claude` 与文档一起可写；
单元默认只放开数据目录，agent 需要写的项目目录要另外加进 `ReadWritePaths`。

## 当前限制

- 没有窗口和 UI；所有桌面交互仍要用 GUI 版。
- 没有添加或管理远端 host 的界面或命令：headless host 只管理本机 hc 和绑定到
  自己的 chat，不能从命令行把它变成其它 host 的客户端。
- `sync` 已接通：host 为每个认证设备维护一个 `localsync` 引擎，用认证过的设备
  id 而不是请求体里的 id；只服务绑定到自己的 chat 文档，其它 host 的会话按 id
  访问也只得到空 ack。空 host 在首次 `sync.hello` 时加入对方 workspace（只加入
  一次），非空或已加入的 host 返回 `workspace_mismatch`，v1 不做 workspace 合并。
  旧配对链接没有 workspace/host 身份，手机不会对它做文档同步；需要同步时用这台
  host 新生成的链接重新配对。同步 wire 协议见 `internal/localsync`。
- 同步进来的 user item 会自动执行：文档变化触发重扫，每个 chat 同时只跑一个
  turn，按 `(hlc, author, item_id)` 排序；开跑前写 `item.exec=running`，结束写
  `done` 或 `error`。启动时把本机遗留的 `running` 改成 `interrupted`（避免崩溃后
  重复执行），之后由手机侧的 `item.retry` 重跑。绑定到其它 host 的 chat 不排队、
  不执行。
- `blob.check` / `blob.put` / `blob.get` 已接通：手机离线写的图片可以先分块上传，
  host 按 SHA-256 内容地址落盘并立即重扫，引用缺失图片的 item 停在
  `waiting_blob`，字节到达后继续执行；客户端丢图时按 offset 分页取回。
- 双方都压缩掉对方缺失的 op 时，引擎返回 `ErrSnapshotDiverged`；v1 不合并，需要
  重置或重新配对。
- 手机必须在 LAN/Tailscale 内，或启用 relay。无窗口的 relay 配置用
  `jijm-host relay` 命令（见「仅中转模式」）；只有 `mobile.json` 里已经有完整
  `relay.url/room/host_key` 时，配对链接才会带 relay。
- 每个文档目录有独占进程锁。打包版 GUI 只使用自己的 `gui-cache/` 投影缓存，可与 `jijm-host` 同时运行。`pair` 命令需要独占 host 的文档目录，运行中的 macOS host 可通过桌面设置配对。
- 默认端口 47800。端口被占用时 `run` 打印失败原因并以 1 退出；`pair` 不绑定
  端口，所以仍可生成配对链接。端口当前只能在 GUI 设置或 `mobile.json` 里改，
  改后已配对设备要用新链接重新配对。
- Linux 只验证了交叉编译、单元测试与 relay-only 的本机冒烟（darwin 二进制
  确认不绑 UDP），没有在真实 Linux/VPS 上做运行时验证。
