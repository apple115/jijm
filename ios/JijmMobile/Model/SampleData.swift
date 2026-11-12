import Foundation

/// The screen layer reads only this protocol. `SampleDataSource` is the first
/// pass; a future network/event source can implement the same contract without
/// touching the views.
protocol JijmDataSource {
    var chats: [ChatSummary] { get }
    var runs: [Run] { get }
    var threads: [String: [ChatMessage]] { get }
}

struct SampleDataSource: JijmDataSource {
    var chats: [ChatSummary] { Self.sampleChats }
    var runs: [Run] { Self.sampleRuns }
    var threads: [String: [ChatMessage]] { Self.sampleThreads }

    static let sampleChats: [ChatSummary] = [
        ChatSummary(
            id: "refine-workspace",
            title: "Refine the workspace",
            project: "jijm",
            time: "14:32",
            preview: "正在检查小窗口布局…",
            status: .running,
            day: .today,
            needsApproval: false,
            runID: "t7"
        ),
        ChatSummary(
            id: "review-the-git-split",
            title: "Review the git split",
            project: "jijm",
            time: "13:10",
            preview: "diff 已按文件分组，待合并",
            status: .done,
            day: .today,
            needsApproval: false,
            runID: "t5"
        ),
        ChatSummary(
            id: "ship-preview-2",
            title: "Ship preview.2",
            project: "jijm",
            time: "11:48",
            preview: "git push origin master",
            status: .blocked,
            day: .today,
            needsApproval: true,
            runID: "t9"
        ),
        ChatSummary(
            id: "docs-pass",
            title: "Docs pass",
            project: "jijm",
            time: "18:06",
            preview: "已更新 architecture.md",
            status: .idle,
            day: .yesterday,
            needsApproval: false,
            runID: "t3"
        ),
        ChatSummary(
            id: "sidebar-counts",
            title: "Sidebar counts",
            project: "design-system",
            time: "16:20",
            preview: "已合并到 master",
            status: .done,
            day: .yesterday,
            needsApproval: false,
            runID: nil
        ),
        ChatSummary(
            id: "icon-audit",
            title: "Icon audit",
            project: "design-system",
            time: "10:14",
            preview: "26 个图标已对齐",
            status: .idle,
            day: .yesterday,
            needsApproval: false,
            runID: nil
        )
    ]

    private static let refineOutput: [TerminalLine] = [
        TerminalLine("✻ Welcome to Claude Code", .dim),
        TerminalLine("  cwd: /Users/apple115/Develop/jijm", .dim),
        TerminalLine(""),
        TerminalLine("> 让聊天成为主角，保留现有工具和项目工作流", .prompt),
        TerminalLine(""),
        TerminalLine("● 界面调整", .bullet),
        TerminalLine("  - 统一阅读宽度和留白"),
        TerminalLine("  - 工具活动收成一行"),
        TerminalLine("  - 检查器五页共用同一套页头"),
        TerminalLine(""),
        TerminalLine("✓ 布局检查通过", .ok),
        TerminalLine("✻ 正在检查小窗口布局…", .warn)
    ]

    private static let refineChanges: [ChangedFile] = [
        ChangedFile(id: "shell-go", path: "internal/app/shell.go", additions: 48, deletions: 12),
        ChangedFile(id: "inspector-go", path: "internal/app/inspector.go", additions: 31, deletions: 7),
        ChangedFile(id: "view-go", path: "internal/app/view.go", additions: 21, deletions: 4),
        ChangedFile(id: "git-panel-go", path: "internal/app/git_panel.go", additions: 12, deletions: 2)
    ]

    static let sampleRuns: [Run] = [
        Run(
            id: "t7",
            name: "ui-refine",
            project: "jijm",
            branch: "master",
            machine: "local",
            status: .running,
            subtitle: "正在检查小窗口布局",
            elapsed: "12m",
            output: refineOutput,
            changedFiles: refineChanges,
            browserURL: URL(string: "http://localhost:5173")
        ),
        Run(
            id: "t9",
            name: "Ship preview.2",
            project: "jijm",
            branch: "master",
            machine: "local",
            status: .awaitingApproval,
            subtitle: "等待审批 git push",
            elapsed: "3m",
            output: [
                TerminalLine("✻ Welcome to Claude Code", .dim),
                TerminalLine("  cwd: /Users/apple115/Develop/jijm", .dim),
                TerminalLine(""),
                TerminalLine("> 推送 preview.2 预览版", .prompt),
                TerminalLine(""),
                TerminalLine("✓ 发布检查通过", .ok),
                TerminalLine("✻ 等待推送审批…", .warn)
            ],
            changedFiles: [
                ChangedFile(id: "release-json", path: "release.json", additions: 6, deletions: 2),
                ChangedFile(id: "update-go", path: "internal/update/update.go", additions: 18, deletions: 5)
            ],
            browserURL: nil
        ),
        Run(
            id: "t5",
            name: "Review the git split",
            project: "jijm",
            branch: "master",
            machine: "local",
            status: .completed,
            subtitle: "diff 已按文件分组",
            elapsed: "1h",
            output: [
                TerminalLine("✻ Welcome to Claude Code", .dim),
                TerminalLine("  cwd: /Users/apple115/Develop/jijm", .dim),
                TerminalLine(""),
                TerminalLine("> 检查 git 分栏和窄窗口 diff", .prompt),
                TerminalLine(""),
                TerminalLine("● 变更", .bullet),
                TerminalLine("  - 4 个文件按目录分组"),
                TerminalLine("  - 窄窗口自动收起次要栏"),
                TerminalLine(""),
                TerminalLine("✓ 检查完成", .ok)
            ],
            changedFiles: [
                ChangedFile(id: "git-panel-go", path: "internal/app/git_panel.go", additions: 26, deletions: 9),
                ChangedFile(id: "git-review-go", path: "internal/app/git_review_ui.go", additions: 14, deletions: 6),
                ChangedFile(id: "view-go", path: "internal/app/view.go", additions: 8, deletions: 3),
                ChangedFile(id: "shell-go", path: "internal/app/shell.go", additions: 5, deletions: 1)
            ],
            browserURL: nil
        ),
        Run(
            id: "t3",
            name: "Docs pass",
            project: "jijm",
            branch: "master",
            machine: "local",
            status: .completed,
            subtitle: "architecture.md 已更新",
            elapsed: "18m",
            output: [
                TerminalLine("✻ Welcome to Claude Code", .dim),
                TerminalLine("  cwd: /Users/apple115/Develop/jijm", .dim),
                TerminalLine(""),
                TerminalLine("> 更新架构文档", .prompt),
                TerminalLine(""),
                TerminalLine("✓ docs/architecture.md 已更新", .ok)
            ],
            changedFiles: [
                ChangedFile(id: "architecture-md", path: "docs/architecture.md", additions: 24, deletions: 6)
            ],
            browserURL: nil
        )
    ]

    static let sampleThreads: [String: [ChatMessage]] = [
        "refine-workspace": [
            ChatMessage(id: "refine-date", kind: .date("今天 14:02")),
            ChatMessage(
                id: "refine-user",
                kind: .user("让聊天成为主角，保留现有工具和项目工作流"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "refine-orchestrator",
                kind: .orchestrator("我先看一遍现有布局和检查器，再按同一套页头收口。改动集中在留白、行高和状态层级，不动三栏结构。"),
                accessibilityID: "chat.message.orchestrator"
            ),
            ChatMessage(
                id: "refine-tool",
                kind: .tool(
                    summary: "读取 3 个文件 · 运行 go test",
                    detail: "读取 internal/app/shell.go\n读取 internal/app/view.go\n读取 internal/app/git_panel.go\n$ go test ./...\nok   jijm/internal/app   0.42s"
                ),
                toolState: .succeeded
            ),
            ChatMessage(id: "refine-run", kind: .runCard(runID: "t7")),
            ChatMessage(
                id: "refine-approval",
                kind: .approval(command: "git push origin master", hint: "将 2 个提交推送到 origin/master")
            )
        ],
        "review-the-git-split": [
            ChatMessage(id: "review-date", kind: .date("今天 13:10")),
            ChatMessage(
                id: "review-user",
                kind: .user("检查 split 模式和窄窗口下的 diff"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "review-orchestrator",
                kind: .orchestrator("diff 已按文件分组，合计 4 个文件。左右分栏在窄窗口下会自动收起次要栏。"),
                accessibilityID: "chat.message.orchestrator"
            ),
            ChatMessage(id: "review-run", kind: .runCard(runID: "t5"))
        ],
        "ship-preview-2": [
            ChatMessage(id: "ship-date", kind: .date("今天 11:48")),
            ChatMessage(
                id: "ship-user",
                kind: .user("推送 preview.2 预览版"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "ship-orchestrator",
                kind: .orchestrator("改动已就绪，签名和发布检查都通过，等待推送审批。"),
                accessibilityID: "chat.message.orchestrator"
            ),
            ChatMessage(id: "ship-run", kind: .runCard(runID: "t9")),
            ChatMessage(
                id: "ship-approval",
                kind: .approval(command: "git push origin master", hint: "将 2 个提交推送到 origin/master")
            )
        ],
        "docs-pass": [
            ChatMessage(id: "docs-date", kind: .date("昨天 18:06")),
            ChatMessage(
                id: "docs-user",
                kind: .user("更新架构文档"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "docs-orchestrator",
                kind: .orchestrator("architecture.md 已更新，补充了 sidecar 与 capability manager 的边界。"),
                accessibilityID: "chat.message.orchestrator"
            )
        ],
        "sidebar-counts": [
            ChatMessage(id: "sidebar-date", kind: .date("昨天 16:20")),
            ChatMessage(
                id: "sidebar-user",
                kind: .user("把侧栏的计数补上"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "sidebar-orchestrator",
                kind: .orchestrator("计数已经和项目过滤对齐，改动已合并到 master。"),
                accessibilityID: "chat.message.orchestrator"
            )
        ],
        "icon-audit": [
            ChatMessage(id: "icon-date", kind: .date("昨天 10:14")),
            ChatMessage(
                id: "icon-user",
                kind: .user("对齐图标和发丝线"),
                accessibilityID: "chat.message.initialUser"
            ),
            ChatMessage(
                id: "icon-orchestrator",
                kind: .orchestrator("26 个图标已对齐到统一的 1.6px 描边和 24px 画布。"),
                accessibilityID: "chat.message.orchestrator"
            )
        ]
    ]
}
