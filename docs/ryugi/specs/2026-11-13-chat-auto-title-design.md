# Chat 自动标题（首轮一次）设计

- 日期：2026-11-13
- 状态：已下线（2026-12-09 整体移除自动标题；本文仅存档设计过程）
- 范围：sidecar / Go 编排器 / 本地优先同步；不改远程协议和 iOS UI

## 1. 背景与目标

Claude Code 在终端里会用 OSC 0 把会话标题写成 `✳ <title>`，来源优先级是
「自定义名 > AI 生成标题 > agent title > Claude Code」。jijm 的 chat 不走
PTY：Go 启动 Node sidecar，sidecar 用 `@anthropic-ai/claude-agent-sdk`
的 `query()` 走 stdio JSON。所以终端标题这条通道对 chat 不可用。

目标：chat 的**第一轮成功结束后**，用 Claude Code 自己的标题生成器生成一个
短标题，写入 `Chat.Title` 一次，之后固定不变。侧栏、tab 标题、通知和 iOS
列表都沿用现有展示与同步路径。手动重命名永远优先。

## 2. 非目标

- 不做随话题持续更新的“终端式”标题。
- 不新增 iOS/远程协议方法；标题继续通过 `jijm.chats`、workspace 文档和
  chats snapshot 传播。
- 已有 chat 永不自动改名；只有本功能上线后新建的 chat 参与自动标题。
  不做资格迁移，也不批量回填。
- 不把 jijm 的手动改名同步成 Claude 的 custom-title（后续可做）。
- 不改变首条消息 24 字的现有兜底行为；生成失败时保持该行为。

## 3. 调研结论（已在本机验证）

- sidecar 依赖 `@anthropic-ai/claude-agent-sdk` **0.3.312**，其 bundled CLI
  为 **2.1.312**。
- SDK 消息流不携带 AI 标题：`SDKSystemMessage.init` 没有 title 字段，
  `SDKMessage` 联合类型里也没有标题消息。CLI 内部的
  `system/session_title_changed` 只携带自定义名（`/rename`、`--name`），
  不带 AI 标题。
- headless/SDK 模式不会自动生成 AI 标题：本机 495 个会话中 249 个有
  `"type":"ai-title"`，但 69 个 jijm sidecar 会话中为 0。因此“读会话 JSONL
  捡标题”在本场景不可行。
- 可用能力（运行时存在，但未写进 `sdk.d.ts`）：
  - `query()` 返回的实例有
    `generateSessionTitle(description, {persist?: boolean}) -> Promise<string>`，
    底层 control request 为 `generate_session_title`，返回 `{title}`；
    `persist: true` 会写入会话。
  - 同一实例有 `renameSession(title, sessionId) -> Promise<void>`。
  - `getSessionInfo(sessionId, {dir})` 已导出；`SDKSessionInfo` 有
    `summary`、`customTitle`、`firstPrompt`。0.3.312 运行时
    `customTitle` 字段取 `customTitle || aiTitle`。
- 这些是内部 API：升级 SDK 必须复查，调用处要 feature-detect 并静默降级。

## 4. 方案

### 4.1 sidecar 协议

新增一个顶层帧：

```json
{"type":"title","title":"生成的标题","session_id":"...","source":"generated"}
```

- `start` 命令增加 `auto_title: true|false`。只有为 true 的 chat 才恢复或
  生成标题；false 时 sidecar 完全不碰标题。
- `source` 取值：`generated`（本轮新生成）或 `existing`（resume 时从会话
  元数据恢复）。
- 该帧是 best-effort：生成失败、超时或不支持时不发帧，也**不**发 error，
  不影响 turn 和 `turn_end`。

Go 侧 `internal/claude.Message` 增加：

```go
Title  string `json:"title,omitempty"`
Source string `json:"source,omitempty"`
```

并更新 `Type` 的注释列表。

### 4.2 sidecar 行为（`sidecar/main.mjs`）

从 SDK 额外导入 `getSessionInfo`。每次 `start` 重置一份标题状态
（首个用户文本、恢复 promise、是否已请求、尝试次数、是否已发送）。
`cmd.auto_title` 不为 true 时，下面的第 2、3 步整体跳过：不恢复、不生成。

1. `turn` 命令：若这是本进程第一次收到非空 `text`，记下来。
2. `system/init` 拿到 `session_id` 后，异步调用
   `getSessionInfo(session_id, { dir: options.cwd })`：
   - 若 `info.customTitle` 非空，说明会话已有标题（自定义或 AI），
     立即发 `source: "existing"` 的 title 帧并标记已发送。
   - 保存 `info.firstPrompt`，供 resume 后生成时使用。
   - 失败静默忽略。
3. 每个 `result`（且 `is_error` 为假）之后，若尚未发送、尚未请求、
   尝试次数小于 3：等待第 2 步的恢复 promise 完成，再次检查未发送后，
   调用
   `session.generateSessionTitle(description, { persist: true })`，
   用现有的 `withTimeout(..., controlTimeoutMs, ...)` 包裹。
   - `description` 取本进程首个用户文本；为空则取 `info.firstPrompt`；
     仍为空则跳过。截断到 4000 字符。
   - 成功且标题非空：发 `source: "generated"` 的 title 帧，标记已发送。
   - 失败、超时或返回空/纯空白标题：尝试次数加一，清掉“请求中”，
     等下一个成功 result 重试；只写 stderr，不发 error 帧。
4. 调用前检查 `typeof session.generateSessionTitle === "function"` 和
   `closing`；`turn_end` 不等待标题生成。

不修改 `includePartialMessages`、权限、MCP 或任何现有帧。

### 4.3 Go 行为

`internal/app/orchestrator.go` 的 `onClaudeFor` 增加：

```go
case "title":
    a.onChatTitle(c, m)
```

`onChatTitle`（建议放在新文件 `internal/app/chat_title.go`）：

1. 资格校验：`c.meta.AutoTitle` 为 false 时直接返回。旧 chat 即使收到
   title 帧也不改名（同时防御 sidecar 误发或旧版本残留）。
2. 会话校验：`m.SessionID` 与 `c.meta.SessionID` 都非空且不相等时忽略，
   防止旧 sidecar 的迟到帧。
3. 规整：`truncateRunes(cleanName(m.Title), maxChatTitleRunes)`；为空则忽略。
4. 与当前标题相同则直接返回。
5. **可替换判定**（关键取舍）：仅当满足其一才应用——
   - `isDefaultChatTitle(c.meta.Title)`（`chat N` 或空）；
   - `c.meta.Title` 等于“派生标题”。派生标题定义为：`c.items` 中第一条
     `ChatUser` 且文本（trim 后）非空的行的 `shortChatTitle(Text)`；
     若没有这样的行，或 `c.items` 尚未加载/不完整，则视为不可替换
     （安全地放弃），与 `deriveHistoryTitle` 的跳过规则一致。
   若除 `c.meta` 外还能从 localDocs 的 workspace 投影同步读到该 chat 的
   当前标题，则两个来源任一不可替换就忽略（见 5 的跨副本说明）。
   否则视为人工命名，忽略。
6. 应用：写 `c.meta.Title`；`source == "generated"` 时把
   `c.meta.Updated` 设为当前毫秒，`existing` 不改时间；调用 `saveChats()`。
   不调用 `noteUsed()`；不改 iOS 展示逻辑；`AutoTitle` 字段见 4.4。

标题变更经 `localdocs.go` 现有的 title diff 生成 `chat.upsert`，进入
workspace LWW 同步；iOS 通过现有 chats snapshot / 文档同步自动看到。
远程 chat 的 sidecar 在 host 上运行，写入 host 的 workspace 文档，同样同步。

### 4.4 资格字段与来源判定

用户已明确：旧 chat 永不自动改名，只有功能上线后新建的 chat 参与。实现
需要一份跨重启、跨同步的“这个 chat 是否参与”标记：

- 在 `Chat` / `doc.ChatMeta` 增加 `AutoTitle bool`（JSON `auto_title`）。
  用户新建 chat 时置 true；旧文档里的行没有这个字段，解码为零值 false，
  正好等于“旧 chat 不参与”，不需要迁移。
- 不用创建时间 cutoff：本机与远端 host 的构建时间、时钟偏差、升级先后
  都不可靠。
- `AutoTitle` 只在创建时写一次，之后不变，不需要额外的 LWW 字段 stamp；
  upsert payload 用 `*bool`，缺省表示“不改这个字段”。
- sidecar 的 `start` 命令带上 `auto_title`；false 时完全不恢复、不生成，
  省掉旧 chat 的一次模型调用。Go 侧仍做资格校验，防止误发。

来源判定仍然不加 `TitleSource` 字段：现有自动标题只有“首条消息 24 字”
一种，可从首条用户行重新算出；其余非默认标题都按人工命名处理。已知局限：
如果人工把 chat 改名成与首条消息派生标题**逐字相同**，随后的自动标题仍会
替换它。概率极低，记录在案。

iOS/远程协议不需要展示这个字段；host 用它在应用标题前做判定。若 iOS 的
文档模型在整表重写时会丢弃未知字段，则需要在 `DocCore` 的 ChatMeta 里补上
该字段（实现时验证一次手机同步往返）。

## 5. 边界与失败行为

- 旧 chat（`AutoTitle == false`）：任何轮次都不恢复、不生成、不改名。
- 新 chat（本功能上线后创建，`AutoTitle == true`）：首轮成功 result 后生成
  一次；resume 时只恢复已有标题。
- 首轮是纯图片、且 `firstPrompt` 为空：跳过生成，保留 `chat N` 或现有兜底。
- resume 且会话已有标题：只恢复，不重新生成。
- sidecar 重启但会话无标题：下一个成功 result 后重试生成，每进程最多 3 次。
- 人工在 sidecar 启动前已改名：生成仍可能发生一次，但 Go 判定不可替换而忽略。
- SDK 升级后内部方法消失或 control request 被拒：sidecar 静默跳过，行为退回现状。
- 生成标题超过 64 runes：按人工改名同规则截断。
- 标题语言跟随对话语言，不做额外翻译。
- sidecar 在 `result` 后异步生成标题，而 `turn_end` 可能触发
  `syncChatModel` / `alignChatProject` 重启 sidecar。旧 sidecar 的迟到
  title 帧会被现有 generation guard 丢弃；新 sidecar 会在下一个成功
  result 后重试。为保留这一帧而改动 reader loop 不值得，接受偶尔少一次
  标题生成、由后续轮次补上。
- 远端 chat：host 在应用标题前，除 `c.meta.Title` 外还会尽量读取
  workspace 文档投影中的当前标题；但另一副本的改名 op 若仍在同步途中，
  LWW 仍可能让生成标题覆盖人工名。iOS 没有改名入口，改名只发生在本机桌面，
  窗口很小；记录为已知局限，不为它引入新的冲突协议。

## 6. 改动文件

- `sidecar/main.mjs`（auto_title 门控、恢复/生成、title 帧）
- `internal/claude/claude.go`（Message 字段、start 选项与注释）
- `internal/app/chats.go`（Chat.AutoTitle；用户新建 chat 时置 true）
- `internal/doc/workspace.go`（ChatMeta.AutoTitle、upsert payload）
- `internal/app/localdocs.go`（新行写入、投影；必要时 diff）
- `internal/app/orchestrator.go`（title case、启动时传 auto_title）
- `internal/app/chat_title.go`（新增，资格/会话/来源判定与应用）
- `internal/app/chat_title_test.go`（新增）
- `internal/claude/claude_test.go`（帧解析，如有现成测试文件则并入）
- `internal/app/chats_test.go` / `localdocs_test.go`（字段与同步）
- `docs/architecture.md` 4.7（标题规则、AutoTitle、title 帧）
- `ios/`：预计不改；若文档模型丢弃未知字段，补 `DocCore.ChatMeta.AutoTitle`

## 7. 测试与验收

单元测试（Go）：

- `title` 帧能解析，`source`、`session_id`、`title` 正确。
- 默认 `chat N` 被生成标题替换，`Updated` 更新，`saveChats` 触发。
- 首条消息派生标题被替换。
- 人工改名后的标题不被替换。
- `session_id` 不匹配的帧被忽略。
- 空标题、纯空白、超长标题的处理。
- `source: "existing"` 不更新 `Updated`。
- 旧 chat（`AutoTitle=false`）收到 title 帧不改名。
- 新 chat（`AutoTitle=true`）的默认标题被替换。
- `AutoTitle` 经 `jijm.chats` 保存/加载、workspace 新行与 upsert 往返后保持。
- 所有“用户新建 chat”的入口都置 true；旧文档补默认标题的路径保持 false。

sidecar 验证（不提交脚本）：

- 用临时目录和临时会话跑一次 `query`，调用
  `generateSessionTitle("...", { persist: true })`，确认返回非空标题，
  并确认会话 JSONL 出现 `"type":"ai-title"`。这一步验证内部 API 在
  0.3.312/2.1.312 上真实可用。

整体验收：

- `go test ./...` 通过。
- 构建并按项目惯例本地签名、安装到 `/Applications`。
- 新建 chat 发一条消息：侧栏标题从 `新会话` 变为生成的标题；重启后保持。
- 升级前创建的 chat 继续对话：标题保持不变。
- 手动改名后再等后续轮次：标题不被覆盖。
- iOS 聊天列表能看到同一标题（现有同步路径，无需新协议）。

## 8. 风险

- **内部 API 不稳定**：`generateSessionTitle` 未类型化，SDK 升级可能移除或改签名。
  版本已 pin 在 0.3.312；实现必须 feature-detect，失败静默。
- **额外模型调用**：每个 chat 一次标题生成调用，成本很小但真实存在；只在
  首轮成功后触发，最多 3 次尝试。
- **control request 在 headless 下被拒**：sidecar 验证步骤先证实；若被拒，
  本方案退回现状，不阻塞其它工作。
- **标题生成延迟**：异步到达，侧栏可能在首轮结束后几秒才变化；不阻塞 turn。

## 9. 已定的决定

用户已定：

- 首轮结束后生成一次，之后固定；不做持续更新。
- 旧 chat 永不自动改名；想要自动标题就新开 chat。

本次设计中的实现取舍（我的判断，可推翻）：

- 用持久 `AutoTitle` 布尔字段标记资格，不用创建时间 cutoff。
- 手动改名永远优先，用可替换判定实现，不新增 `TitleSource` 字段。
- sidecar 在 `auto_title=false` 时完全不恢复、不生成；Go 仍做资格校验。
- 只恢复 `customTitle` 非空的会话标题（0.3.312 运行时包含 AI 标题）。
- `generated` 更新 `Updated`，`existing` 不更新。
- 生成失败静默降级，最多 3 次尝试；返回空/纯空白标题也算失败。
- 不回填历史 chat。
- 自动标题的迟到帧不做特殊路由，接受 generation guard 丢弃，由后续轮次补。
- 应用前尽量比较 workspace 投影中的当前标题；跨副本同步途中的改名竞态
  接受为已知局限。
- 派生标题取第一条非空文本用户行，跳过纯图片行。

## 10. 留给 builder

- sidecar 内部状态的具体组织与 promise 编排。
- Go 测试夹具的选择（复用现有 `onClaudeFor` 测试方式）。
- 标题生成失败时 stderr 日志的具体文案与是否加调试开关。
- 是否把 `onChatTitle` 放进新文件（建议是）。
- 找出所有“用户主动新建 chat”的入口并置 `AutoTitle=true`；旧文档补默认
  标题的迁移路径必须保持 false。
- 验证 iOS workspace 文档同步往返是否保留 `auto_title`；不保留则补模型字段，
  但不需要 UI 改动。
- 确认 `saveChats` 三方合并不会把旧 chat 的 false 覆盖成 true 或反向。
