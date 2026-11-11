# 无窗口 host（M5-lite）

`jijm-host` 复用 `internal/app` 的核心：同一份设置、同一份本地文档、同一个 hc
客户端和同一个手机监听器，只是不创建窗口，也不调用 `mygo.App.Run()`。手机发来
的 `chat.send` 走与桌面端相同的编排器。

## 用法

```sh
jijm-host                 # 默认命令：无窗口运行，直到 SIGINT/SIGTERM
jijm-host run             # 同上，显式写法
jijm-host pair --name iPhone
jijm-host status
```

| 参数 | 说明 |
|---|---|
| `--settings PATH` | `settings.json`，默认 `$JIJM_SETTINGS`，再退到平台配置目录 |
| `--mobile PATH` | `mobile.json`，默认 `$JIJM_MOBILE`，再退到 `settings.json` 旁边 |
| `--name NAME` | `pair` 配对的设备名，默认 `iPhone` |
| `--qr` / `--no-qr` | `pair` 是否在 stderr 打印终端二维码，默认打开 |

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

`pair` 会打开配置目录里的本地文档（与 `run`/GUI 是同一个文档服务、同一把进程
锁），因为配对链接要带上 workspace 和 host 身份。文档服务一直保持到进程退出；
如果另一个 jijm 进程正在使用这个配置目录，`pair` 会拒绝并提示先退出它，且不会
改动 `mobile.json`——否则对方的整份配置保存会把刚配对的设备覆盖掉。

### 配对时的身份

链接在原有参数之外带上 `workspace=<workspace_id>`、`host=<host_id>` 和
`kind=macos|linux`：

- `workspace` 是本机文档的 workspace id。手机用新链接配对时加入同一个
  workspace，而不是自己再生成一个。
- `host` 是本机的文档 host id，也就是本机 device id；`kind` 在 macOS 上为
  `macos`，Linux/VPS 上为 `linux`。
- `host` 同时是手机直连地址参数。新链接把 host id 放在第一个 `host` 值并另写
  `host_id`，旧解析器仍能读到；地址列表本身不变。解析规则见
  [sync-wire.md](sync-wire.md)。
- 旧链接没有这三个参数，仍可解析，但手机不会对这台 host 做文档同步。需要文档
  同步时重新运行 `pair` 生成新链接。
- host 在打开文档和每次设备同步后都会刷新 `workspace.Hosts` 里的自己
  （名称、kind、`last_seen_ms`）。

`status` 只读配置，不绑定端口、不启动 hc。`listening: false` 表示当前进程没有
在监听（`status` 本身总是这样），不代表配置没有启用；看 `enabled` 和 `run` 的
状态行。

退出码：`0` 正常（含信号退出），`1` 配对/启动失败（包括端口被占用导致监听失败、
配置目录被另一个 jijm 进程占用），`2` 参数错误。

## 机器上需要什么

- `hc` 在 `PATH` 中，或用 `JIJM_HC` / `settings.json` 的 `hc_path` 指定。聊天
  回合由 sidecar 执行；Run 卡片、终端和远端机器仍由 hc 管理。
- Node，或用 `JIJM_NODE` / `settings.json` 的 `node_path` 指定。
- `sidecar/main.mjs`：`JIJM_SIDECAR`、`settings.json` 的 `sidecar_path`、可执行
  文件旁边的打包布局，或开发树（从工作目录向上找）都可以。
- 已登录的 `~/.claude`：sidecar 用官方 Agent SDK 和 Claude Code 凭据。
- 手机与 host 在同一 LAN 或 Tailscale 内；否则要在设置里启用 relay，配对 URI
  会带上 relay 地址和房间。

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

## 数据位置

- macOS：`~/Library/Application Support/jijm/`
- Linux：`$XDG_CONFIG_HOME/jijm/`（默认 `~/.config/jijm/`）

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

## 当前限制

- 没有窗口和 UI；所有桌面交互仍要用 GUI 版。
- 还没有远端 host 列表：一个 host 只管理本机 hc。
- 配对链接已经携带 workspace/host 身份，host 侧的 sync 传输也已接通；手机需用
  新链接重新配对才会加入同一个 workspace。同步进来的消息不会自动执行，仍由
  `chat.send` 接手；旧链接不做文档同步。协议细节和当前限制见
  [sync-wire.md](sync-wire.md)。
- 手机必须在 LAN/Tailscale 内，或启用 relay。
- 本地文档目录有进程级文件锁：同一个配置目录不能同时跑 GUI 和 `jijm-host`。
  第二个进程会打开失败并拒绝保存聊天，`pair` 也会拒绝并提示先退出另一个进程；
  需要切换时先退出其中一个。
- 默认端口 47800。端口被占用时 `run` 打印失败原因并以 1 退出；`pair` 不绑定
  端口，所以仍可生成配对链接。端口当前只能在 GUI 设置或 `mobile.json` 里改。
- 没有提供 launchd/systemd 单元；请用现有进程管理器托管。
