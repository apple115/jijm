# 会话级检查器隔离（右栏归属与 Computer 所有权）

日期：2026-11-10
状态：第一、二阶段均已实现

## 1. 背景

右栏 inspector 目前是全局唯一的：

- 开关在 `gitPanelState.open`，tab 与宽度在 `inspectorState`。
- 切会话只替换聊天镜像（`selectChat` → `loadActiveMirror`），检查器不参与。
- 结果是 A 会话的 Computer 镜像留在 B 会话下；`computerAdoptSharedMirror` 还会让 B 接管 A 的镜像。
- 后台会话的 MCP 工具会抢占当前可见面板，并且不看发起会话。

这会把“某个会话正在看的东西”错误地展示给另一个会话，也让后台 agent 的
Browser/Computer 操作直接改变当前会话的可见状态。

## 2. 目标

1. 检查器面板状态按会话保存与恢复；会话切换时右栏跟着绑定。
2. Git/Files 仍按项目/选中 run 共享：同一项目内切换会话保持，不重复加载。
3. Terminal/Capabilities 属会话，切换后重新绑定内容。
4. Browser 属会话：每个会话有自己的标签页、选中 tab 与地址栏；后台操作只写
   发起会话的 tab，不改变可见 tab。
5. Computer 有明确的会话 owner：切换会话只关界面，owner 的采集继续。
6. 后台工具的 mirror / browser_open 不抢占当前可见面板。
7. 显式关闭、删除会话、手机镜像等路径不误停别人的采集。

## 3. 非目标

- 不持久化面板开关/tab 到设置或 `jijm.chats`；只在进程内按会话保存。
- 不改 Git/Files 的数据归属与加载协议。
- 不改手机 Computer 的镜像协议与 manager 生命周期。
- 不重构 inspecter 宽度、快捷键或现有视觉。

## 4. 状态模型

### 4.1 会话面板状态

`inspector.go`：

```go
type chatPanelState struct {
    open       bool
    tab        inspectorTab
    remembered bool
}
```

`chatState` 增加：

```go
panel chatPanelState
```

- `remembered == false`：会话还没有被访问并离开过，属于“首次进入”。
- `remembered == true`：离开该会话时保存的 `open`/`tab` 原样恢复。

全局 `gitPanelState.open` 与 `inspectorState.tab` 继续作为**当前会话的镜像**。
所有现有读取点（视图、快捷键、终端、Files、Git 加载）不用改。

### 4.2 Computer 所有权

`computerPanelState` 增加：

```go
ownerChatID string
```

- `ownerChatID == ""`：旧路径、手机路径或尚未认领；当前会话可以认领。
- `ownerChatID == activeChatID`：当前会话拥有镜像，可显示帧、可输入。
- 其它值：镜像属于另一个会话；当前会话不显示帧、不接受输入，只看到窗口列表
  与一行「「会话名」正在镜像」提示。

## 5. 归属矩阵

| 面板 | 归属 | 切换会话时 |
| --- | --- | --- |
| Git | 项目 / 选中 run | 同项目保持；跨项目由现有 `syncGitPanel` 重载 |
| Files | 项目 / 选中 run | 同项目保持；跨项目由现有 `syncFilesPanel` 重载 |
| Terminal | 会话（跟随选中 run） | 面板关闭则停流；面板打开则重绑 |
| Capabilities | 会话 | 面板打开则按新会话重新加载 |
| Browser | 会话（每会话 tab） | 恢复该会话最后选中的 tab；没有 tab 则空态 |
| Computer | 会话 owner | 只关界面；owner 的采集继续 |

## 6. 保存、恢复与继承

### 6.1 保存

`stashActiveMirror` 追加：

```go
c.panel = chatPanelState{open: a.git.open, tab: a.inspector.tab, remembered: true}
```

### 6.2 恢复

`loadActiveMirror` 在 `activeChatID` 真正切换后调用 `applyChatPanel(c, prev)`：

1. `c.panel.remembered` 为真：恢复 `open`/`tab`。
2. 否则按“新会话首次进入”规则继承：
   - 离开的 tab 是 Git 或 Files；
   - 离开时面板打开；
   - `prev` 与新会话项目相同。
   三者同时满足才继承 `open` 与离开的 tab。
3. 否则关闭。

关闭时保留 tab 的合理缺省（Git）；下次显式打开仍走现有
`toggleGitPanel`，它本来就会回到 Git。

### 6.3 打开时的副作用

设置 `a.git.open` 与 `a.inspector.tab` 后：

- 打开：调用 `refreshInspectorBinding()`，按 tab 直接执行激活副作用：
  - Terminal → `syncTerminalPanel()`
  - Files → `ensureFilesLoaded()`
  - Computer → `computerRefresh()`
  - Capabilities → `openCapabilities(a.capabilities.tab)`
  - Browser → `browserBindChat`，恢复该会话的 tab 与地址栏
  - Git → 保持现有 `selectChat` 后的 `syncGitPanel()`
- 关闭：`stopTerminal()`，并只清界面状态；不 reset 共享的
  Git/Files/Computer 数据。

`refreshInspectorBinding` 必须绕过 `selectInspectorTab` 的“同 tab 提前返回”，
因为会话变了、内容必须重绑。

## 7. Computer 所有权流程

### 7.1 选择窗口

新增：

```go
func (a *App) computerSelectWindowFor(chatID string, windowID uint32)
```

- 桌面窗口选择器传 `activeChatID`。
- MCP mirror 传发起会话。
- 先设置 `ownerChatID`，再走现有 Mirror 流程。

`computerSelectWindow(windowID)` 保留为传 `activeChatID` 的薄包装。

### 7.2 认领

`computerAdoptSharedMirror`：

- `ownerChatID` 非空且不等于 `activeChatID`：不认领。
- `ownerChatID` 为空：认领并把当前会话记为 owner（兼容手机/旧路径）。

`computerPanelShowingMirror` 增加：

```go
(a.computer.ownerChatID == "" || a.computer.ownerChatID == a.activeChatID)
```

`computerInput` 只在 `computerPanelShowingMirror()` 为真时工作。
`computerSyncFrame` 在 owner 是别人时不更新画面。

### 7.3 切会话

切会话不调用 `hideComputerPanel` / `stopComputerMirror`。owner 的采集继续。
当前会话不是 owner 时：

- 清掉本面板的绘制（bitmap/frameSeq/view），不碰 manager；
- 打开 Computer tab 时显示窗口列表（头部选择器）与一行
  「「会话名」正在镜像」；
- 选择窗口即把所有权转给当前会话。

### 7.4 离开 tab / 关闭列

`selectInspectorTab` 离开 Computer、`toggleGitPanel` 关闭列时：

- `activeChatID == ownerChatID`（或 owner 为空）：按原逻辑停采集。
- 否则：只清本会话绘制，不 reset 共享帧和窗口列表。

`mobileMirror` 存在时任何路径都不停 manager，沿用 `hideComputerPanel`
现有的手机分支。

### 7.5 删除会话

`forgetChatPanels` 中若 `ownerChatID == c.meta.ID`：

- 清空 owner；
- 无手机观看时停止采集；
- 有手机观看时保留 manager（手机流不受影响），只清桌面绘制。

## 8. 后台工具

### 8.1 Computer mirror

`computerToolMirror(chatID, ...)`：

- 总是执行 `manager.Mirror`，所有权转给发起会话。
- UI 线程里只有 `chatID == activeChatID` 才打开列并选中 Computer。
- 否则只写发起会话的 `panel = {open: true, tab: Computer, remembered: true}`，
  不碰当前可见面板。

### 8.2 browser_open

`openBrowserURLFor(chatID, url)`：

- 在该会话自己的 active tab 上加载 URL；tab 已有页面时新建（每会话上限 8），
  到上限则在当前 tab 打开并提示。
- 只有 `chatID == activeChatID` 才打开列并选中 Browser。
- 否则只写该会话的 panel 与 tab，不改变可见 tab 与地址栏。
- 非法 URL 的错误写入该会话的 tab，展示保持现有行为。

`openRunTerminal`、`openChatFile`、`openCapabilities` 是用户显式动作，
保持强制打开。

### 8.3 Browser 每会话标签页（第二阶段）

`browser_panel.go`：

- `browserTab` 增加稳定 `id` 与 `ownerChatID`；`browserPanelState` 增加
  `activeByChat map[string]string`（会话 → tab id），以及 `boundChatID` /
  `boundTabID` 记录地址栏当前对应的会话与 tab，避免无关的打开覆盖正在输入的地址。
- `browserTabsFor(chatID)` 只返回该会话拥有的 tab；`browserActiveTabFor(chatID)`
  返回该会话最后选中的 tab，没有则 nil（面板显示空态）；`browserActiveTab()`
  是当前会话的版本，现有视图与快捷键调用点语义不变。
- `browserSelectTab(tab)` 把选择记录到 tab 所属会话；只有当前会话的 tab 会更新
  地址栏并激活页面。若该 tab 已经是记忆中的选择但还没有 page（恢复快照后的
  情形），再次选中仍会创建并加载它的页面，而不是提前返回。
  `browserEnsureTab(chatID)` 在没有 tab 时创建空白 tab。
- MCP `browser_request` 走 `browserToolFor(ctx, chatID, ...)`，读取发起会话的
  active tab；除打开外的操作在该会话没有 tab 时返回 `errBrowserNoPage`，且从不
  切换可见 tab。
- 切换会话时 `applyChatPanel` / `refreshInspectorBinding` / `selectInspectorTab`
  调用 `browserBindChat`：绑定该会话的 tab，地址栏从该 tab 的 `url` 恢复，
  无 tab 时清空。标签条只渲染当前会话的 tab。
- `forgetChatPanels` 调用 `closeBrowserTabsFor` 关闭被删会话的全部 tab 并清理
  `activeByChat`；browser pick 的完成校验要求请求的 tab 仍属于发起会话。
- 持久化在 `BrowserTabs` / `BrowserTab` 之外增加 `browser_tab_entries`
  （`{id,url,owner}`）与 `browser_active`（会话 → tab id）。恢复时保留 id 与
  owner；旧文件没有 entries 时按其 URL 列表恢复为无主 tab，由第一个打开
  Browser 的会话认领，并沿用旧 `BrowserTab` 作为该会话的初始选择。

### 8.4 显式关闭

仍走 `toggleGitPanel`：

- reset Computer 的分支必须先检查 owner，只有 owner 是当前会话才
  `stopComputerMirror` / `resetComputer`。
- Terminal 只影响当前会话流。
- Git/Files 项目共享保持。

## 9. 测试计划

新增覆盖：

1. 切会话保存/恢复 `open` + `tab`，切回还原。
2. 新会话同项目继承 Git/Files；跨项目关闭；无记录且离开 tab 非 Git/Files 时关闭。
3. Computer：
   - B 不接管 A 的镜像；
   - B 的输入不生效、不同步 A 的帧；
   - 切回 A 恢复实时帧。
4. 后台 computer mirror 不打开当前面板，只更新发起会话 panel。
5. Terminal：切到面板关闭的会话时流停止；切回 Terminal 会话重绑。
6. Browser：A 的页面在 B 下不可见，B 的空态、自己的页面，切回 A 恢复 tab 与
   地址栏。
7. 后台 `browser_open` 只创建或更新发起会话的 tab，不改变可见 tab 与检查器；
   访问该会话时页面已就绪。
8. MCP read / navigate 命中发起会话的 tab，另一个会话的页面不受影响；没有 tab
   的会话返回 `errBrowserNoPage`。
9. 删除 B 关闭其全部 tab，A 的 tab 与选中页面不受影响。
10. 每会话上限 8 个 tab，互不影响。
11. 持久化 round-trip 带 id/owner 与 `browser_active`；旧快照无 owner 时恢复为
    无主，由第一个打开 Browser 的会话认领。
12. 恢复快照后直接选中「当前已记住的 tab」仍会创建 page 并加载该 tab 的 URL，
    地址栏同步为该 URL。

现有必须保持通过：

- `TestComputerPanelLeavingTheTabStopsTheMirror`
- `TestComputerToolMirrorResolvesWindows`
- `TestInspectorCapabilityTabFollowsActiveChat`

## 10. 验收与风险

- 先记录基线：`go test ./internal/app/...`。
- 实现后跑 `go test ./internal/app/...` 与受影响的其它包。
- 原有失败不得算作本次引入。
- 不 commit、不构建/安装 `jijm.app`（应用正在被使用）。

已知风险：

- Browser 的页面按会话常驻进程内，直到会话删除或应用退出；每会话上限 8 个
  tab，总页面数随会话数增长。
- 后台 `browser_open` 只影响发起会话的 tab；重定向与非 http(s) 错误也只落在
  该会话的面板里。
- 面板开关/tab 状态只存在内存中，重启后回到关闭；Browser 的 tab、id、owner 与
  每个会话的选中 tab 仍按设置持久化。
- 手机观看与桌面 owner 同时存在时，手机路径以空 owner 认领，避免把手机流
  绑死在某个会话上。
