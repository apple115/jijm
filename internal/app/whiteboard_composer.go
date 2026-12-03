package app

import (
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
)

// whiteboardCommandSpec is one workspace command the top input understands.
// Every command is scoped to the active project; none accepts another
// project as an argument.
type whiteboardCommandSpec struct {
	name   string
	usage  string
	hint   string
	insert bool
}

var whiteboardCommandSpecs = []whiteboardCommandSpec{
	{name: "create-bot", usage: "/create-bot [名称]", hint: "在当前项目打开 Bot 创建表单", insert: true},
	{name: "visit", usage: "/visit [任务、对话 ID 或 Bot]", hint: "打开当前项目的已有任务", insert: true},
	{name: "git-history", usage: "/git-history", hint: "查看当前项目的提交与 Diff"},
	{name: "term", usage: "/term", hint: "在当前项目打开个人 Shell"},
	{name: "files", usage: "/files <路径>[:行号]", hint: "只读预览当前项目中的文件", insert: true},
}

type whiteboardPaletteMode uint8

const (
	whiteboardPaletteCommands whiteboardPaletteMode = iota
	whiteboardPaletteVisits
	whiteboardPaletteMentions
)

type whiteboardPaletteRow struct {
	key       string
	name      string
	usage     string
	hint      string
	workspace bool
	insert    bool
}

type whiteboardMentionRow struct {
	key  string
	name string
	bot  Bot
}

type whiteboardVisitCandidate struct {
	chatID   string
	title    string
	project  string
	bot      string
	item     string
	last     int64
	archived bool
	score    int
}

type whiteboardPaletteState struct {
	open      bool
	mode      whiteboardPaletteMode
	query     string
	draft     string
	cursor    int
	reveal    bool
	rows      []whiteboardPaletteRow
	visits    []whiteboardVisitCandidate
	mentions  []whiteboardMentionRow
	mentionAt int
	dismiss   string
	// source* remember the /visit command a picker consumed, so dismissing
	// the picker can give the text back.
	sourceVisit bool
	sourceChat  string
	sourceDraft string
}

// --- composer --------------------------------------------------------------

func (a *App) whiteboardDraftValue() string {
	if a.whiteboardProject().layout.inVisit() {
		return a.draft
	}
	return a.whiteboardProject().draft
}

func (a *App) whiteboardDraftPointer() *string {
	if a.whiteboardProject().layout.inVisit() {
		return &a.draft
	}
	return &a.whiteboardProject().draft
}

func (a *App) setWhiteboardDraft(text string) {
	if a.whiteboardProject().layout.inVisit() {
		a.draft = text
		if c := a.active(); c != nil {
			c.draft = text
		}
		return
	}
	a.whiteboardProject().draft = text
}

func (a *App) clearWhiteboardDraft() {
	a.setWhiteboardDraft("")
}

func (a *App) whiteboardComposer(c *ui.Context) {
	t := c.Theme()
	visit := a.whiteboardProject().layout.inVisit()
	draft := a.whiteboardDraftPointer()
	if a.whiteboard.commandError != "" && a.whiteboard.commandErrorDraft != *draft {
		a.clearWhiteboardCommandError()
	}
	box := ui.Row(c).Label("whiteboard composer").FillWidth().Height(whiteboardComposerHeight).
		Radius(whiteboardComposerRadius).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 2, 10, 0, ui.RGBA(24, 24, 27, 0.05)).
		Gap(6).Padding(0, 5).AlignItems(ui.Center)
	box.Children(func() {
		key := ui.ButtonBase(c).Size(24, 24).Radius(7).Center().
			Label("whiteboard commands").Tooltip("工作台命令")
		key.Children(func() {
			ui.Text(c, "/").Font("monospace").FontSize(textSize(textCode, 0)).
				TextColor(t.TextMuted)
		})
		if key.Hovered() {
			key.Background(t.SurfaceHover)
		}
		if key.Clicked() {
			if !strings.HasPrefix(*draft, "/") {
				a.setWhiteboardDraft("/" + *draft)
			}
			a.whiteboard.restoreFocus = true
		}
		if visit {
			a.whiteboardVisitTargetLabel(c)
		}
		placeholder := "发消息、@Bot 或输入 /"
		if visit {
			placeholder = "追问当前任务…"
		}
		in := ui.TextArea(c, draft).Lines(1, 1).MinHeight(24).Grow(1).
			Padding(3, 0).BorderWidth(0).Background(ui.Transparent).
			FontSize(textSize(textBody, -0.5)).Placeholder(placeholder).
			PlaceholderColor(inkTertiaryColor(t)).Label("whiteboard message").AutoFocus()
		if visit {
			if chat := a.active(); chat != nil {
				focusComposer(in, &chat.composer, *draft)
			}
		}
		if a.whiteboard.restoreFocus {
			in.Focus()
			a.whiteboard.restoreFocus = false
		}
		if a.whiteboard.caretEnd {
			n := utf8.RuneCountInString(*draft)
			in.SetTextSelection(n, n)
			a.whiteboard.caretEnd = false
		}
		if a.chatSearch.restoreComposer || a.terminals.restoreComposer {
			in.Focus()
			a.chatSearch.restoreComposer = false
			a.terminals.restoreComposer = false
		}
		composing := in.Composing()
		in.OnTextKey(func(k ui.TextKey) bool {
			if composing && k.Mods == 0 {
				switch k.Key {
				case ui.KeyEnter, ui.KeyTab, ui.KeyEscape, ui.KeyUp, ui.KeyDown:
					return true
				}
			}
			if a.whiteboardPaletteKey(k) {
				return true
			}
			if k.Key == ui.KeyEscape && k.Mods == ui.Cmd {
				a.whiteboardEscapeLayer()
				return true
			}
			if k.Key == ui.KeyEscape && k.Mods == 0 {
				a.whiteboardEscapeKey()
				return true
			}
			if k.Key == ui.KeyEnter && k.Mods == 0 {
				a.submitWhiteboardDraft()
				return true
			}
			return false
		})
		empty := strings.TrimSpace(*draft) == ""
		ready, note := true, ""
		if visit {
			if chat := a.active(); chat != nil {
				ready, note = a.composerSendReady(chat)
			}
		}
		tip := "发送"
		if note != "" {
			tip += "（" + note + "）"
		}
		disabled := empty || !ready
		send := ui.ButtonBase(c).Height(26).Radius(13).Padding(2, 10).
			Label("whiteboard send").Tooltip(tip).Disabled(disabled)
		send.Children(func() {
			ui.Text(c, "发送").FontSize(textSize(textInterface, -0.5)).
				TextColor(t.Background)
		})
		send.Background(t.Text)
		if disabled {
			send.Opacity(0.35)
		} else if send.Hovered() {
			send.Background(t.AccentHover)
		}
		if !disabled && send.Clicked() {
			a.submitWhiteboardDraft()
		}
	})
	a.whiteboardPaletteView(c, box)
	a.whiteboardCommandErrorView(c, box)
}

// whiteboardVisitTargetLabel names where the top input sends without adding
// another boxed control.
func (a *App) whiteboardVisitTargetLabel(c *ui.Context) {
	chat := a.active()
	if chat == nil {
		return
	}
	label := a.whiteboardChatTarget(chat)
	t := c.Theme()
	ui.Text(c, "→ "+botCapRunes(label, 16)).FontSize(textSize(textInterface, -2)).
		TextColor(t.TextMuted).SingleLine().Shrink(0).MaxWidth(150).
		Tooltip("发送到 " + a.whiteboardChatTitle(chat.meta.ID))
}

func (a *App) whiteboardChatTarget(chat *chatState) string {
	if chat == nil {
		return ""
	}
	if ChatRoleOf(chat.meta) == ChatRoleBot || strings.TrimSpace(chat.meta.BotID) != "" {
		if project, ok := a.projectByID(chat.meta.ProjectID); ok {
			if bot, ok := botByKeyFold(project, botChatScopeID(chat)); ok {
				return firstNonEmpty(bot.Name, BotDefaultName)
			}
		}
	}
	if title := sidebarChatTitle(chat.meta.Title); title != "" {
		return title
	}
	return chat.meta.ID
}

func (a *App) submitWhiteboardDraft() {
	draft := strings.TrimSpace(a.whiteboardDraftValue())
	if draft == "" {
		return
	}
	if name, arg, ok := parseWhiteboardCommand(draft); ok {
		a.runWhiteboardCommand(name, arg)
		return
	}
	if a.whiteboardProject().layout.inVisit() {
		chat := a.active()
		if chat == nil {
			return
		}
		a.send(a.whiteboardDraftValue())
		return
	}
	a.sendWhiteboardMainGroup()
}

// --- command parsing and execution ----------------------------------------

func parseWhiteboardCommand(draft string) (name, arg string, ok bool) {
	text := strings.TrimSpace(draft)
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, "\r\n") {
		return "", "", false
	}
	body := strings.TrimPrefix(text, "/")
	name = body
	if i := strings.IndexFunc(body, unicode.IsSpace); i >= 0 {
		name, arg = body[:i], strings.TrimSpace(body[i:])
	}
	name = strings.ToLower(name)
	for _, spec := range whiteboardCommandSpecs {
		if spec.name == name {
			return name, arg, true
		}
	}
	return "", "", false
}

func (a *App) runWhiteboardCommand(name, arg string) bool {
	a.clearWhiteboardCommandError()
	a.whiteboard.palette = whiteboardPaletteState{}
	sourceVisit := a.whiteboardProject().layout.inVisit()
	sourceChatID := a.activeChatID
	sourceDraft := a.whiteboardDraftValue()
	if !a.runWhiteboardCommandNow(name, arg) {
		return false
	}
	if whiteboardDraftIsCommand(sourceDraft, name, arg) {
		a.clearWhiteboardSourceDraft(sourceVisit, sourceChatID, sourceDraft)
	}
	return true
}

func whiteboardDraftIsCommand(draft, name, arg string) bool {
	got, gotArg, ok := parseWhiteboardCommand(draft)
	return ok && got == name && strings.TrimSpace(gotArg) == strings.TrimSpace(arg)
}

func (a *App) clearWhiteboardSourceDraft(sourceVisit bool, sourceChatID, sourceDraft string) {
	sourceDraft = strings.TrimSpace(sourceDraft)
	if !sourceVisit {
		state := a.whiteboardProject()
		if strings.TrimSpace(state.draft) == sourceDraft {
			state.draft = ""
		}
		return
	}
	if c := a.chatByID(sourceChatID); c != nil && strings.TrimSpace(c.draft) == sourceDraft {
		c.draft = ""
	}
	if a.activeChatID == sourceChatID && strings.TrimSpace(a.draft) == sourceDraft {
		a.draft = ""
	}
}

func (a *App) runWhiteboardCommandNow(name, arg string) bool {
	switch name {
	case "create-bot":
		return a.runWhiteboardCreateBot(arg)
	case "visit":
		return a.runWhiteboardVisit(arg)
	case "git-history":
		if strings.TrimSpace(arg) != "" {
			a.setWhiteboardCommandError("请先切换项目，再打开 Git")
			return false
		}
		target, ok := a.whiteboardGitTarget()
		if !ok {
			a.setWhiteboardCommandError("当前项目没有可读的 Git 目录")
			return false
		}
		state := a.whiteboardProject()
		tool, ok := state.tools.openGit(target)
		if !ok {
			a.setWhiteboardCommandError("无法打开 Git")
			return false
		}
		if old, ok := state.layout.gitTool(); ok && old.key() != tool.key() {
			state.tools.close(old)
		}
		state.layout.openTool(tool)
		return true
	case "term":
		target, ok := a.whiteboardTerminalTarget()
		if !ok {
			a.setWhiteboardCommandError("当前项目没有可用的终端")
			return false
		}
		state := a.whiteboardProject()
		tool, ok := state.tools.openTerminal(target)
		if !ok {
			a.setWhiteboardCommandError("无法打开终端")
			return false
		}
		state.layout.openTool(tool)
		return true
	case "files":
		arg = strings.TrimSpace(arg)
		if arg == "" {
			a.setWhiteboardCommandError("用法：/files <路径>[:行号]")
			return false
		}
		if _, _, _, ok := a.whiteboardFilesBase(); !ok {
			a.setWhiteboardCommandError("当前项目没有可读的文件目录")
			return false
		}
		target, ok := a.resolveWhiteboardFilesInput(arg)
		if !ok {
			a.setWhiteboardCommandError("路径无法解析，或不在当前项目目录内：" + arg)
			return false
		}
		state := a.whiteboardProject()
		tool, ok := state.tools.openFiles(target)
		if !ok {
			a.setWhiteboardCommandError("无法打开文件")
			return false
		}
		state.layout.openTool(tool)
		return true
	}
	return false
}

func (a *App) runWhiteboardCreateBot(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	name := strings.TrimSpace(arg)
	a.newBotDialog = newBotDialogState{
		open: true, projectID: project.ID, name: name, returnToGroup: a.whiteboard.active,
	}
	return true
}

// --- visit resolution ------------------------------------------------------

func (a *App) runWhiteboardVisit(arg string) bool {
	arg = strings.TrimSpace(arg)
	candidates := a.whiteboardVisitCandidates(arg)
	if len(candidates) == 0 {
		a.setWhiteboardCommandError("当前项目找不到匹配的对话或任务：" + arg)
		return false
	}
	sourceVisit := a.whiteboardProject().layout.inVisit()
	sourceChatID := a.activeChatID
	sourceDraft := a.whiteboardDraftValue()
	if !whiteboardDraftIsCommand(sourceDraft, "visit", arg) {
		sourceDraft = ""
	}
	if arg == "" {
		a.openWhiteboardVisitPicker("", sourceDraft, sourceVisit, sourceChatID)
		return true
	}
	if whiteboardVisitExact(candidates) {
		candidate := candidates[0]
		if a.openWhiteboardVisit(candidate.chatID, candidate.item) {
			return true
		}
		a.setWhiteboardCommandError("无法打开这个对话")
		return false
	}
	a.openWhiteboardVisitPicker(arg, sourceDraft, sourceVisit, sourceChatID)
	return true
}

func whiteboardVisitExact(candidates []whiteboardVisitCandidate) bool {
	if len(candidates) == 0 {
		return false
	}
	if len(candidates) == 1 {
		return true
	}
	return candidates[0].score >= 180 && candidates[0].score > candidates[1].score
}

func (a *App) openWhiteboardVisitPicker(query, sourceDraft string, sourceVisit bool, sourceChatID string) {
	candidates := a.whiteboardVisitCandidates(query)
	if len(candidates) == 0 {
		a.setWhiteboardCommandError("当前项目找不到匹配的对话或任务：" + strings.TrimSpace(query))
		return
	}
	if sourceDraft != "" {
		a.clearWhiteboardSourceDraft(sourceVisit, sourceChatID, sourceDraft)
	}
	a.whiteboard.palette = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteVisits, query: strings.TrimSpace(query),
		draft: a.whiteboardDraftValue(), visits: candidates, reveal: true,
		sourceVisit: sourceVisit, sourceChat: sourceChatID, sourceDraft: sourceDraft,
	}
}

func (a *App) whiteboardVisitCandidates(query string) []whiteboardVisitCandidate {
	projectID := a.whiteboardProjectID()
	if projectID == "" {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	byChat := make(map[string]whiteboardVisitCandidate)
	add := func(candidate whiteboardVisitCandidate, score int) {
		if candidate.chatID == "" || score <= 0 {
			return
		}
		candidate.score = score
		existing, ok := byChat[candidate.chatID]
		if !ok {
			byChat[candidate.chatID] = candidate
			return
		}
		if score > existing.score {
			if candidate.item == "" {
				candidate.item = existing.item
			}
			byChat[candidate.chatID] = candidate
			return
		}
		if existing.item == "" && candidate.item != "" {
			existing.item = candidate.item
			byChat[candidate.chatID] = existing
		}
	}
	for _, chat := range a.chats {
		if chat == nil || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if strings.TrimSpace(chat.meta.ProjectID) != projectID {
			continue
		}
		title, project, bot, last, archived := a.whiteboardChatMeta(chat)
		score := whiteboardMatchScore(q, chat.meta.ID, title, project, bot)
		if q != "" && score == 0 {
			continue
		}
		if q != "" {
			id := strings.ToLower(strings.TrimSpace(chat.meta.ID))
			if id == q {
				score = 300
			} else if strings.HasPrefix(id, q) && score < 150 {
				score = 150
			}
		}
		add(whiteboardVisitCandidate{
			chatID: chat.meta.ID, title: title, project: project, bot: bot,
			last: last, archived: archived,
		}, score)
	}
	for _, item := range a.whiteboardScopedItems(projectID) {
		chat := a.chatByID(item.ChatID)
		if chat == nil || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if strings.TrimSpace(chat.meta.ProjectID) != projectID {
			continue
		}
		title, project, bot, last, archived := a.whiteboardChatMeta(chat)
		if item.ChatTitle != "" {
			title = item.ChatTitle
		}
		if item.Target.ProjectName != "" {
			project = item.Target.ProjectName
		}
		if item.Target.BotName != "" {
			bot = item.Target.BotName
		}
		score := whiteboardMatchScore(q, item.ID, item.ReplyTo, item.RowID,
			item.ChatTitle, item.Target.BotName, item.Target.ProjectName)
		if q != "" && score == 0 {
			continue
		}
		if q != "" && (strings.EqualFold(item.ID, q) || strings.EqualFold(item.RowID, q) ||
			strings.EqualFold(item.ReplyTo, q)) {
			score = 300
		}
		row := ""
		if item.RowID != "" {
			row = docRowPrefix + item.RowID
		}
		add(whiteboardVisitCandidate{
			chatID: chat.meta.ID, title: title, project: project, bot: bot,
			item: row, last: last, archived: archived,
		}, score)
		for _, assoc := range item.Associations {
			if assoc.Kind == whiteboardProjectScopeKind {
				continue
			}
			linked := a.chatByID(assoc.ChatID)
			if linked == nil || a.chatDeleting(linked.meta.ID) {
				continue
			}
			if strings.TrimSpace(linked.meta.ProjectID) != projectID {
				continue
			}
			linkTitle, linkProject, linkBot, linkLast, linkArchived := a.whiteboardChatMeta(linked)
			if assoc.Title != "" {
				linkTitle = assoc.Title
			}
			linkScore := whiteboardMatchScore(q, assoc.ChatID, assoc.Title, assoc.Kind)
			if q != "" && linkScore == 0 {
				continue
			}
			if q != "" && strings.EqualFold(assoc.ChatID, q) {
				linkScore = 300
			}
			add(whiteboardVisitCandidate{
				chatID: linked.meta.ID, title: linkTitle, project: linkProject,
				bot: linkBot, item: assoc.RowID, last: linkLast, archived: linkArchived,
			}, linkScore)
		}
	}
	out := make([]whiteboardVisitCandidate, 0, len(byChat))
	for _, candidate := range byChat {
		out = append(out, candidate)
	}
	sortWhiteboardVisits(out)
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func sortWhiteboardVisits(out []whiteboardVisitCandidate) {
	for i := 1; i < len(out); i++ {
		for j := i; j > 0; j-- {
			left, right := out[j-1], out[j]
			better := right.score > left.score ||
				(right.score == left.score && right.last > left.last) ||
				(right.score == left.score && right.last == left.last &&
					strings.ToLower(right.title) < strings.ToLower(left.title))
			if !better {
				break
			}
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
}

func whiteboardMatchScore(query string, fields ...string) int {
	if query == "" {
		return 1
	}
	best := 0
	for _, field := range fields {
		field = strings.ToLower(strings.TrimSpace(field))
		if field == "" {
			continue
		}
		switch {
		case field == query:
			return 200
		case strings.HasPrefix(field, query):
			if best < 120 {
				best = 120
			}
		case strings.Contains(field, query):
			if best < 80 {
				best = 80
			}
		}
	}
	return best
}

func (a *App) whiteboardChatMeta(chat *chatState) (title, project, bot string, last int64, archived bool) {
	if chat == nil {
		return "", "", "", 0, false
	}
	title = sidebarChatTitle(chat.meta.Title)
	if p, ok := a.projectByID(chat.meta.ProjectID); ok {
		project = strings.TrimSpace(p.Name)
		if ChatRoleOf(chat.meta) == ChatRoleBot || strings.TrimSpace(chat.meta.BotID) != "" {
			if found, ok := botByKeyFold(p, botChatScopeID(chat)); ok {
				bot = firstNonEmpty(found.Name, BotDefaultName)
			}
		}
	}
	if project == "" {
		project = strings.TrimSpace(chat.meta.ProjectID)
	}
	return title, project, bot, chat.meta.Updated, chatArchived(chat)
}

// --- palette ---------------------------------------------------------------

func (a *App) refreshWhiteboardPalette() {
	p := &a.whiteboard.palette
	draft := a.whiteboardDraftValue()
	if p.open && p.mode == whiteboardPaletteVisits {
		if draft != p.draft {
			p.open = false
		}
		return
	}
	if query, ok := slashQuery(draft); ok {
		if p.dismiss == draft {
			p.open = false
			return
		}
		rows := whiteboardCommandRows(query)
		if a.whiteboardProject().layout.inVisit() {
			rows = append(rows, a.whiteboardEngineRows(query)...)
		}
		if p.query != query || p.mode != whiteboardPaletteCommands {
			p.cursor, p.reveal = 0, true
		}
		p.open, p.mode, p.query, p.rows = true, whiteboardPaletteCommands, query, rows
		if p.cursor >= len(rows) {
			p.cursor = max(0, len(rows)-1)
		}
		return
	}
	if !a.whiteboardProject().layout.inVisit() {
		if start, query, ok := whiteboardMentionQuery(draft); ok {
			project, hasProject := a.whiteboardCurrentProject()
			if hasProject {
				rows := whiteboardMentionRows(project, query)
				if p.query != query || p.mode != whiteboardPaletteMentions {
					p.cursor, p.reveal = 0, true
				}
				p.open, p.mode, p.query, p.mentions = true, whiteboardPaletteMentions, query, rows
				p.mentionAt = start
				if p.cursor >= len(rows) {
					p.cursor = max(0, len(rows)-1)
				}
				return
			}
		}
	}
	p.open = false
}

func whiteboardMentionRows(project Project, query string) []whiteboardMentionRow {
	query = strings.ToLower(strings.TrimSpace(query))
	var rows []whiteboardMentionRow
	for _, bot := range ProjectBots(project) {
		name := strings.TrimSpace(bot.Name)
		if name == "" {
			continue
		}
		if query != "" && !strings.Contains(strings.ToLower(name), query) {
			continue
		}
		rows = append(rows, whiteboardMentionRow{key: "whiteboard mention " + bot.Key(), name: name, bot: bot})
	}
	return rows
}

func whiteboardCommandRows(query string) []whiteboardPaletteRow {
	var rows []whiteboardPaletteRow
	for _, spec := range whiteboardCommandSpecs {
		fields := []string{spec.name, spec.usage, spec.hint}
		if !whiteboardRowMatches(query, fields...) {
			continue
		}
		rows = append(rows, whiteboardPaletteRow{
			key: "whiteboard command " + spec.name, name: spec.name, usage: spec.usage,
			hint: spec.hint, workspace: true, insert: spec.insert,
		})
	}
	return rows
}

func (a *App) whiteboardEngineRows(query string) []whiteboardPaletteRow {
	chat := a.active()
	if chat == nil {
		return nil
	}
	var rows []whiteboardPaletteRow
	for _, command := range a.composerCommands(chat) {
		fields := append([]string{command.Name, command.Description, command.ArgumentHint}, command.Aliases...)
		if !whiteboardRowMatches(query, fields...) {
			continue
		}
		name := strings.TrimPrefix(command.Name, "/")
		if name == "" {
			continue
		}
		usage := "/" + name + " "
		hint := strings.TrimSpace(command.Description)
		if hint == "" {
			hint = "引擎命令"
		}
		rows = append(rows, whiteboardPaletteRow{
			key: "whiteboard engine " + name, name: name, usage: usage,
			hint: hint, insert: true,
		})
	}
	return rows
}

func whiteboardRowMatches(query string, fields ...string) bool {
	query = strings.ToLower(query)
	if query == "" {
		return true
	}
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), query) {
			return true
		}
	}
	return false
}

func (a *App) whiteboardPaletteKey(k ui.TextKey) bool {
	p := &a.whiteboard.palette
	if !p.open {
		return false
	}
	switch p.mode {
	case whiteboardPaletteVisits:
		switch k.Key {
		case ui.KeyEscape:
			a.dismissWhiteboardPalette()
			return true
		case ui.KeyUp, ui.KeyDown:
			p.cursor = stepComposerCursor(p.cursor, len(p.visits), k.Key)
			p.reveal = true
			return true
		case ui.KeyEnter, ui.KeyTab:
			a.chooseWhiteboardVisit()
			return true
		}
		return false
	case whiteboardPaletteMentions:
		switch k.Key {
		case ui.KeyEscape:
			a.dismissWhiteboardPalette()
			return true
		case ui.KeyUp, ui.KeyDown:
			p.cursor = stepComposerCursor(p.cursor, len(p.mentions), k.Key)
			p.reveal = true
			return true
		case ui.KeyEnter, ui.KeyTab:
			a.chooseWhiteboardMention()
			return true
		}
		return false
	}
	switch k.Key {
	case ui.KeyEscape:
		a.dismissWhiteboardPalette()
		return true
	case ui.KeyUp, ui.KeyDown:
		p.cursor = stepComposerCursor(p.cursor, len(p.rows), k.Key)
		p.reveal = true
		return true
	case ui.KeyTab:
		a.chooseWhiteboardPaletteRow()
		return true
	case ui.KeyEnter:
		if name, arg, ok := parseWhiteboardCommand(a.whiteboardDraftValue()); ok {
			a.runWhiteboardCommand(name, arg)
			return true
		}
		a.chooseWhiteboardPaletteRow()
		return true
	}
	return false
}

func (a *App) chooseWhiteboardPaletteRow() {
	p := &a.whiteboard.palette
	if p.cursor < 0 || p.cursor >= len(p.rows) {
		return
	}
	row := p.rows[p.cursor]
	if row.insert || !row.workspace {
		a.setWhiteboardDraft(row.usage)
		a.whiteboard.caretEnd = true
		p.open = false
		a.whiteboard.restoreFocus = true
		return
	}
	a.runWhiteboardCommand(row.name, "")
}

func (a *App) chooseWhiteboardMention() {
	p := &a.whiteboard.palette
	if p.cursor < 0 || p.cursor >= len(p.mentions) {
		return
	}
	mention := p.mentions[p.cursor]
	draft := a.whiteboardDraftValue()
	start := p.mentionAt
	if start < 0 || start > len(draft) {
		return
	}
	a.setWhiteboardDraft(draft[:start] + "@" + mention.name + " ")
	a.whiteboard.caretEnd = true
	p.open = false
	a.whiteboard.restoreFocus = true
}

func (a *App) chooseWhiteboardVisit() {
	p := &a.whiteboard.palette
	if p.cursor < 0 || p.cursor >= len(p.visits) {
		return
	}
	candidate := p.visits[p.cursor]
	a.openWhiteboardVisit(candidate.chatID, candidate.item)
}

func (a *App) dismissWhiteboardPalette() {
	p := &a.whiteboard.palette
	if p.mode == whiteboardPaletteVisits {
		a.restoreWhiteboardPickerDraft(p)
		p.open = false
		a.whiteboard.restoreFocus = true
		return
	}
	p.open = false
	p.dismiss = a.whiteboardDraftValue()
	a.whiteboard.restoreFocus = true
}

func (a *App) restoreWhiteboardPickerDraft(p *whiteboardPaletteState) {
	if p.sourceDraft == "" {
		return
	}
	if p.sourceVisit {
		if c := a.chatByID(p.sourceChat); c != nil {
			c.draft = p.sourceDraft
		}
		if a.activeChatID == p.sourceChat {
			a.draft = p.sourceDraft
		}
		return
	}
	a.whiteboardProject().draft = p.sourceDraft
}

func (a *App) whiteboardPaletteView(c *ui.Context, box ui.Element) {
	a.refreshWhiteboardPalette()
	p := &a.whiteboard.palette
	if !p.open {
		return
	}
	t := c.Theme()
	ui.Overlay(c, func() {
		panel := whiteboardOverlayPanel(c, "whiteboard palette", box, 320)
		panel.Children(func() {
			query := "/" + p.query
			status := strconv.Itoa(len(p.rows))
			hint := "↑ ↓ 选择 · Enter 确认"
			switch p.mode {
			case whiteboardPaletteVisits:
				query = p.query
				if query == "" {
					query = "选择一个任务"
				}
				status = strconv.Itoa(len(p.visits))
			case whiteboardPaletteMentions:
				query = "@" + p.query
				status = strconv.Itoa(len(p.mentions))
			}
			ui.Row(c).FillWidth().Height(30).Shrink(0).Padding(2, 8).Gap(8).
				AlignItems(ui.Center).Children(func() {
				ui.Text(c, query).Font("monospace").FontSize(textSize(textCode, -0.5)).
					SingleLine().MinWidth(0).Grow(1)
				ui.Text(c, hint).FontSize(textSize(textInterface, -2)).
					TextColor(t.TextMuted).SingleLine().Shrink(0)
				ui.Text(c, status).Font("monospace").FontSize(textSize(textCode, -1.5)).
					TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
			})
			ui.Scroll(c).FillWidth().Grow(1).MinHeight(0).Label("whiteboard palette scroll").
				Children(func() {
					switch p.mode {
					case whiteboardPaletteVisits:
						a.whiteboardVisitPaletteRows(c, p)
					case whiteboardPaletteMentions:
						a.whiteboardMentionPaletteRows(c, p)
					default:
						a.whiteboardCommandPaletteRows(c, p)
					}
				})
			p.reveal = false
		})
		if panel.PressedOutside() {
			a.dismissWhiteboardPalette()
		}
	})
}

func (a *App) whiteboardCommandPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.rows) == 0 {
		ui.Text(c, "无匹配命令").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		return
	}
	for i, row := range p.rows {
		i, row := i, row
		b := ui.ButtonBase(c).Key(row.key).FillWidth().Height(36).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(row.key).
			Tooltip(row.hint)
		b.Children(func() {
			ui.Text(c, row.usage).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(t.Text).SingleLine().Shrink(0)
			ui.Text(c, row.hint).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).SingleLine().MinWidth(0).Grow(1)
		})
		if i == p.cursor {
			b.Background(t.SurfaceHover)
			if p.reveal {
				b.ScrollIntoView()
			}
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			p.cursor = i
			a.chooseWhiteboardPaletteRow()
		}
	}
}

func (a *App) whiteboardMentionPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.mentions) == 0 {
		ui.Text(c, "当前项目没有匹配的 Bot").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		return
	}
	for i, row := range p.mentions {
		i, row := i, row
		b := ui.ButtonBase(c).Key(row.key).FillWidth().Height(34).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(row.key)
		b.Children(func() {
			ui.Text(c, "@"+row.name).Font("monospace").FontSize(textSize(textCode, -0.5)).
				TextColor(t.Text).SingleLine().Shrink(0)
			ui.Text(c, "Bot").FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).SingleLine().Grow(1)
		})
		if i == p.cursor {
			b.Background(t.SurfaceHover)
			if p.reveal {
				b.ScrollIntoView()
			}
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			p.cursor = i
			a.chooseWhiteboardMention()
		}
	}
}

func (a *App) whiteboardVisitPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.visits) == 0 {
		ui.Text(c, "没有匹配的对话").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		return
	}
	now := time.Now()
	for i, candidate := range p.visits {
		i, candidate := i, candidate
		b := ui.ButtonBase(c).Key("whiteboard visit "+candidate.chatID).
			FillWidth().Height(40).Radius(7).Padding(4, 9).Gap(8).
			AlignItems(ui.Center).Label("whiteboard visit " + candidate.chatID).
			Tooltip(candidate.title)
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					title := firstNonEmpty(candidate.title, candidate.chatID)
					ui.Text(c, title).FontSize(textSize(textInterface, -0.5)).
						TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
					if candidate.archived {
						ui.Text(c, "已归档").FontSize(textSize(textInterface, -2)).
							TextColor(t.TextMuted).Shrink(0)
					}
				})
				meta := candidate.bot
				if candidate.last > 0 {
					age := chatHeaderAge(time.UnixMilli(candidate.last), now)
					if age != "" {
						if meta != "" {
							meta += " · "
						}
						meta += age
					}
				}
				if meta != "" {
					ui.Text(c, meta).FontSize(textSize(textInterface, -2)).
						TextColor(t.TextMuted).SingleLine()
				}
			})
		})
		if i == p.cursor {
			b.Background(t.SurfaceHover)
			if p.reveal {
				b.ScrollIntoView()
			}
		} else if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			p.cursor = i
			a.chooseWhiteboardVisit()
		}
	}
}

// whiteboardOverlayPanel floats under the top composer.
func whiteboardOverlayPanel(c *ui.Context, key string, box ui.Element, height float32) ui.Element {
	t := c.Theme()
	_, windowH := c.Size()
	available := windowH - box.Bounds().Y - box.Bounds().H - 24
	if available < 140 {
		available = 140
	}
	return ui.Column(c.Key(key)).Label(key).KeepFocus().
		AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
		Width(min(560, box.Bounds().W)).Height(min(height, available)).
		Padding(6).Radius(14).Background(t.Surface).
		BorderWidth(0.5).BorderColor(t.Border).
		Shadow(0, 12, 38, 0, ui.RGBA(24, 24, 27, 0.12))
}

func (a *App) whiteboardCommandErrorView(c *ui.Context, box ui.Element) {
	if a.whiteboard.commandError == "" {
		return
	}
	t := c.Theme()
	ui.Overlay(c, func() {
		panel := ui.Column(c.Key("whiteboard command error")).Label("whiteboard command error").
			AttachTo(box, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(8, 0).
			Width(min(560, box.Bounds().W)).Padding(6, 10).Radius(10).
			Background(t.Surface).BorderWidth(0.5).BorderColor(t.Border).
			Shadow(0, 8, 24, 0, ui.RGBA(24, 24, 27, 0.10))
		panel.Children(func() {
			ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
				ui.Text(c, a.whiteboard.commandError).FontSize(textSize(textInterface, -0.5)).
					TextColor(t.Danger).SingleLine().MinWidth(0).Grow(1).
					Tooltip(a.whiteboard.commandError)
				ui.ButtonBase(c).Key("dismiss whiteboard error").Size(20, 20).Radius(5).Center().
					Label("dismiss whiteboard error").Children(func() {
					ui.Icon(c, iconEsc).FontSize(10).TextColor(t.TextMuted)
				})
			})
		})
		if panel.PressedOutside() {
			a.clearWhiteboardCommandError()
		}
	})
}
