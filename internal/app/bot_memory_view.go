package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/memory"
	jui "jijm/internal/ui"

	"jijm/internal/i18n"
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
func botMemoryFilterDefs() []struct{ key, label string } {
	return []struct{ key, label string }{
		{botMemoryFilterAll, i18n.T("All", "全部")},
		{botMemoryFilterShared, i18n.T("Project shared", "项目共享")},
		{botMemoryFilterCore, i18n.T("Core", "核心")},
		{botMemoryFilterFact, i18n.T("Fact", "事实")},
		{botMemoryFilterDecision, i18n.T("Decision", "决策")},
		{botMemoryFilterGoal, i18n.T("Goal", "目标")},
		{botMemoryFilterPending, i18n.T("Pending", "待确认")},
		{botMemoryFilterDeleted, i18n.T("Deleted", "已删除")},
	}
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
	a.publishUI()
}

// closeBotMemory returns the page to the conversation.
func (a *App) closeBotMemory() {
	a.botSurface.memoryOpen = false
	a.botSurface.memoryEditing = false
	a.botMemoryCloseDelete()
	a.publishUI()
}

func botMemoryEditKinds() []string {
	return []string{i18n.T("Instruction", "指令"), i18n.T("Fact", "事实"), i18n.T("Decision", "决策"), i18n.T("Goal", "目标")}
}

func (a *App) botMemoryKindForEditLabel(label string) (memory.Kind, bool) {
	switch label {
	case i18n.T("Instruction", "指令"), "Instruction", "指令":
		return memory.KindInstruction, false
	case i18n.T("Decision", "决策"), "Decision", "决策":
		return memory.KindDecision, false
	case i18n.T("Goal", "目标"), "Goal", "目标":
		return memory.KindGoal, false
	}
	return memory.KindNote, true
}

func botMemoryFormKindLabel(e memory.Entry) string {
	if e.Kind == memory.KindNote {
		return i18n.T("Fact", "事实")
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

// botMemoryEntryEditable confines edits to the selected bot and its projects.
// Global and truncated entries stay read-only here.
func (a *App) botMemoryEntryEditable(e memory.Entry) bool {
	if !e.Active() || e.Scope == memory.ScopeGlobal {
		return false
	}
	s := &a.botSurface
	if a.hostedBot(s.memoryProjectID) && s.memoryRevisions[e.ID] == "" {
		return false
	}
	if e.Scope == memory.ScopeBot {
		return strings.TrimSpace(e.ProjectID) == strings.TrimSpace(s.memoryProjectID) &&
			normalizeChatRef(e.BotID) == normalizeChatRef(s.memoryBotID)
	}
	projectID := strings.TrimSpace(e.ProjectID)
	inScope := projectID == strings.TrimSpace(s.memoryProjectID)
	if !inScope {
		for _, target := range a.botMemoryTargets() {
			if strings.TrimSpace(target.ID) == projectID {
				inScope = true
				break
			}
		}
	}
	if !inScope {
		return false
	}
	if e.Scope == memory.ScopeProjectShared {
		return true
	}
	return e.Scope == memory.ScopeProject &&
		core.NormalizeBotScope(e.ProjectID, e.BotID) == core.NormalizeBotScope(e.ProjectID, s.memoryBotID)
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
	if a.hostedBot(s.memoryProjectID) {
		if s.memoryFilter == botMemoryFilterShared && len(a.botMemoryTargets()) > 0 {
			s.memoryEditScope = memory.ScopeProjectShared
		} else {
			s.memoryEditScope = memory.ScopeBot
		}
	} else if s.memoryFilter == botMemoryFilterShared {
		s.memoryEditScope = memory.ScopeProjectShared
	} else {
		s.memoryEditScope = memory.ScopeProject
	}
	s.memoryEditKindLabel = i18n.T("Instruction", "指令")
	s.memoryEditTitle = ""
	s.memoryEditBody = ""
	s.memoryEditErr = ""
	a.publishUI()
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
	a.publishUI()
}

func (a *App) botMemoryCancelEdit() {
	a.botSurface.memoryEditing = false
	a.botSurface.memoryEditErr = ""
	a.publishUI()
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
		s.memoryEditErr = i18n.T("Title cannot be empty", "标题不能为空")
		a.publishUI()
		return
	}
	body := strings.TrimSpace(s.memoryEditBody)
	stored := title
	if body != "" {
		stored += "\n\n" + body
	}
	kind, fact := a.botMemoryKindForEditLabel(s.memoryEditKindLabel)
	if a.hostedBot(s.memoryProjectID) {
		if s.memoryEditID == "" {
			scope := s.memoryEditScope
			projectID := s.memoryProjectID
			if scope == memory.ScopeProjectShared {
				if targets := a.botMemoryTargets(); len(targets) > 0 {
					projectID = targets[0].ID
				} else {
					scope = memory.ScopeBot
				}
			} else {
				scope = memory.ScopeBot
			}
			a.submitBotMemorySave("", scope, projectID, kind, stored, fact)
			return
		}
		existing, ok := a.botMemoryEntryByID(s.memoryEditID)
		if !ok || !a.botMemoryEntryEditable(existing) {
			s.memoryEditErr = i18n.T("Memory to edit not found", "找不到要编辑的记忆")
			a.publishUI()
			return
		}
		a.submitBotMemorySave(existing.ID, existing.Scope, existing.ProjectID, kind, stored, fact)
		return
	}
	store, err := a.botMemoryStore()
	if err != nil {
		s.memoryEditErr = err.Error()
		a.publishUI()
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
			s.memoryEditErr = i18n.T("Memory to edit not found", "找不到要编辑的记忆")
			a.publishUI()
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
		a.publishUI()
		return
	}
	s.memoryEditing = false
	s.memoryEditErr = ""
	s.memoryFilter = botMemoryFilterAll
	a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
	s.memorySelected = "entry:" + got.ID
	a.publishUI()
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
	a.publishUI()
}

func (a *App) botMemoryCloseDelete() {
	s := &a.botSurface
	s.memoryDeleteOpen = false
	s.memoryDeleteID = ""
	s.memoryDeleteErr = ""
	a.publishUI()
}

func (a *App) botMemoryConfirmDelete() {
	s := &a.botSurface
	e, ok := a.botMemoryEntryByID(s.memoryDeleteID)
	if !ok || !a.botMemoryEntryEditable(e) {
		s.memoryDeleteErr = i18n.T("Memory to delete not found", "找不到要删除的记忆")
		a.publishUI()
		return
	}
	if a.hostedBot(s.memoryProjectID) {
		a.submitBotMemoryDelete(e.ID)
		return
	}
	store, err := a.botMemoryStore()
	if err != nil {
		s.memoryDeleteErr = err.Error()
		a.publishUI()
		return
	}
	if err := store.DeleteWithReason(e.ID, i18n.T("Manual delete", "手动删除")); err != nil {
		s.memoryDeleteErr = err.Error()
		a.publishUI()
		return
	}
	a.botMemoryCloseDelete()
	s.memoryEditing = false
	a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
	a.publishUI()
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
	s.memoryRevisions = nil
	s.memoryTruncated = false
	s.memorySaving = false
	if projectID == "" {
		s.memoryErr = i18n.T("No project", "没有项目")
		return
	}
	if a.hostedBot(projectID) {
		a.loadHostedBotMemory()
		a.publishUI()
		return
	}
	fail := func(err error) {
		s.memoryErr = err.Error()
		a.publishUI()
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
	core.SortBotGoals(goals)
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
	a.publishUI()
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
	a.publishUI()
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
	botRows := make([]botMemoryRow, 0, len(entries))
	projectRows := make([]botMemoryRow, 0, len(entries))
	sharedRows := make([]botMemoryRow, 0, len(entries))
	globalRows := make([]botMemoryRow, 0, len(entries))
	addEntry := func(e memory.Entry) {
		row := botMemoryEntryRow(e)
		switch e.Scope {
		case memory.ScopeGlobal:
			globalRows = append(globalRows, row)
		case memory.ScopeBot:
			botRows = append(botRows, row)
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
		return botMemoryGroupsOf(botMemoryGroup{title: i18n.T("Project-shared memory", "项目共享记忆"), rows: sharedRows})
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
		return botMemoryGroupsOf(botMemoryGroup{title: i18n.T("Goal", "目标"), rows: botMemoryGoalRows(goals)})
	case botMemoryFilterPending:
		return botMemoryGroupsOf(botMemoryGroup{title: i18n.T("Pending", "待确认"), rows: botMemoryPendingRows(pending)})
	case botMemoryFilterDeleted:
		rows := make([]botMemoryRow, 0, len(tombstones))
		for _, tomb := range tombstones {
			if !core.BotTombstoneBelongsTo(tomb, projectID, botID) {
				continue
			}
			rows = append(rows, botMemoryTombstoneRow(tomb))
		}
		return botMemoryGroupsOf(botMemoryGroup{title: i18n.T("Deleted", "已删除"), rows: rows})
	}
	groups := []botMemoryGroup{
		{title: i18n.T("Bot memory", "Bot 记忆"), rows: botRows},
		{title: i18n.T("Project memory", "项目记忆"), rows: projectRows},
		{title: i18n.T("Project-shared memory", "项目共享记忆"), rows: sharedRows},
		{title: i18n.T("Global memory", "全局记忆"), rows: globalRows},
	}
	if filter == botMemoryFilterAll {
		groups = append(groups, botMemoryGroup{title: i18n.T("Goal", "目标"), rows: botMemoryGoalRows(goals)})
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
	for _, def := range botMemoryFilterDefs() {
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
			tag:    i18n.T("Goal", "目标"),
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
			tag:     i18n.T("Pending", "待确认"),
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
		tag:    i18n.T("Deleted", "已删除"),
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
		return i18n.T("Fact", "事实")
	}
	return botMemoryKindLabel(e.Kind)
}

func botMemoryKindLabel(kind memory.Kind) string {
	switch kind {
	case memory.KindInstruction:
		return i18n.T("Instruction", "指令")
	case memory.KindNote:
		return i18n.T("Note", "笔记")
	case memory.KindDecision:
		return i18n.T("Decision", "决策")
	case memory.KindGoal:
		return i18n.T("Goal", "目标")
	}
	return strings.TrimSpace(string(kind))
}

func botMemoryConfidenceLabel(confidence memory.Confidence) string {
	switch confidence {
	case memory.ConfidenceExplicit:
		return i18n.T("Explicit", "明确")
	case memory.ConfidenceExtracted:
		return i18n.T("Extracted", "提炼")
	}
	return strings.TrimSpace(string(confidence))
}

// botMemoryOneLine flattens a body to one line for the list.
func botMemoryOneLine(text string, limit int) string {
	return truncate(strings.Join(strings.Fields(text), " "), limit)
}

func botMemoryTime(at time.Time) string {
	if at.IsZero() {
		return i18n.T("Unknown", "未知")
	}
	return at.Local().Format("2006-01-02 15:04")
}

// --- page ------------------------------------------------------------------

// botMemoryGroupsEqual reports whether two filters' rows show the same
// records, so a list rebuilds only when its rows did.
func botMemoryGroupsEqual(x, y []botMemoryGroup) bool {
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if x[i].title != y[i].title || len(x[i].rows) != len(y[i].rows) {
			return false
		}
		for j := range x[i].rows {
			l, r := x[i].rows[j], y[i].rows[j]
			if l.key != r.key || l.title != r.title || l.tag != r.tag || l.source != r.source || l.kind != r.kind {
				return false
			}
		}
	}
	return true
}

// botMemoryPage is the Memory page's body: the filter chips across the page,
// then the grouped list and the selected record or form.
func (a *App) botMemoryPage() {
	ui.Shortcut(0, ui.KeyEscape, a.closeBotMemory)

	s := &a.botSurface
	errText := sel(a, func() string { return s.memoryErr })
	loaded := sel(a, func() bool { return s.memoryLoaded })
	ui.Column().Label("bot memory page").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
		ui.Show(func() bool { return errText.Get() != "" }, func() {
			ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center), style.Gap(jui.Space8), style.Padding(0, jui.Space24)).Children(func() {
				ui.Icon(jui.IconAlert).Style(style.FontSize(20), style.TextColor(style.Palette.Danger))
				ui.Text(errText).Label("memory error").
					Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Danger), style.Width(style.Fill)).Tooltip(errText)
				actionButton(actionNeutral, i18n.T("Retry", "重试"), "retry memory", i18n.T("Reload memory", "重新读取记忆"), false, func() {
					a.loadBotMemory(s.memoryProjectID, s.memoryBotID)
					a.publishUI()
				})
			})
		}, func() {
			ui.Show(func() bool { return !loaded.Get() }, func() {
				ui.Column().Style(style.Width(style.Fill), style.Grow(1), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
					a.spinner("memory", style.Palette.TextMuted)
				})
			}, func() {
				a.botMemoryFilterRow()
				jui.Hairline(style.Palette.Border, false)
				groups := selFunc(a, func() []botMemoryGroup { return a.botMemoryGroups() }, botMemoryGroupsEqual)
				selected := sel(a, func() string { return a.botSurface.memorySelected })
				filter := sel(a, func() string { return a.botSurface.memoryFilter })
				editing := sel(a, func() bool { return a.botSurface.memoryEditing })
				// Narrow (phone-width) screens cannot hold the 380-wide list
				// beside the detail: the list pane alone would leave the
				// editor a sliver. There the page is one pane at a time —
				// list, then detail/edit full-width with a back row.
				size := ui.Current().Size()
				narrow := sel(a, func() bool {
					return a.mobileMode && size.Get().Width < mobileWideBreakpoint
				})
				ui.Row().Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
					ui.Show(func() bool { return !narrow.Get() || (!editing.Get() && selected.Get() == "") }, func() {
						listStyle := style.Of(style.Height(style.Fill))
						if narrow.Get() {
							listStyle = style.Of(listStyle, style.Width(style.Fill), style.Grow(1), style.MinWidth(0))
						} else {
							listStyle = style.Of(listStyle, style.Width(botMemoryListWidth), style.NoShrink(true))
						}
						ui.Column().Label("memory list pane").Style(listStyle).Children(func() {
							ui.ScrollView().Label("memory list scroll").Style(style.Width(style.Fill), style.Grow(1), style.MinHeight(0)).Children(func() {
								ui.Dynamic(func() {
									rows := groups.Get()
									selKey := selected.Get()
									var keys []string
									for _, group := range rows {
										keys = append(keys, "memory-group:"+group.title)
										for _, row := range group.rows {
											keys = append(keys, "memory-row:"+row.key)
										}
									}
									tr := a.listExitTransition("memory-list:"+filter.Get(), keys, jui.ListRowExitTransition)
									ui.Column().Key("memory-list:"+filter.Get()).Style(style.Width(style.Fill), style.Padding(jui.Space12, jui.Space8), style.Gap(jui.Space8)).Children(func() {
										for _, group := range rows {
											a.botMemoryGroupView(group, tr, selKey)
										}
									})
								})
							})
						})
					})
					ui.Show(func() bool { return !narrow.Get() }, func() {
						jui.Hairline(style.Palette.Border, true)
					})
					ui.Show(func() bool { return !narrow.Get() || editing.Get() || selected.Get() != "" }, func() {
						ui.Column().Style(style.Grow(1), style.MinWidth(0), style.Height(style.Fill)).Children(func() {
							ui.Show(func() bool { return narrow.Get() }, func() {
								ui.Row().Style(style.Width(style.Fill), style.Height(44), style.NoShrink(true), style.Align(style.Center)).Children(func() {
									back := ui.ButtonBase().Label("memory back").Style(style.Height(40), style.Padding(0, jui.Space12), style.Gap(jui.Space4), style.Align(style.Center), style.Radius(jui.RadiusSM))
									back.Children(func() {
										ui.Icon(jui.IconChevronLeft).Style(style.FontSize(15), style.TextColor(style.Palette.Text))
										ui.Text(i18n.T("Back to list", "返回列表")).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.Text))
									})
									back.OnClick(func() {
										if a.botSurface.memoryEditing {
											a.botMemoryCancelEdit()
											return
										}
										a.botSurface.memorySelected = ""
										a.publishUI()
									})
								})
								jui.Hairline(style.Palette.Border, false)
							})
							ui.Show(editing, func() {
								ui.Column().Label("memory edit pane").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0), style.Padding(jui.Space20, jui.Space24)).Children(func() {
									a.botMemoryEditForm()
								})
							}, func() {
								ui.ScrollView().Label("memory detail scroll").Style(style.Grow(1), style.MinWidth(0), style.MinHeight(0)).Children(func() {
									ui.Column().Style(style.Width(style.Fill), style.Padding(jui.Space20, jui.Space24), style.Gap(jui.Space8)).Children(func() {
										ui.Dynamic(func() {
											selected.Get()
											groups.Get()
											a.botMemoryDetail()
										})
									})
								})
							})
						})
					})
				})
			})
		})
	})
	a.botMemoryDeleteDialog()
}

// botMemorySubview switches the memory subpage between the curated Bot
// memory and the project's read-only memory files.
func (a *App) botMemorySubview() {
	project := sel(a, func() bool { return a.botSurface.memoryTab == "project" })
	ui.Show(project, func() {
		a.projectMemoryPanelView()
	}, func() {
		a.botMemoryPage()
	})
}

// botMemoryEditSig is the form's structure: which record it edits, its scope
// and kind, and the error it shows. The title and body live in their own
// signals, so typing never remakes the form.
type botMemoryEditSig struct {
	id    string
	scope memory.Scope
	kind  string
	err   string
}

// botMemoryEditForm is the one form for new and edit: type, title, body, save
// and cancel.
func (a *App) botMemoryEditForm() {
	s := &a.botSurface
	t := ui.Current().Theme()
	titleSig := a.bindString(&s.memoryEditTitle)
	sig := sel(a, func() botMemoryEditSig {
		return botMemoryEditSig{id: s.memoryEditID, scope: s.memoryEditScope, kind: s.memoryEditKindLabel, err: s.memoryEditErr}
	})
	ui.Dynamic(func() {
		st := sig.Get()
		title := i18n.T("New memory", "新建记忆")
		if st.id != "" {
			title = i18n.T("Edit memory", "编辑记忆")
		}
		ui.Column().Style(style.Width(style.Fill), style.Height(style.Fill), style.Gap(jui.Space12)).Label("memory edit form").Children(func() {
			ui.Text(title).Style(style.FontSize(textSize(textInterface, 2)), style.FontWeight(600), style.TextColor(style.Palette.Text))
			ui.Show(st.id == "", func() {
				botMemoryFormRow(i18n.T("Scope", "范围"), func() {
					ui.Row().Style(style.Padding(jui.SpaceTight), style.Radius(jui.RadiusSM), style.Background(style.Palette.SurfaceHover), style.Gap(jui.SpaceTight), style.NoShrink(true)).
						Children(func() {
							for _, opt := range []struct {
								scope memory.Scope
								label string
							}{
								{memory.ScopeProject, i18n.T("Private to this Bot", "本 Bot 私有")},
								{memory.ScopeProjectShared, i18n.T("Project shared", "项目共享")},
							} {
								opt := opt
								active := st.scope == opt.scope || (opt.scope == memory.ScopeProject && (st.scope == "" || st.scope == memory.ScopeBot))
								var b ui.Element
								if active {
									b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space12), style.Height(26), style.Radius(jui.RadiusXS), style.Background(jui.RaisedSurface(t)), style.TextColor(style.Palette.Text)).
										Label("memory edit scope " + string(opt.scope))
								} else {
									b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space12), style.Height(26), style.Radius(jui.RadiusXS), style.TextColor(style.Palette.TextMuted), style.Hover(style.Background(style.Palette.SurfaceHover))).
										Label("memory edit scope " + string(opt.scope))
								}
								b.Children(func() {
									ui.Text(opt.label).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(400), style.SingleLine(true))
								})
								b.OnClick(func() {
									s.memoryEditScope = opt.scope
									a.publishUI()
								})
							}
						})
				})
			})
			botMemoryFormRow(i18n.T("Type", "类型"), func() {
				ui.Row().Style(style.Padding(jui.SpaceTight), style.Radius(jui.RadiusSM), style.Background(style.Palette.SurfaceHover), style.Gap(jui.SpaceTight), style.NoShrink(true)).
					Children(func() {
						for _, label := range botMemoryEditKinds() {
							label := label
							active := st.kind == label
							var b ui.Element
							if active {
								b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space12), style.Height(26), style.Radius(jui.RadiusXS), style.Background(jui.RaisedSurface(t)), style.TextColor(style.Palette.Text)).
									Label("memory edit kind " + label)
							} else {
								b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space12), style.Height(26), style.Radius(jui.RadiusXS), style.TextColor(style.Palette.TextMuted), style.Hover(style.Background(style.Palette.SurfaceHover))).
									Label("memory edit kind " + label)
							}
							b.Children(func() {
								ui.Text(label).Style(style.FontSize(textSize(textInterface, -0.5)), style.FontWeight(400), style.SingleLine(true))
							})
							b.OnClick(func() {
								s.memoryEditKindLabel = label
								a.publishUI()
							})
						}
					})
			})
			botMemoryFormRow(i18n.T("Title", "标题"), func() {
				ui.TextInput(a.bindString(&s.memoryEditTitle)).
					Placeholder(i18n.T("One-line title", "一句话标题")).Label("memory edit title").
					Style(style.FontSize(textSize(textInterface, 0)), style.BorderWidth(0.5), style.Grow(1), style.MinWidth(0), style.Height(34)).AutoFocus()
			})
			botMemoryFormRow(i18n.T("Content", "内容"), func() {
				ui.TextArea(a.bindString(&s.memoryEditBody)).Label("memory edit body").
					Style(style.FontSize(textSize(textBody, 0)), style.Grow(1), style.MinWidth(0), style.Height(168), style.MinHeight(0))
			})
			ui.Text(i18n.T("The title becomes the list's first line; saving writes to memory/ immediately.", "标题会作为列表里的第一行；保存后立即写入 memory/。")).
				Style(style.FontSize(textSize(textInterface, -2)), style.TextColor(style.Palette.TextMuted), style.Padding(0, 0, 0, jui.Space64))
			if e, ok := a.botMemoryEntryByID(st.id); ok && st.id != "" {
				botMemoryMetaLine(i18n.T("Source ", "来源 ") + e.Source)
				botMemoryMetaLine(i18n.T("Confidence · ", "置信 · ") + botMemoryConfidenceLabel(e.Confidence))
			}
			ui.Show(st.err != "", func() {
				ui.Text(st.err).Label("memory edit error").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
					Danger), style.Width(style.Fill))
			})
			ui.Spacer()
			ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
				ui.Show(st.id != "", func() {
					actionButton(actionDanger, i18n.T("Delete", "删除"), "memory delete", "", false, a.botMemoryRequestDelete)
				})
				ui.Spacer()
				actionButton(actionNeutral, i18n.T("Cancel", "取消"), "memory edit cancel",
					"", false, a.botMemoryCancelEdit)
				ui.DynamicOn(func() bool { return strings.TrimSpace(titleSig.Get()) == "" }, func(empty bool) {
					actionButton(actionPrimary, i18n.T("Save", "保存"), "memory edit save",
						"", empty, a.botMemorySaveEdit)
				})
			})
		})
	})
}

func botMemoryFormRow(label string, field func()) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Start)).Children(func() {
		ui.Text(label).Style(style.Width(44), style.NoShrink(true), style.Padding(jui.Space8, 0, 0, 0), style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.
			TextMuted), style.SingleLine(true))
		ui.Column().Style(style.Grow(1), style.MinWidth(0)).Children(field)
	})
}

// botMemoryDeleteDialog confirms one project entry's deletion.
func (a *App) botMemoryDeleteDialog() {
	c := ui.Current()
	s := &a.botSurface
	t := c.Theme()
	size := c.Size()
	errText := sel(a, func() string { return a.botSurface.memoryDeleteErr })
	ui.DialogBase(a.bindBool(&s.memoryDeleteOpen), func(back, panel ui.Element) {
		e, ok := a.botMemoryEntryByID(s.memoryDeleteID)
		if !ok {
			return
		}
		back.Style(style.Background(jui.DialogScrim(t)))
		panel.Style(
			jui.DialogPanelIn,
			style.Width(func() float32 { return min(float32(420), size.Get().Width-32) }),
			style.MaxHeight(func() float32 { return min(float32(360), size.Get().Height-32) }),
			style.Padding(jui.Space20), style.Gap(jui.Space12), style.Radius(jui.RadiusMD), style.Background(jui.RaisedSurface(t)),
			style.BorderWidth(0.5), style.BorderColor(style.Palette.Border)).Label("memory delete dialog")
		panel.Children(func() {
			ui.Row().Style(style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
				ui.Icon(jui.IconAlert).Style(style.FontSize(14), style.TextColor(style.Palette.Warning))
				ui.Text(i18n.T("Delete this memory?", "删除这条记忆？")).Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(600), style.TextColor(style.Palette.
					Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
			})
			ui.Text(botMemoryEntryTitle(e)).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
				Text), style.SingleLine(true)).Tooltip(botMemoryEntryTitle(e))
			ui.Text(i18n.T("Deleting writes a tombstone; the body no longer appears in the list.", "删除后会写入「已删除」，正文不再出现在列表里。")).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
				TextMuted))
			ui.Show(func() bool { return errText.Get() != "" }, func() {
				ui.Text(errText).Label("memory delete error").Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
					Danger), style.Width(style.Fill))
			})
			dialogActions(i18n.T("esc to close", "esc 关闭"), func() {
				actionButton(actionNeutral, i18n.T("Cancel", "取消"), "cancel memory delete",
					"", false, a.botMemoryCloseDelete).AutoFocus()
				actionButton(actionDanger, i18n.T("Delete", "删除"), "memory delete confirm",
					i18n.T("Delete and record tombstone", "删除并写入记录"), false, a.botMemoryConfirmDelete)
			})
		})
	})
}

// botMemoryTabControl switches the memory subpage between the bot's curated
// memory and the project's memory files.
func (a *App) botMemoryTabControl() {
	t := ui.Current().Theme()
	active := sel(a, func() string { return a.botSurface.memoryTab })
	ui.Row().Label("memory tabs").Style(style.Padding(jui.SpaceTight), style.Radius(jui.RadiusSM), style.Background(style.Palette.SurfaceHover), style.Gap(jui.SpaceTight), style.NoShrink(true)).Children(func() {
		ui.Dynamic(func() {
			tab := active.Get()
			for _, def := range []struct{ key, label string }{
				{"bot", i18n.T("Bot memory", "Bot 记忆")},
				{"project", i18n.T("Project memory", "项目记忆")},
			} {
				def := def
				var b ui.Element
				if tab == def.key {
					b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space8), style.Radius(jui.RadiusXS), style.NoShrink(true), style.Background(jui.RaisedSurface(t)), style.TextColor(style.Palette.Text)).
						Label("memory tab " + def.key)
				} else {
					b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space8), style.Radius(jui.RadiusXS), style.NoShrink(true), style.TextColor(style.Palette.TextMuted), style.Hover(style.Background(style.Palette.SurfaceHover))).
						Label("memory tab " + def.key)
				}
				b.Children(func() {
					ui.Text(def.label).Style(style.FontSize(textSize(textInterface, -1)), style.SingleLine(true))
				})
				b.OnClick(func() {
					a.botSurface.memoryTab = def.key
					a.publishUI()
				})
			}
		})
	})
}

// botMemoryFilterRow is the page's single-select chip row and its new action.
func (a *App) botMemoryFilterRow() {
	active := sel(a, func() string { return a.botSurface.memoryFilter })
	ui.Row().Label("memory filters").Style(style.Width(style.Fill), style.Height(botMemoryFilterHeight), style.Padding(0, jui.Space16), style.NoShrink(true), style.Align(style.Center)).Children(func() {
		ui.Row().Style(style.Gap(jui.Space4), style.Align(style.Center)).Children(func() {
			ui.Dynamic(func() {
				filter := active.Get()
				for _, def := range botMemoryFilterDefs() {
					a.botMemoryFilterChip(filter, def.key, def.label)
				}
			})
		})
		ui.Spacer()
		actionButton(actionNeutral, i18n.T("+ New", "+ 新建"), "memory new", "", false, a.botMemoryStartNew)
	})
}

func (a *App) botMemoryFilterChip(activeFilter, key, label string) {
	active := activeFilter == key
	var b ui.Element
	if active {
		b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space8), style.Radius(jui.RadiusXS), style.Background(style.Palette.SurfacePressed), style.TextColor(style.Palette.Text)).
			Label("memory filter " + key).Tooltip(label)
	} else {
		b = ui.ButtonBase().Style(style.Padding(jui.Space4, jui.Space8), style.Radius(jui.RadiusXS), style.TextColor(style.Palette.TextMuted), style.Hover(style.Background(style.Palette.SurfaceHover))).
			Label("memory filter " + key).Tooltip(label)
	}
	b.Children(func() {
		ui.Text(label).Style(style.FontSize(textSize(textInterface, -1)), style.SingleLine(true))
	})
	b.OnClick(func() {
		a.botMemorySetFilter(key)
		a.publishUI()
	})
}

// botMemoryGroupView is one heading with its count, then its rows.
func (a *App) botMemoryGroupView(group botMemoryGroup, tr style.Attr, selected string) {
	ui.Row().Key("memory-group:"+group.title).Style(tr).
		Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center), style.Padding(jui.Space8, jui.Space8, jui.Space4, jui.Space8)).
		Label("memory group " + group.title + " " + strconv.Itoa(len(group.rows))).Children(func() {
		ui.Text(group.title).Style(style.FontSize(textSize(textInterface, -1.5)), style.FontWeight(400), style.TextColor(style.Palette.
			TextMuted), style.SingleLine(true), style.Grow(1), style.MinWidth(0))
		ui.Text(strconv.Itoa(len(group.rows))).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -2)), style.TextColor(style.Palette.
			TextMuted), style.NoShrink(true))
	})
	for _, row := range group.rows {
		a.botMemoryRowView(row, tr, selected)
	}
}

// botMemoryRowView is one list line: a one-line title, its type tag and a
// mono source line. Selecting a row drives the detail pane.
func (a *App) botMemoryRowView(row botMemoryRow, tr style.Attr, selected string) {
	chosen := selected == row.key
	tip := row.title + "\n" + row.tag
	if row.source != "" {
		tip += "\n" + row.source
	}
	bg := style.Transparent
	if chosen {
		bg = style.Palette.SurfaceHover
	}
	b := ui.ButtonBase().Key("memory-row:"+row.key).Style(tr).
		Style(style.Width(style.Fill), style.Padding(jui.Space4, jui.Space8), style.Radius(jui.RadiusXS), style.Background(bg), style.Hover(style.Background(style.Palette.SurfaceHover))).Label("memory row " + row.key).
		Tooltip(tip).Children(func() {
		ui.Column().Style(style.Width(style.Fill), style.Gap(jui.SpaceTight)).Children(func() {
			ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
				ui.Text(row.title).Style(style.FontSize(textSize(textInterface, -0.5)), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).Tooltip(row.title)
				ui.Text(row.tag).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true), style.NoShrink(true))
			})
			if row.source != "" {
				ui.Text(row.source).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -2)), style.TextColor(style.Palette.
					TextMuted), style.SingleLine(true), style.MinWidth(0)).Tooltip(row.source)
			}
		})
	})
	b.OnClick(func() {
		a.botSurface.memorySelected = row.key
		a.publishUI()
	})
}

// botMemoryDetail draws the selected record, or the filter's empty state.
func (a *App) botMemoryDetail() {
	row, ok := a.botMemorySelectedRow()
	if !ok {
		a.botMemoryEmpty()
		return
	}
	switch row.kind {
	case botMemoryRowEntry:
		a.botMemoryEntryDetail(row)
	case botMemoryRowGoal:
		a.botMemoryGoalDetail(row)
	case botMemoryRowPending:
		a.botMemoryPendingDetail(row)
	case botMemoryRowTombstone:
		a.botMemoryTombstoneDetail(row)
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
func botMemoryDetailHeader(title, tag string) {
	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
		ui.Text(title).Style(style.FontSize(textSize(textInterface, 1)), style.FontWeight(600), style.TextColor(style.Palette.
			Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).Tooltip(title)
		botMemoryTag(tag)
	})
}

// botMemoryTag is the small bordered kind tag.
func botMemoryTag(tag string) {
	ui.Row().Style(style.Padding(jui.SpaceTight, jui.Space8), style.Radius(jui.RadiusXS), style.BorderWidth(0.5), style.BorderColor(style.Palette.Border), style.NoShrink(true), style.Align(style.Center)).Children(func() {
		ui.Text(tag).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.TextMuted), style.SingleLine(true))
	})
}

// botMemoryMetaLine is one quiet secondary line in the detail.
func botMemoryMetaLine(text string) {
	ui.Text(text).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.TextMuted), style.Width(style.Fill), style.MinWidth(0))
}

func botMemoryMetaRow(label, value string) {
	c := ui.Current()
	t := c.Theme()
	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Start)).Children(func() {
		ui.Text(label).Style(style.Width(56), style.NoShrink(true), style.FontSize(textSize(textInterface, -1)), style.TextColor(jui.InkTertiaryColor(t)), style.SingleLine(true))
		ui.Text(value).Style(style.FontSize(textSize(textInterface, -1)), style.TextColor(style.Palette.Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).Tooltip(value)
	})
}

// botMemorySourceLine is the mono source pointer every curated record carries.
func botMemorySourceLine(source string) {
	if strings.TrimSpace(source) == "" {
		return
	}

	ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Start)).Children(func() {
		ui.Text(i18n.T("Source", "来源")).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted), style.NoShrink(true))
		ui.Text(source).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -1)), style.TextColor(style.Palette.
			TextMuted), style.Width(style.Fill), style.MinWidth(0)).Tooltip(source)
	})
}

// botMemoryEntryDetail is one curated entry: title, kind tag, full body,
// source, confidence and the two timestamps.
func (a *App) botMemoryEntryDetail(row botMemoryRow) {
	e := row.entry

	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space12)).Label("memory detail " + row.key).Children(func() {
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
			ui.Text(botMemoryEntryTitle(e)).Style(style.FontSize(textSize(textInterface, 2)), style.FontWeight(600), style.TextColor(style.Palette.
				Text), style.SingleLine(true), style.Grow(1), style.MinWidth(0)).Tooltip(botMemoryEntryTitle(e))
			if a.botMemoryEntryEditable(e) {
				actionButton(actionNeutral, "编辑", "memory edit", "", false, a.botMemoryStartEdit)
				jui.IconButton(jui.IconTrash, "memory delete", i18n.T("Delete this memory", "删除这条记忆"), false, a.botMemoryRequestDelete)
			}
		})
		ui.Show(botMemoryEntryRest(e.Body) != "", func() {
			ui.Text(botMemoryEntryRest(e.Body)).Style(style.FontSize(textSize(textBody, 0)), style.TextColor(style.Palette.
				Text), style.Width(style.Fill), style.MaxWidth(680))
		})
		ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Padding(jui.Space12, 0, 0, 0), style.BorderColor(style.Palette.
			Border), style.BorderWidth(0.5, 0, 0, 0)).Children(func() {
			botMemoryMetaRow(i18n.T("Source", "来源"), e.Source)
			botMemoryMetaRow(i18n.T("Confidence", "置信"), botMemoryConfidenceLabel(e.Confidence))
			botMemoryMetaRow(i18n.T("Created", "创建"), botMemoryTime(e.Created))
			botMemoryMetaRow(i18n.T("Updated", "更新"), botMemoryTime(e.Updated))
		})
	})
}

// botMemoryGoalDetail is one goal: its status, its plan with the finished
// steps marked, the open steps it still waits on, and its progress entries.
func (a *App) botMemoryGoalDetail(row botMemoryRow) {
	c := ui.Current()
	goal := row.goal
	t := c.Theme()
	done, total := goalPlanCounts(goal.Plan)
	open := len(goal.OpenSteps())
	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(goal.Title, i18n.T("Goal", "目标"))
		ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space12), style.Align(style.Center)).Children(func() {
			ui.Text(i18n.T("Status ", "状态 ")+goalStatusLabel(goal.Status)).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(goalStatusColor(t, goal.Status)), style.SingleLine(true), style.NoShrink(true))
			ui.Show(total > 0, func() {
				ui.Textf(i18n.T("Plan %d/%d", "计划 %d/%d"), done, total).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -1)), style.TextColor(style.Palette.
					TextMuted), style.SingleLine(true), style.NoShrink(true))
			})
			ui.Textf(i18n.T("%d open", "未完成 %d"), open).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -1)), style.TextColor(style.Palette.
				TextMuted), style.SingleLine(true), style.NoShrink(true))
		})
		if len(goal.Plan) > 0 {
			ui.Text(i18n.T("Plan", "计划")).Style(style.FontSize(textSize(textInterface, 0)), style.FontWeight(600), style.TextColor(style.Palette.
				TextMuted), style.SingleLine(true))
			for _, step := range goal.Plan {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Center)).Children(func() {
					if step.Done {
						ui.Icon(jui.IconCheck).Style(style.FontSize(11), style.TextColor(style.Palette.TextMuted)).
							Label("memory goal step done " + goal.ID)
					} else {
						ui.Box().Style(style.Width(11), style.Height(11), style.NoShrink(true), style.Radius(jui.RadiusXS), style.BorderWidth(0.5), style.BorderColor(style.Palette.
							Border)).
							Label("memory goal step open " + goal.ID)
					}
					color := style.Palette.Text
					if step.Done {
						color = style.Palette.TextMuted
					}
					ui.Text(step.Text).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(color), style.SingleLine(true), style.MinWidth(0), style.Grow(1)).Tooltip(step.Text)
				})
			}
		}
		if len(goal.Progress) > 0 {
			ui.Text(i18n.T("Progress", "进度")).Style(style.FontSize(textSize(textInterface, 0)), style.FontWeight(600), style.TextColor(style.Palette.
				TextMuted), style.SingleLine(true))
			for _, progress := range goal.Progress {
				ui.Row().Style(style.Width(style.Fill), style.Gap(jui.Space8), style.Align(style.Start)).Children(func() {
					at := botMemoryTime(progress.At)
					ui.Show(at != i18n.T("Unknown", "未知"), func() {
						ui.Text(at).Style(style.Font("monospace"), style.FontSize(textSize(textCode, -2)), style.TextColor(style.Palette.
							TextMuted), style.SingleLine(true), style.NoShrink(true))
					})
					ui.Text(progress.Conclusion).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
						Text), style.Width(style.Fill), style.MinWidth(0))
				})
			}
		}
		botMemorySourceLine(goal.Source)
		if !goal.Updated.IsZero() {
			botMemoryMetaLine(i18n.T("Updated ", "更新 ") + botMemoryTime(goal.Updated))
		}
	})
}

// botMemoryPendingDetail is one extraction candidate waiting for approval.
func (a *App) botMemoryPendingDetail(row botMemoryRow) {
	candidate := row.pending
	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(botMemoryOneLine(candidate.Body, 80), i18n.T("Pending", "待确认"))
		ui.Text(candidate.Body).Style(style.FontSize(textSize(textBody, 0)), style.TextColor(style.Palette.
			Text), style.Width(style.Fill))
		botMemoryMetaLine(i18n.T("Type ", "类型 ") + botMemoryKindLabel(candidate.Kind))
		botMemorySourceLine(candidate.Source)
		botMemoryMetaLine(i18n.T("Created ", "创建 ") + botMemoryTime(candidate.Created))
	})
}

// botMemoryTombstoneDetail is one deletion: what was removed, why, and when.
func (a *App) botMemoryTombstoneDetail(row botMemoryRow) {
	tomb := row.tomb

	ui.Column().Style(style.Width(style.Fill), style.Gap(jui.Space8)).Label("memory detail " + row.key).Children(func() {
		botMemoryDetailHeader(tomb.ID, i18n.T("Deleted", "已删除"))
		reason := strings.TrimSpace(tomb.Reason)
		if reason == "" {
			reason = i18n.T("No reason recorded", "未记录原因")
		}
		ui.Text(reason).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.
			Text), style.Width(style.Fill))
		botMemoryMetaLine(i18n.T("Deleted at ", "删除于 ") + botMemoryTime(tomb.DeletedAt))
		botMemorySourceLine(tomb.Source)
	})
}

// botMemoryEmpty is the detail pane when the filter has no rows.
func (a *App) botMemoryEmpty() {
	title, detail := botMemoryEmptyCopy(a.botSurface.memoryFilter)

	ui.Column().Style(style.Width(style.Fill), style.Padding(0, jui.Space24), style.Gap(jui.Space8), style.Align(style.Center), style.Justify(style.Center)).
		Label("memory empty " + a.botSurface.memoryFilter).Children(func() {
		ui.Icon(jui.IconMemory).Style(style.FontSize(24), style.TextColor(style.Palette.TextMuted))
		ui.Text(title).Style(style.FontSize(textSize(textInterface, 1)), style.TextColor(style.Palette.Text))
		ui.Text(detail).Style(style.FontSize(textSize(textInterface, 0)), style.TextColor(style.Palette.TextMuted))
	})
}

func botMemoryEmptyCopy(filter string) (title, detail string) {
	switch filter {
	case botMemoryFilterCore:
		return i18n.T("No behavioral memory yet", "还没有行为记忆"), i18n.T("Instructions and preferences will appear here", "指令与偏好会出现在这里")
	case botMemoryFilterFact:
		return i18n.T("No facts yet", "还没有事实"), i18n.T("Confirmed project facts will appear here", "确认过的项目事实会出现在这里")
	case botMemoryFilterDecision:
		return i18n.T("No decisions yet", "还没有决策"), i18n.T("Decisions you make will appear here", "已定的决策会出现在这里")
	case botMemoryFilterGoal:
		return i18n.T("No goals yet", "还没有目标"), i18n.T("Goals the bot breaks down will appear here", "bot 拆出目标后会出现在这里")
	case botMemoryFilterPending:
		return i18n.T("No pending memory", "没有待确认的记忆"), i18n.T("Extracted candidates land here first", "提炼出的候选会先放在这里")
	case botMemoryFilterDeleted:
		return i18n.T("No deleted memory", "没有已删除的记忆"), i18n.T("Deleted memory leaves a record", "删除的记忆会留下记录")
	}
	return i18n.T("No memory yet", "还没有记忆"), i18n.T("What the bot remembers will appear here", "bot 记下的内容会出现在这里")
}
