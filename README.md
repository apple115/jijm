# jijm (极简)

Chat 形式的原生 GUI（[mygo](https://github.com/egoist/mygo)），内置 Claude Code 编排器（官方 Claude Agent SDK，随包 sidecar），通过 [herdr-core](https://github.com/herdrdev/herdr-core)（`hc`）管理本机与 Tailscale 远端上长期存活的 `claude` / `codex` / `pi` TUI。

- 架构与决策：[docs/architecture.md](docs/architecture.md)
- 原则：hc 负责执行、状态与持久化；GUI 只做 Chat、观察和人工介入；Browser / Git / Files 是后续的、跟随当前 Run 的辅助面板。
- UI 语言：**布局 + 图标**。文字只保留数据（run 名、地址、cwd、worker 输出）；状态和操作全部用图标 + 颜色 + tooltip 表达。
- UI 只用 mygo 组件（Markdown、编辑器、DiffView、Tree、Table、终端、WebView…）；Browser 也用 mygo 自带的 WebView。

```
Chat  ←→  Claude Code orchestrator (官方 Agent SDK)  ←→  hc (herdr-core)  ←→  claude / codex / pi TUI
                                                                  └── SSH / Tailscale ── 远端机器
```

## 开发运行

需要 Go、Node（sidecar 运行 `@anthropic-ai/claude-agent-sdk`）和 `hc`：

```sh
(cd sidecar && npm install)
go run .
```

- `JIJM_SIDECAR=/path/to/main.mjs` 覆盖 sidecar 位置；默认找 `sidecar/main.mjs`（可执行文件旁或当前目录向上）。
- 编排器 session id 存在 `~/Library/Application Support/jijm/settings.json`，重启后 resume。
- 编排器继承 `~/.claude/settings.json` 的 `env`（认证、代理、模型）；sidecar 自身仍不加载 CLAUDE.md、hooks、plugins。
- 侧边栏每台机器都有模板图标：后台预检 jijm-claude/codex/pi，缺失时显示警告；点开弹窗、点安装才写入目标机器的 $HOME/.config/herdr-core/templates/（hc 不展开 ~）。
- Git 面板默认收起：点聊天头部的 Git 图标，只读展示当前选中 Run 的 git status / diff --stat / 最近 20 条 log；命令经 hc machine.exec 在目标机器执行。
- 聊天只走编排器；编排器通过 `Bash(hc:*)` 启停 worker，worker 卡片仍由 hc 事件实时更新。
