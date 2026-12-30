# 部署无窗口 host（Linux / VPS、Windows + WSL 与 macOS）

`jijm-host` 是 jijm 的无窗口 host：它打开本机文档、监听手机连接、提供
`sync` 与 `blob.check/put/get`，并按文档执行绑定到本机的 chat。设计见
[Local-first 离线行为设计 §7](../docs/ryugi/specs/2026-12-24-local-first-offline-behavior-design.md) 与 [Windows jijm-host 设计](../docs/ryugi/specs/2026-12-30-windows-jijm-host-design.md)。
命令行行为见 [docs/headless-host.md](../docs/headless-host.md)。

- **Linux / VPS**：用 [jijm-host.service](jijm-host.service)（systemd）常驻，
  是 Linux 主路径。
- **Windows + WSL**：用 [install-host.ps1](install-host.ps1) 安装到 `%LOCALAPPDATA%\jijm\bin` 并注册 Task Scheduler 交互式登录任务，同时支持 WSL2 原生编程环境、Windows 原生环境与 GPU 硬件投屏。
- **macOS**：桌面版会在首次打开时为当前登录会话启动随包签名的 `jijm-host`。纯无窗口的 Mac 可以手动配置 [com.jijm.host.plist](com.jijm.host.plist)；同一文档目录由一个 host 进程独占。

## 1. 前置条件

在目标机器上：

- systemd 的 Linux（VPS 或常开主机），能创建系统用户。
- `hc` 在 `PATH` 中，或用 `JIJM_HC` / `settings.json` 的 `hc_path` 指定。
- `claude` CLI 在 `PATH` 中，或用 `JIJM_CLAUDE` / `settings.json` 的 `claude_path` 指定（不再需要 Node 或 `sidecar/`）。
- **以服务用户身份登录过 Claude Code**：`claude` 读取 `~/.claude` 和
  `~/.claude.json`。第一次可以在目标机上直接登录：

  ```sh
  sudo -u jijm -H claude        # 完成登录后退出
  ```

  也可以从已登录的机器复制 `~/.claude` 与 `~/.claude.json` 到
  `/var/lib/jijm/`，再 `chown -R jijm:jijm`。
- 手机可达的网络：同一 LAN / Tailscale，或在 `mobile.json` 里配置 relay。
  直连需要放行 **UDP 47800**（默认端口）：

  ```sh
  sudo ufw allow 47800/udp
  # 云主机还要在安全组放行同样的 UDP 端口
  ```

  只暴露给 Tailscale/WireGuard 更稳妥：把上面的规则限制在虚拟网卡或
  手机所在网段，而不是对全网开放。
- 建议开启 NTP（`timedatectl set-ntp true`）：文档用 HLC 排序，系统时钟
  长期跑偏会影响跨端顺序。

## 2. 构建

在仓库根目录交叉编译（host 不依赖 cgo）：

```sh
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o jijm-host ./cmd/jijm-host
# ARM VPS：
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o jijm-host ./cmd/jijm-host
```

然后把 `jijm-host` 和 `deploy/jijm-host.service` 拷到目标机。目标机安装好
`hc` 与本机 `claude` CLI 即可。

## 3. 安装（systemd）

全新 Linux 主机可以一条命令安装：

```sh
curl -fsSL https://raw.githubusercontent.com/apple115/jijm/master/deploy/install-host.sh | sudo sh
```

脚本按架构下载并校验 `host-latest` 的 `jijm-host`，创建 `jijm` 系统用户和
`/var/lib/jijm`、`/etc/jijm`，安装 `/usr/local/bin/jijm-host` 与 systemd 单元并
启动服务。二进制和单元已存在时，重跑同一条命令等价于升级（备份 → 停服务 →
替换 → 启动，启动失败回滚）；已是同一 SHA-256 时直接退出 0。数据目录不动，
已配对设备不受影响。它不安装 `hc`、agent CLI，也不登录 Claude；先按 §1 准备
这些依赖，再用 §4 的 `pair` 配对。镜像/内网用 `JIJM_HOST_RELEASE_BASE` 覆盖
release 地址。

手动安装时，创建专用用户和目录。**登录 home 就是数据目录** `/var/lib/jijm`：Claude
凭据（`~/.claude`、`~/.claude.json`）和文档放在一起，单元只需要一条
`ReadWritePaths`：

```sh
sudo useradd --system --create-home --home-dir /var/lib/jijm \
    --shell /usr/sbin/nologin jijm
sudo install -m 0755 jijm-host /usr/local/bin/jijm-host
sudo install -m 0644 deploy/jijm-host.service /etc/systemd/system/jijm-host.service
sudo install -d -m 0750 -o root -g jijm /etc/jijm
```

可选的 `/etc/jijm/jijm-host.env`（不写也能跑；写在里面的变量优先于单元
里的默认值）：

```sh
sudo tee /etc/jijm/jijm-host.env >/dev/null <<'EOF'
# JIJM_HC=/usr/local/bin/hc
# JIJM_CLAUDE=/usr/local/bin/claude
# JIJM_SETTINGS=/var/lib/jijm/.config/jijm/settings.json
# JIJM_MOBILE=/var/lib/jijm/.config/jijm/mobile.json
# JIJM_DOCS=/var/lib/jijm/.config/jijm/docs
EOF
sudo chmod 0640 /etc/jijm/jijm-host.env
```

| 变量 | 作用 | 不设置时 |
|---|---|---|
| `JIJM_SETTINGS` | `settings.json` 路径 | `$HOME/.config/jijm/settings.json` |
| `JIJM_MOBILE` | `mobile.json` 路径（监听开关、证书、设备 PSK） | `settings.json` 旁边 |
| `JIJM_DOCS` | 文档目录（workspace + chat + blobs） | `<settings 目录>/docs` |
| `JIJM_HC` | `hc` 可执行文件 | `PATH`、然后内置搜索路径 |
| `JIJM_CLAUDE` | `claude` CLI 可执行文件 | `PATH`、然后常见安装位置 |

注意：`pair` / `status` 是普通命令，不读 systemd 的环境。如果你在 env
文件里改了 `JIJM_SETTINGS` / `JIJM_MOBILE` / `JIJM_DOCS`，手动运行这两个
命令时也要带上同样的变量，否则它们会看默认位置、和 service 不是同一份
配置。

## 4. 配对

`pair` 要独占文档目录的进程锁，所以**先停服务**（首次安装还没启动就跳过
`stop`），配对完再启动：

```sh
sudo systemctl stop jijm-host
sudo -u jijm -H /usr/local/bin/jijm-host pair --name '<host label>'
sudo systemctl start jijm-host
```

`pair` 会启用手机访问、把新设备写进 `mobile.json`，然后：

- 用手机相机扫描终端里的二维码；或者
- 复制 stdout 上唯一的那行 `jijm://pair?...` 链接，在手机上打开。

stdout 只有 URI，二维码在 stderr（`--no-qr` 可关闭），所以
`... pair --no-qr > /tmp/pair.txt` 这种脚本用法也成立——但那个文件里是
设备 PSK，用完立即删除。

链接在手机从未连接过时 10 分钟后失效；重新运行 `pair` 即可。设备首次
握手后不再过期。**旧链接（没有 `workspace`/`host`/`kind` 参数）不做文档
同步**，手机必须用这台 host 新生成的链接重新配对。

## 5. 首次运行与验证

```sh
sudo systemctl enable --now jijm-host
systemctl status jijm-host --no-pager
sudo journalctl -u jijm-host -n 50 --no-pager
```

启动行应包含下面之一：

```text
jijm-host: listening on UDP <addr>:47800, 1 paired device(s)
jijm-host: not listening (mobile access disabled), 0 paired device(s)
```

第二行说明还没配对（或 `mobile.json` 里 `enabled=false`），服务本身是
健康的，配对后重启即可。

配置和配对设备：

```sh
sudo -u jijm -H /usr/local/bin/jijm-host status
```

```text
enabled: true
port: 47800
listening: false
devices: 1
  - iPhone (last seen: 2026-11-11T12:00:00Z)
```

`status` 只读 `mobile.json`，不绑定端口，所以它眼里的 `listening` 永远是
`false`；判断服务是否在监听看 journal 里的启动行。`devices` 的
`last seen` 是手机最近一次握手时间，能反映连接是否真的通了。

持续观察：

```sh
sudo journalctl -u jijm-host -f
```

手机第一次连上后，host 会为它建立一个 sync 引擎；空 host 会在首次
`sync.hello` 时加入手机所在的 workspace，之后只持有绑定到自己的 chat。

## 6. 升级

数据与二进制分开，升级只替换二进制。已安装的 `jijm-host` 内置更新命令，不需要仓库检出：

```sh
sudo jijm-host update            # 备份 → 停服务 → 替换 → 启动；失败自动回滚
jijm-host update --check         # 免 root；已最新退出 0，有更新退出 1
jijm-host version                # 打印当前构建版本
```

它从 `host-latest` 读 `jijm-host-manifest.json`，按 `uname -m` 对应的架构选 asset，
先比对 size 和 SHA-256，全部通过才停服务；下载或校验不匹配时直接失败，服务不动。
旧二进制备份为 `<bin>.pre-<UTC 时间戳>`；服务启动后 10 秒内没有变成 active 就恢复
备份、重新启动，并打印 `journalctl -u jijm-host` 的尾部。

默认二进制路径取 `systemctl show -p ExecStart --value jijm-host` 里的 `path=`，
读不到时用 `/usr/local/bin/jijm-host`；服务名默认 `jijm-host`；release base 是
`https://github.com/apple115/jijm-releases/releases/download/host-latest`。
非默认布局用环境变量覆盖：

- `JIJM_HOST_BIN`：已安装二进制路径。例如服务用户 home 下的布局：

  ```sh
  sudo JIJM_HOST_BIN=/home/jijm/bin/jijm-host jijm-host update
  ```

- `JIJM_HOST_SERVICE`：systemd 单元名。
- `JIJM_HOST_RELEASE_BASE`：asset 基础 URL（镜像或内部地址）。

### 旧版本 / 离线：update-host.sh

`deploy/update-host.sh` 用于两种情况：

- **旧版本还没有内置 `update`**：在仓库检出目录运行 `sudo sh deploy/update-host.sh`。
  它按 `uname -m` 选择 asset、下载 `.sha256` 并比对、备份旧二进制、停服务、替换、
  重启；启动失败会恢复备份。`--check` 只比较 SHA-256，不做修改，已是最新时退出 0，
  有更新时退出 1。
- **离线 / 镜像环境**：配合 `JIJM_HOST_RELEASE_BASE` 指向本地或内网的 asset 地址。

全新的机器用 §3 的一条命令安装（或手动安装），之后的升级都走 `jijm-host update`。

只想手动下载并校验（不安装）时，可以写成一条 curl 命令（仅 amd64 / arm64）：

```sh
arch=$(uname -m | sed 's/^x86_64$/amd64/;s/^aarch64$/arm64/'); base=https://github.com/apple115/jijm-releases/releases/download/host-latest; curl -fsSLo "/tmp/jijm-host-linux-$arch" "$base/jijm-host-linux-$arch" && curl -fsSLo "/tmp/jijm-host-linux-$arch.sha256" "$base/jijm-host-linux-$arch.sha256" && (cd /tmp && sha256sum -c "jijm-host-linux-$arch.sha256")
```

`docs/`、`mobile.json`、`settings.json` 都留在数据目录里，不动、不迁移；
已配对设备不需要重新配对。保留上一版二进制即可回滚（同样的 stop →
install → start）。升级时不要同时运行 `pair`。

## 7. 备份与恢复

需要备份的是数据目录里的 `docs/` 和 `mobile.json`（`settings.json` 建议
一起，内容是路径等设置）。默认在 `/var/lib/jijm/.config/jijm/`；如果你在
env 文件里改了路径，以实际为准。

```sh
sudo systemctl stop jijm-host
sudo umask 077
sudo tar -czf /root/jijm-backup-$(date +%F).tar.gz \
    -C /var/lib/jijm/.config/jijm docs mobile.json settings.json
sudo chmod 600 /root/jijm-backup-*.tar.gz
sudo systemctl start jijm-host
```

`mobile.json` 保存每台设备的 PSK 和 relay host key，权限是 `0600`（应用
每次保存都会重新收紧）。**配对链接（和它的二维码）是新设备 PSK 唯一出现
的地方**，日志、`status`、通知里都没有；因此：

- 备份包按密钥对待，不要放进公开的制品库。
- 丢失 `mobile.json` 后无法恢复旧 PSK，所有设备都必须重新 `pair`。
- 配对链接不要贴进聊天记录、issue 或 shell 历史；用完的
  `jijm://pair?...` 文件立即删除。

恢复：

```sh
sudo systemctl stop jijm-host
sudo tar -xzf jijm-backup-YYYY-MM-DD.tar.gz -C /var/lib/jijm/.config/jijm
sudo chown -R jijm:jijm /var/lib/jijm
sudo chmod 600 /var/lib/jijm/.config/jijm/mobile.json
sudo systemctl start jijm-host
```

## 8. 安全说明

- 服务以专用用户 `jijm` 运行；systemd 单元关闭了提权
  （`NoNewPrivileges`）、把根文件系统设为只读
  （`ProtectSystem=strict`），只放开数据目录。
  **agent 要写的项目目录也要加进 `ReadWritePaths`**，例如
  `ReadWritePaths=/srv/app`，否则 chat 能读不能写。
- 不要给数据目录或 home 加 `NoExecPaths`：`hc`、`node`、git 和 agent
  调用的工具都要执行；`MemoryDenyWriteExecute` 同样不行（V8 JIT）。
- QUIC 是 UDP；直连时只放行需要的来源（LAN/Tailscale/WireGuard），不要
  为了省事对全网开放 47800/udp。无法限制来源时优先用 relay。
- 手机连接是 PSK 握手 + 固定证书 + AEAD 加密，但监听端口本身会对未认证
  数据包做出反应，减少暴露面仍然值得。
- relay 配置用无窗口命令设置（停服务时执行，重启后生效）：
  `jijm-host relay --url https://…workers.dev --enable`。只有 TCP 出站、
  放行不了 UDP 47800 的环境加 `--only` 开 relay-only 模式：不绑直连
  监听器、配对链接不带直连地址。细节见 [headless-host 文档的「仅中转模式」](../docs/headless-host.md)。
  没有完整 relay 配置时，`pair` 生成的链接只带直连地址。

## 9. 卸载

```sh
sudo systemctl disable --now jijm-host
sudo rm /etc/systemd/system/jijm-host.service
sudo systemctl daemon-reload
sudo rm /usr/local/bin/jijm-host
sudo rm -r /opt/jijm /etc/jijm
# 数据不可恢复，先确认已备份：
sudo rm -r /var/lib/jijm
sudo userdel jijm
```

## 10. macOS（launchd，可选）

桌面应用已经是 macOS host。只有无 GUI 会话、或把 Mac 当 VPS 用时才需要
这个 LaunchAgent：

1. 构建本机二进制并放到一个绝对路径，例如
   `~/bin/jijm-host`（`go build -o jijm-host ./cmd/jijm-host`）。
2. 修改 [com.jijm.host.plist](com.jijm.host.plist) 的
   `EnvironmentVariables`：

   - `JIJM_HOST_BIN` 必须是 `jijm-host` 的绝对路径（默认
     `/usr/local/bin/jijm-host`）。launchd 不展开 `~`，所以如果二进制在
     `~/bin`，这里要写展开后的 `/Users/<你>/bin/jijm-host`。
   - 按需添加 `JIJM_HC`、`JIJM_NODE`、`JIJM_SIDECAR`、
     `JIJM_SETTINGS` 等，规则同 systemd 单元。

   plist 通过 `/bin/sh -c` 启动二进制：重定向里的 `$HOME` 由 shell 展开，
   wrapper 会创建 `~/Library/Logs/jijm` 并把 stdout/stderr 追加到
   `host.log`。要换日志位置，改 `ProgramArguments` 里的重定向；不要改回
   `StandardOutPath`（launchd 不展开那里的 `~`）。
3. 加载（日志目录由 wrapper 创建，无需预先 `mkdir`）：

   ```sh
   cp deploy/com.jijm.host.plist ~/Library/LaunchAgents/
   launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.jijm.host.plist
   ```

4. 验证：

   ```sh
   launchctl print gui/$(id -u)/com.jijm.host | head -30
   tail -f ~/Library/Logs/jijm/host.log
   jijm-host status
   ```

配对同样要先卸载 agent（文档目录的进程锁）：

```sh
launchctl bootout gui/$(id -u)/com.jijm.host
jijm-host pair --name '<host label>'
launchctl bootstrap gui/$(id -u) ~/Library/LaunchAgents/com.jijm.host.plist
```

`KeepAlive` 只在异常退出时重启：`jijm-host run` 收到 SIGTERM 后以 0 退出，
所以 `bootout` 不会把它立刻拉起来。这个 plist 是**用户级 LaunchAgent**，
要求该用户已登录（SSH 登录也算加载了 gui 域；纯无人登录的 Mac 需要
LaunchDaemon，属于另一套凭据/钥匙串问题，这里不提供）。

## 11. 故障排查

| 现象 | 原因与处理 |
|---|---|
| `status` 显示 `enabled: false` | 还没配对。停服务，运行 `pair`，再启动。 |
| `status` 显示 `listening: false` | 正常：`status` 不监听。看 journal 启动行。 |
| 启动后立刻退出，journal 报 `mobile listener failed: ... address already in use` | UDP 47800 被别的进程占用：`sudo ss -lunp \| grep 47800`。停掉对方，或改 `mobile.json` 的 `port`；改端口后已配对手机要用新链接重新配对。 |
| `pair` 报配置目录被另一个 jijm 进程占用 | 先 `systemctl stop jijm-host`（或退出 GUI 版），再配对。 |
| `pair` 成功但手机连不上 | 检查防火墙/安全组 UDP、手机是否在 LAN/Tailscale 内；`status` 的 devices 看 last seen；旧链接要重新配对。 |
| 手机能连，但聊天不执行 | host 只执行**绑定到自己**的 chat；项目根目录必须在 `ReadWritePaths` 里；`hc`、Node、sidecar 任一缺失都会让回合失败，journal 里有原因。 |
| 日志里出现 workspace mismatch | 非空 host 不会加入另一个 workspace（设计如此）。要么用这台 host 的链接重新配对手机，要么换一个空数据目录重新部署。 |
| 想启用 relay | 停服务后运行 `jijm-host relay --url https://…workers.dev --enable`（只有 TCP 出站时再加 `--only`），再 `pair` 并重启服务。带完整 `relay.url/room/host_key` 的 `mobile.json` 才会把 relay 写进配对链接。 |

## 12. Windows + WSL 部署与投屏

在**管理员 PowerShell** 中一条命令安装（下载并校验 `jijm-host-windows-amd64.zip`，包含内嵌 Linux WSL 执行器的 `jijm-host.exe` 与 GPU 投屏组件 `jijm-wincast.exe`）：

```powershell
irm https://raw.githubusercontent.com/apple115/jijm/master/deploy/install-host.ps1 | iex
```

如需仅中转模式或关闭托盘图标，可先下载脚本再传参数：

```powershell
.\deploy\install-host.ps1 -RelayOnly -NoTray
```

安装完成后常用命令：

```powershell
jijm-host doctor                  # 检查 WSL 发行版、内嵌执行器/hc/inotify、GPU HEVC/H.264 编码器、VDD、提权与防火墙
jijm-host pair --name iPhone      # 生成手机配对二维码与 URI（也可在系统托盘右键复制）
jijm-host service status          # 查看 Task Scheduler 任务状态（支持 install/uninstall/start/stop/status）
jijm-host update                  # 下载校验新版 zip，原子替换 .exe 并重启任务
```

本地从源码交叉构建 `jijm-host.exe`（含内嵌 Linux WSL 执行器）：

```sh
sh scripts/build-windows-host.sh amd64 dist/jijm-host.exe
```

GPU 投屏提示：
- Windows 侧无需安装虚拟显示器即可直接使用（自动回退到主物理显示器，iOS/iPad 自动优先协商 HEVC 硬件编码）。
- 若希望像 macOS 一样在手机端使用独立自适应分辨率虚拟屏，可先自行安装开源 IddCx 虚拟显示器驱动 VirtualDrivers/MttVDD（`Root\MttVDD`，官方签名版；jijm 不代为下载/安装驱动）。装好后 `jijm-host doctor` 应显示 `vdd=true`；手机请求任意分辨率而驱动模式列表里没有时，`jijm-wincast.exe` 会把该分辨率写进 `C:\VirtualDisplayDriver\vdd_settings.xml` 并重启设备节点使之生效（需当前用户能写该目录/可重启设备，`service install` 的最高权限任务天然满足）。
