# jijm (极简)

Chat 形式的原生 GUI（[mygo](https://github.com/egoist/mygo)），内置 Claude Code 编排器（官方 Claude Agent SDK，随包 sidecar），通过 [herdr-core](https://github.com/herdrdev/herdr-core)（`hc`）管理本机与 Tailscale 远端上长期存活的 `claude` / `codex` / `pi` TUI。

- 架构与决策：[docs/architecture.md](docs/architecture.md)
- Pi 聊天引擎接入与验证：[docs/pi-agent-integration.md](docs/pi-agent-integration.md)
- 原则：hc 负责执行、状态与持久化；GUI 只做 Chat、观察和人工介入；右侧检查器里的 Git / Terminal（可交互）/ Files / Browser（WebView）跟随当前项目或 Run，Shell（自己的终端）按项目/聊天作用域各自保活，都是辅助面板而不是另一个应用。
- UI 语言：**布局 + 图标**。文字只保留数据（run 名、地址、cwd、worker 输出）；状态和操作全部用图标 + 颜色 + tooltip 表达。
- UI 只用 mygo 组件（Markdown、编辑器、DiffView、Tree、Table、终端、WebView…）；Browser 也用 mygo 自带的 WebView。

```
Chat  ←→  Claude Code orchestrator (官方 Agent SDK)  ←→  hc (herdr-core)  ←→  claude / codex / pi TUI
                                                                  └── SSH / Tailscale ── 远端机器
```

## 开发运行

需要 Go、Node（sidecar 运行 `@anthropic-ai/claude-agent-sdk`）和 `hc`：

```sh
npm --prefix sidecar install
go run .
```

- `hc` / Node 解析：`JIJM_HC` / `JIJM_NODE` → 设置里保存的路径 → `PATH` → 固定目录（`/opt/homebrew/bin`、`/usr/local/bin`、`~/.local/bin`、`~/bin`、`/usr/bin`）→ Node 的 nvm/fnm 版本目录（新的优先）。sidecar 解析：`JIJM_SIDECAR` → 设置里的路径 → `os.Executable()` 推导的 `.app` `Contents/Resources/sidecar/main.mjs` → 开发树（从 cwd 向上找 `sidecar/main.mjs`）。Finder/launchd 启动没有登录 shell 的 `PATH`，所以固定目录和开发树兜底；仍找不到时错误会列出所有搜索过的位置，可在设置里用文件选择器指定。
- 打包：先 `npm --prefix sidecar install`，再 `mygo build`（配置见 `mygo.config.ts`）。`sidecar/` 整个目录作为资源随包进入 `.app` 的 `Contents/Resources/sidecar/`（`main.mjs` + `node_modules`）；没装依赖时 `mygo build` 在配置求值阶段按 `sidecar/main.mjs` 的 import 找到 SDK 包，检查包目录和 `package.json` 声明的入口文件，缺失（包括安装中断留下的空壳目录）即报错并停止，不会产出缺 SDK 的包；产物目录 `build/` 已 gitignore。不捆 Node runtime，运行时用解析到的系统 Node。
- 模型、主题、字体、通知开关、hc 路径、Node 路径和 sidecar 路径存在 `~/Library/Application Support/jijm/settings.json`（原子写）；每个 chat 的 session id 存在 `jijm.chats`，settings 保留活动 session 的兼容回退，重启后按 chat resume。通知开关同时约束编排器 turn 结束和 worker 状态通知。hc 路径改动在运行中立即重连（启动前或停止中提示重启）；Node/sidecar 是已启动的子进程，改动保存后提示重启 jijm 生效。
- 编排器继承 `~/.claude/settings.json` 的 `env`（认证、代理、模型）；sidecar 不加载用户级 CLAUDE.md、hooks、plugins，只加载项目级 `.claude/settings.json`（项目插件及其 hooks、项目 CLAUDE.md 因此生效，可用来给编排器添加插件），以及 jijm 中明确启用的指令型 Skills 快照。
- composer 的 `/` 命令列表使用 SDK 实际返回值，按聊天及项目/机器/运行环境保留缓存；加载超过 8 秒显示超时，可通过刷新图标调用 `RefreshCapabilities` 重试，不发送聊天消息或打断当前 turn。`@文件` 在聊天所属项目的机器上搜索（需 Python 3），选中后将真实绝对路径及远端机器信息插入草稿；不读取文件内容、不自动发送。
- composer 的模型、推理强度、权限模式三个选择 chip 已移除；这些值仍按聊天保存在 `jijm.chats` 的 `model`/`effort`/`mode`：**仅 hc**（`dontAsk`，默认；未预授权的工具直接拒绝、不弹窗）、**询问**（`default`；需要额外工具时在聊天里请求授权）、**自动编辑**（`acceptEdits`；文件编辑自动允许，其他敏感操作仍请求授权）、**计划**（`plan`；只读规划、不执行修改）、**自动**（`auto`；分类器判断，无法判断时请求授权）。这些值先持久化，再有 sidecar 时以 `set_permission_mode` 热更新（不重启）；仅收到 SDK 确认才算生效，失败保留状态并提示。所有模式仍只预授权 `hc` 命令与内置 `jijm_browser` 工具，用户 MCP 工具始终被硬拒绝；不提供 `bypassPermissions`。需要授权时聊天里出现内联卡片（工具、输入摘要、SDK 理由、允许一次 / 拒绝），一次性生效、不写持久规则；sidecar 重启、退出或启动失败会把未回答的卡片标为「已失效」，后台聊天收到请求会发通知。Review 的独立 sidecar 不经过这条通道。
- 右侧检查器的「Skills 与 MCP」页打开原生管理器，作用于当前聊天所属项目（无项目时为当前聊天）。Skills 只导入所选目录的 `SKILL.md` 指令快照，不导入脚本、hooks 或工具授权；变更在会话空闲后以同一 session resume 生效。MCP 支持配置、启停、状态与重连，工具调用仍被禁止；当前 SDK 无公开 MCP OAuth 登录 API。配置按项目作用域（无项目时按聊天）保存在 jijm 设置目录的 `capabilities/<scopehash>.json`，权限 0600。
- 侧边栏每台机器都有模板图标：后台预检 jijm-claude/codex/pi，缺失时显示警告；点开弹窗、点安装才写入目标机器的 $HOME/.config/herdr-core/templates/（hc 不展开 ~）。
- 右侧检查器默认收起：点聊天头部的检查器图标打开，内有 Git / Terminal / Files / Browser 四个图标页；左边界可拖宽，最多为窗口宽度的 60%，实际宽度达到 480 时切换工作区布局；窄窗口优先保留聊天宽度并收缩辅助面板。个人 Shell 在输入框下方展开内嵌抽屉。Git 只读展示当前项目（优先）或选中 Run 的 status / diff --stat / 最近 20 条 log（底部可「加载更多」，每次 +20、上限 200；行内是 short hash、subject 与相对时间），log 可点看 commit diff。status 顶部一行是**整个工作区**的 diff（staged + working tree 两段），与单文件、commit 三个选择互斥；仓库有多个 worktree 时头部出现 worktree 选择器，切换后以该目录重读全部区块（只读，机器仍由项目/Run 决定）。宽版支持有界多仓库发现/切换、worktree 与 history/diff 工作区。命令经 hc machine.exec 在目标机器执行。Git 页的 `Review` 是只读固定快照审查：范围可选工作区（HEAD→采集时工作区，含未跟踪）、仅暂存、单个提交（第一父提交→该提交，根提交用空树）和提交范围（共同祖先或两端直接比较）；采集后默认显示 Diff，可切换讲解 / 问题 / 关系，证据回到快照文件与行。分析必须点「分析」显式启动，使用独立 sidecar，禁止工具、MCP、插件与设置源，只读输入快照并返回结构化结果；失败或取消不影响 Diff。问题只能「添加到修复草稿」追加到快照所属聊天的现有草稿，不自动发送。快照只写应用私有缓存（每 owner 3 份、全局 8 份 / 32 MiB），「检查变化」只更新过期状态并保留旧快照。关系图只覆盖快照内 Go/JavaScript/Python 的直接 import / export-from 声明，模块名是字面量、不解析文件，不是调用图；JS/Python 使用有界词法扫描，遇到裸 `/`、`<`、模板插值或 f-string 等无法识别的语法时会跳过该版本全部关系并显示限制。
- Terminal 页用 hc framed attach（DATA / CREDIT / RESIZE / CLOSE）接上选中 Run 的终端，可直接输入；锁图标切到只读 observe（不发按键、不改尺寸）。本机与远端同一路径（`t7` / `box/t7`）。宽版可切换当前聊天/项目的 worker，并上下排列两个终端；最多两个并发 attach，每屏回滚缓存 2 MiB。收窄释放副连接，离开页签释放连接，不结束 worker。attach 握手超时与长连接生命周期分离；Terminal / Shell 断线重试保留原地址、机器和进程，不重建终端。
- Files 页支持文件名/内容搜索及 UTF-8 文本编辑，宽版并排显示导航和文档；普通浏览以选中 Run 的 cwd（优先）或项目 path 为根。聊天文件链接另按消息来源绑定机器与目录，目录导航不能越过所绑定的根。`.md` / `.markdown` 默认渲染排版后的只读预览（可滚动、可选择复制，正文与代码分别用正文/等宽字体，主题跟随全局），文档栏图标可切到源码编辑器；带行号的请求默认源码，打开或切换文件时重置默认，预览显示当前草稿的未保存修改。预览内标题锚点滚动到对应标题，http / https / mailto 交给系统，根目录内的相对文件链接经同一套脏稿保存/丢弃/取消流程打开，绝对路径与越界链接不动作；内嵌图片不加载，保留 alt 文本。目标机器需 Python 3，编辑上限 128 KiB；搜索最多 5000 项 / 16 MiB / 200 命中，使用固定排除规则、不读取 `.gitignore`。草稿仅存内存；保存做版本检查、锁和临时文件替换，但无法完全排除不遵守锁的外部写入竞争。图片本机直接读取，远端经 hc；目录列表虚拟化。
- 聊天中的 Markdown 文件链接、明确路径引用和已知文件工具条目可打开右侧原生 Files，支持绝对/相对路径、带空格的链接及 `path:line` / `#Lxx` 行跳；目标绑定产生消息的聊天/项目/机器。打开文件或 diff 都遵守脏稿的保存/丢弃/取消。文件条目去重；“本次工具改动”只按可靠 patch / 结构化结果逐次累计，“当前工作区差异”使用真实 Git numstat（暂存 + 未暂存，未跟踪文件用 no-index），分别提供 diff 图标；缺少可靠数据不显示计数。
- Browser 页用 mygo 自带 WebView，最多 8 个标签页：＋新建、×关闭，标签按顺序和当前页持久化；地址栏回车只加载当前标签页，宽版提供真实 `Page.OpenDevTools()` 入口，停靠方式由原生 WebView 决定。内置 `jijm_browser` 打开网页时优先复用空白标签页，否则新建；达到上限则在当前标签页打开并提示。拾取图标可选择顶层页面元素，将有界摘要作为不可信引用追加到当前草稿，保留原文、选区与附件，不自动发送；拒绝 iframe，Esc、导航或切聊天会取消。页面和系统开发者工具只在真实窗口里渲染。
- Shell 是**自己的终端**：输入框下方入口显示 `local` 或实际机器名，点击在 composer 下方展开终端抽屉，参与聊天列布局、不覆盖消息。每个项目（没有项目时每个聊天）连同解析后的目标（机器 + cwd）拥有独立会话；首次打开按项目（优先）或选中 Run 的机器/cwd 定目标，本机用 `$SHELL`（空则 `/bin/zsh`），远端解析自己的登录 shell。`jijm.shell=1` 与 `jijm.shell.scope=<16 位 hex>` 标记使它不进侧栏 Run 列表，并让之后的启动能按同一作用域找回它。切换聊天/项目/Run 只断开旧作用域的本地流，终端继续在 hc 后台运行；回到该作用域时按原地址重新 attach，期间退出的终端在恢复时显示退出状态。退出 jijm 同样只断开本地流、清空内存表，所有作用域的终端继续在 hc 运行；下次启动由同一 scope label 找回并重新 attach，不会另起一个。入口及顶部只描述当前作用域的机器/cwd，用状态点/图标、tooltip 区分待连接、连接中、已连接和断开。再次点击入口或小叉只隐藏并返回输入框，保留当前作用域的会话、目标、内容与后台重连；终端内普通 Esc 发送给终端；重开取得终端焦点。头部重启/关闭只作用于当前作用域并结束其终端；退出 jijm 不结束任何作用域的终端。
- 图片：composer 右侧有「添加图片」和「粘贴剪贴板图片」两个图标。文件选择器接受 PNG/JPEG/GIF/WebP，单张 ≤5 MB、总计 ≤10 MB，解码前检查宽×高 ≤40 MP；粘贴优先取图片，剪贴板只有文字时照常粘贴文字。输入框没有焦点时 Cmd+V 也能附加图片，后备链是 mygo → `osascript` → `pngpaste`（每个后备 3 秒）。assistant 回复里的本地 Markdown 图片和本地工具命令/结果里的绝对图片路径会显示缩略图（解码结果按路径 + 大小 + mtime 缓存，LRU 64 项 / 256 MiB）；图片来源绑定消息所属聊天，远端 Markdown 图片只显示图标与路径，远端工具图片不读本机同名文件。普通图片链接仍打开原生图片预览，远端经 hc 读取；历史回放的用户图片显示占位图标。
- 当前限制：Files 编辑/搜索有上述大小和数量边界；Git 只读，写操作交给 worker；Review 采集需目标机器 Python 3，关系视图不是调用图；Browser 只开本机 WebView；diff 每次最多 1 MiB / 2000 行；transcript 回放只读本机文件尾部 8 MiB；编码前先解析符号链接。真实 AI 分析、真实远端 hc 采集与真实窗口交互尚未验证。完整列表见 architecture 第 12 节。
- 设置：聊天头部的齿轮打开。可选模型（default/haiku/sonnet/opus/custom）、主题（system/light/dark）、通知开关，以及 hc / Node / sidecar 路径（都是只读输入框 + 文件选择器 + 自动检测 + 重置，不能手填）。界面、正文、终端字体分别通过可搜索的原生选择器选择本机字体（终端仅等宽），即时应用并持久化，各项可恢复系统默认；macOS 系统菜单及原生右键菜单受 mygo 接口限制，继续使用系统字体。模型替换空闲 sidecar，正在跑的 turn 到结束时才换；主题下一帧生效；hc 路径保存后立即重连；Node/sidecar 路径保存后提示重启 jijm 生效。
- 系统通知：聊天 turn 结束或 worker 的 blocked/error/done/lost/removed 状态变化可触发原生通知，仅在应用后台且开关与系统授权允许时自动投递；启动/重连快照、历史回放及重复事件不提醒。点击关联 chat/project/run，数据未加载时保留定位目标。设置提供状态、测试、刷新和系统设置入口，只有显式启用/测试会请求授权。macOS 需带 bundle identifier 的 `.app`（`mygo dev` / `mygo build`）；`go run` / 裸二进制不支持。测试显示“已提交”只表示系统接受请求，横幅仍受系统设置和专注模式影响；真实授权、横幅与 OS 点击回跳尚未实机验证。
- 项目 =（machine, path），machine 空即本机；列表存 hc doc `jijm.projects`（version CAS），侧栏按项目展示所属聊天，未绑定或归属失效的聊天列在「未分组」，worker 独立列在「运行」区；项目行可切换项目或直接新建所属聊天，管理入口支持新建、改名和删除项目；路径用目录选择器按所选机器浏览（本机/远端同理），确认后在目标机器上 `test -d` 校验。已有项目的路径可原地编辑（每行的文件夹图标）：machine 固定，路径仍是只读输入框 + 选择器；保存前在同一台机器上重新校验，写回走 doc 的 CAS 合并。路径变更后，cwd 仍在旧路径下的 worker 不再匹配该项目；绑定该项目的空闲 sidecar 立即以新 cwd resume 重启，正在跑的 turn 不打断，结束后再对齐。
- 选中项目后：新建 worker 默认用项目的 cwd / 机器并带 `jijm.project` 标签，cwd 同样用目录选择器；编排器 system prompt 注入项目契约；不属于项目的 run 只标警告；Git 面板优先绑定项目。
- 切换项目会选中该项目已有的 chat，没有时新建独立 chat/session；各项目保留自己的会话。原项目的 sidecar、正在执行的 turn 与待发送队列继续在后台运行，返回原 chat 恢复其消息、草稿和滚动位置；新项目不继承原项目的 session 或草稿。
- 多 chat：每个 tab 是独立会话，各有 sidecar、消息、草稿和 working 状态；元数据（id、title、session_id、project_id）存 hc doc `jijm.chats`，`active_chat` 存 settings；消息不持久化，但重启后会从本机 Claude transcript 回放：编排器及其 transcript 始终在本机，本机项目以项目 path、远端项目或无项目以 jijm 的 cwd 作为 sidecar 工作目录（只读尾部 8 MiB）。项目目录名按 CLI 规则编码：非字母数字→`-`、按 UTF-16 code unit（emoji 两个 `-`）、超过 200 截断并加 base36 hash，编码前先解析符号链接。回放失败只留一条提示；瞬时错误可在下次选中时重试，transcript 缺失则不再重试；已有 run 卡片不阻塞回放。
- 新建 chat 继承当前项目；切 tab 不中断后台 chat 的 sidecar；关闭 tab 只关该 chat 的 sidecar，worker 继续跑。worker 用 `jijm.chat` 标签归属，卡片只出现在所属 chat，无标签的 run 只在侧栏。
- chat 管理：侧栏 Bots/项目/chat 列表与 Runs 共用顶部过滤框（空格分词，所有词都要命中；Esc 清空）。chat 双击或右键重命名（≤64 字符），关闭图标/右键删除先弹确认，写明仍在运行的 worker 数；删除只移除该 chat 的消息、草稿与面板并关闭它的 sidecar，worker 保留在 hc。最后一个 chat 删除后自动新建默认 chat。项目删除同理；当前项目有 turn 在跑时拒绝。
- 聊天内搜索：Cmd+F 在任何焦点下打开聊天头部下方的查找栏。输入即匹配当前 chat 已渲染的行（用户/assistant/notice 文本、工具命令；工具结果只是悬浮提示，不参与匹配；大小写不敏感、纯子串；折叠组任一调用命中即算），计数 n/m，空查询不显示、无匹配 0/0。Enter 或 ↓ 按钮下一个、↑ 按钮上一个，两端循环并滚到匹配行。查找栏开着时切 chat 保留查询和各 chat 已选的匹配，改查询从第一个匹配重新开始。Esc 无论焦点在哪都关闭查找栏、清掉匹配与计数并保留查询供下次打开，焦点回到 composer。
- run 卡片的人工操作只作用于卡片自己的 run：刷新屏幕、发送消息（Enter 发送 / Esc 取消；blocked 时显示 hc 的原文，永不 `force`）、中断、结束（先确认）、移除（仅非 live；live 时禁用并说明先结束）、打开终端、Enter/Esc。会改变终端的操作完成后都用 `terminal.list` 对账。
- 聊天只走编排器；编排器通过 `Bash(hc:*)` 启停 worker，worker 卡片仍由 hc 事件实时更新。
