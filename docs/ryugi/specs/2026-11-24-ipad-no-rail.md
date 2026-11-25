# iPad shell: desktop-like, no right rail

Status: approved 2026-11-24 (navigation A + per-tool presentation). Artboard:
`ipad-no-rail`; rationale: `ipad-no-rail-rationale`.

## 1. Goal

Replace the iPad's right-hand rail with a desktop-like two-pane shell:

```
┌──────────────┬─────────────────────────────────────┐
│ sidebar 264  │ chat header 44                      │
│ projects     ├─────────────────────────────────────┤
│ chats        │ conversation 660 (540 with float)    │
│ runs         │                                     │
│ footer       │ composer                             │
└──────────────┴─────────────────────────────────────┘
```

The conversation is the primary surface at every width. Tools are layers, not
a column. The phone shell (`PhoneRootView`) is unchanged.

## 2. Navigation: A fixed sidebar

- 264 pt wide at ≥ 980 pt. Projects are sections; each section lists its bot
  row first, then ordinary chats. A trailing “运行” section lists runs.
- Sidebar top row 44: wordmark `jijm`, host connection dot, new-chat button.
  New chat uses the active chat's project, or the last-used host when there is
  none.
- Filter field 32: matches project name, chat title and run name.
- Each project row: folder, project name, host label (from its chats), plus
  button that starts a new chat in that project.
- Bot row: sparkles, bot name, `等你` when the bot chat needs approval or an
  answer. Tap opens the bot chat.
- Chat row: message icon, title, running spinner, attention dot. Active row
  uses `Theme.selectedRow`.
- Run row: terminal icon, run name, terminal id tag, cwd. Tap opens the chat
  whose `runID` matches and selects the terminal tool.
- Footer 44: settings gear, connection state. Tapping the state reconnects
  when paired, otherwise opens Settings.
- No archive entry: the iOS app has no archive feature; do not draw a dead
  control.
- Empty project/chat states reuse the existing copy and `emptyChat` styling.

## 3. Tools: per-tool presentation

A single `PadTool` selection drives one layer. Selecting the active tool again
closes it. Selection is remembered per chat.

| Tool | Presentation | Content |
| --- | --- | --- |
| 变更 (diff) | T1 floating card, 320 wide, top 54, trailing 14, bottom 14 | `GitChangesView(projectID:)` |
| 终端 (terminal) | T2 full page | `RunTerminalPane(run:)` |
| 文件 (files) | T2 full page | `ChatFilesPane(projectID:)` |
| 电脑 (computer) | T2 full page | `ComputerView()` |
| 草图 (sketch) | T3 bottom sheet, height 452, large detent | `SketchPanelView` |
| Bot | not a tool | header sparkles on bot chats opens `PadBotRailView` in a sheet |

- Chat header 44: optional sidebar toggle (below 980), title 15, run spinner
  and status, host label, tool buttons 32 (44 pt hit area), active tool uses
  `Theme.accentSoft`.
- Tool availability: diff/files need a project ID; terminal needs a run;
  sketch and computer are always available.
- T1 reserves width: while the diff float is open the chat column lays out in
  the remaining width and `ChatView` caps its column at 540; closed it caps at
  660. The float never covers text.
- T2 page: a 44 pt page bar under the chat header with a `对话` back chip and
  segments for the page tools. The chat header stays visible; the composer is
  hidden while a page is open. Returning to 对话 keeps the selected tool
  remembered but closed.
- T3 sheet: grabber, `SketchPanelView`; lazy `SketchStore` load happens on
  first open. The panel's own expand action still opens the full-screen sketch
  editor.
- Bot chats: the normal header tools plus a sparkles button that presents the
  existing `PadBotRailView` (board, goals, memory) in a large sheet.

## 4. Adaptive width

Reuse `PadLayoutMode` thresholds:

- `wide` ≥ 980: fixed 264 sidebar, chat fills the rest.
- `overlay` 700–979: sidebar hidden by default; a header button slides a
  280 pt sidebar over the chat with a scrim. Selecting a chat closes it.
- `sheet` < 700: sidebar in a full-screen cover opened from the header.

Portrait iPad (834) therefore uses the overlay; “desktop-like” is a landscape
state, not a promise at every orientation.

## 5. Data and pure state

New pure types in `ios/JijmMobile/Model/PadShellState.swift`:

- `enum PadTool: String, CaseIterable, Identifiable { files, diff, terminal, sketch, computer }`
  with `title`, `systemImage`, `accessibilityID`, `presentation`.
- `enum PadToolPresentation { floating, page, sheet }`.
- `struct PadToolMemory` — per-chat selection; `select(_:for:)` toggles and
  `tool(for:)` restores.
- `struct PadSidebarSection` + `PadSidebarProjection.make(chats:botProjects:
  projects:query:)` returning project sections (bot first, ordinary chats,
  unassigned last) and filtered runs. Bot chats never appear as ordinary rows.
- Keep `PadSessionState` launch resolution; remove its `PadPanelState`
  dependency on `PadRailTab` when `PadRail.swift` is deleted.

## 6. Accessibility IDs for verification

- Sidebar: `pad.sidebar`, `pad.sidebar.filter`, `pad.sidebar.new`,
  `pad.sidebar.project.<key>`, `pad.sidebar.bot.<key>`,
  `pad.sidebar.chat.<chatID>`, `pad.sidebar.run.<terminalID>`,
  `pad.sidebar.settings`, `pad.sidebar.host`.
- Header: `pad.topbar` (wordmark/launch probe), `pad.chat.title`,
  `pad.chat.sidebar`, `pad.tool.<tool>`, `pad.bot.open` (bot chats only).
- Layers: `pad.tool.float`, `pad.tool.page`, `pad.tool.sheet`,
  `pad.tool.page.back`, `pad.tool.page.<tool>`.
- Keep `pad.bot.board`, `pad.bot.title` and goal/memory IDs from the existing
  `PadBotRailView`.

## 7. Verification

- Pure state: XCTest in `JijmMobileTests/PadShellStateTests.swift`; watched red
  before implementation.
- UI: build the `JijmMobile` scheme for the iPad Pro 11-inch simulator,
  launch, and capture wide/overlay/sheet screenshots with `sim-use`.
- Update `ios/Scripts/sim-use-ipad-bot.sh` where it asserts the removed rail
  and top-bar Bot entry; the Bot board must remain reachable from the sidebar
  row and the bot-chat header.

## 8. Out of scope

- Phone layouts, desktop UI, protocol or host changes.
- Sketch business logic; only its container moves.
- Search inside the conversation, archive, and new server capabilities.

## Rulings (implementation decisions)

- Archive is omitted from the sidebar footer because iOS has no archive
  feature; the footer carries Settings and connection instead.
- Run rows select the matching chat and terminal rather than opening a run page
  the iOS app does not have.
- The Bot board keeps `PadBotRailView` as a sheet instead of being rebuilt as a
  chat page; this preserves goals/memory and existing IDs while removing the
  rail.
- `ChatView` gains a `columnWidth` parameter; the default stays 660 and the
  float case passes 540.
