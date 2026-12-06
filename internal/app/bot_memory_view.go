package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/memory"
	jui "jijm/internal/ui"
)

// The project bot's Memory page reads the same curated files the bot writes
// under <settings>/memory — project entries, the global entries the core draws
// from, goals, pending candidates and tombstones — and lets the person add,
// edit and delete project entries (docs/project-bot.md 5.2, 9).
const (
	// The filter keys are the page's internal vocabulary; the labels are its
	// copy. 事实 and 决策 overlap by design: decisions are data too, so the
	// decision list is also part of 事实.
	botMemoryFilterAll      = "all"
	botMemoryFilterShared   = "shared"
	botMemoryFilterCore     = "core"
	botMemoryFilterFact     = "fact"
	botMemoryFilterDecision = "decision"
	botMemoryFilterGoal     = "goal"
	botMemoryFilterPending  = "pending"
	botMemoryFilterDeleted  = "deleted"

	// botMemoryListWidth is the page's left list pane. The detail takes the
	// rest, with one hairline between them.
	botMemoryListWidth float32 = 380
	// botMemoryFilterHeight is the filter chip row above the list.
	botMemoryFilterHeight float32 = 38
	// botMemoryFooterHeight is the read-only note under both panes.
	botMemoryFooterHeight float32 = 32
)

// botMemoryFilterDefs is the chip row's order. 全部 leads because it is the
// page's default view.
var botMemoryFilterDefs = []struct{ key, label string }{
	{botMemoryFilterAll, "全部"},
	{botMemoryFilterShared, "项目共享"},
	{botMemoryFilterCore, "核心"},
	{botMemoryFilterFact, "事实"},
	{botMemoryFilterDecision, "决策"},
	{botMemoryFilterGoal, "目标"},
	{botMemoryFilterPending, "待确认"},
	{botMemoryFilterDeleted, "已删除"},
}

// botMemoryVisible reports whether the Memory page owns the active bot chat's
// content. The page belongs to one project, so another project's bot chat
// never shows it.
func (a *App) botMemoryVisible(chat *chatState) bool {
	if chat == nil || !a.botSurface.memoryOpen {
		return false
	}
	if a.botSurface.memoryProjectID != strings.TrimSpace(chat.meta.ProjectID) {
		return false
	}
	return normalizeChatRef(a.botSurface.memoryBotID) == botChatScopeID(chat)
}

// openBotMemory opens the Memory page for one project and reads its files
// once. Opening is the explicit read: the person asked for this page.
func (a *App) openBotMemory(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	a.botSurface.memoryOpen = true
	a.botSurface.memoryProjectID = projectID
	a.botSurface.memoryBotID = normalizeChatRef(botID)
	a.botSurface.memoryFilter = botMemoryFilterAll
	a.botSurface.memorySelected = ""
	a.botSurface.memoryTab = "bot"
	a.botSurface.memoryEditing = false
	a.botSurface.memoryEditErr = ""
	a.botMemoryCloseDelete()
	a.loadBotMemory(projectID, botID)
}

// closeBotMemory returns the page to the conversation.
func (a *App) closeBotMemory() {
	a.botSurface.memoryOpen = false
	a.botSurface.memoryEditing = false
	a.botMemoryCloseDelete()
}

var botMemoryEditKinds = []string{"指令", "事实", "决策", "目标"}

func (a *App) botMemoryKindForEditLabel(label string) (memory.Kind, bool) {
	switch label {
	case "指令":
		return memory.KindInstruction, false
	case "决策":
		return memory.KindDecision, false
	case "目标":
		return memory.KindGoal, false
	}
	return memory.KindNote, true
}

func botMemoryFormKindLabel(e memory.Entry) string {
	if e.Kind == memory.KindNote {
		return "事实"
	}
	return botMemoryKindLabel(e.Kind)
}

func botMemorySetFactTag(tags []string, fact bool) []string {
	out := make([]string, 0, len(tags)+1)
	seen := false
	for _, tag := range tags {
		if strings.EqualFold(strings.TrimSpace(tag), memory.TagFact) {
			if !fact {
				continue
			}
			seen = true
		}
		out = append(out, tag)
	}
	if fact && !seen {
		out = append(out, memory.TagFact)
	}
	return out
}

// botMemoryEntryEditable confines edits to the selected project and bot. The
// global entries the page shows stay read-only here.
func (a *App) botMemoryEntryEditable(e memory.Entry) bool {
	s := &a.botSurface
	if strings.TrimSpace(e.ProjectID) != strings.TrimSpace(s.memoryProjectID) {
		return false
	}
	if e.Scope == memory.ScopeProjectShared {
		return true
	}
	return e.Scope == memory.ScopeProject &&
		normalizeBotScope(e.ProjectID, e.BotID) == normalizeBotScope(s.memoryProjectID, s.memoryBotID)
}

func (a *App) botMemoryEntryByID(id string) (memory.Entry, bool) {
	for _, e := range a.botSurface.memoryEntries {
		if e.ID == id {
			return e, true
		}
	}
	return memory.Entry{}, false
}

func (a *App) botMemoryStartNew() {
	s := &a.botSurface
	s.memoryEditing = true
	s.memoryEditID = ""
	if s.memoryFilter == botMemoryFilterShared {
		s.memoryEditScope = memory.ScopeProjectShared
	} else {
		s.memoryEditScope = memory.ScopeProject
	}
	s.memoryEditKindLabel = "指令"
	s.memoryEditTitle = ""
	s.memoryEditBody = ""
	s.memoryEditErr = ""
}

func (a *App) botMemoryStartEdit() {
	row, ok := a.botMemorySelectedRow()
	if !ok || row.kind != botMemoryRowEntry || !a.botMemoryEntryEditable(row.entry) {
		return
	}
	s := &a.botSurface
	s.memoryEditing = true
	s.memoryEditID = row.entry.ID
	s.memoryEditKindLabel = botMemoryFormKindLabel(row.entry)
	s.memoryEditTitle = botMemoryEntryTitle(row.entry)
	s.memoryEditBody = botMemoryEntryRest(row.entry.Body)
	s.memoryEditErr = ""
}

func (a *App) botMemoryCancelEdit() {
	a.botSurface.memoryEditing = false
	a.botSurface.memoryEditErr = ""
}

// botMemoryEntryRest drops the title line, which the form edits separately.
func botMemoryEntryRest(body string) string {
	if idx := strings.IndexByte(body, '\n'); idx >= 0 {
		return strings.TrimSpace(body[idx+1:])
	}
	return ""
}

func (a *App) botMemorySaveEdit() {
	s := &a.botSurface
	title := strings.TrimSpace(s.memoryEditTitle)
	if title == "" {
		s.memoryEditErr = "标题不能为空"
		return
	}
	body := strings.TrimSpace(s.memoryEditBody)
	stored := title
	if body != "" {
		stored += "\n\n" + body
	}
	kind, fact := a.botMemoryKindForEditLabel(s.memoryEditKindLabel)
	store, err := a.botMemoryStore()
	if err != nil {
		s.memoryEditErr = err.Error()
		return
	}
	now := time.Now()
	var e memory.Entry
	if s.memoryEditID == "" {
		scope := s.memoryEditScope
		if scope != memory.ScopeProjectShared {
			scope = memory.ScopeProject
		}
		botID := s.memoryBotID
		if scope == memory.ScopeProjectShared {
			botID = ""
		}
		e = memory.Entry{
			Scope: scope, ProjectID: s.memoryProjectID, BotID: botID,
			Kind: kind, Body: stored, Source: "manual",
			Confidence: memory.ConfidenceExplicit, Created: now, Updated: now,
			Tags: botMemorySetFactTag(nil, fact),
		}
	} else {
		existing, ok := a.botMemoryEntryByID(s.memoryEditID)
		if !ok || !a.botMemoryEntryEditable(existing) {
			s.memoryEditErr = "找不到要编辑的记忆"
			return
		}
		e = existing
		e.Kind = kind
		e.Body = stored
		e.Tags = botMemorySetFactTag(e.Tags, fact)
		e.Updated = now
	}
	got, err := store.WriteEntry(e)
	if err != nil {
		s.memoryEditErr = err.Error()
		return
	}
	s.memoryEditing = false
	s.memoryEditErr = ""
	s.memoryFilter = botMemoryFilterAll
	a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
	s.memorySelected = "entry:" + got.ID
}

func (a *App) botMemoryRequestDelete() {
	row, ok := a.botMemorySelectedRow()
	if !ok || row.kind != botMemoryRowEntry || !a.botMemoryEntryEditable(row.entry) {
		return
	}
	s := &a.botSurface
	s.memoryDeleteID = row.entry.ID
	s.memoryDeleteErr = ""
	s.memoryDeleteOpen = true
}

func (a *App) botMemoryCloseDelete() {
	s := &a.botSurface
	s.memoryDeleteOpen = false
	s.memoryDeleteID = ""
	s.memoryDeleteErr = ""
}

func (a *App) botMemoryConfirmDelete() {
	s := &a.botSurface
	e, ok := a.botMemoryEntryByID(s.memoryDeleteID)
	if !ok || !a.botMemoryEntryEditable(e) {
		s.memoryDeleteErr = "找不到要删除的记忆"
		return
	}
	store, err := a.botMemoryStore()
	if err != nil {
		s.memoryDeleteErr = err.Error()
		return
	}
	if err := store.DeleteWithReason(e.ID, "手动删除"); err != nil {
		s.memoryDeleteErr = err.Error()
		return
	}
	a.botMemoryCloseDelete()
	s.memoryEditing = false
	a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
}

// loadBotMemory reads every surface the page shows: the project's entries,
// the global entries 核心 needs, the goals, the pending candidates and the
// tombstones. The first error stops the read and is shown on the page.
func (a *App) loadBotMemory(projectID, botID string) {
	projectID = strings.TrimSpace(projectID)
	s := &a.botSurface
	s.memoryProjectID = projectID
	s.memoryBotID = normalizeChatRef(botID)
	s.memoryLoaded = false
	s.memoryErr = ""
	s.memoryEntries = nil
	s.memoryGoals = nil
	s.memoryPending = nil
	s.memoryTombstones = nil
	if projectID == "" {
		s.memoryErr = "没有项目"
		return
	}
	fail := func(err error) {
		s.memoryErr = err.Error()
	}
	root, err := BotMemoryRoot()
	if err != nil {
		fail(err)
		return
	}
	store, err := memory.Open(root)
	if err != nil {
		fail(err)
		return
	}
	projectEntries, err := store.ListEntries(memory.ScopeProject, projectID, botID)
	if err != nil {
		fail(err)
		return
	}
	sharedEntries, err := store.ListEntries(memory.ScopeProjectShared, projectID, "")
	if err != nil {
		fail(err)
		return
	}
	globalEntries, err := store.ListEntries(memory.ScopeGlobal, "", "")
	if err != nil {
		fail(err)
		return
	}
	goals, err := store.Goals(projectID, botID)
	if err != nil {
		fail(err)
		return
	}
	pending, err := store.Pending(projectID, botID)
	if err != nil {
		fail(err)
		return
	}
	tombstones, err := store.Tombstones()
	if err != nil {
		fail(err)
		return
	}
	sortBotGoals(goals)
	entries := make([]memory.Entry, 0, len(projectEntries)+len(sharedEntries)+len(globalEntries))
	entries = append(entries, projectEntries...)
	entries = append(entries, sharedEntries...)
	entries = append(entries, globalEntries...)
	s.memoryEntries = entries
	s.memoryGoals = goals
	s.memoryPending = pending
	s.memoryTombstones = tombstones
	s.memoryLoaded = true
	if s.memoryFilter == "" {
		s.memoryFilter = botMemoryFilterAll
	}
	a.botMemoryEnsureSelection()
}

// botMemorySetFilter switches the chip row's single selection. A row the new
// filter does not show no longer drives the detail: the first visible row
// takes over instead.
func (a *App) botMemorySetFilter(filter string) {
	if !botMemoryFilterKnown(filter) {
		filter = botMemoryFilterAll
	}
	a.botSurface.memoryFilter = filter
	a.botMemoryEnsureSelection()
}

// botMemoryEnsureSelection keeps the selected key inside the current list.
func (a *App) botMemoryEnsureSelection() {
	groups := a.botMemoryGroups()
	if botMemoryGroupsContain(groups, a.botSurface.memorySelected) {
		return
	}
	a.botSurface.memorySelected = botMemoryFirstKey(groups)
}

// botMemoryGroups builds the current filter's grouped rows from the loaded
// state.
func (a *App) botMemoryGroups() []botMemoryGroup {
	return botMemoryGroupsFor(a.botSurface.memoryFilter, a.botSurface.memoryProjectID,
		a.botSurface.memoryBotID, a.botSurface.memoryEntries, a.botSurface.memoryGoals,
		a.botSurface.memoryPending, a.botSurface.memoryTombstones)
}

// botMemoryGroupsFor maps one filter onto the memory semantics:
//
//	全部   active entries plus goals
//	核心   IsBehavior — instructions, preferences and goals
//	事实   IsFact — facts and decisions
//	决策   KindDecision
//	目标   the project's goals
//	待确认 Pending candidates
//	已删除 tombstones
//
// Entries carry their own scope, so project and global rows stay separate.
// Tombstones of another project are not this project's history.
func botMemoryGroupsFor(filter, projectID, botID string, entries []memory.Entry, goals []memory.Goal,
	pending []memory.Candidate, tombstones []memory.Tombstone) []botMemoryGroup {
	if filter == "" {
		filter = botMemoryFilterAll
	}
	projectRows := make([]botMemoryRow, 0, len(entries))
	sharedRows := make([]botMemoryRow, 0, len(entries))
	globalRows := make([]botMemoryRow, 0, len(entries))
	addEntry := func(e memory.Entry) {
		row := botMemoryEntryRow(e)
		switch e.Scope {
		case memory.ScopeGlobal:
			globalRows = append(globalRows, row)
		case memory.ScopeProjectShared:
			sharedRows = append(sharedRows, row)
		default:
			projectRows = append(projectRows, row)
		}
	}
	switch filter {
	case botMemoryFilterAll:
		for _, e := range entries {
			if e.Active() {
				addEntry(e)
			}
		}
	case botMemoryFilterShared:
		for _, e := range entries {
			if e.Active() && e.Scope == memory.ScopeProjectShared {
				addEntry(e)
			}
		}
		return botMemoryGroupsOf(botMemoryGroup{title: "项目共享记忆", rows: sharedRows})
	case botMemoryFilterCore:
		for _, e := range entries {
			if e.IsBehavior() {
				addEntry(e)
			}
		}
	case botMemoryFilterFact:
		for _, e := range entries {
			if e.IsFact() {
				addEntry(e)
			}
		}
	case botMemoryFilterDecision:
		for _, e := range entries {
			if e.Kind == memory.KindDecision {
				addEntry(e)
			}
		}
	case botMemoryFilterGoal:
		return botMemoryGroupsOf(botMemoryGroup{title: "目标", rows: botMemoryGoalRows(goals)})
	case botMemoryFilterPending:
		return botMemoryGroupsOf(botMemoryGroup{title: "待确认", rows: botMemoryPendingRows(pending)})
	case botMemoryFilterDeleted:
		rows := make([]botMemoryRow, 0, len(tombstones))
		for _, tomb := range tombstones {
			if !botTombstoneBelongsTo(tomb, projectID, botID) {
				continue
			}
			rows = append(rows, botMemoryTombstoneRow(tomb))
		}
		return botMemoryGroupsOf(botMemoryGroup{title: "已删除", rows: rows})
	}
	groups := []botMemoryGroup{
		{title: "项目记忆", rows: projectRows},
		{title: "项目共享记忆", rows: sharedRows},
		{title: "全局记忆", rows: globalRows},
	}
	if filter == botMemoryFilterAll {
		groups = append(groups, botMemoryGroup{title: "目标", rows: botMemoryGoalRows(goals)})
	}
	return botMemoryGroupsOf(groups...)
}

// botMemoryGroupsOf drops empty groups: a heading with no rows is noise.
func botMemoryGroupsOf(groups ...botMemoryGroup) []botMemoryGroup {
	out := make([]botMemoryGroup, 0, len(groups))
	for _, group := range groups {
		if len(group.rows) > 0 {
			out = append(out, group)
		}
	}
	return out
}

func botMemoryFilterKnown(filter string) bool {
	for _, def := range botMemoryFilterDefs {
		if def.key == filter {
			return true
		}
	}
	return false
}

func botMemoryGroupsContain(groups []botMemoryGroup, key string) bool {
	if key == "" {
		return false
	}
	for _, group := range groups {
		for _, row := range group.rows {
			if row.key == key {
				return true
			}
		}
	}
	return false
}

func botMemoryFirstKey(groups []botMemoryGroup) string {
	for _, group := range groups {
		if len(group.rows) > 0 {
			return group.rows[0].key
		}
	}
	return ""
}

// --- rows ------------------------------------------------------------------

type botMemoryRowKind uint8

const (
	botMemoryRowEntry botMemoryRowKind = iota + 1
	botMemoryRowGoal
	botMemoryRowPending
	botMemoryRowTombstone
)

// botMemoryRow is one line in the page's list, with the record its detail
// needs. The key is the selection's identity across frames.
type botMemoryRow struct {
	key     string
	kind    botMemoryRowKind
	title   string
	tag     string
	source  string
	entry   memory.Entry
	goal    memory.Goal
	pending memory.Candidate
	tomb    memory.Tombstone
}

type botMemoryGroup struct {
	title string
	rows  []botMemoryRow
}

func botMemoryEntryRow(e memory.Entry) botMemoryRow {
	return botMemoryRow{
		key:    "entry:" + e.ID,
		kind:   botMemoryRowEntry,
		title:  botMemoryEntryTitle(e),
		tag:    botMemoryEntryTag(e),
		source: e.Source,
		entry:  e,
	}
}

func botMemoryGoalRows(goals []memory.Goal) []botMemoryRow {
	rows := make([]botMemoryRow, 0, len(goals))
	for _, goal := range goals {
		rows = append(rows, botMemoryRow{
			key:    "goal:" + goal.ID,
			kind:   botMemoryRowGoal,
			title:  goal.Title,
			tag:    "目标",
			source: goal.Source,
			goal:   goal,
		})
	}
	return rows
}

func botMemoryPendingRows(pending []memory.Candidate) []botMemoryRow {
	rows := make([]botMemoryRow, 0, len(pending))
	for i, candidate := range pending {
		rows = append(rows, botMemoryRow{
			key:     "pending:" + strconv.Itoa(i),
			kind:    botMemoryRowPending,
			title:   botMemoryOneLine(candidate.Body, 80),
			tag:     "待确认",
			source:  candidate.Source,
			pending: candidate,
		})
	}
	return rows
}

func botMemoryTombstoneRow(tomb memory.Tombstone) botMemoryRow {
	source := ""
	if !tomb.DeletedAt.IsZero() {
		source = tomb.DeletedAt.Local().Format("2006-01-02")
	}
	return botMemoryRow{
		key:    "tombstone:" + tomb.ID,
		kind:   botMemoryRowTombstone,
		title:  tomb.ID,
		tag:    "已删除",
		source: source,
		tomb:   tomb,
	}
}

// botMemoryEntryTitle is the one line a list row and the detail's title show.
func botMemoryEntryTitle(e memory.Entry) string {
	if title := e.Summary(80); title != "" {
		return title
	}
	return e.ID
}

// botMemoryEntryTag names an entry's kind in the list. A note is a fact only
// when it carries the fact tag; the rest keeps its kind's name.
func botMemoryEntryTag(e memory.Entry) string {
	if e.Kind == memory.KindNote && e.HasTag(memory.TagFact) {
		return "事实"
	}
	return botMemoryKindLabel(e.Kind)
}

func botMemoryKindLabel(kind memory.Kind) string {
	switch kind {
	case memory.KindInstruction:
		return "指令"
	case memory.KindNote:
		return "笔记"
	case memory.KindDecision:
		return "决策"
	case memory.KindGoal:
		return "目标"
	}
	return strings.TrimSpace(string(kind))
}

func botMemoryConfidenceLabel(confidence memory.Confidence) string {
	switch confidence {
	case memory.ConfidenceExplicit:
		return "明确"
	case memory.ConfidenceExtracted:
		return "提炼"
	}
	return strings.TrimSpace(string(confidence))
}

// botMemoryOneLine flattens a body to one line for the list.
func botMemoryOneLine(text string, limit int) string {
	return truncate(strings.Join(strings.Fields(text), " "), limit)
}

func botMemoryTime(at time.Time) string {
	if at.IsZero() {
		return "未知"
	}
	return at.Local().Format("2006-01-02 15:04")
}

// --- page ------------------------------------------------------------------

// botMemoryPage is the Memory page's body: the filter chips across the page,
// then the grouped list and the selected record or form.
func (a *App) botMemoryPage(c *ui.Context) {
	c.OnWindowShortcut(0, ui.KeyEscape, a.closeBotMemory)
	t := c.Theme()
	s := &a.botSurface
	ui.Column(c).Label("bot memory page").FillWidth().Grow(1).MinHeight(0).Children(func() {
		switch {
		case s.memoryErr != "":
			ui.Column(c).FillWidth().Grow(1).Center().Gap(8).Padding(0, 24).Children(func() {
				ui.Icon(c, jui.IconAlert).FontSize(20).TextColor(t.Danger)
				ui.Text(c, s.memoryErr).Label("memory error " + s.memoryErr).
					FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
					FillWidth().Tooltip(s.memoryErr)
				actionButton(c, actionNeutral, "重试", "retry memory", "重新读取记忆", false, func() {
					a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
				})
			})
		case !s.memoryLoaded:
			ui.Column(c).FillWidth().Grow(1).Center().Children(func() {
				a.spinner(c, "memory", t.TextMuted)
			})
		default:
			a.botMemoryFilterRow(c)
			jui.Hairline(c, t.Border, false)
			ui.Row(c).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c).Label("memory list pane").Width(botMemoryListWidth).Shrink(0).
					FillHeight().Children(func() {
					ui.Scroll(c).Label("memory list scroll").FillWidth().Grow(1).MinHeight(0).Children(func() {
						groups := a.botMemoryGroups()
						var keys []string
						for _, group := range groups {
							keys = append(keys, "memory-group:"+group.title)
							for _, row := range group.rows {
								keys = append(keys, "memory-row:"+row.key)
							}
						}
						tr := a.listExitTransition(c, "memory-list:"+s.memoryFilter, keys, jui.ListRowExitTransition)
						ui.Column(c.Key("memory-list:"+s.memoryFilter)).FillWidth().Padding(10, 8).Gap(8).Children(func() {
							for _, group := range groups {
								a.botMemoryGroupView(c, group, tr)
							}
						})
					})
				})
				jui.Hairline(c, t.Border, true)
				if s.memoryEditing {
					ui.Column(c).Label("memory edit pane").Grow(1).MinWidth(0).FillHeight().
						Padding(18, 24).Children(func() {
						a.botMemoryEditForm(c)
					})
				} else {
					ui.Scroll(c).Label("memory detail scroll").Grow(1).MinWidth(0).
						FillHeight().Children(func() {
						ui.Column(c).FillWidth().Padding(18, 24).Gap(8).Children(func() {
							a.botMemoryDetail(c)
						})
					})
				}
			})
		}
	})
	a.botMemoryDeleteDialog(c)
}

// botMemorySubview switches the memory subpage between the curated Bot
// memory and the project's read-only memory files.
func (a *App) botMemorySubview(c *ui.Context) {
	if a.botSurface.memoryTab == "project" {
		a.projectMemoryPanelView(c)
		return
	}
	a.botMemoryPage(c)
}

// botMemoryEditForm is the one form for new and edit: type, title, body, save
// and cancel.
func (a *App) botMemoryEditForm(c *ui.Context) {
	s := &a.botSurface
	t := c.Theme()
	title := "新建记忆"
	if s.memoryEditID != "" {
		title = "编辑记忆"
	}
	ui.Column(c).FillWidth().FillHeight().Gap(12).Label("memory edit form").Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, 2)).FontWeight(600).TextColor(t.Text)
		if s.memoryEditID == "" {
			botMemoryFormRow(c, "范围", func() {
				ui.Row(c).Padding(2).Radius(7).Background(t.SurfaceHover).Gap(2).Shrink(0).
					Children(func() {
						for _, opt := range []struct {
							scope memory.Scope
							label string
						}{
							{memory.ScopeProject, "本 Bot 私有"},
							{memory.ScopeProjectShared, "项目共享"},
						} {
							opt := opt
							active := s.memoryEditScope == opt.scope || (s.memoryEditScope == "" && opt.scope == memory.ScopeProject)
							b := ui.ButtonBase(c).Padding(3, 10).Height(26).Radius(5).
								Label("memory edit scope " + string(opt.scope))
							b.Children(func() {
								ui.Text(c, opt.label).FontSize(textSize(textInterface, -0.5)).FontWeight(400).SingleLine()
							})
							if active {
								b.Background(jui.RaisedSurface(t)).TextColor(t.Text)
							} else {
								b.TextColor(t.TextMuted)
							}
							if b.Hovered() && !active {
								b.Background(t.SurfaceHover)
							}
							if b.Clicked() {
								s.memoryEditScope = opt.scope
							}
						}
					})
			})
		}
		botMemoryFormRow(c, "类型", func() {
			ui.Row(c).Padding(2).Radius(7).Background(t.SurfaceHover).Gap(2).Shrink(0).
				Children(func() {
					for _, label := range botMemoryEditKinds {
						label := label
						active := s.memoryEditKindLabel == label
						b := ui.ButtonBase(c).Padding(3, 10).Height(26).Radius(5).
							Label("memory edit kind " + label)
						b.Children(func() {
							ui.Text(c, label).FontSize(textSize(textInterface, -0.5)).FontWeight(400).SingleLine()
						})
						if active {
							b.Background(jui.RaisedSurface(t)).TextColor(t.Text)
						} else {
							b.TextColor(t.TextMuted)
						}
						if b.Hovered() && !active {
							b.Background(t.SurfaceHover)
						}
						if b.Clicked() {
							s.memoryEditKindLabel = label
						}
					}
				})
		})
		botMemoryFormRow(c, "标题", func() {
			ui.TextInput(c, &s.memoryEditTitle).Label("memory edit title").
				FontSize(textSize(textInterface, 0)).BorderWidth(0.5).Grow(1).MinWidth(0).
				Height(34).Placeholder("一句话标题").AutoFocus()
		})
		botMemoryFormRow(c, "内容", func() {
			ui.TextArea(c, &s.memoryEditBody).Label("memory edit body").
				FontSize(textSize(textBody, 0)).Grow(1).MinWidth(0).Height(168).MinHeight(0)
		})
		ui.Text(c, "标题会作为列表里的第一行；保存后立即写入 memory/。").
			FontSize(textSize(textInterface, -2)).TextColor(t.TextMuted).Padding(0, 0, 0, 56)
		if e, ok := a.botMemoryEntryByID(s.memoryEditID); ok && s.memoryEditID != "" {
			botMemoryMetaLine(c, "来源 "+e.Source)
			botMemoryMetaLine(c, "置信 · "+botMemoryConfidenceLabel(e.Confidence))
		}
		if s.memoryEditErr != "" {
			ui.Text(c, s.memoryEditErr).Label("memory edit error").FontSize(textSize(textInterface, 0)).
				TextColor(t.Danger).FillWidth()
		}
		ui.Spacer(c)
		ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
			if s.memoryEditID != "" {
				actionButton(c, actionDanger, "删除", "memory delete", "删除这条记忆", false, a.botMemoryRequestDelete)
			}
			ui.Spacer(c)
			actionButton(c, actionNeutral, "取消", "memory edit cancel",
				"放弃这次修改", false, a.botMemoryCancelEdit)
			actionButton(c, actionPrimary, "保存", "memory edit save",
				"保存并重新读取记忆", strings.TrimSpace(s.memoryEditTitle) == "", a.botMemorySaveEdit)
		})
	})
}

func botMemoryFormRow(c *ui.Context, label string, field func()) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Start).Children(func() {
		ui.Text(c, label).Width(44).Shrink(0).Padding(8, 0, 0, 0).
			FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
		ui.Column(c).Grow(1).MinWidth(0).Children(field)
	})
}

// botMemoryDeleteDialog confirms one project entry's deletion.
func (a *App) botMemoryDeleteDialog(c *ui.Context) {
	s := &a.botSurface
	if !s.memoryDeleteOpen {
		return
	}
	e, ok := a.botMemoryEntryByID(s.memoryDeleteID)
	if !ok {
		return
	}
	t := c.Theme()
	ui.DialogBase(c, &s.memoryDeleteOpen, func(back, panel ui.Element) {
		w, h := c.Size()
		back.Background(jui.DialogScrim(t))
		panel.Width(min(float32(420), w-32)).MaxHeight(min(float32(360), h-32)).
			Padding(18).Gap(10).Radius(12).Background(jui.RaisedSurface(t)).
			BorderWidth(0.5).BorderColor(t.Border).Label("memory delete dialog")
		panel.Children(func() {
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, jui.IconAlert).FontSize(14).TextColor(t.Warning)
				ui.Text(c, "删除这条记忆？").FontSize(textSize(textInterface, 1)).FontWeight(600).
					TextColor(t.Text).SingleLine().Grow(1).MinWidth(0)
			})
			ui.Text(c, botMemoryEntryTitle(e)).FontSize(textSize(textInterface, 0)).
				TextColor(t.Text).SingleLine().Tooltip(botMemoryEntryTitle(e))
			ui.Text(c, "删除后会写入「已删除」，正文不再出现在列表里。").FontSize(textSize(textInterface, 0)).
				TextColor(t.TextMuted)
			if s.memoryDeleteErr != "" {
				ui.Text(c, s.memoryDeleteErr).Label("memory delete error").FontSize(textSize(textInterface, 0)).
					TextColor(t.Danger).FillWidth()
			}
			dialogActions(c, "esc 关闭", func() {
				actionButton(c, actionNeutral, "取消", "cancel memory delete",
					"保留这条记忆", false, a.botMemoryCloseDelete).AutoFocus()
				actionButton(c, actionDanger, "删除", "memory delete confirm",
					"删除并写入记录", false, a.botMemoryConfirmDelete)
			})
		})
	})
}

// botMemoryTabControl switches the memory subpage between the bot's curated
// memory and the project's memory files.
func (a *App) botMemoryTabControl(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Label("memory tabs").Padding(2).Radius(7).Background(t.SurfaceHover).
		Gap(2).Shrink(0).Children(func() {
		for _, def := range []struct{ key, label string }{
			{"bot", "Bot 记忆"},
			{"project", "项目记忆"},
		} {
			active := a.botSurface.memoryTab == def.key
			b := ui.ButtonBase(c).Padding(3, 8).Radius(5).Shrink(0).
				Label("memory tab " + def.key)
			b.Children(func() {
				ui.Text(c, def.label).FontSize(textSize(textInterface, -1)).SingleLine()
			})
			if active {
				b.Background(jui.RaisedSurface(t)).TextColor(t.Text)
			} else {
				b.TextColor(t.TextMuted)
			}
			if b.Hovered() && !active {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
				a.botSurface.memoryTab = def.key
			}
		}
	})
}

// botMemoryFilterRow is the page's single-select chip row and its new action.
func (a *App) botMemoryFilterRow(c *ui.Context) {
	ui.Row(c).Label("memory filters").FillWidth().Height(botMemoryFilterHeight).
		Padding(0, 14).Shrink(0).AlignItems(ui.Center).Children(func() {
		ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
			for _, def := range botMemoryFilterDefs {
				a.botMemoryFilterChip(c, def.key, def.label)
			}
		})
		ui.Spacer(c)
		actionButton(c, actionNeutral, "+ 新建", "memory new", "新建一条记忆", false, a.botMemoryStartNew)
	})
}

func (a *App) botMemoryFilterChip(c *ui.Context, key, label string) {
	t := c.Theme()
	active := a.botSurface.memoryFilter == key
	b := ui.ButtonBase(c).Padding(3, 6).Radius(5).Label("memory filter " + key).Tooltip(label).
		Children(func() {
			ui.Text(c, label).FontSize(textSize(textInterface, -1)).SingleLine()
		})
	if active {
		b.Background(t.SurfacePressed).TextColor(t.Text)
	} else {
		b.TextColor(t.TextMuted)
	}
	if b.Hovered() && !active {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.botMemorySetFilter(key)
	}
}

// botMemoryGroupView is one heading with its count, then its rows.
func (a *App) botMemoryGroupView(c *ui.Context, group botMemoryGroup, tr ui.ElementTransition) {
	t := c.Theme()
	ui.Row(c).Key("memory-group:"+group.title).Transition(tr).
		FillWidth().Gap(6).AlignItems(ui.Center).Padding(8, 8, 4, 8).
		Label("memory group " + group.title + " " + strconv.Itoa(len(group.rows))).Children(func() {
		ui.Text(c, group.title).FontSize(textSize(textInterface, -1.5)).FontWeight(400).
			TextColor(t.TextMuted).SingleLine().Grow(1).MinWidth(0)
		ui.Text(c, strconv.Itoa(len(group.rows))).Font("monospace").
			FontSize(textSize(textCode, -2)).TextColor(t.TextMuted).Shrink(0)
	})
	for _, row := range group.rows {
		a.botMemoryRowView(c, row, tr)
	}
}

// botMemoryRowView is one list line: a one-line title, its type tag and a
// mono source line. Selecting a row drives the detail pane.
func (a *App) botMemoryRowView(c *ui.Context, row botMemoryRow, tr ui.ElementTransition) {
	t := c.Theme()
	selected := a.botSurface.memorySelected == row.key
	tip := row.title + "\n" + row.tag
	if row.source != "" {
		tip += "\n" + row.source
	}
	b := ui.ButtonBase(c.Key("memory-row:"+row.key)).Transition(tr).
		FillWidth().Padding(4, 8).Radius(5).Label("memory row " + row.key).
		Tooltip(tip).Children(func() {
		ui.Column(c).FillWidth().Gap(2).Children(func() {
			ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
				ui.Text(c, row.title).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
					SingleLine().Grow(1).MinWidth(0).Tooltip(row.title)
				ui.Text(c, row.tag).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).
					SingleLine().Shrink(0)
			})
			if row.source != "" {
				ui.Text(c, row.source).Font("monospace").FontSize(textSize(textCode, -2)).
					TextColor(t.TextMuted).SingleLine().MinWidth(0).Tooltip(row.source)
			}
		})
	})
	if selected || b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		a.botSurface.memorySelected = row.key
	}
}

// botMemoryDetail draws the selected record, or the filter's empty state.
func (a *App) botMemoryDetail(c *ui.Context) {
	row, ok := a.botMemorySelectedRow()
	if !ok {
		a.botMemoryEmpty(c)
		return
	}
	switch row.kind {
	case botMemoryRowEntry:
		a.botMemoryEntryDetail(c, row)
	case botMemoryRowGoal:
		a.botMemoryGoalDetail(c, row)
	case botMemoryRowPending:
		a.botMemoryPendingDetail(c, row)
	case botMemoryRowTombstone:
		a.botMemoryTombstoneDetail(c, row)
	}
}

// botMemorySelectedRow finds the selected row in the current filter's groups.
func (a *App) botMemorySelectedRow() (botMemoryRow, bool) {
	for _, group := range a.botMemoryGroups() {
		for _, row := range group.rows {
			if row.key == a.botSurface.memorySelected {
				return row, true
			}
		}
	}
	return botMemoryRow{}, false
}

// botMemoryDetailHeader is the detail's title and its type tag.
func botMemoryDetailHeader(c *ui.Context, title, tag string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).FontWeight(600).
			TextColor(t.Text).SingleLine().Grow(1).MinWidth(0).Tooltip(title)
		botMemoryTag(c, tag)
	})
}

// botMemoryTag is the small bordered kind tag.
func botMemoryTag(c *ui.Context, tag string) {
	t := c.Theme()
	ui.Row(c).Padding(1, 6).Radius(4).BorderWidth(0.5).BorderColor(t.Border).
		Shrink(0).AlignItems(ui.Center).Children(func() {
		ui.Text(c, tag).FontSize(textSize(textInterface, -1)).TextColor(t.TextMuted).SingleLine()
	})
}

// botMemoryMetaLine is one quiet secondary line in the detail.
func botMemoryMetaLine(c *ui.Context, text string) {
	ui.Text(c, text).FontSize(textSize(textInterface, -1)).TextColor(c.Theme().TextMuted).
		FillWidth().MinWidth(0)
}

func botMemoryMetaRow(c *ui.Context, label, value string) {
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Start).Children(func() {
		ui.Text(c, label).Width(56).Shrink(0).FontSize(textSize(textInterface, -1)).
			TextColor(jui.InkTertiaryColor(t)).SingleLine()
		ui.Text(c, value).FontSize(textSize(textInterface, -1)).TextColor(t.Text).
			SingleLine().Grow(1).MinWidth(0).Tooltip(value)
	})
}

// botMemorySourceLine is the mono source pointer every curated record carries.
func botMemorySourceLine(c *ui.Context, source string) {
	if strings.TrimSpace(source) == "" {
		return
	}
	t := c.Theme()
	ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
		ui.Text(c, "来源").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, source).Font("monospace").FontSize(textSize(textCode, -1)).
			TextColor(t.TextMuted).FillWidth().MinWidth(0).Tooltip(source)
	})
}

// botMemoryEntryDetail is one curated entry: title, kind tag, full body,
// source, confidence and the two timestamps.
func (a *App) botMemoryEntryDetail(c *ui.Context, row botMemoryRow) {
	e := row.entry
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(12).Label("memory detail " + row.key).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Text(c, botMemoryEntryTitle(e)).FontSize(textSize(textInterface, 2)).FontWeight(600).
				TextColor(t.Text).SingleLine().Grow(1).MinWidth(0).Tooltip(botMemoryEntryTitle(e))
			if a.botMemoryEntryEditable(e) {
				actionButton(c, actionNeutral, "编辑", "memory edit", "编辑这条记忆", false, a.botMemoryStartEdit)
				jui.IconButton(c, jui.IconTrash, "memory delete", "删除这条记忆", false, a.botMemoryRequestDelete)
			}
		})
		if body := botMemoryEntryRest(e.Body); body != "" {
			ui.Text(c, body).FontSize(textSize(textBody, 0)).
				TextColor(t.Text).FillWidth().MaxWidth(680)
		}
		ui.Column(c).FillWidth().Gap(7).Padding(12, 0, 0, 0).
			BorderWidth(0.5, 0, 0, 0).BorderColor(t.Border).Children(func() {
			botMemoryMetaRow(c, "来源", e.Source)
			botMemoryMetaRow(c, "置信", botMemoryConfidenceLabel(e.Confidence))
			botMemoryMetaRow(c, "创建", botMemoryTime(e.Created))
			botMemoryMetaRow(c, "更新", botMemoryTime(e.Updated))
		})
	})
}

// botMemoryGoalDetail is one goal: its status, its plan with the finished
// steps marked, the open steps it still waits on, and its progress entries.
func (a *App) botMemoryGoalDetail(c *ui.Context, row botMemoryRow) {
	goal := row.goal
	t := c.Theme()
	done, total := goalPlanCounts(goal.Plan)
	open := len(goal.OpenSteps())
	ui.Column(c).FillWidth().Gap(8).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(c, goal.Title, "目标")
		ui.Row(c).FillWidth().Gap(12).AlignItems(ui.Center).Children(func() {
			ui.Text(c, "状态 "+goalStatusLabel(goal.Status)).FontSize(textSize(textInterface, 0)).
				TextColor(goalStatusColor(t, goal.Status)).SingleLine().Shrink(0)
			if total > 0 {
				ui.Text(c, fmt.Sprintf("计划 %d/%d", done, total)).Font("monospace").
					FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
			}
			ui.Text(c, fmt.Sprintf("未完成 %d", open)).Font("monospace").
				FontSize(textSize(textCode, -1)).TextColor(t.TextMuted).SingleLine().Shrink(0)
		})
		if len(goal.Plan) > 0 {
			ui.Text(c, "计划").FontSize(textSize(textInterface, 0)).FontWeight(600).
				TextColor(t.TextMuted).SingleLine()
			for _, step := range goal.Plan {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
					if step.Done {
						ui.Icon(c, jui.IconCheck).FontSize(11).TextColor(t.TextMuted).
							Label("memory goal step done " + goal.ID)
					} else {
						ui.Box(c).Width(11).Height(11).Shrink(0).Radius(2).
							BorderWidth(0.5).BorderColor(t.Border).
							Label("memory goal step open " + goal.ID)
					}
					color := t.Text
					if step.Done {
						color = t.TextMuted
					}
					ui.Text(c, step.Text).FontSize(textSize(textInterface, 0)).TextColor(color).
						SingleLine().MinWidth(0).Grow(1).Tooltip(step.Text)
				})
			}
		}
		if len(goal.Progress) > 0 {
			ui.Text(c, "进度").FontSize(textSize(textInterface, 0)).FontWeight(600).
				TextColor(t.TextMuted).SingleLine()
			for _, progress := range goal.Progress {
				ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
					if at := botMemoryTime(progress.At); at != "未知" {
						ui.Text(c, at).Font("monospace").FontSize(textSize(textCode, -2)).
							TextColor(t.TextMuted).SingleLine().Shrink(0)
					}
					ui.Text(c, progress.Conclusion).FontSize(textSize(textInterface, 0)).
						TextColor(t.Text).FillWidth().MinWidth(0)
				})
			}
		}
		botMemorySourceLine(c, goal.Source)
		if !goal.Updated.IsZero() {
			botMemoryMetaLine(c, "更新 "+botMemoryTime(goal.Updated))
		}
	})
}

// botMemoryPendingDetail is one extraction candidate waiting for approval.
func (a *App) botMemoryPendingDetail(c *ui.Context, row botMemoryRow) {
	candidate := row.pending
	ui.Column(c).FillWidth().Gap(8).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(c, botMemoryOneLine(candidate.Body, 80), "待确认")
		ui.Text(c, candidate.Body).FontSize(textSize(textBody, 0)).
			TextColor(c.Theme().Text).FillWidth()
		botMemoryMetaLine(c, "类型 "+botMemoryKindLabel(candidate.Kind))
		botMemorySourceLine(c, candidate.Source)
		botMemoryMetaLine(c, "创建 "+botMemoryTime(candidate.Created))
	})
}

// botMemoryTombstoneDetail is one deletion: what was removed, why, and when.
func (a *App) botMemoryTombstoneDetail(c *ui.Context, row botMemoryRow) {
	tomb := row.tomb
	t := c.Theme()
	ui.Column(c).FillWidth().Gap(8).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(c, tomb.ID, "已删除")
		reason := strings.TrimSpace(tomb.Reason)
		if reason == "" {
			reason = "未记录原因"
		}
		ui.Text(c, reason).FontSize(textSize(textInterface, 0)).
			TextColor(t.Text).FillWidth()
		botMemoryMetaLine(c, "删除于 "+botMemoryTime(tomb.DeletedAt))
		botMemorySourceLine(c, tomb.Source)
	})
}

// botMemoryEmpty is the detail pane when the filter has no rows.
func (a *App) botMemoryEmpty(c *ui.Context) {
	title, detail := botMemoryEmptyCopy(a.botSurface.memoryFilter)
	t := c.Theme()
	ui.Column(c).FillWidth().Padding(0, 24).Gap(8).Center().
		Label("memory empty " + a.botSurface.memoryFilter).Children(func() {
		ui.Icon(c, jui.IconMemory).FontSize(24).TextColor(t.TextMuted)
		ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text)
		ui.Text(c, detail).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
	})
}

func botMemoryEmptyCopy(filter string) (title, detail string) {
	switch filter {
	case botMemoryFilterCore:
		return "还没有行为记忆", "指令与偏好会出现在这里"
	case botMemoryFilterFact:
		return "还没有事实", "确认过的项目事实会出现在这里"
	case botMemoryFilterDecision:
		return "还没有决策", "已定的决策会出现在这里"
	case botMemoryFilterGoal:
		return "还没有目标", "bot 拆出目标后会出现在这里"
	case botMemoryFilterPending:
		return "没有待确认的记忆", "提炼出的候选会先放在这里"
	case botMemoryFilterDeleted:
		return "没有已删除的记忆", "删除的记忆会留下记录"
	}
	return "还没有记忆", "bot 记下的内容会出现在这里"
}
