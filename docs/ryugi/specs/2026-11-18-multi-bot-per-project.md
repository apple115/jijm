# 一个项目多个 bot（multi-bot per project）设计

- 日期：2026-11-18
- 状态：草案，待批准
- 范围：bot 数据模型与迁移、桌面 Bots 区、事件路由、iPad Bot 选择器、remote bot 协议
- 取代：`docs/project-bot.md` 的 `bot-count=one` 决策（`docs/project-bot.md:4`、`:91`、`:345`）。`docs/project-bot.md` 的其余部分（五原语、工具边界、记忆、看板）继续有效。

> **一句话** 项目仍是唯一边界，bot 是项目里的工作单元：一个项目 N 个 bot，每个 bot 有稳定 ID、名字、自己的 bot 聊天和权限模式；看板、Goals、项目记忆仍按项目共享；`Chat.BotID` 从「等于 projectID」变成「指向具体 bot」，事件按 BotID 回到正确的父 bot。

## 1. 语义与决策

### 1.1 现在的单 bot 假设

现行实现把「bot 的 ID」直接等同于 `projectID`，并在整条链路上依赖这个等式：

- `Project.Bot *Bot` 是单指针（`internal/app/projects.go:44-50`）。
- `Bot.ProjectID` 就是 bot 的身份，`Bot.ID()` 直接返回 `projectID`（`internal/app/bot_record.go:89-110`）。
- `ListBots` 因此只可能返回 0 或 1 条（`internal/app/bot_record.go:310-321`）。
- 每个项目只保证一条 `role=bot` 聊天，`botChatForProject` 返回找到的第一条（`internal/app/bot.go:321-355`、`:405-420`）。
- 桌面 Bots 区每个项目一行，名字优先读项目记录（`internal/app/bot_board_view.go:363-407`）。
- 事件归属靠 `Chat.BotID`，但注释明确写「v1 一个 bot 服务一个项目，所以值是 bot 记录的 ID，也就是 project id」（`internal/app/chats.go:45-49`）；路由里甚至有 `projectID = botID` 的回退（`internal/app/bot_events.go:220-225`）。
- runtime 以 projectID 为 key 和目录名（`internal/app/bot.go:477-500`、`internal/app/bot_paths.go:50-65`）。

这些假设在只有一个 bot 时是同义反复，加入第二个 bot 后全部变成歧义：`BotID=p1` 到底指「项目 p1 的那个 bot」还是「p1 里某个 bot」。

### 1.2 目标语义

| 概念 | 归属 | 说明 |
|---|---|---|
| 项目（Project） | 机器上的一个工作目录 | 权限、看板、Goals、记忆的唯一边界，不变 |
| bot | 且只属于一个项目 | 一个项目 1..N 个；`ProjectID` 创建后不可改 |
| bot 身份 | 稳定 ID | 遗留 bot 的 ID 继续等于 `projectID`；新 bot 用随机 8 hex，项目内唯一 |
| bot 聊天 | 每个 bot 恰好一条 | `Role=bot`、`BotID=该 bot 的 ID`、`ParentChat` 空 |
| 子工作 chat | 归创建它的那个 bot | `Role=work`、`BotID=该 bot 的 ID`、`ParentChat=该 bot 的 bot 聊天` |
| 看板 | 项目级共享 | 多个 bot 看同一个项目看板 |
| Goals | 项目级共享 | 仍存在项目记忆的 `goals.md` |
| 项目记忆 | 项目级共享 | `memory.ScopeProject` + `projectID`；bot 的 `memory_scope` 只决定它能不能写 global |
| 用户级记忆 | 跨项目共享 | 不变 |

**一个 bot 自己拥有**：ID、name、instructions、model、effort、`memory_scope`、`proactive_level`、skills、权限模式、一条 bot 聊天、自己的 runtime（inbox / timers / outbox / runs）。**一个项目共享**：看板、Goals、项目记忆、工作 chat 列表、run 列表。

### 1.3 决策表

| 问题 | 决定 | 理由 |
|---|---|---|
| 一个项目几个 bot | 1..N，N 建议上限 16 | 先支持多个角色，但不做无限列表 |
| bot 身份 | 稳定 ID；遗留 bot = `projectID` | 现有 bot 聊天和子 chat 的 `BotID` 全部不用迁移 |
| 新 bot ID | 随机 8 位小写 hex，项目内唯一，且不等于 `projectID` | 与 chat id 同形但不是同一命名空间；可作目录名 |
| 一个 bot 几条聊天 | 恰好 1 条 `role=bot` | 「一个 bot 一个主对话」，看板和会话都落在这条聊天上 |
| 子 chat 的 `BotID` | 具体 bot ID | 完成事件必须回到创建它的父 bot，而不是项目 |
| 看板 | 项目级共享 | 见 1.4 |
| Goals | 项目级共享 | 见 1.4 |
| 项目记忆 | 项目级共享 | 见 1.4 |
| 权限模式 | 每个 bot 一个 `permission_mode`，默认 `auto` | 满足「每个 bot 自己的权限模式」；是否允许改成非 auto 见 §9 |
| 删除 bot | 归档其 bot 聊天 + 从 `bots` 移除；主 bot 不可删 | 不硬删聊天，保留 transcript 和审计 |
| 遗留/主 bot | `ID == projectID` 的 bot 是 primary，可重命名、不可删除 | 旧 chat 的 `BotID=projectID` 仍能解析到它 |

### 1.4 为什么看板、Goals、记忆保持项目级共享

这不是偷懒，而是现有代码的事实和产品语义共同决定的：

1. **看板本来就不按 bot 分。** `BuildBoard` 只接收 `projectID`，把「属于该项目、不是 bot 聊天、已经开始工作」的 chat 放进四组（`internal/app/bot_board.go:135-192`）。`BoardChat` 没有 `BotID` 字段（`internal/app/bot_board.go:47-72`）。多个 bot 开的工作 chat 会自然出现在同一张看板上，不需要改数据结构。若按 bot 拆，用户打开某个 bot 只能看到它自己派出的活，而「项目现在卡在哪」这个看板的核心问题反而答不出来。
2. **Goals 和记忆本来就以 projectID 为作用域。** `BotGoals` 用 `store.Goals(projectID)`（`internal/app/mobile_bot.go:58-75`），`BotMemory` 用 `memory.ScopeProject, projectID`（`internal/app/mobile_bot.go:77-101`）；runtime 的 `botMemorySnapshot` 也是 `scope=project, projectID`（`internal/app/bot.go:599-612`）。拆成 per-bot 需要新增存储维度、迁移文件和协议字段，而 v1 的价值不在这里。
3. **`BotID` 是来源，不是看板分区键。** 工作 chat 的 `BotID` 用于事件回流和权限校验（`internal/app/bot_tools.go:617`、`:1050`），不是「这个 chat 属于哪个看板」。把来源当分区键会让「bot A 的 chat 完成后出现在 bot B 的看板上」变成违规，而现实里两个 bot 协作同一个项目是正常的。
4. **共享是默认，拆开要有理由。** 本文的默认是共享；只有代码约束要求拆时才拆。目前没有这样的约束。

### 1.5 与现行代码/文档的冲突（以代码为准）

| # | 冲突 | 位置 | 处理 |
|---|---|---|---|
| 1 | 文档写 v1 一项目一 bot | `docs/project-bot.md:4`、`:91`、`:345` | 本文取代 `bot-count=one`；`docs/project-bot.md` 在 P3 同步改成 v3 |
| 2 | `Bot` 的注释说「v1 一个项目一个 bot」 | `internal/app/bot_record.go:89-95` | P1 改写注释与默认值 |
| 3 | `Chat.BotID` 注释说值就是 project id | `internal/app/chats.go:45-49` | P1 改为「具体 bot 的 ID」 |
| 4 | 远程协议注释说 `bot_id` 是项目 bot | `internal/remote/proto.go:242-244` | P2 改为具体 bot；旧 host 缺省仍读作 projectID |
| 5 | **Go 不允许字段 `ID` 与方法 `ID()` 同名** | `internal/app/bot_record.go:108-110` | 新增持久字段 `ID`（JSON 字段 `id`），把方法 `ID()` 改名为 `Key()`；调用点如 `internal/app/bot.go:348` 同步改 |
| 6 | **`Project` 现在必须 comparable** | `internal/app/chats.go:523` 的 `mergeDocList[T comparable]` 用 `==` 比较；`internal/app/projects.go:183`、`internal/app/project_ui.go:484` 调用 | 加 `Bots []Bot` 后 `Project` 不再 comparable，编译会断。`mergeDocList` 必须增加 `same func(T, T) bool` 参数（或改成基于比较键的投影），不能只加字段 |
| 7 | `cloneProjects` 是浅拷贝 | `internal/app/projects.go:194-200` | 有 `[]Bot` 后必须深拷贝 bot 列表和每个 bot 的 `Skills`，否则 baseline/local 共享底层数组，三方合并会误判 |
| 8 | 文档 upsert 用 `Bot *doc.Bot`，nil 表示「别动」 | `internal/doc/workspace.go:149-152`、`:246-252` | `bots` 要用 `*[]doc.Bot`：nil=不动，非 nil（含空列表）=整体替换，否则删除 bot 无法表达 |
| 9 | `botChatForProject` 取第一条 | `internal/app/bot.go:405-420` | 新增 `botChatForBot`；`botChatForProject` 只保留为「项目的第一条/主 bot」兼容入口 |
| 10 | runtime store 以 projectID 为 key | `internal/app/bot.go:277-286`、`:477-500` | 改为以 botID 为 key；runtime 目录按 bot 分 |
| 11 | 事件归属回退 `projectID = botID` | `internal/app/bot_events.go:220-225` | 删除该回退；改为「按 BotID 查 bot 记录，查不到就不唤醒」 |
| 12 | `RenameBot` 总是取 `project.ProjectBot()` | `internal/app/mobile_bot.go:205-226` | 改为按 bot ID 定位；见 §6 和 §8 的合并顺序 |
| 13 | iOS 按 `hostID + projectID` 去重 | `ios/JijmMobile/Model/AppModel.swift:20`、`:2858-2860`、`:2880` | 改为按 `hostID + botID` 去重 |
| 14 | 桌面 Bots 行名优先读第一个记录 | `internal/app/bot_board_view.go:363-375` | 改为按聊天的 `BotID` 取对应记录 |
| 15 | bot 聊天被强制 auto | `internal/app/bot.go:331-339`、`:350-352`；测试 `internal/app/bot_surface_test.go:363-392` | 记录新增 `permission_mode`，默认 auto；是否开放非 auto 见 §9 |
| 16 | 工具/事件 turn 取的是项目第一个记录 | `internal/app/bot_tools.go:144-158`、`internal/app/bot_chat.go:87-124` | 多 bot 下会拿错 instructions/model/memory_scope。改为按 chat 的 `BotID` 取记录；`ProjectBot()` 只保留为 primary 兼容 |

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
    PermissionMode string   `json:"permission_mode,omitempty"` // auto | dontAsk; empty reads as auto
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
- `Validate` 增加：`ID` 非空时同样要满足 `validateBotProjectID` 的安全规则（可作目录名、不允许路径分隔符、长度上限 `botProjectIDMaxLen`），并且 `Key()` 在项目内唯一。
- `PermissionMode` 只接受 `auto` 和 `dontAsk`；空读作 `auto`。不允许 `plan`/`default` 作为 bot 的长期默认，因为 bot 的 run 是无人值守的。
- `Name` 仍不是身份（`internal/app/bot_record.go:65-67`）：允许重名；展示层用「bot 名 + 项目名」区分。

### 2.2 `Project` 的行形状

```go
type Project struct {
    ID      string `json:"id"`
    Name    string `json:"name"`
    Machine string `json:"machine,omitempty"`
    HostID  string `json:"-"`
    Path    string `json:"path"`
    Created int64  `json:"created"`

    // Bots is the authoritative list. The legacy Bot field below is kept as
    // a one-release dual write so an older host can still read one bot.
    Bots []Bot `json:"bots,omitempty"`

    // Deprecated: read-only compatibility with pre-multi-bot documents.
    // Loaders treat it as Bots when Bots is absent; writers mirror Bots[0].
    Bot *Bot `json:"bot,omitempty"`
}
```

磁盘上的示例：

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
      "permission_mode": "auto",
      "created": 1762764003
    },
    {
      "id": "a1b2c3d4",
      "project_id": "p1",
      "name": "Reviewer",
      "memory_scope": "project",
      "proactive_level": "quiet",
      "permission_mode": "auto",
      "created": 1765000000
    }
  ],
  "bot": { "id": "p1", "project_id": "p1", "name": "Bot", "...": "..." }
}
```

首个/遗留 bot 的 `id` 写 `projectID` 或留空都合法：`Key()` 对两者都返回 `projectID`。新写入统一写显式 `projectID`，读旧文档时留空也不触发重写。

### 2.3 读规则

在 `LoadProjects`（`internal/app/projects.go:154-197`）和 localdocs 的 `projectListLocked`（`internal/app/localdocs.go:642-668`）里做同一套归一化：

1. `Bots` 非空：以 `Bots` 为准，忽略 `Bot`（若两者都有且 `Bot` 与 `Bots[0]` 不一致，记一条诊断，仍以 `Bots` 为准）。
2. `Bots` 为空且 `Bot != nil`：合成 `[]Bot{*Bot}`。这是旧文档的唯一迁移动作，纯读，不写回。
3. 两者都空：项目还没有 bot，交给 `EnsureProjectBot` 的创建路径。
4. 每条记录：`ProjectID` 为空时用项目行 ID 补；`Name` 空时保留空（展示层再回退）；`MemoryScope`/`ProactiveLevel`/`PermissionMode` 用现有 `normalized()` 的默认值。
5. 去重：按 `Key()` 去重，保留第一条；重复 ID 是手改文档或合并冲突的痕迹，不让它产生两个 bot。
6. 排序：primary（`Key()==projectID`）永远第一；其余按 `Created` 升序，`Created` 相同按 `Key()` 升序。排序只在读取/展示层做，不改写文档顺序。
7. 空名字回退链：记录名 → bot 聊天的标题 → `BotDefaultName`（沿用 `internal/app/bot_board_view.go:363-375` 的顺序）。新建 bot 时若名字为空，默认名用 `Bot 2`、`Bot 3`…（按已有数量），避免两个 `Bot` 在 Bots 区无法分辨。

### 2.4 写规则

- 写项目时同时写 `bots` 和 `bot`：`bot` 镜像 `bots[0]`，供旧 host / 旧版本读取。`bots` 是唯一真相。
- localdocs 的 `project.upsert` 增加 `Bots *[]doc.Bot`（`internal/app/localdocs.go:2421-2429`）：nil 表示「本次不碰」；非 nil 表示整体替换，空列表表示「项目没有 bot」。文档层 `applyProjectUpsert` 用 `p.Bots != nil && setField(proj.Fields, "bots", stamp)` 应用；非空列表时 `proj.Bot` 镜像 `Bots[0]`，空列表时 `proj.Bot = nil`；`doc.Project` 增加 `Bots []Bot`（JSON 字段 `bots`，`internal/doc/workspace.go:24-36`）。
- **双写要成对出现在同一个 op 里**：新写入同时带 `Bots` 和 `Bot`（`Bot` 是 `Bots[0]` 的镜像）；旧 host 只写 `Bot` 时，新 host 的 `applyProjectUpsert` 只更新 `Bots` 里的 primary（按 `Key()` 匹配），不能把整个 `Bots` 列表替换成一条，否则旧 host 一次改名会吞掉第二个 bot。
- `botDocRecord` / `botFromDocRecord` 增加 ID 和 PermissionMode 的映射（`internal/app/localdocs.go:2459-2500`）。
- `SaveProjects` 的整表路径（`internal/app/projects.go:165-190`）也要写 `bots`；旧 host 的整表写入不认识 `bots`，会在自己的副本里丢掉第二个 bot，这是 §7 的远端兼容风险，处理方式是版本门禁 + 一个版本的 dual write。
- `cloneProjects` 必须深拷贝：`Bots` 逐条 `Clone()`，`Skills` 逐条复制；否则 `projectsBaseline` 与 `projects` 共享底层数组，合并比较会失真（`internal/app/projects.go:194-200`）。

### 2.5 比较与三方合并

`mergeDocList` 目前要求 `T comparable` 并用 `l == r`（`internal/app/chats.go:523-575`）。`Project` 加入 `[]Bot` 后不再是 comparable，编译会停在所有 `mergeDocList` 调用（`internal/app/projects.go:183`、`internal/app/project_ui.go:484`、`internal/app/chats.go:498`、`internal/app/chat_ui.go:307`）。

推荐改法：

```go
func mergeDocList[T any, ID comparable](
    base, local, remote []T,
    idOf func(T) ID,
    same func(T, T) bool,
) ([]T, int)
```

并把所有 `l == r` / `l == b` / `r == b` 换成 `same(...)`。chat 调用传一个比较 `Chat` 的浅比较（现有字段都可 `==`，除 future 的 slice）；project 调用传一个比较 ID、Name、Path、Machine、Created 和 `Bots` 深比较的函数。`sameBotList` 可以先按 `Key()` 排序再逐字段比较，忽略顺序，避免「只是重排」被当成冲突。

### 2.6 迁移步骤

1. **纯读兼容**：旧文档只有 `bot` 字段；`LoadProjects` / localdocs 合成单元素 `Bots`，不写回。现有 bot 聊天、`BotID=projectID`、runtime 目录全部不动。
2. **首次写回**：用户下次改项目名、bot 名或新建 bot 时，写入 `bots` + `bot`。此时 primary 的 `id` 写 `projectID`。
3. **聊天映射**：`Chat.BotID` 的值不迁移。`BotID == projectID` 的旧 bot 聊天和旧工作 chat 自动解析到 primary（`Key()==projectID`）。新 bot 的聊天写入新 ID。
4. **新建 bot**：`CreateBot(projectID, name)` 生成新 ID、追加 `Bots`、写项目、创建其 bot 聊天。
5. **回滚**：旧版本读新文档时只认 `bot`，仍能看到 primary；第二个 bot 在旧版本里不可见，但文档里的 `bots` 不会被旧版本主动删除（field-level upsert 不碰未知字段；整表 `SaveProjects` 是例外，见 §7）。
6. **不迁移**：不改旧聊天 ID、不重建旧 runtime、不改旧记忆/Goals 路径、不批量回填。

## 3. 聊天绑定与事件路由

### 3.1 一个 bot 一条 bot 聊天

不变量：对每个 bot 记录，`a.chats` 里至多一条满足 `Role=bot && ProjectID == bot.ProjectID && BotID == bot.Key()` 的聊天。创建参数与现在一致（`internal/app/bot.go:342-354`）：

- `Role = "bot"`；
- `BotID = bot.Key()`；
- `ParentChat = ""`；
- `Mode = bot.PermissionMode`（默认 `auto`；旧的「非 auto 就改回 auto」迁移只对 `permission_mode` 为空的遗留记录执行，已有显式模式的 bot 不被覆盖）；
- `AutoTitle = false`（标题就是 bot 名，sidecar 不得用首轮摘要覆盖）；
- 标题 = `bot.Name`，空则 `BotDefaultName`。

### 3.2 函数边界

| 函数 | 现在 | 改成 |
|---|---|---|
| `EnsureProjectBotChat(projectID)` | 取 primary 记录，取/建第一条聊天（`internal/app/bot.go:321-355`） | 保留为兼容入口：等价于 `EnsureBotChat(projectID, primary.Key())` |
| `EnsureProjectBotChats()` | 每个项目调一次上面的函数（`internal/app/bot.go:444-460`） | 每个项目 `ListBots`，再对每个 bot 调 `EnsureBotChat`；runtime recovery 的 id 列表改成 botID |
| `botChatForProject(projectID)` | 返回第一条 `role=bot`（`internal/app/bot.go:405-420`） | 保留为「primary/第一条」兼容；新增 `botChatForBot(projectID, botID)` 精确匹配 |
| `ensureProjectBotRecord` | 只保证 primary（`internal/app/bot.go:372-390`） | 改成 `ensureBotRecord(projectID, botID)`；`ensureProjectBotRecord` 保留为 primary |
| `adoptProjectBot` | 按 projectID 替换 `Project.Bot`（`internal/app/bot.go:393-402`） | 新增 `adoptProjectBots(projectID, []Bot)` 与 `adoptProjectBot(projectID, Bot)`（按 Key 替换列表中的一条） |
| `botRuntimeFor(projectID)` | key 和 root 都用 projectID（`internal/app/bot.go:477-500`） | `botRuntimeFor(botID)`：从 bot 记录取 projectID，root 按 bot 分 |
| `botRunSnapshot(projectID)` | 取第一条 bot 聊天和 `project.ProjectBot()`（`internal/app/bot.go:553-597`） | `botRunSnapshot(botID)`：按 ID 取聊天和记录；看板仍 `BuildBoard(projectID, ...)` |
| `TickProjectBot(projectID)` | trigger 按项目合并（`internal/app/bot_events.go:88-142`） | `TickBot(botID)`；保留 `TickProjectBot` 为 primary 的兼容包装 |

### 3.3 `BotID` 在 chat_meta 与事件路由里的用法

`Chat.BotID` 的语义固定为「这个聊天属于哪个 bot」：

| 聊天 | `Role` | `BotID` |
|---|---|---|
| 用户聊天 | `user`/空 | 空 |
| bot 聊天 | `bot` | 该 bot 的 `Key()` |
| bot 创建的工作 chat | `work` | 该 bot 的 `Key()` |
| 用户自己开的 chat | `user` | 空（即使被 `chat_watch` 关注） |

路由链（`internal/app/bot_events.go:184-300`）：

1. `botChatStateOwner(c)` 返回 `(projectID, botID)`。工作 chat 用 `c.meta.BotID`；bot 自己的聊天不产生事件（`:195-197`）。
2. 删除 `projectID = botID` 的回退（`:220-225`）。改为：有 `projectID` 时用 `botID` 查 `ListBots(projectID)`；`projectID` 为空时扫描已加载项目的 `Bots` 找 `Key()==botID`；都查不到就返回 `ok=false`——bot 已删除，历史聊天保留，但不再唤醒任何 run。
3. `chat_watch` 注册表仍放在项目 runtime 根下、条目带 `BotID`（`internal/app/bot_watch.go:40-47`）。一个共享 registry 不会让 bot A 认领 bot B 的 watch；owner 取 `watch.BotID`，为空才回退 projectID。所有来源（work chat 的 `BotID`、watch 的 `BotID`）最终都要解析到一个仍存在的 bot 记录，否则按删除后的悬空引用处理：不建 runtime、不入队。
4. `botChatStateEnqueue` 用 `botRuntimeFor(botID)` 入队、`TickBot(botID)` 触发，不再走 projectID（`:289-299`）。
5. 事件 payload 增加 `BotID`（现有 `SourceBotID` 保留，`internal/app/bot_events.go:48-57`），让 prompt 和日志能说清「哪个 bot 的哪个 chat」。
6. 自唤醒抑制比较具体 bot ID（`:255-258`）；两个 bot 关注同一个 chat 时，各自收自己的事件，互不吞并。
7. `markBotTurnSource` / `takeBotTurnSource` 已按 chat 存 bot ID（`internal/app/bot_events.go:150-180`），不用改结构；值从 projectID 变成具体 bot ID。

子工作 chat 的写入点在 `bot_tools.go`：`c.meta.BotID = scope.BotID`（`internal/app/bot_tools.go:617`）、`ParentChat = scope.BotChatID`（`:618`）、`markBotTurnSource(c.meta.ID, scope.BotID)`（`:635`）。`scope.BotID` 来自 bot 聊天的 `meta.BotID`（`:148-154`），所以多 bot 天然正确；现在只是「ID 恰好等于 projectID」，改完就变成真正按 bot。

### 3.4 runtime 目录与 watches

```text
<settings>/bot/projects/<project_id>/                 # 遗留/主 bot 的 runtime（不变）
  inbox.jsonl  timers.json  runs/  outbox.jsonl  watches.json
<settings>/bot/projects/<project_id>/bots/<bot_id>/   # 新 bot 的 runtime
  inbox.jsonl  timers.json  runs/  outbox.jsonl
```

- `BotRuntimeRootFor(projectID, botID)`：`botID == projectID` 时返回旧路径（`internal/app/bot_paths.go:77-85`），否则 `filepath.Join(BotRoot, "bots", botID)`。旧 runtime 的状态文件原地保留，崩溃恢复继续有效。
- `watches.json` 只在项目根保留一份，条目带 `BotID`（`internal/app/bot_watch.go:28-47`）；`registerBotWatch` 仍用项目根（`internal/app/bot_tools.go:1044-1052`）。这样 owner 解析不需要扫描每个 bot 目录。
- `BotRuntimeRoot(projectID)` 保留为 primary 的兼容入口。
- 每个 bot 的 engine 独立：`OpenBotRuntime` 的 `ProjectID` 是项目、`BotID` 是具体 bot（`internal/app/bot.go:54-61`、`:126-137`）。`botRuntimeStore.byProject`/`triggers` 都改成按 botID key。

### 3.5 删除 bot

删除不是硬删聊天：

1. 拒绝删除 primary（`Key()==projectID`）：旧聊天和旧工作 chat 的 `BotID` 都指向它，删掉会让历史归属悬空。
2. 先归档 bot 聊天（设置 `Chat.ArchivedAt`，沿用现有归档语义），再写项目移除该 bot。归档是可逆的，先做，失败就不动记录。
3. 记录写失败：恢复聊天归档状态，返回错误。
4. 记录写成功：该 bot 的 runtime 不再被打开；其工作 chat 保留 `BotID`（悬空引用按现有规则读得出来，`internal/app/bot_record.go:47-52`），但 owner 查不到 bot，事件被丢弃，不会唤醒已删除的 bot。
5. 移动端 snapshot 隐藏归档聊天（`internal/app/mobile.go:44-48`），所以删除后 iPad/iPhone 的 bot 列表自然少一项。
6. 项目记忆、Goals、看板不属于某个 bot，删除 bot 不删除它们。

## 4. macOS UI

### 4.1 Bots 区：每个 bot 一行

现在的 Bots 区是「每个项目一行」：`sidebarBotEntries` 循环项目（`internal/app/bot_board_view.go:386-407`），行名用 `botEntryName(project, chat)` 优先取 `Project.ProjectBot()`（`:363-375`）。改成：

- 外层仍按项目顺序；内层按 `Bots` 顺序（primary 第一，其余按创建时间）。
- 每个 bot 生成一个 `sidebarBotEntry{project, bot, chat, name}`；行数 = 所有项目的 bot 总数。
- 行名 = `bot.Name` → 该 bot 的 bot 聊天标题 → `BotDefaultName`。`botEntryName` 改为接收 `(bot Bot, chat *chatState)`，不再读项目的第一个记录。
- 行副标题 = 项目名 + 状态（沿用 `sidebarBotRow` 的 `subtitle` 拼装，`:446-452`）。同一个项目两个 bot 时，项目名重复是刻意的：它告诉用户这两个入口属于同一项目。
- 行 ID / accessibility label 用 bot 的聊天 ID（没有聊天时用 `bot.Key()`），不要用 projectID，否则两个 bot 的 label 会撞（`:439-474`）。
- 过滤：`filterMatch` 同时匹配 bot 名、项目名、host、path（`:399-403`）；搜索一个项目名应列出它的所有 bot。
- 计数：`sidebarFilterSegments` 的 Bots 数改成 bot 总数（`internal/app/sidebar_projects.go:1237`）；section 标题 tooltip 改成「共 N 个 bot · M 个项目」（`internal/app/bot_board_view.go:416-421`）。
- 空状态：Bots 视图下显示「还没有项目 Bot」；有项目无 bot 时不应发生（启动会补 primary）。

### 4.2 新建、重命名、删除

**新建 Bot。** 两个入口，都调用同一个 `CreateBot(projectID, name)`：

1. Bots 区 section 标题右侧的「+」按钮：默认把 bot 建在当前选中的项目；没有选中项目时打开项目选择菜单。
2. 项目行的右键菜单新增「新建 Bot…」（项目菜单现有「重命名」在 `internal/app/sidebar_projects.go:598-600`），项目上下文明确。

`CreateBot` 流程：校验项目存在 → 生成唯一 ID（8 hex，重试直到项目内不重复且不等于 projectID）→ 构造 `Bot{ProjectID, ID, Name, 默认 memory_scope=project, proactive=quiet, permission_mode=auto, Created}` → 追加 `Bots` 并写项目 → `EnsureBotChat` → 选中新聊天。任何一步失败都回滚列表，不留半个 bot。

**重命名。** bot 行右键菜单「重命名」→ 复用现有重命名对话框，但新增 `renameBotKind`（`internal/app/workflow_ui.go:281-325` 目前只处理 project/chat）。确认时调用 `RenameBotByID(botID, name)`：

- 名字 `cleanName`，空或超过 `botNameMaxRunes` 拒绝（与 `internal/app/mobile_bot.go:189-198` 一致）；
- 先写记录，再写聊天标题；聊天写失败则回滚记录（沿用 `RenameBot` 的顺序，`internal/app/mobile_bot.go:215-240`）；
- 成功后 `adoptProjectBot(projectID, updated)`，Bots 行和 bot 页头立即更新。

**删除。** bot 行右键菜单「删除」，primary 置灰；二次确认后走 §3.5。删除后如果当前正开着它的聊天，退回项目最近的一个会话或 Bots 区。

### 4.3 点击、看板、页头

- 点击 bot 行：`openBot(projectID, botID)`。先找 `botChatForBot`；没有就 `EnsureBotChat` 再 `selectChat`。现有 `openProjectBot` 保留为 primary 的兼容入口（`internal/app/bot_board_view.go:542-556`）。
- 看板：`activeBotChat` 任意 `role=bot` 都成立（`internal/app/bot_board_view.go:35-42`）；`botProjectBoard(projectID)` 不变（`:45-56`）。所以第二个 bot 的页面显示的仍是同一个项目看板，符合 §1.4。
- 页头：`botChatHeaderContent` 当前用 `botEntryName(project, chat)`（`:193-245`），多 bot 下会显示第一个记录的名字。改成按 `chat.meta.BotID` 取记录；副标题仍是「host · 项目名」。看板行点击仍跳工作 chat，不跳 bot 聊天（`:330-357`）。
- Goals / Memory 按钮仍用 projectID（`:231-245`），保持项目级。

### 4.4 键盘与 VoiceOver

- 行本身是 `ButtonBase`，沿用侧栏现有的上下键导航；`sidebarNavItem` 每行登记自己的聊天 ID（`:444`），多行不会争同一个 nav 槽。
- Enter/Space 打开 bot 聊天；右键菜单键打开同一菜单；「+」按钮可通过 Tab 到达，快捷键沿用应用现有的「新建」绑定，不新增全局冲突。
- VoiceOver 标签：行 = `"bot entry <botKey> <name>"`（`:468-472`），值补充项目名和状态；「+」= `"新建 Bot"`，hint = `"在当前项目创建一个新 bot"`；重命名/删除菜单项按角色禁用并给出原因（primary 不可删除）。
- 测试可用 label 前缀 `bot entry`、`bot entry name`、`bot entry state` 定位；新增行不能改变旧单 bot 测试的语义（旧测试仍然只看到一行）。

### 4.5 涉及文件

| 文件 | 改动 |
|---|---|
| `internal/app/projects.go` | `Project.Bots`、读归一化、深拷贝、`ProjectBot` 系列 |
| `internal/app/bot_record.go` | `Bot.ID`/`Key()`、`PermissionMode`、`ListBots`、`BotByID`、`CreateBot`、`UpdateBot`、`DeleteBot` |
| `internal/app/bot.go` | `EnsureBotChat`、`EnsureProjectBotChats`、`botChatForBot`、runtime/snapshot 按 bot |
| `internal/app/bot_tools.go` | `resolveBotToolScope` 按 chat 的 `BotID` 取记录，不再用 `ProjectBot()` |
| `internal/app/bot_chat.go` | bot 系统 prompt / runtime prefs 按 chat 的 `BotID` 取记录 |
| `internal/app/bot_events.go` | owner 解析、payload `BotID`、`TickBot` |
| `internal/app/bot_paths.go` | `BotRuntimeRootFor` |
| `internal/app/bot_board_view.go` | Bots 行、新建/重命名/删除入口、页头按 BotID |
| `internal/app/sidebar_projects.go` | 计数、项目菜单「新建 Bot…」 |
| `internal/app/workflow_ui.go` | `renameBotKind` 对话框 |
| `internal/app/localdocs.go` / `internal/doc/workspace.go` | `bots` 行、upsert 指针列表、映射 |
| `internal/app/chats.go` | `mergeDocList` 的 `same` 参数（与 chats 调用一起改） |
| `internal/app/mobile_bot.go` | 重命名按 bot（P1 只做内部入口，协议在 P2） |

## 5. iPad

### 5.1 `BotProject` 的身份

现在 `BotProject.id` 是 `hostID + projectID`（`ios/JijmMobile/Model/AppModel.swift:20`、`:2858-2860`），`botProjects` 又用这个 id 去重（`:2880`），所以同一项目的第二个 bot 聊天会被吞掉。改成：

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

- `botProjects` 从 `ChatSummary` 派生：`botChatIDs` 里的每条聊天 → `BotProject`；`botID = chat.botID` 非空时用它，空时回退 `chat.id`（极旧 host）。按 `hostID + botID` 去重，不再按 project 去重。
- 排序：项目名 → bot 名 → host → botID，保证同一项目的两个 bot 稳定相邻。
- 旧 host：每个项目仍只有一条 bot 聊天，`bot_id` 通常等于 projectID（`internal/app/mobile.go:66-69` 的语义在旧 host 上就是 projectID），列表仍是一项目一项，不需要特判。
- 删除 bot 后聊天被归档，snapshot 不再下发（`internal/app/mobile.go:44-48`），列表自然消失。

### 5.2 picker 与页头

- `BotProjectPicker` 现在显示 `project.projectName`（`ios/JijmMobile/Views/BotView.swift:159`），accessibility id 用 `project.projectID`（`:185`）。改成主文本 `project.botName`，同一项目有多个 bot 时把项目名作为次级文本；host 有多个时显示 `hostName` 而不是原始 hostID（`:196-198`）。
- accessibility：id = `...bot.pick.<botChatID>`（或 botID），label = `"\(botName)，\(projectName)，\(hostName)"`；选中态保留 `.isSelected`。
- 手机 Header 仍显示 `botTitle`（bot 聊天标题）+ 项目名（`ios/JijmMobile/Views/PhoneBotView.swift:171-193`）；板、Goals、Memory 仍按 projectID 请求（`:194-220`），所以两个 bot 看到同一张项目看板。
- 手机 bot 选择器只在 `projects.count > 1` 时出现（`:225-235`）；同一个项目两个 bot 时 `count` 也会 >1，选择器出现，这是期望行为。
- iPad 轨道栏 `PadBotRailView` 用同一个 `botProjects` 和 picker（`ios/JijmMobile/Views/PadBotRailView.swift:16`、`:40`），因此自动获得多 bot；`PadRootView` 的 Bot 入口打开的是当前选中的 bot（`:358` 附近），不需要新逻辑。

### 5.3 重命名、新建、删除

- 正在合入的 `renameBot` 已经带 `botName`/`hostName` 字段（`ios/JijmMobile/Model/AppModel.swift:14-18`），但调用仍只传 `chatID`（`:2932`）。P2 改为 `renameBot(botID:chatID:to:)`：请求带 `bot_id` 和 `chat_id`，响应更新对应的 `ChatSummary` 和本地文档。
- 新建：iPad 的 Bot 面板标题栏加「+」；调用 `bot.create`，成功后把返回的 `chat_id` 加进本地文档/聊天列表并选中。
- 删除：bot 行的上下文菜单加「删除 Bot」，primary 不显示；调用 `bot.delete` 后从 `chats` 移除/更新，`botProjects` 自动重算。
- 旧 host：`bot.create`/`bot.delete` 返回 `unsupported`；客户端把入口置灰并提示「升级 Mac 上的 jijm 才能管理多个 bot」，不假装成功。

### 5.4 涉及文件

`ios/JijmMobile/Model/AppModel.swift`、`Net/JijmClient.swift`、`Net/JijmProtocol.swift`、`Views/BotView.swift`、`Views/PhoneBotView.swift`、`Views/PadBotRailView.swift`、`App/PadRootView.swift`（如入口需要）、`ios/README.md` 和 smoke 脚本。

## 6. 协议

### 6.1 方法表

| 方法 | 参数 | 返回 | 状态 |
|---|---|---|---|
| `bot.board` | `project_id` | `{project_id, groups[4]}` | 不变；看板项目级 |
| `bot.goals` | `project_id` | `{project_id, goals[], truncated?}` | 不变；Goals 项目级 |
| `bot.memory` | `project_id` | `{project_id, entries[], goals[], pending[], tombstones[], truncated?}` | 不变；项目记忆共享 |
| `bot.list` | `project_id` | `{project_id, bots:[{bot_id,name,created,chat_id}]}` | 新增；旧 host 返回 `unsupported` |
| `bot.create` | `project_id`, `name?` | `{project_id, bot_id, chat_id, name}` | 新增；`name` 空用 host 默认名 |
| `bot.delete` | `project_id`, `bot_id` | `{project_id, bot_id, chat_id}` | 新增；归档 bot 聊天；primary 拒绝 |
| `bot.rename` | `project_id?`, `bot_id?`, `chat_id`, `name` | `{project_id, bot_id, chat_id, name}` | 按 bot 定位；保留 `chat_id` 兼容 |

实现落点：

- `internal/remote/proto.go:616-820` 增加 `BotSummary`、`BotListResult`、`BotCreateResult`、`BotDeleteResult`，`BotRenameResult` 增加 `BotID` 和 `ProjectID`（现有结构在 `:795-800`）。
- `internal/remote/server.go:3898-3984` 增加 case；`botProjectParam`（`:3994-4011`）继续服务 board/goals/memory/list/create/delete；`botRenameParam` 改为同时解码 `bot_id`、`chat_id`、`name`（现有 `:4013-4032`）。
- `internal/app/mobile_bot.go` 增加 `ListBots(projectID)`、`CreateBot(...)`、`DeleteBot(...)`、`RenameBot(botID, chatID, name)`；`RenameBot` 先按 `bot_id` 找记录，`bot_id` 为空时用 `chat_id → Chat.BotID → 记录`，再回退到 primary（兼容未升级的旧客户端）。两者都给出但不一致时返回 `invalid_bot`，不做猜测。
- 错误码沿用 `remote.ErrBotInvalid`（`invalid_bot_rename`，`internal/remote/proto.go:209-213`）表示名字/目标不合法；新增 `invalid_bot`（或复用 `bad_request`）表示 bot 不存在/不可删；`unknown_project`、`unknown_chat`、`unsupported`、`not_ready` 不变。

### 6.2 `ChatSummary.bot_id` 语义

| 客户端/主机 | bot 聊天 | 工作 chat | 普通用户 chat |
|---|---|---|---|
| 新 host | 该 bot 的 `Key()` | 创建它的 bot 的 `Key()` | 空 |
| 旧 host（多 bot 之前） | `projectID`（唯一 bot） | `projectID` | 空 |
| 更旧 host（没有 bot 字段） | 空 + `role` 也可能空 | 空 | 空 |

新客户端必须把 `bot_id` 当作不透明字符串，不做「等于 project_id」的假设；空值只表示「没有 bot 归属」，不能用来推断项目。`role=bot` 且 `bot_id` 为空时，iPad 回退到 `chat.id` 作为 bot 身份（只影响极旧 host 的只读展示）。

### 6.3 旧客户端 / 旧 host 降级

| 场景 | 行为 |
|---|---|
| 新客户端 + 旧 host，读 | `bot.list` 返回 `unsupported`：客户端回退到从 `role=bot` 的聊天派生列表；每个项目只有一条，`bot_id` 读作 projectID；不显示新建/删除 |
| 新客户端 + 旧 host，`bot.rename` | 请求带 `bot_id` + `chat_id`；旧 host 忽略 `bot_id`，按 `chat_id` 找到唯一 bot 并改记录+标题，行为正确 |
| 旧客户端 + 新 host，读 | 带 bot surface 但按项目去重的旧客户端只显示每个项目的第一条 bot 聊天；更旧的、不认识 `role` 的客户端会把多条 bot 聊天都当普通聊天。已知降级，不阻断桌面使用 |
| 旧客户端 + 新 host，`bot.rename` | 只发 `chat_id`；新 host 用该聊天精确找到 bot，正确 |
| 新客户端 + 新 host，多 bot | 全部方法可用；`bot.board/goals/memory` 仍只传 `project_id`，两个 bot 返回同一份项目数据 |
| 旧 host 的同步写入 | 整表 `SaveProjects` 不认识 `bots`，可能在它自己的副本里丢掉第二个 bot；P2 用 host 版本/能力门禁阻止旧 host 参与多 bot 项目的写，且 `bot` dual write 至少保住 primary |

## 7. 测试与风险

### 7.1 测试矩阵

| 主题 | 测试 | 要点 |
|---|---|---|
| 迁移 | 扩展 `TestLocalDocsLegacyDocWithoutBotFields`（`internal/app/localdocs_bot_test.go:124`） | 只有 `bot` 的文档 → `ListBots` 1 条，`Key()==projectID`；聊天 `BotID` 不变；读取不写回 |
| 迁移往返 | 扩展 `TestLocalDocsBotChatAndRecordRoundTrip`（`:94`）、`TestLocalDocsFineGrainedMutationsAndBotRecordOps`（`:301`） | 写回后 `bots` 和 `bot` 都在；旧 reader 仍能读到 primary |
| 创建 | 新增 `TestCreateSecondBot` / 扩展 `TestEnsureProjectBotChatsForLoadedProjects`（`internal/app/bot_lifecycle_test.go:444`） | 同项目两条 bot 聊天，ID 不同，标题不同；primary 仍在第一 |
| 重命名 | 新增 `TestRenameSecondBotOnly`（Go）和 iPad 单测 | 只改目标 bot 的记录和聊天；另一个 bot 不变；primary 兼容旧签名 |
| 删除 | 新增 `TestDeleteBotArchivesChatAndKeepsWorkChats` | 聊天归档、记录移除、工作 chat 保留、primary 拒绝、snapshot 不再下发 |
| 看板共享 | 扩展 `internal/app/bot_board_test.go` | 两个 bot 的工作 chat 出现在同一 `ProjectBoard`；bot 聊天本身不进看板（`internal/app/bot_board.go:186-192`） |
| 事件路由 | 扩展 `internal/app/bot_events_test.go` | 工作 chat `BotID=b2` 的事件只进 b2 的 inbox；b1 的 inbox 不变；删除 b2 后事件被丢弃 |
| 工具作用域 | 扩展 `internal/app/bot_tools_test.go` | b2 的 bot 聊天调工具时，`scope.Bot` 是 b2 的记录（instructions/model/memory_scope），不是 b1 |
| 桌面 Bots 区 | 扩展 `internal/app/bot_surface_test.go`（`:446-604`） | 两行、名字、项目副标题、点击打开各自聊天、菜单项、primary 删除置灰、accessibility label |
| iPad | 新增 `AppModel` 单测 / 扩展 `BotProjectPicker` 可测逻辑 | 同项目两个 bot 都列出；picker 显示 bot 名；rename 只更新目标；旧 host 单 bot |
| 远端 | 扩展 `internal/remote/bot_test.go`、`cmd/jijm-remote-fixture/bot.go` | 两个 bot 的 fixture；`bot.list/create/delete`；旧 host 的 `chat_id` rename 兼容 |
| 并发/合并 | 新增 `mergeDocList` project 相等性测试 | 仅 bot 列表顺序变化不算冲突；两边各加一个 bot 都保留；一边删、另一边改时按现有「远端优先/删除不复活」规则 |

### 7.2 风险

| 风险 | 表现 | 对策 |
|---|---|---|
| `BotID` 歧义 | 旧工作 chat 的 `BotID=projectID`；如果 primary 被删，所有旧 chat 指向不存在的 bot | primary 不可删除；`Key()==projectID` 永远解析到 primary；查不到记录时丢弃事件而不是新建 runtime |
| 旧聊天归属 | 旧 bot 聊天 `BotID=projectID`，新 bot 聊天 `BotID=随机 ID` | 读取时按 `Key()` 匹配，不按「值是否像 projectID」猜测；迁移不重写旧聊天 |
| 远端 host 版本 | 旧 host 的整表写入丢掉 `bots`；旧 host 的 `bot.list` 不支持 | dual write `bot`；`bot.list` 作为能力探测；多 bot 写操作要求 host 升级；合并冲突时以新版副本为准并提示 |
| 双写字段分叉 | `bot` 和 `bots` 是两个 LWW 字段；旧 host 只改 `bot`、新 host 只改 `bots` 时，两边看到的主 bot 名字可能短暂不同 | 新写入始终成对写；`bot`-only op 只合并到 primary；读侧以 `bots` 为准；P3 在最低 host 版本提高后移除 dual write |
| rename 并发 | 两个客户端同时改同一个 bot；记录先写、聊天标题后写，失败会回滚 | 沿用现有「记录优先 + 聊天失败回滚」；不做 per-bot CAS（现阶段成本不值）；UI 串行化同一 bot 的 rename；冲突以最后一次成功写为准 |
| 两 bot 同时 watch 同一 chat | 同一完成事件触发两个 run，重复汇报/噪音 | watch 注册带 `BotID`，各自 inbox 隔离；outbox 仍按 bot 的 `proactive_level` 限流；P1 不做跨 bot 去重 |
| 删除时有 run 在跑 | 归档后 turn 继续写聊天；事件被丢弃 | 先归档再移除记录；runtime 标记停止；已发出的 turn 允许落盘，但不再触发新 run |
| 记忆共享写冲突 | 两个 bot 同时写项目记忆 | 记忆条目本身有版本/`superseded_by`/tombstone（`docs/project-bot.md` §5.2）；项目级最后写入生效；P1 不做 per-bot 记忆 |
| 文档膨胀 | 每项目 16 个 bot 的 instructions 进 1 MiB 文档 | 沿用 16 KiB instructions / 记录上限；`bots` 最多 16 条；超限创建失败并提示 |
| 快照/首屏回归 | 多出的一行打乱旧测试或导航 | 旧单 bot 文档的行为逐字节等价；新增行只追加，不改变 primary 的顺序和 label 前缀 |

### 7.3 与已合入的 `bot.rename` 改动的合并顺序

`bot.rename` 已合入（`bfb58d3`、`799ad04`）：Go 侧 `RenameBot(chatID, name)`（`internal/app/mobile_bot.go:179-242`）、server 的 `bot.rename` case（`internal/remote/server.go:3964-3984`）、iOS 的 `renameBot(_ project:to:)`（`ios/JijmMobile/Model/AppModel.swift:2917-2945`）和 `BotProject.botName/hostName`（`:14-18`）。它按「chat → project → 第一个 bot 记录」实现，即当前单 bot 模型。

合并顺序建议：

1. **rename 已落地，P1 直接在其上演进。** 不需要等待或重写；下面的兼容点仍成立。
2. **P1 把 `RenameBot` 变成薄包装**：`RenameBot(chatID, name)` 从 chat 的 `BotID` 找记录，找不到再回退 primary；新增 `RenameBotByID(botID, name)` 供桌面使用。这样旧 iOS 客户端继续可用，行为对单 bot 不变。
3. **P2 再加 `bot_id` 参数**：`botRenameParam` 同时接受 `bot_id`/`chat_id`；新 iOS 客户端发两个字段；旧 host 忽略 `bot_id` 仍按 `chat_id` 工作。
4. 如果 P1 先合入，rename 分支 rebase 时只需要把 `project.ProjectBot()` 的调用换成 `botByKey`，不要重写两份实现。

## 8. 分阶段实施

### 8.1 P1：模型 + 迁移 + 桌面 Bots 多行 + 创建/重命名/删除

**范围**：只在桌面本地完成，不改 remote 协议方法（`bot.rename` 的 Go 入口保留兼容）。

**要改的文件**

1. `internal/app/projects.go` — `Bots []Bot`、读归一化、`ProjectBot`/`ProjectBots`、深拷贝、`SaveProjects` 写 `bots`。
2. `internal/app/bot_record.go` — `Bot.ID` + `Key()`、`PermissionMode`、`ListBots`、`BotByKey`、`CreateBot`、`UpdateBot`、`DeleteBot`、校验/默认名/ID 生成。
3. `internal/doc/workspace.go` — `doc.Bot.ID`/`PermissionMode`、`doc.Project.Bots`、`upsertPayload.Bots *[]Bot`、`applyProjectUpsert`。
4. `internal/app/localdocs.go` — 项目行/投影映射、`ProjectBots`/`EnsureBot`/`UpdateBot`/`DeleteBot`、`localProjectUpsert.Bots`、`project.upsert` 的字段级写。
5. `internal/app/chats.go` — `mergeDocList` 增加 `same` 参数；更新 chat 调用。
6. `internal/app/bot.go` — `EnsureBotChat`、`botChatForBot`、`EnsureProjectBotChats` 遍历、runtime/snapshot 按 bot、`adoptProjectBot(s)`。
7. `internal/app/bot_tools.go` — `resolveBotToolScope` 按 chat 的 `BotID` 取记录。
8. `internal/app/bot_chat.go` — bot prompt / runtime prefs 按 chat 的 `BotID` 取记录。
9. `internal/app/bot_events.go` — owner 精确解析、payload `BotID`、`TickBot`、runtime 按 bot。
10. `internal/app/bot_paths.go` — `BotRuntimeRootFor`。
11. `internal/app/bot_board_view.go` — Bots 行、`botEntryName(bot, chat)`、新建/重命名/删除入口、页头按 BotID、`openBot`。
12. `internal/app/sidebar_projects.go` — Bots 计数、项目菜单「新建 Bot…」。
13. `internal/app/workflow_ui.go` — `renameBotKind` 对话框与提交。
14. `internal/app/mobile_bot.go` — `RenameBot` 改为按 chat 的 `BotID` 解析；新增内部 `RenameBotByID`（协议 case 留到 P2）。
15. 测试：`internal/app/bot_record_test.go`、`bot_lifecycle_test.go`、`bot_surface_test.go`、`bot_events_test.go`、`localdocs_bot_test.go`、`bot_board_test.go`、`bot_tools_test.go`、`internal/app/workflow_ui_test.go`。

**验收标准**

- 旧文档（只有 `bot`）加载后 `ListBots` 返回 1 条，`Key()==projectID`；bot 聊天、子 chat、runtime 目录都不变，读取不产生写。
- 同一项目创建第二个 bot：Bots 区两行；两行名字不同、副标题都是项目名；各自打开自己的聊天；两个 bot 的页头各自显示自己的名字。
- 重命名第二个 bot 只改它的记录和聊天标题；primary 的名字、聊天、旧工作 chat 不变。
- 删除第二个 bot：其 bot 聊天归档、记录移除、工作 chat 保留；primary 的删除菜单置灰；项目记忆/Goals/看板不受影响。
- 两个 bot 的工作 chat 出现在同一张项目看板上；`BuildBoard` 不把 bot 聊天放进看板。
- 工作 chat 完成事件只唤醒其 `BotID` 对应的 bot；另一个 bot 的 inbox 不增加；删除 bot 后事件被丢弃。
- 所有旧单 bot 测试保持通过；新增测试覆盖迁移、创建、重命名、删除、路由、看板共享。
- `go test ./internal/app ./internal/doc ./internal/remote` 通过（只读验证，不在本设计阶段执行）。

### 8.2 P2：iPad / 协议

**范围**：多 bot 在受控客户端可读可管理；旧 host/旧客户端继续工作。

**要改的文件**

1. `internal/remote/proto.go` — `BotSummary`、`BotListResult`、`BotCreateResult`、`BotDeleteResult`、`BotRenameResult.project_id/bot_id`。
2. `internal/remote/server.go` — `bot.list`/`bot.create`/`bot.delete` case、`botRenameParam` 支持 `bot_id`、`botProjectParam` 复用。
3. `internal/app/mobile_bot.go` — `ListBots`/`CreateBot`/`DeleteBot`/`RenameBot(botID, chatID, name)`；`botProjectScope` 改为「项目存在且有 bot」而不是「有第一条 bot 聊天」。
4. `cmd/jijm-remote-fixture/bot.go`、`cmd/jijm-remote-fixture/main.go`、`cmd/jijm-remote-fixture/bot_test.go` — 两个 bot 的 fixture 和测试。
5. `internal/remote/bot_test.go` — list/create/delete/rename（含旧 `chat_id` 兼容）。
6. `ios/JijmMobile/Model/AppModel.swift` — `BotProject.botID`、`botKey(hostID:botID:)`、`botProjects` 派生/去重、`renameBot(botID:chatID:to:)`、create/delete action。
7. `ios/JijmMobile/Net/JijmClient.swift`、`Net/JijmProtocol.swift` — 新 payload 与方法。
8. `ios/JijmMobile/Views/BotView.swift` — picker 显示 `botName`/`hostName`、accessibility id 用 bot id。
9. `ios/JijmMobile/Views/PhoneBotView.swift` — `selectedID` 用 bot 身份；项目名/看板仍 projectID。
10. `ios/JijmMobile/Views/PadBotRailView.swift` — 同一 picker 和选择逻辑。
11. `ios/README.md`、`ios/Scripts/sim-use-*.sh` — 多 bot fixture 的 smoke 断言。

**验收标准**

- 同一项目两个 bot 在 iPhone/iPad 都出现；picker 显示 bot 名，项目名作为次级信息；选中第二个 bot 打开它自己的聊天。
- picker/header 的 accessibility id 不冲突；VoiceOver 能读出 bot 名和项目名。
- 重命名第二个 bot 只更新它；`ChatSummary` 和本地文档同步；重开 App 后名字保持。
- 两个 bot 的看板/Goals/Memory 返回同一份项目数据，请求参数仍是 `project_id`。
- `bot.create` 返回的 bot 出现在列表；`bot.delete` 后聊天归档并从列表消失；primary 删除返回 `invalid_bot`。
- 旧 host：`bot.list` 返回 `unsupported` 时客户端回退单 bot 展示，新建/删除置灰；旧客户端只发 `chat_id` 的 `bot.rename` 仍成功。
- iOS 单测/模拟器 smoke 与 Go 侧 `go test ./internal/remote ./internal/app` 通过。

### 8.3 P3：清理旧入口

- `docs/project-bot.md` 改为 v3：删除 `bot-count=one`，把「多 bot」从 v1.1 提前；保留共享看板/记忆的说明。
- `EnsureProjectBotChat`、`botChatForProject`、`TickProjectBot`、`BotRuntimeRoot` 只保留一个发布周期的兼容别名；调用点全部迁到按 bot 的版本后删除。
- 移除 `Project.Bot` 的 dual write（确认所有同步 host 都支持 `bots` 后）；在此之前保留。
- 移除 iOS 的 `bot_id` 空回退（等最低支持 host 版本提高后）。
- 删除 fixture/测试里的「一项目一 bot」假设；把多 bot 作为默认 fixture。

**验收标准**：仓库内不再有「一个项目一个 bot」的注释或默认值；旧文档仍可读（迁移路径保留）；新文档只写 `bots` 时旧 host 的最低版本要求写进 `docs/architecture.md` 或 host 接口文档。

## 9. 需要用户拍板

1. **primary 是否可删除。** 本文建议不可删：`Key()==projectID` 的 bot 承载所有旧聊天归属。若希望「任意 bot 都能删」，需要额外的 BotID 重映射/墓碑机制，成本明显更高。
2. **per-bot 权限模式。** 本文建议 `Bot.PermissionMode` 默认 `auto`，允许 `dontAsk`，不允许 `plan`/`default`；但这会推翻 `docs/project-bot.md` 的「bot chat 固定 auto」安全决策（`docs/project-bot.md:321`、`internal/app/bot.go:331-339`）。如果坚持固定 auto，`permission_mode` 字段只存不用，语义上就不满足「每个 bot 自己的权限模式」。
3. **看板/Goals/记忆共享。** 本文建议保持项目级共享（§1.4）。如果产品上需要「每个 bot 自己的看板」，需要给 `BoardChat` 加 `BotID`、给 Goals/记忆加 bot 维度，并决定「用户聊天归谁」。
4. **旧 host 策略。** 是否允许旧 host 参与多 bot 项目的写？本文建议：读可以（dual write 保 primary），新建/删除 bot 要求 host 升级；整表 `SaveProjects` 的旧 host 写入用能力门禁挡住，避免丢第二个 bot。
5. **默认名与上限。** 建议新 bot 默认 `Bot 2`、`Bot 3`…，每项目最多 16 个；名字允许重复，展示用「名字 + 项目」区分。
6. **删除语义。** 本文建议归档 bot 聊天、保留工作 chat 的 `BotID` 作为历史来源、事件丢弃。若希望工作 chat 一并归档，需要在删除时列出并确认。
