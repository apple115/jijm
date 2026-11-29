# Pi Agent 接入报告

日期：2026-11-28
状态：已接入聊天引擎，单元测试与真实 Pi 1.6.0 联调通过；改动未提交。

## 一句话

jijm 的聊天引擎从 **Claude Code / agy / Codex** 扩展到 **Claude Code / agy / Codex / Pi**。Pi 使用官方 `pi --mode rpc` 长驻进程，支持会话恢复、流式文本、工具卡片、图片、模型切换、思考等级和中断；桌面聊天与 iOS host 的引擎选择都已接上。

> `pi` 之前已经作为 hc worker 模板存在（`jijm-pi`）；这次补的是“直接和某个 Pi 聊天”的引擎路径，和 Claude Code / agy / Codex 同级，不需要经过 hc worker 模板。

## 怎么接的

### 协议

Pi 1.6.0 自带 RPC 模式：stdin/stdout 上的一条条 JSON（JSONL），一个进程长期存活。

- 启动：`pi --mode rpc`
- 恢复会话：`--session-id <id>`
- 初始模型：`--model <provider>/<model>`（Pi 支持 `provider/model`，model id 本身带 `/` 也可以）
- 思考等级：`--thinking off|minimal|low|medium|high|xhigh|max`
- 系统提示：`--append-system-prompt <jijm 的编排提示>`
- 权限模式为“跳过权限”时追加 `--approve`，允许加载项目 `.pi` 资源；“自动”不覆盖 Pi 自己的项目信任设置。

新增文件 `internal/chatengine/pi.go`，实现 `Engine` / `Session` 接口：

| Pi RPC 事件/命令 | jijm 事件 |
|---|---|
| `get_state` | `SessionReady`（session id）+ `ModelCurrent` |
| `get_available_models` | `ModelList` |
| `message_update.assistantMessageEvent.text_delta` | `TextDelta` |
| `text_end` / `message_end` | `TextFinal`（同一 reply id，替换流式行） |
| `tool_execution_start` | `ToolStart`（`bash`→`Bash`，`read`→`Read` 等） |
| `tool_execution_end` | `ToolEnd`（提取 content 文本作为摘要） |
| `agent_settled` | `TurnEnd`（`aborted` / 错误映射为失败或取消） |
| `abort` | `Stop` |
| `extension_ui_request` 的 dialog | 自动回 `cancelled`，避免聊天被没有 UI 的扩展弹窗卡死 |

会话按聊天保存：jijm 把 Pi 的 `sessionId` 存进现有的 `chat-engines.json`，和 Codex/agy 共用切换、恢复、handoff 逻辑。切回 Pi 时恢复它自己的原生会话；切换时“携带近期对话”仍然生效。

### 模型与思考等级

Pi 的模型目录按 `provider/id` 作为唯一值，例如 `magpie/auto/deepseek-v4.1-flash`。模型列表会读取 `reasoning` 和 `thinkingLevelMap`，按 Pi 自己的 `getSupportedThinkingLevels` 规则生成可选思考等级：

- 普通推理模型：`off, minimal, low, medium, high`
- `thinkingLevelMap` 显式映射的：再出现 `xhigh` / `max`
- 映射为 `null` 的等级隐藏

当前模型标记为默认项；不选模型就是 Pi 配置里的默认模型。

### jijm 内部改动

- `internal/model/engine.go`：新增 `Pi` 引擎 id 和显示名 `Pi`
- `internal/chatengine/`：新增 `pi.go`、`pi_test.go`；`OpenNativeSession` 分发到 Pi；模型刷新支持 Pi
- `internal/app/`：引擎选择列表、引擎识别、切换校验、模型/思考等级 catalog 判断、模型错误展示、会话能力、底部引擎标签
- `internal/mobilehost/session.go`：iOS host 的引擎列表、`pi` 识别、模型/思考等级、忙碌时延迟重启设置
- 顺带修了一个 host 侧问题：以前非 Claude 引擎在模型为空时会继承全局 Claude 模型 id；现在只有 Claude 继承，Pi/Codex 保持各自的默认模型

## 功能

- 聊天内切换引擎，历史保留，每个引擎保留自己的原生会话
- Pi 原生会话恢复（`--session-id`）
- 流式回复、工具开始/结束卡片、图片输入
- 模型列表与切换；每个模型的思考等级列表
- 停止按钮发送 `abort`
- 自动标题沿用现有 Claude 一次性标题生成
- iOS host 的引擎选择、模型、思考等级、切换后重启
- 错误路径：prompt 被拒绝、进程中途退出、模型列表失败、扩展对话框

## 测试

### 自动测试

新增：

- `TestPiResumesSessionStreamsTextAndModels`：启动参数、`get_state` 恢复、模型目录、流式与最终文本、图片
- `TestPiFlushesTextAroundToolsAndMapsNames`：文本在工具前收尾、`bash`→`Bash`、工具输出提取
- `TestPiStopAbortsAndReportsCanceled`：`abort` 后 `TurnEnd(Canceled)`
- `TestPiCancelsExtensionDialogs`：扩展 `confirm` 自动取消，不挂死
- `TestPiPromptFailureEndsTurn`：prompt 被拒绝 → 失败 turn
- `TestPiRejectsTurnsAfterProcessExit`：进程退出后发送返回 `ErrClosed`
- `TestChatEngineSwitchSupportsPi`：桌面聊天可切到 Pi，标签和选项存在
- `TestRuntimeEngineAcceptsPi`：iOS host 识别 `pi`

真实 Pi 联调（需要本机 Pi 和可用的 provider，默认跳过）：

```bash
JIJM_PI_LIVE=1 go test ./internal/chatengine -run TestPiLive -v
```

结果：

- `TestPiLiveTurn`：约 2s 通过，真实返回 `pi-live-ok`
- `TestPiLiveToolTurn`：约 4s 通过，真实执行 `bash`，工具输出包含 `pi-tool-ok`
- `go test -race ./internal/chatengine -run TestPi`：通过

### 全量测试

```bash
go build ./...          # 通过
go vet ./...            # 通过
go test ./internal/chatengine ./internal/mobilehost  # 通过
```

`go test ./...` 仍有 3 个与本次改动无关的失败：

- `internal/app/TestAssistantMessagePreviewsAMachineImage`：剪贴板读取 3 秒超时（本机环境问题，未触及剪贴板代码）
- `cmd/jijm-remote-fixture/TestFixtureBotChatsCarryRole`：`scroll-lab` fixture 的 `bot_id` 断言（已知的旧 fixture 问题）
- `internal/remote/TestTunnelFirstStreamUsesTunnelBudget`：QUIC 隧道拨号超时（网络环境）

`make archcheck` 在当前工作区仍报 `internal/layerfs` 未注册 layer（layerdep），这是工作区里已有的 LayerFS 改动，不是 Pi 接入引入的。

### UI

- `TestComposerEngineSelectorShowsCurrentEngineAndSwitches` 通过，引擎面板会列出 `Pi` 并可选中。
- 尝试用 `go run .` 启动真实窗口并 `screencapture`，但当前 `go run` 二进制没有屏幕录制权限，截图是全黑，所以没有把真实窗口截图作为证据。明早实际界面需要你亲自看一眼。

## 明早怎么验

先退出正在运行的旧 jijm，再：

```bash
cd /Users/apple115/Develop/jijm
go run .
```

建议按这个顺序看：

1. 打开一个聊天，点输入框下方的引擎标签，选 `Pi`
2. 发一句普通消息，看流式回复
3. 让它执行一个 bash 命令，看工具卡片和输出
4. 切换模型、切换思考等级，各发一轮
5. 点停止，确认长任务被中断
6. 切回 Claude 再切回 Pi，确认历史在、Pi 会话继续
7. 如果 host 也更新了，在 iOS 上确认引擎列表出现 `Pi`

Pi 本身的登录/模型配置先用 `pi` 交互式确认；如果 provider 报错，先用 `pi /login` 或检查 `~/.pi/agent/models.json`。

## 明早可以顺手调的旋钮

- Pi 在引擎列表里的顺序：`internal/app/chat_engine.go` 的 `chatEngineChoices`
- “跳过权限”是否继续映射为 `--approve`：`internal/chatengine/pi.go` 的 `Open`
- 模型列表是否过滤非 chat 模型、是否按 provider 分组：`pi.go` 的 `loadModels`
- 是否把 Pi 的 `get_commands` 接进 `/` 命令面板（这次没做）
- 是否让 Bot 也支持 Pi（这次没做，Bot 仍固定 Claude）

## 已知限制

- **Bot 聊天仍固定 Claude**，和现有设计一致，Pi 暂不接 Bot。
- **Pi 的扩展对话框不会显示**：RPC 模式没有对应 UI，jijm 自动取消；依赖交互确认的 Pi 扩展在聊天里不会生效。
- **Pi 没有逐次工具审批**，所以“权限”选择对 Pi 只影响项目信任（自动不覆盖，跳过权限加 `--approve`），不是逐工具批准。
- **Pi 的斜杠命令/扩展命令列表未接入**聊天输入框；目前按普通消息发送。
- **模型切换通过重启 Pi 进程生效**，不是进程内 `set_model`；和 agy/Codex 当前做法一致。
- Pi 会话文件损坏或被清理时，jijm 仍会按已记录的进度只补最近对话；极端情况下可能丢更早上下文。

## 改动文件

新增：

- `internal/chatengine/pi.go`
- `internal/chatengine/pi_test.go`
- `internal/mobilehost/engine_pi_test.go`

修改：

- `internal/model/engine.go`
- `internal/chatengine/engine.go`
- `internal/chatengine/process.go`
- `internal/chatengine/message_session.go`
- `internal/app/chat_engine.go`
- `internal/app/chat_engine_test.go`
- `internal/app/chat_models.go`
- `internal/app/chat_effort.go`
- `internal/app/chat_session.go`
- `internal/app/chat_capabilities.go`
- `internal/app/orchestrator.go`
- `internal/app/composer_capabilities.go`
- `internal/app/composer_capabilities_view.go`
- `internal/mobilehost/session.go`

改动都在工作区，未提交。
