# local / remote host 统一（host 接口）设计

- 日期：2026-11-15
- 状态：方向已确认，待实现。第一批只做 Git。
- 决策来源：.ryugi/artifacts/document/local-remote-parity（第 1 轮 7 个问题，用户以“可以的 继续吧”接受全部推荐）。

## 1. 背景

local 和 remote host 现在是两条平行实现：本地面板直接调 Go（git.Repo、os、hc attach、gh），远端面板走 internal/remote 的 RPC（git.status、git.diff、shell.text、files.read 等），客户端另有一套 remotegit.go、remote_shell.go 适配层。每加一个能力要改三处：服务端加方法、客户端加调用、UI 加一条“远端不支持”的守卫。漏掉任何一处就是静默的只读、没颜色、不能滚——远端 Git 历史不能展开、终端没有颜色/光标/滚动都是这么来的。

目标是把“数据从哪来”变成唯一的差别：同一套 UI、同一套行为，本机一个实现，链路一个实现。

## 2. 已确认的决策

| 问题 | 决定 |
| --- | --- |
| 统一放在哪一层 | App 层 host 接口，本地/远端两个实现 |
| 服务端实现 | 复用桌面端同一份本地实现，server 直接把它注册成 RPC |
| 调用模型 | 接口同步；UI 在后台 goroutine 调用，结果 submit 回 UI 线程 |
| 旧 host 兼容 | 不保留逐功能降级，按接口版本整体要求；低于最低版本给统一提示 |
| 首批范围 | 先 Git，跑通框架再推 Files / GitHub / Terminal / Computer |
| 终端 | 同一个 terminal 控件 + Conn（本地 hc attach，远端 Mirror 帧） |
| chat.* | 保持独立，不进 host 接口（语义是“在 host 上开/发/停会话”） |

## 3. 目标与非目标

目标：

- UI 只面向 host 接口，不再出现“本地这样、远端那样”的数据分支。
- 一处实现、一处测试：同一个面板在本地和远端走同一份代码。
- 加能力的成本变成“接口加方法 + 两端各一个薄实现”，漏实现是编译错误或测试失败，不是运行时静默降级。

非目标（本轮不做）：

- 远端写操作（git stage / commit / push 等），只做读一致。
- chat.*、sync、blob 等会话/同步协议的重构。
- iOS 端改动。

## 4. 结构

### 4.1 新包 internal/host

按域拆接口，UI 只依赖它：

    type Host interface {
        ID() string
        Caps() Caps
        Git() Git
        Files() Files
        GitHub() GitHub
        Terminal() Terminal
    }

    type Caps struct {
        Version int
        Domains uint32
    }

    type Git interface {
        Repos(ctx context.Context, project ProjectRef) ([]string, error)
        Status(ctx context.Context, project ProjectRef, repo string) (StatusResult, error)
        FileDiff(ctx context.Context, project ProjectRef, repo string, entry Entry) (FileDiffResult, error)
        CommitDiff(ctx context.Context, project ProjectRef, repo, hash string, contextLines int) (DiffResult, error)
        WorktreeDiff(ctx context.Context, project ProjectRef, repo string) (FileDiffResult, error)
    }

ProjectRef 表示 UI 眼里的项目（项目 id 或路径，由实现自己解析），repo 为空表示项目根。Files、GitHub、Terminal 用同样的形状；Terminal.Attach 返回一个带 Resize 的 io.ReadWriteCloser，本地实现返回 hc attach 流，远端实现返回链路 Conn。

### 4.2 两个实现

- LocalHost：直接调用现有逻辑（internal/git、os、gh、hc attach）。桌面端跑本地 chat 时用它；jijm-host 也是同一个二进制，server 端注册的也是它。
- RemoteHost：同样的方法，内部调用链路上的 RPC（沿用现有方法名和参数），把 JSON 结果映射成同一套类型。UI 看不出区别。

### 4.3 RPC 方法表

internal/remote 里维护一张方法表：方法名 → 参数/结果类型 → 处理函数。处理函数由 LocalHost 提供，不再为每个功能手写平行后端。两端共用这张表；加一个接口方法而没加对应处理，测试直接失败。

现有 Backend 的可选接口（GitReposBackend 等）保留给测试 fixture；生产后端改为同一份 LocalHost。

### 4.4 调用模型

接口是同步的。UI 侧统一用一个 helper：在后台 goroutine 里调接口，用现有的 submit 把结果投回 UI 线程；RemoteHost 在内部阻塞等 RPC。面板里的 seq / target 校验保留一份，不再每个面板各写一遍。

### 4.5 版本协商

hello 事件里加 host 接口版本（或复用握手 V）。客户端要求最低版本；低于它，远端面板统一显示一条“host 版本过旧，需要升级”，不再逐功能探测 unsupported。同一个版本的 host 与客户端行为完全一致，这是 lockstep 的含义。

## 5. Git 迁移步骤（第一批）

1. 合入已完成的两份传输层工作：remote-git-history worktree 的 git.commit RPC 与 git.status 的 limit 分页；remote-terminal-vt 分支（终端阶段用，先并入集成分支避免二次冲突）。
2. 新建 internal/host：类型、接口、Caps；先只实现 Git。
3. LocalHost.Git：把 internal/app/mobile_git.go 里的 gitStatusAt / gitDiffAt / CommitDiff 逻辑抽成不依赖 App 状态的实现（命令执行器 + 目标目录作为入参），桌面本地 chat 与 host server 共用。
4. RemoteHost.Git：包一层 link.Call，方法名与参数沿用 git.repos / git.status / git.diff / git.commit。
5. 服务端：把 LocalHost.Git 的方法注册进方法表，删除 mobile_git.go 里重复的适配代码。
6. 面板：git_panel.go 只调用 host.Git()，删除 remotegit.go 里重复的 load/apply 流程与 remoteGitReadOnly 分支；保留一份 target 归属校验。远端点击提交展开 patch、加载更多与本地完全同路。
7. 测试：现有的远端 Git 用例保持通过；新增“同一份 fixture 数据下，本地与远端得到相同的面板状态”的用例；删除只测旧分支的用例。

## 6. 验证

在 worktree wt/host-unified 内：

- go build ./...
- go test ./internal/app ./internal/remote -count=1
- 远端 Git 面板：点击提交展开 patch、加载更多、无只读守卫。
- 本地 chat 的 Git 面板行为不变。
- 低版本 host：只出现一条升级提示，不出现逐功能守卫。

## 7. 风险与边界

- 这次是跨模块重构，按域推进；本轮只 Git，其他域暂时保留旧路径，等框架验证完再迁移。
- Terminal 阶段把 remote-terminal-vt 的 Mirror/Conn 实现挂到 Terminal.Attach，删掉文字投影的远端分支。
- 远端 resize 的已知边界（桌面抽屉打开时尺寸归桌面 view）不在本轮解决。

## 8. 产物

- 设计讨论：.ryugi/artifacts/document/local-remote-parity（第 1 轮 7 个问题与选择）。
- 传输层预研：wt/remote-terminal-vt 分支 215de3e；wt/remote-git-history 未提交改动。

## 9. Builder check 之后确定的事项（我的决定）

1. 写操作闸门不能删。remoteGitReadOnly 现在是写操作的安全闸，直接删掉会让远端 chat 对本地仓库执行 stage/commit/push。做法：把“能不能写”变成 host 能力（GitHost.CanWrite() bool，本版远端 false、本地 true）；所有写入口（runGitWrite、Review、openGitFileInFiles 等）一律查目标 host 的能力，不再散落 remoteGitReadOnly。测试 TestRemoteGitPanelIsReadOnly 保留其意图，改为断言能力闸门。
2. 第一批做 Git 面板读能力的完整对齐：接口补齐 Worktrees、Branches、Status 的 limit、FileDiff/CommitDiff/WorktreeDiff 的 contextLines、Repos 的 Root/Limited/Error；新增 git.worktree、git.worktrees、git.branches 等 RPC（沿用现有命名风格），远端工作树与分支选择器、diff context 菜单和本地同路。写操作（stage/commit/push/建分支等）不在第一批。
3. 版本走 hello 事件的新字段 host_api，不复用握手 V（复用会在握手期拒绝旧 host 和未升级的 iOS，而 iOS 是非目标）；语义是最低版本：新客户端要求 host_api 不低于当前值，低版本远端面板统一一条“host 版本过旧”提示；新 host 仍服务旧客户端（旧客户端忽略该字段）。Caps.Domains 允许同版本按平台缺域（例如 Linux host 没有 macOS Computer、没有 gh），缺域时对应面板统一禁用并给原因，不做逐方法探测。
4. ProjectRef 是“目标”而不是纯项目：{ProjectID, RunID, Machine, Cwd}，由 app 根据 Machine 选择 LocalHost 或该 machine 的 RemoteHost；这样 gitBaseTarget 现有的 run/cwd 回退和跨机器 hc 目标都保留。
