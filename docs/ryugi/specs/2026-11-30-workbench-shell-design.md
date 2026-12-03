# Workbench shell v1

Status: approved 2026-11-30 (artifact `.ryugi/artifacts/document/agent-workbench/doc.xml`;
visual boards `.ryugi/artifacts/artboard/agent-workbench-ui`, pages shell/bot/bot-memory).
Parent design: `docs/ryugi/specs/2026-11-30-agent-workbench-design.md`.

## 1. Goal

Replace the sidebar + right inspector with the approved workbench shell:

- left rail 224: project switcher, Bot, Chat, Git, 终端, 文件, footer (归档/设置/连接);
- Chat page: 272 recent-chat column + the existing conversation, no tool rail;
- Bot page: conversation + page-owned board column 330, and a memory subpage
  (Bot 记忆 | 项目记忆) with new/edit/delete;
- Git, Files and Terminal pages: their existing panels drawn in the new
  page, full width (the Git three-column page, Files tree and terminal
  worker group are later phases);
- the right inspector and chat tool rail are no longer drawn; SSH has no
  entry. The inspector code/tests may remain, unused;
- Host RPC v11 (already landed) is not used by this phase except that the
  existing Git panel still loads through `git.open`.

## 2. Non-goals

Git three-column page and GitHub review merge; Files tree; terminal worker
group; AI summary/commit; file handoff; scheduled tasks; iOS/mobile; SSH
deletion. The rail's Git count may be a simple changed-file count; the
per-repo counts are later.

## 3. Decisions

- `workbenchPage`: bot, chat, git, terminal, files. Chat is the startup page.
- The rail is a new component; the old sidebar is not drawn. Its project
  tabs become the project switcher popover; the bot card becomes the Bot nav;
  the terminal section moves to the rail; the chat list moves to the Chat
  page.
- Page state is app state, not persisted this phase.
- `a.git.open` is true while the Git page is active (the existing panel's
  load lifetime); selecting another page closes it.
- The inspector state/functions stay in the code but `View` does not draw
  them; the chat tool rail is removed from the conversation.
- Bot page board is `botBoardCard` in a 330 column; memory is the existing
  memory data rendered as the approved subpage, now writable through
  `memory.Store.WriteEntry`/`DeleteWithReason`.
- Terminal page is `terminalPageView`; the rail terminal list drives
  `a.terminals.selected` and the page. The terminal keeps running across pages.
- Archive/Settings still replace the page area; Escape returns.
- SSH has no rail entry.
- Visual language: existing warm paper tokens, system font, 13px; rail 224,
  row 30, subrow 26; Chat list 272; Bot board 330; page header 44.

## 4. Behaviour

### 4.1 Rail

Top: traffic lights + search (⌘K) + new chat (⌘N).
Project card 40: name + count; second line repo count · machine; popover
lists projects, 未分组 and the existing project management.
Rows: Bot (status dot + project bots), Chat (count + current chat), Git
(changed count; opens the Git page), 终端 (personal terminals; + new), 文件.
Footer: 归档, 设置 ⌘,, connection dot/version/update hint.
Clicking a row switches the page; clicking the active row does nothing.

### 4.2 Chat page

Recent chats for the selected project (not Bot chats), row 44: title,
status dot/spinner, state word, relative time. Selecting a row selects that
chat. The conversation is the existing one, without the tool rail. New chat
and search keep their shortcuts.

### 4.3 Bot page

Bot identity header: avatar/status/name, project · machine, 记忆, refresh,
settings, new Bot. Conversation: existing Bot bubbles, tool rows, waiting
cards and composer. Right board 330: 进行中 / 等你 / 完成 / 异常 + goals
entry; the board is always visible.
Memory subpage: header back + 记忆 + Bot 记忆 | 项目记忆; filters 全部 /
核心 / 事实 / 决策 / 目标 / 待确认 / 已删除; list 380 + detail. Detail has
编辑 and delete; edit/new use one form: type (指令/事实/决策/目标), title,
body, save/cancel, delete. New entries use source "manual" and explicit
confidence. Title is the first line of the stored body.

### 4.4 Git / Files / Terminal pages

Git page draws the existing Git panel content full width and opens its load;
Files page draws the existing Files panel; Terminal page draws the existing
terminal page with the rail terminal list. No inspector column.

### 4.5 Archive / Settings

Entries in the footer replace the page area, as today.

## 5. Acceptance

- The window is rail + page only; no inspector, no tool rail, no SSH row.
- All five pages are reachable from the rail; Chat opens on launch.
- The existing conversation, Git panel, Files editor, terminal, archive and
  settings still work in their pages.
- Bot board and memory are reachable in the Bot page; memory new/edit/delete
  persists through the memory store.
- Terminal keeps running while switching pages.
- The old sidebar and inspector tests are updated or retired; the full
  `go test ./internal/...` is green.
- UI verification uses ryugi:verifying-ui: a verify group with screenshots
  of the rail, Chat, Bot, Bot memory, Git, Files and Terminal waits for the
  person's pass/reject.

## 6. Review focus

- No page loses a control the old shell offered without a new home.
- Page switches do not stop terminals, chats or Git reads.
- The inspector is truly not drawn (no invisible hit areas or dead shortcuts).
- Rail counts/states match the selected project.
- Memory edits cannot write another project's entries; delete confirms.
