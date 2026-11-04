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
