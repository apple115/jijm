# jijm

Chat 形态的原生桌面应用（macOS，mygo）：编排器对话、启动和管理
[herdr-core](https://github.com/herdrdev/herdr-core)（`hc`）worker，
右侧检查器里有 Git / Terminal / Files / Browser。安装包内含独立的
`jijm-host` 进程：执行聊天回合的引擎、管理终端、服务手机连接；
GUI 退出后 host 继续运行。

同一套代码还跑在远端 Linux/VPS 上（无窗口 host）和 iPhone/iPad 上
（自持文档库的客户端）。设计总纲：
[Local-first 离线行为设计](docs/ryugi/specs/2026-12-24-local-first-offline-behavior-design.md)。

## 架构：每台机器一份文档库

```
┌─ Mac ─────────────────────────────────────────────┐   ┌─ Linux ──────────────────────┐
│ jijm-host ── docs/（唯一文档库）                  │◄─►│ jijm-host ── docs/（唯一文档库）│
│     ▲ 本机通道（读写同一份）                       │同步│     ▲ 绑定会话在此执行          │
│ GUI（view 只读本机 docs/）                        │   └──────────────────────────────┘
└───────────────────────────────────────────────────┘              ▲
        ▲ 手机 app 进程持有自己的 docs/，直连同步各 host ──────────┘
```

- **读只依赖本机副本**：列表、历史、搜索离线可读，不依赖连接、也不
  依赖“这个会话在本机打开过没有”。从未同步到本机的会话离线打开时，
  线程内明说“尚未同步到本机”。
- **写先进文档库**：发送、删除（墓碑）、归档/改名（字段 LWW）都是
  文档操作，进同步日志传播到每台机器；排队消息随墓碑作废。桌面端
  GUI 本机 host 不可达时写入 durable 本地队列（fsync 后 ack），
  恢复后按序幂等重放；旧 gui-cache 数据由
  `scripts/migrate-projection.py` 一次性迁移，没有兼容层。
- **执行只归绑定 host**：每条用户消息是一个带显式
  `item.exec=queued` 的文档行；只有绑定 host 能 claim 并执行恰好
  一次，重启不重发。host 直发（`chat.send` 无 itemID）是唯一例外：
  它自己执行，永不进文档队列。两条入口的契约在
  `internal/hostcore/exec_paths_test.go` 钉死。
- **实时操作不进文档、不排队**：审批回答、中断、切模型、Git /
  Files / Terminal 离线只在面板内说明并禁用控件，重连自动恢复；
  Terminal 保留原地址 attach 回去。无顶部横幅、无全局离线弹窗。

进程锁不变：`docs/` 由 host 进程独占，GUI 经本机通道读写，不直读
文档目录。

## 本地开发

前置：Go、`hc` 在 PATH 里，再加要用的引擎 CLI（claude / codex /
pi）。两个终端：

```sh
go run ./cmd/jijm-host run   # 本机 host（持有 docs/）
go run .                     # GUI，连本机 host
```

没有 host 时 GUI 也能打开：读走本地通道的错误态，写进 durable
本地队列，host 起来后自动重放。

安装/更新本机应用（Apple Development 证书签名、原子替换
`/Applications/jijm.app`，重启后录屏/辅助功能授权保留）：

```sh
sh scripts/install-local.sh
```

iPhone / iPad（真机需先配对）：

```sh
sh scripts/install-ios-device.sh            # 自动选择可用 iPhone / iPad
sh scripts/install-ios-device.sh --ipad     # 指定安装到 iPad
```

## 无窗口 host

```sh
jijm-host pair     # 开启手机访问，打印配对 URI 和二维码
jijm-host run      # 常驻（默认子命令）；systemd 单元见 deploy/
jijm-host status   # 状态
jijm-host doctor   # 诊断
```

发行渠道：GitHub Actions 的 `release.yml` 统一构建并发布 macOS、iOS/iPadOS（Universal）与 Linux/macOS `jijm-host`，发布前强制跑完完整 CI（见 `docs/ci-cd.md`）。
版本统一采用 CalVer `YY.MMDD.R`（如 `v26.0105.1`），由 `scripts/app-version.sh` 解析，支持 `sh scripts/release.sh` 一键触发。

## 检查与门禁

```sh
make check      # go vet + archcheck + 全量测试
make archcheck  # 分层/禁导入/架构公理/UI 线程禁令（tools/archcheck）
make formal     # 形式化模型（TLA+/TLC、Quint；无 Java 时跳过 Apalache 段）
make chat-e2e   # 端到端聊天（-tags=e2e）
```

## 文档

- 部署无窗口 host（Linux/macOS）、配对与排障：[docs/headless-host.md](docs/headless-host.md)
- CI/CD 与发布渠道、高风险 RPC 的存储契约：[docs/ci-cd.md](docs/ci-cd.md)
- 形式化模型：[docs/formal/local-first-offline](docs/formal/local-first-offline/README.md)、
  [docs/formal/chat-interrupt](docs/formal/chat-interrupt/README.md)、
  [docs/formal/transport-sharing](docs/formal/transport-sharing/README.md)

## 许可证

[Apache License 2.0](LICENSE)
