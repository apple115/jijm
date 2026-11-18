# 一个项目多个 bot（multi-bot per project）设计

- 日期：2026-11-18
- 状态：已拍板，待实施
- 范围：bot 数据模型与迁移、桌面 Bots 区、看板/Goals/项目记忆的按 bot 隔离、事件路由、iPad Bot 选择器、remote bot 协议
- 取代：`docs/project-bot.md` 的 `bot-count=one` 决策（`docs/project-bot.md:4`、`:91`、`:345`）。`docs/project-bot.md` 的其余部分（五原语、工具边界、记忆、看板）继续有效。

> **一句话** 项目仍是唯一边界，bot 是项目里的工作单元：一个项目 1..16 个 bot，每个 bot 有稳定 ID、名字、自己的 bot 聊天、runtime、看板、Goals 和项目记忆；`Chat.BotID` 从「等于 projectID」变成「指向具体 bot」，事件按 BotID 回到正确的父 bot。看板、Goals、项目记忆都按 bot 隔离；全局用户记忆仍然跨项目共享。

## 1. 语义与决策

### 1.1 现在的单 bot 假设

现行实现把「bot 的 ID」直接等同于 `projectID`，并在整条链路上依赖这个等式：

- `Project.Bot *Bot` 是单指针（`internal/app/projects.go:32-50`）。
- `Bot.ProjectID` 就是 bot 的身份，`Bot.ID()` 直接返回 `projectID`（`internal/app/bot_record.go:96-110`）。
- `ListBots` 因此只可能返回 0 或 1 条（`internal/app/bot_record.go:312-321`）。
- 每个项目只保证一条 `role=bot` 聊天，`botChatForProject` 返回找到的第一条（`internal/app/bot.go:321-355`、`:406-420`）。
- 桌面 Bots 区每个项目一行，名字优先读项目记录（`internal/app/bot_board_view.go:363-407`）。
- 事件归属靠 `Chat.BotID`，但注释明确写「v1 一个 bot 服务一个项目，所以值是 bot 记录的 ID，也就是 project id」（`internal/app/chats.go:45-49`）；路由里甚至有 `projectID = botID` 的回退（`internal/app/bot_events.go:188-234`）。
- runtime 以 projectID 为 key 和目录名（`internal/app/bot.go:477-500`、`internal/app/bot_paths.go:50-85`）。
- 看板只按 projectID 过滤（`internal/app/bot_board.go:140-190`），Goals/记忆只按 projectID 读写（`internal/app/mobile_bot.go:59-119`、`internal/app/bot.go:602-619`）。

这些假设在只有一个 bot 时是同义反复，加入第二个 bot 后全部变成歧义：`BotID=p1` 到底指「项目 p1 的那个 bot」还是「p1 里某个 bot」。

### 1.2 目标语义

| 概念 | 归属 | 说明 |
|---|---|---|
| 项目（Project） | 机器上的一个工作目录 | 路径、host、权限边界；不再是看板/Goals/项目记忆的唯一分区键 |
| bot | 且只属于一个项目 | 一个项目 1..16 个；`ProjectID` 创建后不可改 |
| bot 身份 | 稳定 ID | 遗留 bot 的 ID 继续等于 `projectID`；新 bot 用随机 8 hex，项目内唯一 |
| bot 聊天 | 每个 bot 恰好一条 | `Role=bot`、`BotID=该 bot 的 Key()`、`ParentChat` 空；权限固定 `auto` |
| 子工作 chat | 归创建它的那个 bot | `Role=work`、`BotID=该 bot 的 Key()`、`ParentChat=该 bot 的 bot 聊天` |
| 看板 | 按 bot 隔离 | 每个 bot 只看 `Chat.BotID == 该 bot 的 Key()` 的工作 chat |
| Goals | 按 bot 隔离 | 按 `(projectID, botID)` 存储和查询 |
| 项目记忆 | 按 bot 隔离 | 按 `(projectID, botID)` 存储和查询；`memory.ScopeProject` 增加 bot 维度 |
| 用户级记忆 | 用户级、跨项目共享 | `memory.ScopeGlobal` 不变；它不是项目状态 |
| 用户自己的 chat | 不属于任何 bot | `BotID` 为空；不出现在任何 bot 看板 |

**一个 bot 自己拥有**：ID、name、instructions、model、effort、`memory_scope`、`proactive_level`、skills、一条 bot 聊天、自己的 runtime、自己的看板、自己的 Goals、自己的项目记忆。**一个项目共享**：项目路径、host、项目名、全局用户记忆。

### 1.3 决策表

| 问题 | 决定 | 理由 |
|---|---|---|
| 一个项目几个 bot | 1..16；主 bot 计入上限 | 不做无限列表；16 也限制文档行大小 |
| bot 身份 | 稳定 ID；遗留 bot = `projectID` | 现有 bot 聊天和子 chat 的 `BotID` 全部不用迁移 |
| 新 bot ID | 随机 8 位小写 hex，项目内唯一，且不等于 `projectID` | 与 chat id 同形但不是同一命名空间；可作目录名 |
| 一个 bot 几条聊天 | 恰好 1 条 `role=bot` | 「一个 bot 一个主对话」，看板和会话都落在这条聊天上 |
| 子 chat 的 `BotID` | 具体 bot ID | 完成事件必须回到创建它的父 bot，而不是项目 |
| 看板 | 按 bot 隔离 | 见 §1.4 |
| Goals | 按 bot 隔离 | 见 §1.4 |
| 项目记忆 | 按 bot 隔离 | 见 §1.4 |
| 全局用户记忆 | 用户级、跨项目共享 | 不是项目状态；以后若要 per-bot global，另立设计 |
| 权限模式 | 所有 bot 固定 `auto` | bot 聊天与工作 chat 都用 auto；不提供 `dontAsk`；不存 `PermissionMode` 字段 |
| 主 bot（primary） | `Key() == projectID`，可重命名、不可删除 | 旧聊天和旧工作 chat 的 `BotID=projectID` 都指向它 |
| 删除 bot | 归档它的 bot 聊天和它创建的所有 work chat；从 `bots` 移除；Goals/记忆文件保留在磁盘 | 不硬删聊天；保留 transcript 和审计 |
| 默认名 | `Bot`、`Bot 2`、`Bot 3`… | 按当前 bot 数 +1；名字允许重复 |
| 旧 host | 不要求兼容 | 当前所有 host 都已是最新版；旧文档仍要能读 |
| 旧客户端最低兼容 | 请求缺 `bot_id` 时回退 primary；列表身份缺 `bot_id` 时回退 `chat.id`；`bot.rename` 仍可按 `chat_id` 找到 `Chat.BotID` 对应的记录 | 只保留最低兼容，不做旧 host 能力门禁 |

### 1.4 为什么看板、Goals、记忆按 bot 隔离

这不是把项目拆碎，而是承认「看板、Goals、记忆描述的是一个 bot 的工作状态」：

1. **看板回答的是「这个 bot 现在在做什么」。** 一个 bot 的看板只应包含它自己派出的工作 chat；把 bot A 的 chat 放进 bot B 的看板，会让 B 在下一轮 prompt 里看到并可能接管 A 的工作。按 bot 拆后，`BuildBoard(projectID, botID, ...)` 只筛 `BoardChat.BotID == botID` 且不是 bot 自身聊天的行，边界与事件路由、工具作用域一致。
2. **Goals 和项目记忆是 bot 的上下文，不是项目的公共白板。** 两个 bot 同时写同一份 `goals.md`/项目记忆时，谁覆盖谁没有正确答案；按 `(projectID, botID)` 存储后，每个 bot 的 memory core、Goals、pending 都只来自自己的目录，不会把另一个 bot 的结论注入自己的 prompt。
3. **删除语义要求隔离。** 删除一个 bot 时，它的 Goals/记忆文件要「保留在磁盘但不可见」。只有文件本来就属于这个 bot，删除记录后才能自然隐藏；共享文件无法在保留审计的同时只对另一个 bot 可见。
4. **用户聊天不属于任何 bot。** 用户自己的 chat `BotID` 为空，不是「primary 的 chat」；它不出现在任何 bot 看板。bot 要处理一件事，应自己开 work chat。这样看板不会把用户的手工工作和 bot 的委派混在一起。

**代价，明确接受：**

- 没有项目级总看板。用户要了解整个项目，需要依次看每个 bot 的看板；桌面 Bots 区列出所有 bot 和各自状态，但它只是索引，不是聚合看板。
- 用户自己的 chat 不进任何 bot 看板。用户在与 bot 的对话里提到的任务，若希望被跟踪，必须由 bot 开 work chat；用户不能靠自己的 chat 出现在看板上。
- 跨 bot 协作要用户自己看两个看板。bot A 与 bot B 不共享看板、Goals、项目记忆；它们只能通过用户转述或各自的 work chat 协作。这是刻意的边界，P1 不做跨 bot 自动汇总。
- 旧项目的 project 级 Goals/记忆直接归 primary，新 bot 从空开始。新 bot 不会「继承」项目旧记忆；需要的话由用户或 primary 重新写入。

**仍然共享的边界：** 项目路径/host、项目名、全局用户记忆。全局记忆是用户的，不是项目状态；它跨项目注入，不参与 per-bot 隔离。

### 1.5 与现行代码/文档的冲突（以代码为准）

| # | 冲突 | 位置 | 处理 |
|---|---|---|---|
| 1 | 文档写 v1 一项目一 bot | `docs/project-bot.md:4`、`:91`、`:345` | 本文取代 `bot-count=one`；`docs/project-bot.md` 在 P3 同步改成 v3 |
| 2 | `Bot` 的注释说「v1 一个项目一个 bot」 | `internal/app/bot_record.go:89-110` | P1 改写注释、增加 `ID`/`Key()`，不加权限字段 |
| 3 | `Chat.BotID` 注释说值就是 project id | `internal/app/chats.go:45-49` | P1 改为「具体 bot 的 ID」 |
| 4 | 远程协议注释说 `bot_id` 是项目 bot | `internal/remote/proto.go:242-244` | P2 改为具体 bot；旧聊天值仍解析到 primary |
| 5 | **Go 不允许字段 `ID` 与方法 `ID()` 同名** | `internal/app/bot_record.go:108-110` | 新增持久字段 `ID`（JSON 字段 `id`），把方法 `ID()` 改名为 `Key()`；调用点如 `internal/app/bot.go:348` 同步改 |
| 6 | **`Project` 现在必须 comparable** | `internal/app/chats.go:523` 的 `mergeDocList[T comparable]` 用 `==` 比较；`internal/app/projects.go:183`、`internal/app/project_ui.go:484` 调用 | 加 `Bots []Bot` 后 `Project` 不再 comparable，编译会断。`mergeDocList` 必须增加 `same func(T, T) bool` 参数（或改成基于比较键的投影），不能只加字段 |
| 7 | `cloneProjects` 是浅拷贝 | `internal/app/projects.go:194-200` | 有 `[]Bot` 后必须深拷贝 bot 列表和每个 bot 的 `Skills`，否则 baseline/local 共享底层数组，三方合并会误判 |
| 8 | 文档 upsert 用 `Bot *doc.Bot`，nil 表示「别动」 | `internal/doc/workspace.go:129-153`、`:215-252` | `bots` 要用 `*[]doc.Bot`：nil=不动，非 nil（含空列表）=整体替换；`Bots != nil` 时同一次 op 清掉旧 `bot` |
| 9 | `botChatForProject` 取第一条 | `internal/app/bot.go:406-420` | 新增 `botChatForBot(projectID, botID)`；`botChatForProject` 只保留为 primary 兼容入口 |
| 10 | runtime store 以 projectID 为 key | `internal/app/bot.go:277-286`、`:477-500` | 改为以 botID 为 key；runtime 目录按 bot 分 |
| 11 | 事件归属回退 `projectID = botID` | `internal/app/bot_events.go:188-234` | 删除该回退；改为「按 BotID 查 bot 记录，查不到就不唤醒」 |
| 12 | `RenameBot` 总是取 `project.ProjectBot()` | `internal/app/mobile_bot.go:179-242` | P1 保留旧签名作包装，按 chat 的 `BotID` 找记录；P2 增加 `bot_id` 参数；见 §7.3 |
| 13 | iOS 按 `hostID + projectID` 去重 | `ios/JijmMobile/Model/AppModel.swift:20`、`:2858-2889` | 改为按 `hostID + botID` 去重 |
| 14 | 桌面 Bots 行名优先读第一个记录 | `internal/app/bot_board_view.go:363-375` | 改为按聊天的 `BotID` 取对应记录 |
| 15 | 工具/事件 turn 取的是项目第一个记录 | `internal/app/bot_tools.go:124-160`、`internal/app/bot_chat.go:77-124` | 改为按 chat 的 `BotID` 取记录；`ProjectBot()` 只保留为 primary 兼容 |
| 16 | 通用归档拒绝 bot 聊天 | `internal/app/chat_archive.go:33-37` | 删除 bot 时走专用归档路径，绕过这条普通归档策略；只允许 bot.delete 调用 |
| 17 | 记忆存储只按 projectID | `internal/memory/memory.go:202-215`、`internal/memory/goal.go:183-196`、`internal/memory/store.go:126-132` | P1 给 project scope 增加 botID，primary 继续使用旧路径 |

## 2. 数据模型与迁移

### 2.1 `Bot` 记录

```go
type Bot struct {
    // ID is the bot's stable identity inside its project. Empty in a record
    // written before multi-bot means "the legacy bot": Key() falls back to
    // ProjectID. New bots always store an explicit id.
    ID string `json:"id,omitempty"`

    ProjectID      string   `json:"project_id"`
    Name           string   `json:"name"`
    Instructions   string   `json:"instructions,omitempty"`
    Model          string   `json:"model,omitempty"`
    Effort         string   `json:"effort,omitempty"`
    MemoryScope    string   `json:"memory_scope,omitempty"`
    ProactiveLevel string   `json:"proactive_level,omitempty"`
    Skills         []string `json:"skills,omitempty"`
    Created        int64    `json:"created"`
}

// Key is the value Chat.BotID holds for this bot.
func (b Bot) Key() string {
    if id := strings.TrimSpace(b.ID); id != "" {
        return id
    }
    return strings.TrimSpace(b.ProjectID)
}
```

- `Key()` 替换现有的 `ID()`（`internal/app/bot_record.go:108-110`），因为 Go 不允许字段和方法同名；所有 `bot.ID()` 调用改成 `bot.Key()`。
- **不增加 `PermissionMode`。** bot 不保存权限模式；bot 聊天和工作 chat 的 `Mode` 固定为 `auto`，不提供 `dontAsk`。相关 UI、协议、测试设计一并删除。
- `Validate` 增加：`ID` 非空时同样要满足 `validateBotProjectID` 的安全规则（可作目录名、不允许路径分隔符、长度上限 `botProjectIDMaxLen`），并且 `Key()` 在项目内唯一。`ID == projectID` 是合法的 primary 身份；新 bot 的 ID 不允许等于 `projectID`。
- `Name` 仍不是身份（`internal/app/bot_record.go:65-67`）：允许重名；展示层用「bot 名 + 项目名」区分。
- `normalized()` 继续应用 `memory_scope=project`、`proactive_level=quiet` 等默认值，但不处理权限模式。
- `DefaultBot(projectID, now)` 继续创建 primary 的默认记录；`CreateBot(projectID, name)` 设置显式 `ID`。
- 默认名：primary 为 `Bot`；新 bot 为 `Bot N`，N 取当前 bot 数 + 1（至少 2）。名字允许重复，所以删除后再建可能再次得到 `Bot 2`，展示层用项目名区分。
- 新 ID 生成 8 位小写 hex；重试直到项目内 `Bots` 无重复，且磁盘上 `<project>/bots/<id>` 的 memory/runtime 目录不存在，避免复用已删除 bot 的审计文件。

### 2.2 `Project` 的行形状

```go
type Project struct {
    ID      string `json:"id"`
    Name    string `json:"name"`
    Machine string `json:"machine,omitempty"`
    HostID  string `json:"-"`
    Path    string `json:"path"`
    Created int64  `json:"created"`

    // Bots is the authoritative list. Writers only write this field.
    Bots []Bot `json:"bots,omitempty"`

    // Deprecated: read-only compatibility with pre-multi-bot documents.
    // Loaders treat it as Bots when Bots is absent. Writers clear it on the
    // first bots write; P3 removes the field.
    Bot *Bot `json:"bot,omitempty"`
}
```

磁盘上的示例（首次写入后不再出现 `bot`）：

```json
{
  "id": "p1",
  "name": "jijm",
  "path": "/code/jijm",
  "created": 1762764003,
  "bots": [
    {
      "id": "p1",
      "project_id": "p1",
      "name": "Bot",
      "memory_scope": "project",
      "proactive_level": "quiet",
      "created": 1762764003
    },
    {
      "id": "a1b2c3d4",
      "project_id": "p1",
      "name": "Bot 2",
      "memory_scope": "project",
      "proactive_level": "quiet",
      "created": 1765000000
    }
  ]
}
```

首个/遗留 bot 的 `id` 写 `projectID` 或留空都合法：`Key()` 对两者都返回 `projectID`。新写入统一写显式 `projectID`；读旧文档时留空也不触发重写。

### 2.3 读规则

在 `LoadProjects`（`internal/app/projects.go:154-197`）和 localdocs 的 `projectListLocked`（`internal/app/localdocs.go:642-668`）里做同一套归一化：

1. `Bots` 非空：以 `Bots` 为准，忽略 `Bot`（若两者都有且 `Bot` 与 `Bots` 里的 primary 不一致，记一条诊断，仍以 `Bots` 为准）。
2. `Bots` 为空且 `Bot != nil`：合成 `[]Bot{*Bot}`。这是旧文档的唯一迁移动作，纯读，不写回。
3. 两者都空：项目还没有 bot，交给 `EnsureProjectBot` 的创建路径。
4. 每条记录：`ProjectID` 为空时用项目行 ID 补；`Name` 空时保留空（展示层再回退）；`MemoryScope`/`ProactiveLevel` 用现有 `normalized()` 的默认值。
5. 去重：按 `Key()` 去重，保留第一条；重复 ID 是手改文档或合并冲突的痕迹，不让它产生两个 bot。
6. 排序：primary（`Key()==projectID`）永远第一；其余按 `Created` 升序，`Created` 相同按 `Key()` 升序。排序只在读取/展示层做，不改写文档顺序。
7. 空名字回退链：记录名 → bot 聊天的标题 → `BotDefaultName`（沿用 `internal/app/bot_board_view.go:363-375` 的顺序）。
8. 上限：读取时保留最多 16 条（primary + 15 个新 bot）；多余记录记诊断并忽略，不自动删除磁盘数据。

### 2.4 写规则

- **只写 `bots`，不写 `bot`。** `bots` 是唯一真相；首次写入时清掉旧 `bot` 字段。`Project.Bot` 只作为只读兼容别名，P3 删除。
- localdocs 的 `project.upsert` 增加 `Bots *[]doc.Bot`（`internal/app/localdocs.go:2421-2429`）：nil 表示「本次不碰」；非 nil 表示整体替换，空列表表示「项目没有 bot」。文档层 `applyProjectUpsert`（`internal/doc/workspace.go:215-252`）在 `p.Bots != nil && setField(proj.Fields, "bots", stamp)` 时写入列表，并在同一次 op 里 `proj.Bot = nil`；`doc.Project` 增加 `Bots []Bot`（JSON 字段 `bots`，`internal/doc/workspace.go:23-35`）。
- 整表 `SaveProjects`（`internal/app/projects.go:148-190`）只序列化 `Bots`：marshal 前把每个 project 的 `Bot` 清空，避免旧别名被重新写回。`LoadProjects` 仍同时接受 `bots` 和 `bot`。
- `botDocRecord` / `botFromDocRecord`（`internal/app/localdocs.go:2459-2500`）增加 ID 映射，删除权限字段；`ProjectBot()`（`internal/app/bot_record.go:415-424`）先读 `Bots` 里的 primary，再回退旧 `Bot`。
- `cloneProjects` 必须深拷贝：`Bots` 逐条 `Clone()`，`Skills` 逐条复制；旧 `Bot` 指针也复制一份，但它只读。否则 `projectsBaseline` 与 `projects` 共享底层数组，合并比较会失真（`internal/app/projects.go:194-200`）。
- 新建/更新/删除 bot 的写顺序按操作不同：新建先写 `Bots` 再建聊天；重命名先写记录再改聊天标题；删除先归档聊天再移除记录。任何一步失败按 §3.5 回滚，不留下「记录已删、聊天还可见」或反过来的状态。

### 2.5 比较与三方合并

`mergeDocList` 目前要求 `T comparable` 并用 `l == r`（`internal/app/chats.go:517-575`）。`Project` 加入 `[]Bot` 后不再是 comparable，编译会停在所有 `mergeDocList` 调用（`internal/app/projects.go:183`、`internal/app/project_ui.go:484`、`internal/app/chats.go:498`、`internal/app/chat_ui.go:307`）。

推荐改法：

```go
func mergeDocList[T any, ID comparable](
    base, local, remote []T,
    idOf func(T) ID,
    same func(T, T) bool,
) ([]T, int)
```

并把所有 `l == r` / `l == b` / `r == b` 换成 `same(...)`。chat 调用传一个比较 `Chat` 的浅比较（现有字段都可 `==`，除 future 的 slice）；project 调用传一个比较 ID、Name、Path、Machine、Created 和 `Bots` 深比较的函数。`sameBotList` 先按 `Key()` 排序再逐字段比较，忽略顺序，避免「只是重排」被当成冲突。

### 2.6 记忆、Goals 与 runtime 的 per-bot 布局

现有 memory store 的 project scope 只接受 projectID：

- `Store.projectDir(projectID)` 决定目录（`internal/memory/memory.go:202-208`）。
- `Goals`/`ActiveGoals` 只收 projectID（`internal/memory/goal.go:183-212`）；`SaveGoal` 用 `goal.ProjectID` 找文件（`:229-283`）。
- `Core` 只收 `(scope, projectID)`（`internal/memory/core.go:25-45`）。
- `ListEntries`/`Search` 只按 projectID（`internal/memory/store.go:126-132`、`:524-537`）；`Pending`/`AppendPending` 只按 projectID（`internal/memory/memory.go:284-330`）。
- 实际调用点：`internal/app/mobile_bot.go:68`、`:93`、`:113`、`:119`；`internal/app/bot.go:602-619`；`internal/app/bot_goals_view.go:77`；`internal/app/bot_memory_view.go:111`、`:121`、`:126`；bot 工具的 remember/search/goal 写入在 `internal/app/bot_tools.go:1197-1232`、`:1453-1473`、`:1722`、`:1734`。

**目标 key：`(projectID, botID)`。** `botID` 为空或等于 `projectID` 时表示 primary，继续使用旧路径；新 bot 总是显式 ID。具体 API 演进：

```go
func (s *Store) Goals(projectID, botID string) ([]Goal, error)
func (s *Store) ActiveGoals(projectID, botID string) ([]Goal, error)
func (s *Store) GetGoal(projectID, botID, goalID string) (Goal, error)
func (s *Store) DeleteGoal(projectID, botID, goalID string) error
func (s *Store) Core(scope Scope, projectID, botID string) (string, error)
func (s *Store) ListEntries(scope Scope, projectID, botID string) ([]Entry, error)
func (s *Store) AppendPending(projectID, botID string, c Candidate) error
func (s *Store) Pending(projectID, botID string) ([]Candidate, error)
```

`SaveGoal(goal Goal)` 保持单参数，但 `Goal` 增加 `BotID`，写入时和 `ProjectID` 一起决定目录。`SearchOptions` 增加 `BotID`；`ScopeProject` 时按 `(ProjectID, BotID)` 搜索，`ScopeGlobal` 忽略两者。`Entry`、`Goal`、`Tombstone` 增加 `BotID`（`internal/memory/entry.go:82-98`、`internal/memory/goal.go:58-77`、`internal/memory/store.go:412-420`）；primary 写空，旧记录没有该字段读作空。`Candidate` 不增加字段，文件路径已经限定 bot。

目标磁盘布局：

```text
<settings>/memory/
  global/                                             # 用户级，跨项目共享（不变）
  projects/<project_id>/                              # primary 的旧路径（不变）
    facts.md  decisions.md  goals.md  index.md
    entries/<entry_id>.md
  projects/<project_id>/bots/<bot_id>/                # 新 bot
    facts.md  decisions.md  goals.md  index.md
    entries/<entry_id>.md
  pending/<project_id>.jsonl                          # primary（不变）
  pending/<project_id>/bots/<bot_id>.jsonl            # 新 bot
  tombstones/<id>.json                              # 全局；记录带 project_id/bot_id
```

实现要点：

- `projectDir(projectID, botID)`、`projectEntriesDir`、`pendingPath` 按 key 解析；primary 分支返回原路径，所以旧文件原地读写，不需要迁移。
- `entriesDirs()`（`internal/memory/store.go:30-62`）同时扫描 `projects/<id>/entries` 和 `projects/<id>/bots/<bot_id>/entries`，把后者的 `BotID` 标成目录名；`bots` 不能当作 project id。
- `ensureProjectLayout` 只在写时创建对应 bot 目录；新 bot 第一次写入前不存在任何文件，读为空。
- tombstone 是全局按 id 存的文件；新增 `BotID` 后，`botTombstoneBelongsTo`（`internal/app/mobile_bot.go:351-360`）按 `(ProjectID, BotID)` 过滤。旧 tombstone 没有 BotID，归 primary。
- 删除 bot 时**不删除**上述目录；记录移出 `Bots` 后，桌面/协议/看板都不再查它，文件保留供审计。

runtime 目录：

```text
<settings>/bot/projects/<project_id>/                 # primary（不变）
  inbox.jsonl  timers.json  runs/  outbox.jsonl  watches.json
<settings>/bot/projects/<project_id>/bots/<bot_id>/   # 新 bot
  inbox.jsonl  timers.json  runs/  outbox.jsonl
```

- `BotSettingsPaths(projectID, botID)` / `BotRuntimeRootFor(projectID, botID)`：`botID` 为空或等于 `projectID` 时返回旧路径（`internal/app/bot_paths.go:46-85`），否则 `filepath.Join(BotRoot, "bots", botID)`。
- `watches.json` 只在项目根保留一份，条目带 `BotID`（`internal/app/bot_watch.go:40-47`）；`registerBotWatch` 仍用项目根（`internal/app/bot_tools.go:1044-1052`）。删除 bot 留下的旧 watch 条目在 owner 解析时因查不到 bot 记录而被丢弃。
- 每个 bot 的 engine 独立：`OpenBotRuntime` 的 `ProjectID` 是项目、`BotID` 是具体 bot（`internal/app/bot.go:54-61`、`:121-137`）。`botRuntimeStore` 的 key 从 projectID 改成 botID。

### 2.7 迁移步骤

1. **纯读兼容**：旧文档只有 `bot` 字段；`LoadProjects` / localdocs 合成单元素 `Bots`，不写回。现有 bot 聊天、`BotID=projectID`、runtime 目录全部不动。
2. **首次写回**：用户下次改项目名、bot 名或新建 bot 时，只写 `bots`，并清掉旧 `bot`。primary 的 `id` 写 `projectID`。
3. **聊天映射**：`Chat.BotID` 的值不迁移。`BotID == projectID` 的旧 bot 聊天和旧工作 chat 自动解析到 primary（`Key()==projectID`）。新 bot 的聊天写入新 ID。
4. **新建 bot**：`CreateBot(projectID, name)` 生成新 ID、追加 `Bots`、写项目、创建其 bot 聊天；它的 Goals/记忆目录从空开始。
5. **旧 Goals/记忆归 primary**：旧项目的 `projects/<project_id>/` 和 `pending/<project_id>.jsonl` 保持原位，只有 primary 读写它们；不复制给任何新 bot。新 bot 从空开始。
6. **不迁移**：不改旧聊天 ID、不重建旧 runtime、不移动旧记忆/Goals 路径、不批量回填、不保留旧 host 双写。
7. **回滚**：不要求旧 host 读新文档。旧版本看到没有 `bot` 字段时会认为项目没有 bot；这是明确接受的降级。旧客户端仍可通过 `ChatSummary` 的 `role`/`bot_id` 读；缺少 `bot_id` 时列表回退 `chat.id`、请求回退 primary。

## 3. 聊天绑定与事件路由

### 3.1 一个 bot 一条 bot 聊天

不变量：对每个 bot 记录，`a.chats` 里至多一条满足 `Role=bot && ProjectID == bot.ProjectID && BotID == bot.Key()` 的聊天。创建参数与现在一致（`internal/app/bot.go:342-354`）：

- `Role = "bot"`；
- `BotID = bot.Key()`；
- `ParentChat = ""`；
- `Mode = "auto"`，固定；不读取 bot 记录，也不提供 `dontAsk`；
- `AutoTitle = false`（标题就是 bot 名，sidecar 不得用首轮摘要覆盖）；
- 标题 = `bot.Name`，空则 `BotDefaultName`。

旧的、已经是 `dontAsk` 的 bot 聊天在加载/确保时迁回 `auto`；已有 `auto` 不改写。工作 chat 也在创建时固定 `auto`（`internal/app/bot_tools.go:607-625`）。

### 3.2 函数边界

| 函数 | 现在 | 改成 |
|---|---|---|
| `EnsureProjectBotChat(projectID)` | 取 primary 记录，取/建第一条聊天（`internal/app/bot.go:321-355`） | 保留为兼容入口：等价于 `EnsureBotChat(projectID, primary.Key())` |
| `EnsureProjectBotChats()` | 每个项目调一次上面的函数（`internal/app/bot.go:444-466`） | 每个项目 `ListBots`，再对每个 bot 调 `EnsureBotChat`；runtime recovery 的 id 列表改成 `(projectID, botID)` |
| `botChatForProject(projectID)` | 返回第一条 `role=bot`（`internal/app/bot.go:406-420`） | 保留为「primary/第一条」兼容；新增 `botChatForBot(projectID, botID)` 精确匹配 |
| `ensureProjectBotRecord` | 只保证 primary（`internal/app/bot.go:372-390`） | 改成 `ensureBotRecord(projectID, botID)`；`ensureProjectBotRecord` 保留为 primary |
| `adoptProjectBot` | 按 projectID 替换 `Project.Bot`（`internal/app/bot.go:393-402`） | 新增 `adoptProjectBots(projectID, []Bot)` 与 `adoptProjectBot(projectID, Bot)`（按 Key 替换列表中的一条） |
| `botRuntimeFor(projectID)` | key 和 root 都用 projectID（`internal/app/bot.go:477-517`） | `botRuntimeFor(projectID, botID)`：key 用 botID，root 按 bot 分 |
| `botRunSnapshot(projectID)` | 取第一条 bot 聊天和 `project.ProjectBot()`（`internal/app/bot.go:555-597`） | `botRunSnapshot(projectID, botID)`：按 ID 取聊天和记录；看板用 `BuildBoard(projectID, botID, ...)` |
| `TickProjectBot(projectID)` | trigger 按项目合并（`internal/app/bot_events.go:74-142`） | `TickBot(projectID, botID)`；保留 `TickProjectBot` 为 primary 的兼容包装 |
| `botMemorySnapshot(projectID)` | 项目 core + goals（`internal/app/bot.go:602-619`） | `botMemorySnapshot(projectID, botID)`：按 `(projectID, botID)` 读 |

### 3.3 `BotID` 在 chat_meta 与事件路由里的用法

`Chat.BotID` 的语义固定为「这个聊天属于哪个 bot」：

| 聊天 | `Role` | `BotID` | 是否进该 bot 看板 |
|---|---|---|---|
| 用户聊天 | `user`/空 | 空 | 否（不属于任何 bot） |
| bot 聊天 | `bot` | 该 bot 的 `Key()` | 否（看板不列自己） |
| bot 创建的工作 chat | `work` | 该 bot 的 `Key()` | 是 |
| 用户自己开的 chat | `user` | 空（即使被 `chat_watch` 关注） | 否 |

路由链（`internal/app/bot_events.go:184-300`）：

1. `botChatStateOwner(c)` 返回 `(projectID, botID)`。工作 chat 用 `c.meta.BotID`；bot 自己的聊天不产生事件（`:195-197`）。
2. 删除 `projectID = botID` 的回退（`:220-225`）。改为：有 `projectID` 时用 `botID` 查 `ListBots(projectID)`；`projectID` 为空时扫描已加载项目的 `Bots` 找 `Key()==botID`；都查不到就返回 `ok=false`——bot 已删除，历史聊天保留，但不再唤醒任何 run。
3. `chat_watch` 注册表仍放在项目 runtime 根下、条目带 `BotID`（`internal/app/bot_watch.go:40-47`）。一个共享 registry 不会让 bot A 认领 bot B 的 watch；owner 取 `watch.BotID`，为空才回退 projectID（primary）。所有来源（work chat 的 `BotID`、watch 的 `BotID`）最终都要解析到一个仍存在的 bot 记录，否则按删除后的悬空引用处理：不建 runtime、不入队。
4. `botChatStateEnqueue` 用 `botRuntimeFor(projectID, botID)` 入队、`TickBot(projectID, botID)` 触发，不再走 projectID（`:245-300`）。
5. 事件 payload 增加 `BotID`（现有 `SourceBotID` 保留，`internal/app/bot_events.go:47-57`），让 prompt 和日志能说清「哪个 bot 的哪个 chat」。
6. 自唤醒抑制比较具体 bot ID（`:255-258`）；两个 bot 关注同一个 chat 时，各自收自己的事件，互不吞并。
7. `markBotTurnSource` / `takeBotTurnSource` 已按 chat 存 bot ID（`internal/app/bot_events.go:150-180`），不用改结构；值从 projectID 变成具体 bot ID。

子工作 chat 的写入点在 `bot_tools.go`：`c.meta.BotID = scope.BotID`（`internal/app/bot_tools.go:617`）、`ParentChat = scope.BotChatID`（`:618`）、`markBotTurnSource(c.meta.ID, scope.BotID)`（`:635`）。`scope.BotID` 来自 bot 聊天的 `meta.BotID`（`:124-160`），所以多 bot 天然正确；现在只是「ID 恰好等于 projectID」，改完就变成真正按 bot。

### 3.4 看板过滤

`BuildBoard` 增加 `botID` 参数：

```go
func BuildBoard(projectID, botID string, chats []BoardChat, runs []BoardRun) ProjectBoard
```

- `BoardChat` 增加 `BotID string`；`botToolBoardChat` 从 `c.meta.BotID` 填（`internal/app/bot_tools.go:317-343`）。
- 行进入看板的条件：`chat.ProjectID == projectID && chat.BotID == botID && role != bot`，且已开始工作。用户聊天 `BotID` 为空，因此天然不进入任何 bot 看板。
- `ProjectBoard` 增加 `BotID` 字段，桌面/协议都用它标识这张看板属于哪个 bot。
- 现有 `botProjectBoard(projectID)` 改成 `botProjectBoard(projectID, botID)`（`internal/app/bot_board_view.go:47-56`）；`BuildBoard` 的纯函数性质不变。

### 3.5 删除 bot

删除不是硬删聊天：

1. 拒绝删除 primary（`Key()==projectID`）：旧聊天和旧工作 chat 的 `BotID` 都指向它，删掉会让历史归属悬空。primary 仍不可删，也不能通过编辑 `bots` 绕过。
2. 先停止该 bot 的触发：后续 `TickBot`/`botRuntimeFor` 不再打开它；已经发出的 turn 允许落盘，但不再触发新 run。
3. 归档该 bot 的 bot 聊天（`Role=bot && BotID==botID`）和所有它创建的 work chat（`Role=work && BotID==botID`），设置 `Chat.ArchivedAt`。这是显式删除路径，绕过普通归档对 bot 聊天和运行中 chat 的拒绝（`internal/app/chat_archive.go:27-64`）；归档仍可逆，不删除 transcript。
4. 归档失败就不动记录；记录写失败则恢复已做的归档状态，返回错误。
5. 写项目，从 `Bots` 移除该 bot。它的 Goals/记忆文件保留在磁盘（不可见、可审计），不删除；runtime 和 watches 文件也保留，但不再被打开。
6. 移动端 snapshot 隐藏归档聊天（`internal/app/mobile.go:44-50`），所以删除后 iPad/iPhone 的 bot 列表自然少一项；旧 watch 条目因 bot 记录不存在而被丢弃。
7. 其他 bot 的看板、Goals、记忆不受影响；用户自己的 chat（`BotID` 为空）不归档，也不属于被删 bot。

删除确认文案必须说明：「删除后会归档这个 bot 的 bot 聊天，以及它创建的所有工作聊天；它的 Goals 和记忆会保留在磁盘但不再显示。此操作不会删除聊天记录。」

## 4. macOS UI

### 4.1 Bots 区：每个 bot 一行

现在的 Bots 区是「每个项目一行」：`sidebarBotEntries` 循环项目（`internal/app/bot_board_view.go:389-407`），行名用 `botEntryName(project, chat)` 优先取 `Project.ProjectBot()`（`:363-375`）。改成：

- 外层仍按项目顺序；内层按 `Bots` 顺序（primary 第一，其余按创建时间）。
- 每个 bot 生成一个 `sidebarBotEntry{project, bot, chat, name}`；行数 = 所有项目的 bot 总数。
- 行名 = `bot.Name` → 该 bot 的 bot 聊天标题 → `BotDefaultName`。`botEntryName` 改为接收 `(bot Bot, chat *chatState)`，不再读项目的第一个记录。
- 行副标题 = 项目名 + 状态（沿用 `sidebarBotRow` 的 `subtitle` 拼装，`:433-452`）。同一个项目两个 bot 时，项目名重复是刻意的：它告诉用户这两个入口属于同一项目。
- 行 ID / accessibility label 用 bot 的聊天 ID（没有聊天时用 `bot.Key()`），不要用 projectID，否则两个 bot 的 label 会撞（`:433-474`）。
- 过滤：`filterMatch` 同时匹配 bot 名、项目名、host、path（`:399-403`）；搜索一个项目名应列出它的所有 bot。
- 计数：`sidebarFilterSegments` 的 Bots 数改成 bot 总数（`internal/app/sidebar_projects.go:1237`）；section 标题 tooltip 改成「共 N 个 bot · M 个项目」（`internal/app/bot_board_view.go:416-421`）。
- 空状态：Bots 视图下显示「还没有项目 Bot」；有项目无 bot 时不应发生（启动会补 primary）。

### 4.2 新建、重命名、删除

**新建 Bot。** 两个入口，都调用同一个 `CreateBot(projectID, name)`：

1. Bots 区 section 标题右侧的「+」按钮：默认把 bot 建在当前选中的项目；没有选中项目时打开项目选择菜单。
2. 项目行的右键菜单新增「新建 Bot…」（项目菜单现有「重命名」在 `internal/app/sidebar_projects.go:598-600`），项目上下文明确。

`CreateBot` 流程：校验项目存在 → 检查当前 bot 数 < 16 → 生成唯一 ID（8 hex，重试直到项目内不重复、不等于 projectID、磁盘目录不冲突）→ 构造 `Bot{ProjectID, ID, Name: "Bot N", 默认 memory_scope=project, proactive=quiet, Created}` → 追加 `Bots` 并写项目 → `EnsureBotChat` → 选中新聊天。任何一步失败都回滚列表，不留半个 bot。名字允许重复，不因重名拒绝。

**重命名。** bot 行右键菜单「重命名」→ 复用现有重命名对话框，但新增 `renameBotKind`（`internal/app/workflow_ui.go:281-332` 目前只处理 project/chat）。确认时调用 `RenameBotByID(projectID, botID, name)`：

- 名字 `cleanName`，空或超过 `botNameMaxRunes` 拒绝（与 `internal/app/mobile_bot.go:189-198` 一致）；
- 先写记录，再写聊天标题；聊天写失败则回滚记录（沿用 `RenameBot` 的顺序，`internal/app/mobile_bot.go:215-240`）；
- 成功后 `adoptProjectBot(projectID, updated)`，Bots 行和 bot 页头立即更新。

**删除。** bot 行右键菜单「删除」，primary 置灰；二次确认文案按 §3.5。删除后如果当前正开着它的聊天，退回项目最近的一个会话或 Bots 区。没有权限模式菜单。

### 4.3 点击、看板、页头

- 点击 bot 行：`openBot(projectID, botID)`。先找 `botChatForBot`；没有就 `EnsureBotChat` 再 `selectChat`。现有 `openProjectBot` 保留为 primary 的兼容入口（`internal/app/bot_board_view.go:544-556`）。
- 看板：`activeBotChat` 任意 `role=bot` 都成立（`internal/app/bot_board_view.go:35-43`）；`botProjectBoard(projectID, botID)` 按该 bot 过滤（`:45-56`）。用户聊天和另一个 bot 的 chat 不出现。
- 页头：`botChatHeaderContent` 当前用 `botEntryName(project, chat)`（`:193-245`），多 bot 下会显示第一个记录的名字。改成按 `chat.meta.BotID` 取记录；副标题仍是「host · 项目名」。看板行点击仍跳工作 chat，不跳 bot 聊天（`:330-357`）。
- Goals / Memory 按钮改为传 `(projectID, botID)`：`openBotGoals(projectID, botID)`、`openBotMemory(projectID, botID)`（`:231-245`；实现见 `internal/app/bot_goals_view.go:45-82`、`internal/app/bot_memory_view.go:64-132`）。页面标题仍是「项目名 · bot 名」或页头已有的 bot 名。
- 不提供任何权限模式切换；bot 聊天和工作 chat 的 `Mode` 固定 `auto`。

### 4.4 键盘与 VoiceOver

- 行本身是 `ButtonBase`，沿用侧栏现有的上下键导航；`sidebarNavItem` 每行登记自己的聊天 ID（`:444`），多行不会争同一个 nav 槽。
- Enter/Space 打开 bot 聊天；右键菜单键打开同一菜单；「+」按钮可通过 Tab 到达，快捷键沿用应用现有的「新建」绑定，不新增全局冲突。
- VoiceOver 标签：行 = `"bot entry <botKey> <name>"`（`:468-472`），值补充项目名和状态；「+」= `"新建 Bot"`，hint = `"在当前项目创建一个新 bot"`；重命名/删除菜单项按角色禁用并给出原因（primary 不可删除）。
- 测试可用 label 前缀 `bot entry`、`bot entry name`、`bot entry state` 定位；新增行不能改变旧单 bot 测试的语义（旧测试仍然只看到一行）。

### 4.5 涉及文件

| 文件 | 改动 |
|---|---|
| `internal/app/projects.go` | `Project.Bots`、读归一化、深拷贝、`ProjectBot` 系列、`SaveProjects` 只写 `bots` |
| `internal/app/bot_record.go` | `Bot.ID`/`Key()`、`ListBots`、`BotByKey`、`CreateBot`、`UpdateBot`、`DeleteBot`、校验/默认名/ID 生成；不加权限字段 |
| `internal/app/bot.go` | `EnsureBotChat`、`EnsureProjectBotChats`、`botChatForBot`、runtime/snapshot 按 bot、`botMemorySnapshot` |
| `internal/app/bot_tools.go` | `resolveBotToolScope` 按 chat 的 `BotID` 取记录；`BoardChat.BotID`；goal/remember/search 按 bot |
| `internal/app/bot_chat.go` | bot 系统 prompt / runtime prefs 按 chat 的 `BotID` 取记录 |
| `internal/app/bot_events.go` | owner 精确解析、payload `BotID`、`TickBot`、runtime 按 bot |
| `internal/app/bot_paths.go` | `BotSettingsPaths`/`BotRuntimeRootFor(projectID, botID)` |
| `internal/app/bot_board.go` | `BuildBoard(projectID, botID, ...)`、`BoardChat.BotID`、`ProjectBoard.BotID` |
| `internal/app/bot_board_view.go` | Bots 行、新建/重命名/删除入口、页头按 BotID、`openBot`、按 bot 的看板 |
| `internal/app/bot_goals_view.go` / `bot_memory_view.go` | Goals/Memory 读取传 `(projectID, botID)` |
| `internal/app/chat_archive.go` | 删除 bot 的专用归档路径，允许归档 bot 聊天和其 work chat |
| `internal/app/sidebar_projects.go` | 计数、项目菜单「新建 Bot…」 |
| `internal/app/workflow_ui.go` | `renameBotKind` 对话框 |
| `internal/app/localdocs.go` / `internal/doc/workspace.go` | `bots` 行、upsert 指针列表、映射、清旧 `bot` |
| `internal/app/chats.go` | `mergeDocList` 的 `same` 参数（与 chats 调用一起改） |
| `internal/app/mobile_bot.go` | Goals/记忆按 bot；重命名按 bot（P1 只做内部入口，协议在 P2） |
| `internal/memory/*.go` | project scope 的 `(projectID, botID)` key、目录布局、Entry/Goal/Tombstone 的 BotID |

## 5. iPad

### 5.1 `BotProject` 的身份

现在 `BotProject.id` 是 `hostID + projectID`（`ios/JijmMobile/Model/AppModel.swift:20`、`:2858-2860`），`botProjects` 又用这个 id 去重（`:2865-2889`），所以同一项目的第二个 bot 聊天会被吞掉。改成：

```swift
struct BotProject: Identifiable, Hashable, Sendable {
    let hostID: String
    let projectID: String
    let botID: String          // new: ChatSummary.bot_id
    let projectName: String
    let botChatID: String
    let botName: String
    let hostName: String
    var id: String { AppModel.botKey(hostID: hostID, botID: botID) }
}

nonisolated static func botKey(hostID: String, botID: String) -> String {
    "\(hostID)\u{1F}\(botID)"
}
```

- `botProjects` 从 `ChatSummary` 派生：`botChatIDs` 里的每条聊天 → `BotProject`；`botID = chat.botID` 非空时用它，空时回退 `chat.id`（极旧 host/旧快照）。按 `hostID + botID` 去重，不再按 project 去重。
- 排序：项目名 → bot 名 → host → botID，保证同一项目的两个 bot 稳定相邻。
- 旧 host 不再作为目标：不要求 `bot.list` 能力探测，不显示「升级 Mac」的旧 host 分支；列表身份在 `bot_id` 为空时只回退 `chat.id`，请求才回退 primary。
- 删除 bot 后聊天被归档，snapshot 不再下发（`internal/app/mobile.go:44-50`），列表自然消失。

### 5.2 picker 与页头

- `BotProjectPicker` 现在显示 `project.botName`（`ios/JijmMobile/Views/BotView.swift:159`），accessibility id 用 `project.projectID`（`:186`）。改成主文本 `project.botName`，同一项目有多个 bot 时把项目名作为次级文本；host 有多个时显示 `hostName` 而不是原始 hostID（`:196-208`）。
- accessibility：id = `...bot.pick.<botChatID>`（或 botID），label = `"\(botName)，\(projectName)，\(hostName)"`；选中态保留 `.isSelected`。
- 手机 Header 仍显示 `botTitle`（bot 聊天标题）+ 项目名（`ios/JijmMobile/Views/PhoneBotView.swift:170-193`）；板、Goals、Memory 改成按 `(projectID, botID)` 请求（`:197-219`），每个 bot 看到自己的看板/Goals/记忆。
- 手机 bot 选择器只在 `projects.count > 1` 时出现（`:225-235`）；同一个项目两个 bot 时 `count` 也会 >1，选择器出现，这是期望行为。
- iPad 轨道栏 `PadBotRailView` 用同一个 `botProjects` 和 picker（`ios/JijmMobile/Views/PadBotRailView.swift:12-63`），因此自动获得多 bot；`PadRootView` 的 Bot 入口打开的是当前选中的 bot（`ios/JijmMobile/App/PadRootView.swift:309-361`），不需要新逻辑。

### 5.3 重命名、新建、删除

- 当前 `BotProject` 已带 `botName`/`hostName` 字段（`ios/JijmMobile/Model/AppModel.swift:8-21`），但 `renameBot(_ project:to:)` 的请求仍只传 `chatID`（`:2917-2945`）。P2 改为 `renameBot(projectID:botID:chatID:to:)`：请求带 `bot_id`、`project_id` 和 `chat_id`，响应更新对应的 `ChatSummary` 和本地文档。缺少 `bot_id` 时只发 `chat_id`，由 host 按聊天找记录。
- 新建：iPad 的 Bot 面板标题栏加「+」；调用 `bot.create`，成功后把返回的 `bot_id`/`chat_id` 加进本地文档/聊天列表并选中。
- 删除：bot 行的上下文菜单加「删除 Bot」，primary 不显示；确认文案说明会归档它的 bot 聊天和所有 work chat；调用 `bot.delete` 后从 `chats` 移除/更新归档聊天，`botProjects` 自动重算。
- 权限：不显示模式选择，iPad 也不发送任何权限模式参数。
- 旧客户端：列表身份缺少 `bot_id` 时回退 `chat.id`；board/goals/memory 请求缺少 `bot_id` 时回退 primary；不把旧 host 当作多 bot 目标。

### 5.4 涉及文件

`ios/JijmMobile/Model/AppModel.swift`、`Net/JijmClient.swift`、`Net/JijmProtocol.swift`、`Views/BotView.swift`、`Views/PhoneBotView.swift`、`Views/PadBotRailView.swift`、`App/PadRootView.swift`（如入口需要）、`ios/README.md` 和 smoke 脚本。

## 6. 协议

### 6.1 方法表

| 方法 | 参数 | 返回 | 说明 |
|---|---|---|---|
| `bot.board` | `project_id`, `bot_id` | `{project_id, bot_id, groups[4]}` | 只返回该 bot 的工作 chat |
| `bot.goals` | `project_id`, `bot_id` | `{project_id, bot_id, goals[], truncated?}` | 该 bot 的 goals.md |
| `bot.memory` | `project_id`, `bot_id` | `{project_id, bot_id, entries[], goals[], pending[], tombstones[], truncated?}` | 该 bot 的项目记忆 + 共享的 global behavior |
| `bot.list` | `project_id` | `{project_id, bots:[{bot_id,name,created,chat_id,primary}]}` | 新方法；primary 标为 true |
| `bot.create` | `project_id`, `name?` | `{project_id, bot_id, chat_id, name}` | `name` 空用 host 默认名 `Bot N` |
| `bot.delete` | `project_id`, `bot_id` | `{project_id, bot_id, chat_ids[]}` | 归档 bot 聊天 + 其 work chat；primary 返回 `invalid_bot` |
| `bot.rename` | `project_id?`, `bot_id?`, `chat_id?`, `name` | `{project_id, bot_id, chat_id, name}` | 优先 `bot_id`；保留 `chat_id` 兼容 |

`bot.board`/`goals`/`memory` 的 `bot_id` 对新客户端必填；host 收到缺少 `bot_id` 的旧客户端请求时回退 primary（`Key()==projectID`），不返回 `bad_request`。旧 host 不作为目标，因此不需要 `unsupported` 降级分支。

实现落点：

- `internal/remote/proto.go:698-800` 增加 `BotSummary`、`BotListResult`、`BotCreateResult`、`BotDeleteResult`；`BotBoardResult`/`BotGoalsResult`/`BotMemoryResult` 增加 `BotID`；`BotRenameResult` 增加 `BotID` 和 `ProjectID`（现有结构在 `:795-800`）。
- `internal/remote/server.go:3898-3984` 增加 `bot.list`/`bot.create`/`bot.delete` case；`botBoardParam`/`botProjectParam`（`:3994-4011`）改为同时解码 `project_id`、`bot_id`；`botRenameParam`（`:4013-4032`）同时解码 `bot_id`、`chat_id`、`name`。`bot_id` 为空时 rename 才走 `chat_id`。
- `internal/app/mobile_bot.go` 增加 `ListBots(projectID)`、`CreateBot(projectID, name)`、`DeleteBot(projectID, botID)`、`RenameBotByID(projectID, botID, name)`；`RenameBot(chatID, name)` 保留为包装，按 `chat_id → Chat.BotID → 记录`，缺少 `bot_id` 时回退 primary（兼容未升级客户端）。`bot_id` 与 `chat_id` 都给出但不一致时返回 `invalid_bot`，不做猜测。
- `BotBoard`/`BotGoals`/`BotMemory` 改为 `(projectID, botID)`；`botProjectScope` 改成「项目存在且该 bot 记录存在」，不再以「有第一条 bot 聊天」为准（`internal/app/mobile_bot.go:247-261`）。
- 错误码：`remote.ErrBotInvalid`（`invalid_bot_rename`，`internal/remote/proto.go:209-213`）继续表示 rename 的名字/目标不合法；新增 `invalid_bot` 表示 bot 不存在、primary 不可删或 `bot_id` 与 `chat_id` 不一致；`unknown_project`、`unknown_chat`、`bad_request`、`not_ready` 不变。

### 6.2 `ChatSummary.bot_id` 语义

| 聊天 | 新 host | 旧 host（多 bot 之前） | 更旧 host（没有 bot 字段） |
|---|---|---|---|
| bot 聊天 | 该 bot 的 `Key()` | `projectID`（唯一 bot） | 空；`role` 也可能空 |
| bot 创建的 work chat | 该 bot 的 `Key()` | `projectID` | 空 |
| 普通用户 chat | 空 | 空 | 空 |

新客户端把 `bot_id` 当作不透明字符串，不做「等于 project_id」的假设；空值只表示「没有 bot 归属」，不能用来推断项目。`role=bot` 且 `bot_id` 为空时，iPad 回退到 `chat.id` 作为 bot 身份（只影响极旧 host 的只读展示）。当前实现已经在下发 `Role`/`BotID`（`internal/app/mobile.go:55-73`、`internal/remote/proto.go:224-244`）。

### 6.3 旧客户端 / 旧 host 降级

不要求旧 host 兼容；当前所有 host 都是最新版。只保留最低旧客户端兼容：

| 场景 | 行为 |
|---|---|
| 旧客户端 + 新 host，读 | `ChatSummary.bot_id` 为空时列表身份回退 `chat.id`；board/goals/memory 缺少 `bot_id` 时也回退 primary；旧客户端按项目去重时只显示每个项目第一条 bot 聊天，这是已知降级 |
| 旧客户端 + 新 host，`bot.rename` | 只发 `chat_id`；新 host 用该聊天精确找到 `Chat.BotID` 对应的记录，正确 |
| 新客户端 + 新 host，多 bot | 全部方法可用；`bot.board/goals/memory` 必须带 `bot_id`，每个 bot 返回自己的数据 |
| 旧 host | 不再作为多 bot 目标；不做双写、不做能力门禁、不显示「升级 Mac」分支。旧文档仍可读（只有 `bot` 时合成 `Bots`） |

## 7. 测试与风险

### 7.1 测试矩阵

| 主题 | 测试 | 要点 |
|---|---|---|
| 迁移 | 扩展 `TestLocalDocsLegacyDocWithoutBotFields`（`internal/app/localdocs_bot_test.go:124`） | 只有 `bot` 的文档 → `ListBots` 1 条，`Key()==projectID`；聊天 `BotID` 不变；读取不写回 |
| 迁移写回 | 扩展 `TestLocalDocsBotChatAndRecordRoundTrip`（`:94`）、`TestLocalDocsFineGrainedMutationsAndBotRecordOps`（`:301`） | 首次写入只有 `bots`、没有 `bot`；旧 reader 不再看到 `bot` 字段；旧 Goals/记忆仍在 primary 路径 |
| 旧 Goals/记忆归 primary | 新增 `TestLegacyProjectGoalsAndMemoryBelongToPrimary` | 旧项目级 goals.md/entries 仍由 primary 读出；新 bot 读出空；文件不移动 |
| 创建/上限 | 新增 `TestCreateSecondBot` / 扩展 `TestEnsureProjectBotChatsForLoadedProjects`（`internal/app/bot_lifecycle_test.go:444`） | 同项目两条 bot 聊天，ID 不同，默认名 `Bot 2`；第 16 个后创建失败；重名允许 |
| 重命名 | 新增 `TestRenameSecondBotOnly`（Go）和 iPad 单测 | 只改目标 bot 的记录和聊天；另一个 bot 不变；primary 兼容旧签名 |
| 删除 | 新增 `TestDeleteBotArchivesBotChatAndWorkChats` | bot 聊天 + 该 bot 全部 work chat 归档；其他 bot/用户 chat 不动；记录移除；primary 拒绝；Goals/记忆文件仍在；snapshot 不再下发 |
| 看板隔离 | 扩展 `internal/app/bot_board_test.go`；新增两 bot 测试 | b1 的看板只有 b1 的 work chat；b2 的只有 b2 的；用户 chat 不出现在任何 bot 看板；bot 聊天不进看板 |
| Goals/记忆隔离 | 扩展 `internal/app/mobile_bot_test.go`、`bot_memory_view_test.go`、`internal/memory/*_test.go` | 两个 bot 写不同 goals/entries，各读各的；global 仍共享；旧 project 数据归 primary |
| 事件路由 | 扩展 `internal/app/bot_events_test.go` | 工作 chat `BotID=b2` 的事件只进 b2 的 inbox；b1 的 inbox 不变；删除 b2 后事件被丢弃 |
| 工具作用域 | 扩展 `internal/app/bot_tools_test.go` | b2 的 bot 聊天调工具时，`scope.Bot` 是 b2 的记录（instructions/model/memory_scope），不是 b1；goal/remember/search 落在 b2 目录 |
| 桌面 Bots 区 | 扩展 `internal/app/bot_surface_test.go`（`:446-604`） | 两行、名字、项目副标题、点击打开各自聊天、菜单项、primary 删除置灰、accessibility label、Goals/Memory 带 botID |
| iPad | 新增 `AppModel` 单测 / 扩展 `BotProjectPicker` 可测逻辑 | 同项目两个 bot 都列出；picker 显示 bot 名；board/goals/memory 请求带 botID；rename 只更新目标；缺 `bot_id` 时列表回退 `chat.id`、请求回退 primary |
| 远端 | 扩展 `internal/remote/bot_test.go`、`cmd/jijm-remote-fixture/bot.go` | 两个 bot 的 fixture；board/goals/memory 必带 bot_id；`bot.list/create/delete`；`chat_id` rename 兼容 |
| 并发/合并 | 新增 `mergeDocList` project 相等性测试 | 仅 bot 列表顺序变化不算冲突；两边各加一个 bot 都保留；一边删、另一边改时按现有「远端优先/删除不复活」规则 |

### 7.2 风险

| 风险 | 表现 | 对策 |
|---|---|---|
| 没有项目级总看板 | 用户必须逐个 bot 看看板才能了解全项目 | 接受这个代价；Bots 区列出每个 bot 的状态作为索引；P1 不做跨 bot 聚合 |
| 用户 chat 不可见 | 用户自己开的 chat 不属于任何 bot，不进入看板 | 文案说明「bot 只看它自己创建的 work chat」；需要跟踪时由 bot 开 work chat |
| 旧项目记忆只在 primary | 新 bot 看不到项目旧 Goals/记忆，像是「失忆」 | 明确边界：旧数据归 primary；新 bot 从空开始；需要时由用户重新写入或 primary 转述 |
| 跨 bot 协作 | 两个 bot 不共享看板/Goals/记忆，无法自动看到对方进度 | 由用户看两个看板并在对话中转述；P1 不做自动汇总 |
| 删除后文件残留 | 旧 bot 的 Goals/记忆/runtime 仍在磁盘，占用空间 | 这是刻意的审计保留；记录移出后不可见；不做自动清理 |
| ID 复用 | 删除后新建 bot 若复用旧 ID，会读到旧审计文件 | 生成 ID 时同时检查当前 `Bots` 和磁盘 `bots/<id>` 目录；冲突就重试 |
| 旧聊天归属 | 旧 bot 聊天 `BotID=projectID`，新 bot 聊天 `BotID=随机 ID` | 读取时按 `Key()` 匹配，不按「值是否像 projectID」猜测；迁移不重写旧聊天 |
| primary 误删 | 旧聊天和旧 work chat 全部悬空 | primary 不可删；`Key()==projectID` 永远解析到 primary；UI 和协议双重拒绝 |
| 删除时有 run 在跑 | 归档后 turn 继续写聊天 | 先停止该 bot 的触发再归档；已发出的 turn 允许落盘，但不再触发新 run；归档是显式的删除路径 |
| rename 并发 | 两个客户端同时改同一个 bot；记录先写、聊天标题后写，失败会回滚 | 沿用现有「记录优先 + 聊天失败回滚」；UI 串行化同一 bot 的 rename；冲突以最后一次成功写为准 |
| 两 bot 同时 watch 同一 chat | 同一完成事件触发两个 run，重复汇报/噪音 | watch 注册带 `BotID`，各自 inbox 隔离；outbox 仍按 bot 的 `proactive_level` 限流；P1 不做跨 bot 去重 |
| 文档膨胀 | 每项目 16 个 bot 的 instructions 进 1 MiB 文档 | 沿用 16 KiB instructions / 记录上限；`bots` 最多 16 条；超限创建失败并提示 |
| 快照/首屏回归 | 多出的一行打乱旧测试或导航 | 旧单 bot 文档的行为逐字节等价；新增行只追加，不改变 primary 的顺序和 label 前缀 |
| 旧客户端缺 bot_id | 旧客户端把多 bot 当单 bot | 请求缺 `bot_id` 回退 primary，列表身份缺 `bot_id` 回退 `chat.id`；旧客户端按项目去重是已知降级；P3 再提高最低客户端版本 |

### 7.3 与已合入的 `bot.rename` 改动的合并顺序

`bot.rename` 已合入（`bfb58d3`、`799ad04`）：

- Go：`RenameBot(chatID, name)`（`internal/app/mobile_bot.go:179-242`）按「chat → project → `project.ProjectBot()`」改名，先写记录、再写聊天标题，失败回滚；server 的 `bot.rename` case（`internal/remote/server.go:3964-3984`）和 `botRenameParam`（`:4017-4032`）目前只收 `chat_id`/`name`；`BotRenameResult` 只有 `chat_id`/`name`（`internal/remote/proto.go:795-800`）。
- iOS：`renameBot(_ project:to:)`（`ios/JijmMobile/Model/AppModel.swift:2917-2945`）调用 `JijmClient.renameBot(chatID:name:)`（`ios/JijmMobile/Net/JijmClient.swift:2067-2076`）；`BotProject` 已有 `botName`/`hostName`（`ios/JijmMobile/Model/AppModel.swift:8-21`），但 id 仍是 `hostID + projectID`（`:20`）。

合并顺序：

1. **rename 已落地，P1 直接在其上演进。** 不需要等待或重写；当前代码是单 bot 的「chat → project → 第一个记录」。
2. **P1 把 `RenameBot` 变成薄包装**：`RenameBot(chatID, name)` 从 chat 的 `BotID` 找记录，找不到再回退 primary；新增 `RenameBotByID(projectID, botID, name)` 供桌面使用。这样旧 iOS 客户端继续可用，单 bot 行为不变。
3. **P2 再加 `bot_id`/`project_id` 参数**：`botRenameParam` 同时接受 `bot_id`/`chat_id`；新 iOS 客户端发两个字段；缺少 `bot_id` 时 host 按 `chat_id` 工作。
4. 如果 P1 先合入，rename 分支 rebase 时只需要把 `project.ProjectBot()` 的调用换成 `botByKey`，不要重写两份实现。若之后还有 rename 改动，按同一规则 rebase，以当前代码为准更新本节行号。

## 8. 分阶段实施

### 8.1 P1：模型 + 迁移 + 桌面 Bots 多行 + 创建/重命名/删除 + 按 bot 的看板/Goals/记忆

**范围**：只在桌面本地完成，不改 remote 协议方法（`bot.rename` 的 Go 入口保留兼容）。

**要改的文件**

1. `internal/app/projects.go` — `Bots []Bot`、读归一化、`ProjectBot`/`ProjectBots`、深拷贝、`SaveProjects` 只写 `bots`。
2. `internal/app/bot_record.go` — `Bot.ID` + `Key()`、`ListBots`、`BotByKey`、`CreateBot`、`UpdateBot`、`DeleteBot`、校验/默认名/ID 生成；不加 `PermissionMode`。
3. `internal/doc/workspace.go` — `doc.Bot.ID`、`doc.Project.Bots`、`upsertPayload.Bots *[]Bot`、`applyProjectUpsert` 清旧 `bot`。
4. `internal/app/localdocs.go` — 项目行/投影映射、`ProjectBots`/`Bots` 读写、`localProjectUpsert.Bots`、`project.upsert` 的字段级写。
5. `internal/app/chats.go` — `mergeDocList` 增加 `same` 参数；更新 chat 调用。
6. `internal/app/bot.go` — `EnsureBotChat`、`botChatForBot`、`EnsureProjectBotChats` 遍历、runtime/snapshot 按 bot、`adoptProjectBot(s)`。
7. `internal/app/bot_tools.go` — `resolveBotToolScope` 按 chat 的 `BotID` 取记录；`BoardChat.BotID`；goal/remember/search 按 bot。
8. `internal/app/bot_chat.go` — bot prompt / runtime prefs 按 chat 的 `BotID` 取记录。
9. `internal/app/bot_events.go` — owner 精确解析、payload `BotID`、`TickBot`、runtime 按 bot。
10. `internal/app/bot_paths.go` — `BotSettingsPaths`/`BotRuntimeRootFor(projectID, botID)`。
11. `internal/app/bot_board.go` — `BuildBoard(projectID, botID, ...)`、`BoardChat.BotID`、`ProjectBoard.BotID`。
12. `internal/app/bot_board_view.go` — Bots 行、`botEntryName(bot, chat)`、新建/重命名/删除入口、页头按 BotID、`openBot`、按 bot 的看板。
13. `internal/app/bot_goals_view.go` / `bot_memory_view.go` — Goals/Memory 按 `(projectID, botID)`。
14. `internal/app/chat_archive.go` — 删除 bot 的专用归档路径。
15. `internal/app/sidebar_projects.go` — Bots 计数、项目菜单「新建 Bot…」。
16. `internal/app/workflow_ui.go` — `renameBotKind` 对话框与提交。
17. `internal/app/mobile_bot.go` — Goals/记忆按 bot；`RenameBot` 改为按 chat 的 `BotID` 解析；新增内部 `RenameBotByID`（协议 case 留到 P2）。
18. `internal/memory/*.go` — project scope 的 `(projectID, botID)` key、目录布局、Entry/Goal/Tombstone 的 BotID；primary 旧路径不变。
19. 测试：`internal/app/bot_record_test.go`、`bot_lifecycle_test.go`、`bot_surface_test.go`、`bot_events_test.go`、`localdocs_bot_test.go`、`bot_board_test.go`、`bot_tools_test.go`、`bot_goals_view`/`bot_memory_view` 测试、`internal/app/workflow_ui_test.go`、`internal/memory/*_test.go`。

**验收标准**

- 旧文档（只有 `bot`）加载后 `ListBots` 返回 1 条，`Key()==projectID`；bot 聊天、子 chat、runtime 目录都不变，读取不产生写；首次写入只有 `bots`，旧 `bot` 被清掉。
- 旧项目的 Goals/记忆仍由 primary 读出；新 bot 的 Goals/记忆为空；文件不移动。
- 同一项目创建第二个 bot：默认名 `Bot 2`；Bots 区两行；两行名字不同、副标题都是项目名；各自打开自己的聊天；两个 bot 的页头各自显示自己的名字。
- 第 16 个 bot 创建失败并提示上限；重名允许。
- 重命名第二个 bot 只改它的记录和聊天标题；primary 的名字、聊天、旧工作 chat 不变。
- 删除第二个 bot：它的 bot 聊天和所有 work chat 归档、记录移除、其他 bot/用户 chat 不动；primary 的删除菜单置灰；它的 Goals/记忆文件仍在磁盘。
- 两个 bot 的看板互相隔离：b1 的看板只有 b1 的 work chat，b2 的只有 b2 的；用户自己的 chat 不出现在任何 bot 看板；bot 聊天不进看板。
- 两个 bot 的 Goals/记忆互相隔离；全局用户记忆仍共享；旧 project 级数据归 primary。
- 工作 chat 完成事件只唤醒其 `BotID` 对应的 bot；另一个 bot 的 inbox 不增加；删除 bot 后事件被丢弃。
- 所有旧单 bot 测试保持通过；新增测试覆盖迁移、创建、重命名、删除、看板隔离、Goals/记忆隔离、路由、用户 chat 排除。
- `go test ./internal/app ./internal/doc ./internal/remote ./internal/memory` 通过（只读验证，不在本设计阶段执行）。

### 8.2 P2：iPad / 协议

**范围**：多 bot 在受控客户端可读可管理；旧 host 不再作为目标，旧客户端保留最低兼容。

**要改的文件**

1. `internal/remote/proto.go` — `BotSummary`、`BotListResult`、`BotCreateResult`、`BotDeleteResult`、`BotRenameResult.project_id/bot_id`、board/goals/memory 的 `BotID`。
2. `internal/remote/server.go` — `bot.list`/`bot.create`/`bot.delete` case；`botBoardParam`/`botProjectParam` 同时解码 `project_id`+`bot_id`；`botRenameParam` 支持 `bot_id`。
3. `internal/app/mobile_bot.go` — `ListBots`/`CreateBot`/`DeleteBot`/`RenameBotByID`；`botProjectScope` 改为「项目存在且该 bot 存在」。
4. `cmd/jijm-remote-fixture/bot.go`、`cmd/jijm-remote-fixture/main.go`、`cmd/jijm-remote-fixture/bot_test.go` — 两个 bot 的 fixture 和测试。
5. `internal/remote/bot_test.go` — board/goals/memory 带 bot_id；list/create/delete/rename（含旧 `chat_id` 兼容）。
6. `ios/JijmMobile/Model/AppModel.swift` — `BotProject.botID`、`botKey(hostID:botID:)`、`botProjects` 派生/去重、`renameBot(projectID:botID:chatID:to:)`、create/delete action。
7. `ios/JijmMobile/Net/JijmClient.swift`、`Net/JijmProtocol.swift` — 新 payload 与方法；board/goals/memory 带 `bot_id`。
8. `ios/JijmMobile/Views/BotView.swift` — picker 显示 `botName`/`hostName`、accessibility id 用 bot id。
9. `ios/JijmMobile/Views/PhoneBotView.swift` — `selectedID` 用 bot 身份；board/goals/memory 带 botID。
10. `ios/JijmMobile/Views/PadBotRailView.swift` — 同一 picker 和选择逻辑。
11. `ios/README.md`、`ios/Scripts/sim-use-*.sh` — 多 bot fixture 的 smoke 断言。

**验收标准**

- 同一项目两个 bot 在 iPhone/iPad 都出现；picker 显示 bot 名，项目名作为次级信息；选中第二个 bot 打开它自己的聊天。
- picker/header 的 accessibility id 不冲突；VoiceOver 能读出 bot 名和项目名。
- 重命名第二个 bot 只更新它；`ChatSummary` 和本地文档同步；重开 App 后名字保持；只发 `chat_id` 的旧请求仍能改名。
- 两个 bot 的看板/Goals/Memory 返回各自的数据；请求参数是 `project_id` + `bot_id`。
- `bot.create` 返回的 bot 出现在列表；`bot.delete` 后 bot 聊天和它的 work chat 归档并从列表消失；primary 删除返回 `invalid_bot`。
- `bot_id` 为空时，列表身份回退 `chat.id`，board/goals/memory 请求回退 primary；不出现旧 host 的「升级 Mac」分支。
- iOS 单测/模拟器 smoke 与 Go 侧 `go test ./internal/remote ./internal/app ./internal/memory` 通过。

### 8.3 P3：清理旧入口

- `docs/project-bot.md` 改为 v3：删除 `bot-count=one`，把「多 bot」从 v1.1 提前；保留共享路径/host/全局记忆的说明。
- 移除 `Project.Bot` 只读兼容别名和 `doc.Project.Bot`；所有读写只认 `bots`。
- `EnsureProjectBotChat`、`botChatForProject`、`TickProjectBot`、`BotRuntimeRoot` 只保留一个发布周期的兼容别名；调用点全部迁到按 bot 的版本后删除。
- 移除 `bot.rename` 的 `chat_id` 回退和 iOS 的 `bot_id` 空回退（等最低客户端版本提高后）。
- 删除 fixture/测试里的「一项目一 bot」假设；把多 bot 作为默认 fixture。

**验收标准**：仓库内不再有「一个项目一个 bot」的注释或默认值；旧文档仍可读（迁移路径保留，只有 `bot` 时合成 `bots`）；新文档只写 `bots`；按 bot 的看板/Goals/记忆是默认行为；旧客户端最低兼容版本写进 `docs/architecture.md` 或 host 接口文档。

## 9. 已拍板

| # | 决定 | 对设计的影响 |
|---|---|---|
| 1 | primary（`Key()==projectID`）不可删除 | 旧聊天和旧 work chat 始终有归属；UI/协议都拒绝删除 primary；不设计重映射/墓碑 |
| 2 | 所有 bot 的权限模式都是 auto；删除 `Bot.PermissionMode` 及相关 UI/协议/测试；bot 聊天固定 auto，不提供 `dontAsk` | `Bot` 记录、桌面 UI、iPad、协议、测试矩阵都不含权限模式字段；旧 `dontAsk` bot 聊天迁回 auto |
| 3 | 看板、Goals、项目记忆按 bot 隔离；用户 chat 不属于任何 bot；全局用户记忆仍用户级、跨项目共享 | `BuildBoard` 增加 `botID`；`BoardChat` 增加 `BotID`；Goals/记忆按 `(projectID, botID)` 存储和查询；旧 project 级 Goals/记忆归 primary；新 bot 从空开始 |
| 4 | 不要求旧 host 兼容；去掉 bot 字段双写、旧 host 能力门禁和大部分降级；旧文档仍可读，首次写入只写 `bots` 并清掉 `bot`；旧客户端只保留最低兼容 | `Project.Bot` 只读兼容别名，P3 删除；旧 host 不参与新文档读写；旧客户端列表身份缺 `bot_id` 回退 `chat.id`、请求缺 `bot_id` 回退 primary，`bot.rename` 保留 `chat_id` |
| 5 | 默认名 `Bot 2`、`Bot 3`…；每项目最多 16 个；名字允许重复 | `CreateBot` 按当前数量生成默认名；创建前检查上限；展示层用「bot 名 + 项目名」区分 |
| 6 | 删除 bot：归档它的 bot 聊天和所有 `Chat.BotID==该 bot` 的 work chat；不硬删；Goals/记忆文件保留在磁盘；primary 不可删；确认文案说明会归档所有聊天 | 删除走专用归档路径；`bot.delete` 返回归档的 `chat_ids`；桌面对话框、iPad 菜单、协议文案统一 |

**待拍板：无。** 原 §9 的六项都已由上述决定覆盖。实施时若发现新的产品取舍，只应围绕「是否提供跨 bot 聚合看板」或「是否提供 per-bot global 记忆」另立设计，不阻塞本文的 P1/P2。
