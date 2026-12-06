package app

import (
	"context"
	"errors"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/maingroup"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

const (
	whiteboardTaskFilterWaiting = "waiting"
	whiteboardTaskFilterRunning = "running"
	whiteboardTaskFilterDone    = "done"

	whiteboardSearchLimit         = 40
	whiteboardSearchMaxPages      = 4
	whiteboardSearchMaxChats      = 80
	whiteboardSearchMaxChatRows   = 20000
	whiteboardSearchMainChatID    = "main-group"
	whiteboardSearchSourceMain    = "主群组"
	whiteboardSearchSourceTask    = "任务历史"
	whiteboardMemoryScopePrivate  = "private"
	whiteboardMemoryScopeShared   = "shared"
	whiteboardRememberKindBot     = "bot"
	whiteboardRememberKindScope   = "scope"
	whiteboardRememberKindSave    = "save"
	whiteboardRememberScopeBot    = string(memory.ScopeProject)
	whiteboardRememberScopeShared = string(memory.ScopeProjectShared)
)

var whiteboardTaskFilters = []struct{ key, label string }{
	{whiteboardTaskFilterWaiting, "等我"},
	{whiteboardTaskFilterRunning, "进行中"},
	{whiteboardTaskFilterDone, "已完成"},
}

var whiteboardSearchDebounce = 160 * time.Millisecond

type whiteboardTaskCandidate struct {
	chatID   string
	title    string
	status   string
	botName  string
	last     int64
	source   string
	archived bool
}

type whiteboardSearchHit struct {
	key         string
	main        bool
	chatID      string
	itemID      string
	mainItem    maingroup.Item
	title       string
	sourceLabel string
	snippet     string
	when        time.Time
}

type whiteboardSearchChat struct {
	id    string
	title string
}

type whiteboardSearchData struct {
	hits      []whiteboardSearchHit
	mainCount int
	chatCount int
	bounded   bool
	mainErr   string
}

type whiteboardMemoryRow struct {
	key        string
	body       string
	kind       string
	scopeLabel string
	botKey     string
	botName    string
	source     string
	tags       []string
	updatedMS  int64
}

type whiteboardMemorySourceTarget struct {
	chatID   string
	itemID   string
	mainItem maingroup.Item
	inMain   bool
}

type whiteboardRememberSource struct {
	itemID string
	text   string
	chatID string
	rowID  string
}

type whiteboardRememberRow struct {
	kind     string
	key      string
	title    string
	hint     string
	botKey   string
	scope    string
	selected bool
	disabled bool
}

func whiteboardTaskFilterLabel(key string) string {
	for _, def := range whiteboardTaskFilters {
		if def.key == key {
			return def.label
		}
	}
	return "等我"
}

func whiteboardTaskFilterFromArg(arg string) (string, bool) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return whiteboardTaskFilterWaiting, true
	}
	switch arg {
	case "等我", "等待", "waiting", "wait":
		return whiteboardTaskFilterWaiting, true
	case "进行中", "运行中", "running", "active":
		return whiteboardTaskFilterRunning, true
	case "已完成", "完成", "done", "finished":
		return whiteboardTaskFilterDone, true
	}
	return "", false
}

func whiteboardTaskGroup(filter string) string {
	switch filter {
	case whiteboardTaskFilterRunning:
		return BoardGroupRunning
	case whiteboardTaskFilterDone:
		return BoardGroupDone
	}
	return BoardGroupWaiting
}

func whiteboardTaskFilterIndex(key string) int {
	for i, def := range whiteboardTaskFilters {
		if def.key == key {
			return i
		}
	}
	return 0
}

func (a *App) runWhiteboardTasks(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	filter, ok := whiteboardTaskFilterFromArg(arg)
	if !ok {
		a.setWhiteboardCommandError("任务状态只支持：等我、进行中、已完成")
		return false
	}
	return a.openWhiteboardTasks(project.ID, filter)
}

func (a *App) openWhiteboardTasks(projectID, filter string) bool {
	projectID = strings.TrimSpace(projectID)
	if _, ok := a.projectByID(projectID); !ok {
		a.setWhiteboardCommandError("当前项目已不可用")
		return false
	}
	if filter == "" {
		filter = whiteboardTaskFilterWaiting
	}
	rows := a.whiteboardTaskCandidates(projectID, filter)
	p := &a.whiteboard.palette
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteTasks, draft: a.whiteboardDraftValue(),
		tasks: rows, taskFilter: filter, taskProject: projectID, reveal: true, pinned: true,
		sourceVisit: a.whiteboardProject().layout.inVisit(), sourceChat: a.activeChatID,
		sourceDraft: a.whiteboardDraftValue(),
	}
	if len(rows) > 0 {
		p.cursor = 0
	}
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) whiteboardTaskCandidates(projectID, filter string) []whiteboardTaskCandidate {
	projectID = strings.TrimSpace(projectID)
	project, ok := a.projectByID(projectID)
	if !ok {
		return nil
	}
	group := whiteboardTaskGroup(filter)
	byChat := make(map[string]whiteboardTaskCandidate)
	var order []string
	for _, bot := range ProjectBots(project) {
		key := strings.TrimSpace(bot.Key())
		if key == "" {
			continue
		}
		board := a.botProjectBoard(projectID, key)
		for _, row := range board.Group(group).Rows {
			chatID := strings.TrimSpace(row.ChatID)
			if chatID == "" {
				continue
			}
			if _, exists := byChat[chatID]; !exists {
				order = append(order, chatID)
			}
			byChat[chatID] = whiteboardTaskCandidate{
				chatID: chatID, title: row.Title, status: row.Status,
				botName: firstNonEmpty(bot.Name, BotDefaultName), last: row.LastActivity,
				source: a.whiteboardTaskSourceItem(projectID, chatID),
			}
			if chat := a.chatByID(chatID); chat != nil {
				candidate := byChat[chatID]
				candidate.archived = chatArchived(chat)
				byChat[chatID] = candidate
			}
		}
	}
	out := make([]whiteboardTaskCandidate, 0, len(order))
	for _, chatID := range order {
		out = append(out, byChat[chatID])
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].last != out[j].last {
			return out[i].last > out[j].last
		}
		return strings.ToLower(out[i].title) < strings.ToLower(out[j].title)
	})
	return out
}

func (a *App) whiteboardTaskSourceItem(projectID, chatID string) string {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return ""
	}
	items := a.mainGroupItemsFor(projectID)
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if strings.TrimSpace(item.ChatID) == chatID && strings.TrimSpace(item.RowID) != "" {
			return item.RowID
		}
		for _, assoc := range item.Associations {
			if strings.TrimSpace(assoc.ChatID) == chatID && strings.TrimSpace(assoc.RowID) != "" {
				return assoc.RowID
			}
		}
	}
	return ""
}

func (a *App) stepWhiteboardTaskFilter(forward bool) {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteTasks || len(whiteboardTaskFilters) == 0 {
		return
	}
	index := whiteboardTaskFilterIndex(p.taskFilter)
	if forward {
		index = (index + 1) % len(whiteboardTaskFilters)
	} else {
		index = (index + len(whiteboardTaskFilters) - 1) % len(whiteboardTaskFilters)
	}
	p.taskFilter = whiteboardTaskFilters[index].key
	p.tasks = a.whiteboardTaskCandidates(p.taskProject, p.taskFilter)
	p.cursor, p.reveal = 0, true
	if p.cursor >= len(p.tasks) {
		p.cursor = max(0, len(p.tasks)-1)
	}
}

func (a *App) chooseWhiteboardTask() {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteTasks || p.cursor < 0 || p.cursor >= len(p.tasks) {
		return
	}
	candidate := p.tasks[p.cursor]
	if a.whiteboardProjectID() != p.taskProject {
		a.setWhiteboardCommandError("项目已切换，任务列表已失效")
		p.open = false
		return
	}
	p.open = false
	a.clearWhiteboardPaletteSource(p)
	if candidate.source != "" {
		if a.openWhiteboardVisit(candidate.chatID, candidate.source) {
			a.whiteboard.restoreFocus = true
			return
		}
	}
	if !a.openWhiteboardVisit(candidate.chatID, "") {
		a.setWhiteboardCommandError("无法打开这个任务")
		return
	}
	a.whiteboard.restoreFocus = true
}

func (a *App) whiteboardTaskFilterChips(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	ui.Row(c).FillWidth().Height(28).Shrink(0).Padding(2, 8).Gap(4).
		AlignItems(ui.Center).Label("whiteboard task filters").Children(func() {
		for _, def := range whiteboardTaskFilters {
			def := def
			active := def.key == p.taskFilter
			b := ui.ButtonBase(c).Key("whiteboard task filter "+def.key).
				Height(22).Radius(5).Padding(1, 8).Label("whiteboard task filter " + def.key)
			b.Children(func() {
				ui.Text(c, def.label).FontSize(textSize(textInterface, -1.5)).SingleLine()
			})
			if active {
				b.Background(t.SurfacePressed).TextColor(t.Text)
			} else {
				b.TextColor(t.TextMuted)
			}
			if b.Hovered() && !active {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() && !active {
				p.taskFilter = def.key
				p.tasks = a.whiteboardTaskCandidates(p.taskProject, p.taskFilter)
				p.cursor, p.reveal = 0, true
			}
		}
		ui.Spacer(c)
		ui.Text(c, "当前项目看板").FontSize(textSize(textInterface, -2)).
			TextColor(inkTertiaryColor(t)).SingleLine().Shrink(0)
	})
}

func (a *App) whiteboardTaskPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.tasks) == 0 {
		ui.Text(c, "当前项目没有"+whiteboardTaskFilterLabel(p.taskFilter)+"的任务").
			FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Padding(10, 10)
		return
	}
	now := time.Now()
	for i, candidate := range p.tasks {
		i, candidate := i, candidate
		key := "whiteboard task " + candidate.chatID
		b := ui.ButtonBase(c).Key(key).FillWidth().Height(42).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(key).Tooltip(candidate.title)
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					title := firstNonEmpty(candidate.title, candidate.chatID)
					ui.Text(c, title).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).
						SingleLine().Shrink(1).MinWidth(0)
					if candidate.archived {
						ui.Text(c, "已归档").FontSize(textSize(textInterface, -2)).
							TextColor(t.TextMuted).Shrink(0)
					}
				})
				meta := candidate.botName
				if candidate.last > 0 {
					if age := botBoardActivityLabel(candidate.last, now); age != "" {
						meta += " · " + age
					}
				}
				if candidate.source != "" {
					meta += " · 可定位来源"
				}
				if meta != "" {
					ui.Text(c, meta).FontSize(textSize(textInterface, -2)).
						TextColor(t.TextMuted).SingleLine()
				}
			})
			ui.Text(c, candidate.status).FontSize(textSize(textInterface, -1.5)).
				TextColor(botBoardStatusColor(t, whiteboardTaskGroup(p.taskFilter))).
				SingleLine().Shrink(0)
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
			a.chooseWhiteboardTask()
		}
	}
}

func (a *App) runWhiteboardSearch(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	query := strings.TrimSpace(arg)
	p := &a.whiteboard.palette
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteSearch, query: query,
		draft: a.whiteboardDraftValue(), pinned: true,
		sourceVisit: a.whiteboardProject().layout.inVisit(), sourceChat: a.activeChatID,
		sourceDraft: a.whiteboardDraftValue(), searchProject: project.ID,
	}
	a.startWhiteboardSearch(query)
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) startWhiteboardSearch(query string) {
	projectID := a.whiteboardProjectID()
	p := &a.whiteboard.palette
	p.searchSeq++
	seq := p.searchSeq
	p.searchProject = projectID
	p.searchQuery = query
	p.searchHits = nil
	p.searchErr = ""
	p.searchNote = ""
	p.searchMainCount, p.searchChatCount, p.searchBounded = 0, 0, false
	p.searchLoading = projectID != "" && strings.TrimSpace(query) != ""
	p.sourceVisit = a.whiteboardProject().layout.inVisit()
	p.sourceChat = a.activeChatID
	if !p.searchLoading {
		return
	}
	if p.sourceDraft == "" {
		p.sourceDraft = a.whiteboardDraftValue()
	}

	var mainItems []maingroup.Item
	if !a.guiClient {
		mainItems = append(mainItems, a.mainGroupItemsFor(projectID)...)
	}
	chats := make([]whiteboardSearchChat, 0, len(a.chats))
	for _, chat := range a.chats {
		if chat == nil || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if strings.TrimSpace(chat.meta.ProjectID) != projectID {
			continue
		}
		chats = append(chats, whiteboardSearchChat{
			id: chat.meta.ID, title: firstNonEmpty(sidebarChatTitle(chat.meta.Title), chat.meta.ID),
		})
	}
	docs := a.localStore()
	call := a.mainGroupCall
	gui := a.guiClient
	a.submit(func() {
		go func() {
			if whiteboardSearchDebounce > 0 {
				time.Sleep(whiteboardSearchDebounce)
			}
			data := a.collectWhiteboardSearch(projectID, query, gui, call, mainItems, chats, docs)
			a.submit(func() { a.applyWhiteboardSearch(seq, projectID, query, data) })
		}()
	})
}

func (a *App) collectWhiteboardSearch(projectID, query string, gui bool,
	call func(context.Context, string, any, any) error, mainItems []maingroup.Item,
	chats []whiteboardSearchChat, docs *localDocsService) whiteboardSearchData {
	var data whiteboardSearchData
	rows := make([]core.BotHistoryRow, 0, len(mainItems))
	mainByItem := make(map[string]maingroup.Item)
	addMain := func(item maingroup.Item) {
		text := strings.TrimSpace(item.Text)
		if text == "" {
			return
		}
		row := core.BotHistoryRow{
			ChatID: whiteboardSearchMainChatID, ItemID: item.ID, Role: "main", Text: text,
		}
		if !item.Time.IsZero() {
			row.Time = item.Time
		}
		rows = append(rows, row)
		mainByItem[whiteboardSearchMainChatID+"\x1f"+item.ID] = item
	}
	if gui {
		before := int64(0)
		for page := 0; page < whiteboardSearchMaxPages; page++ {
			ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
			var result remote.MainGroupSnapshotResult
			err := call(ctx, "main-group.snapshot", remote.MainGroupSnapshotParams{
				ProjectID: projectID, BeforeMS: before, Limit: remote.MainGroupEntriesMax,
			}, &result)
			cancel()
			if err != nil {
				data.mainErr = mainGroupRemoteError(err)
				break
			}
			if strings.TrimSpace(result.ProjectID) != projectID {
				data.mainErr = "主群组响应属于另一个项目，已拒绝"
				break
			}
			for _, entry := range result.Entries {
				if entry.ProjectID != "" && entry.ProjectID != projectID {
					continue
				}
				addMain(mainGroupItemFromWire(entry))
			}
			data.mainCount += len(result.Entries)
			if !result.Truncated || result.OldestCreatedMS <= 0 {
				break
			}
			before = result.OldestCreatedMS
			if page == whiteboardSearchMaxPages-1 {
				data.bounded = true
			}
		}
	} else {
		for _, item := range mainItems {
			addMain(item)
		}
		data.mainCount = len(mainItems)
	}

	chatTitles := make(map[string]string, len(chats))
	chatByItem := make(map[string]whiteboardSearchHit)
	scanned := 0
	for _, chat := range chats {
		if len(chatTitles) >= whiteboardSearchMaxChats {
			data.bounded = true
			break
		}
		chatTitles[chat.id] = chat.title
		var history []core.BotHistoryRow
		if docs != nil {
			if chatDoc, err := docs.ChatDoc(chat.id); err == nil {
				history = botHistoryRowsFromDoc(chat.id, chatDoc)
			}
		}
		if scanned+len(history) > whiteboardSearchMaxChatRows {
			if room := whiteboardSearchMaxChatRows - scanned; room > 0 {
				history = history[:room]
			} else {
				history = nil
			}
			data.bounded = true
		}
		for _, row := range history {
			rows = append(rows, row)
			chatByItem[chat.id+"\x1f"+row.ItemID] = whiteboardSearchHit{
				chatID: chat.id, itemID: row.ItemID, sourceLabel: chat.title,
			}
		}
		scanned += len(history)
		data.chatCount += len(history)
	}

	hits, err := searchBotHistory(rows, botHistoryQuery{
		Terms: query, Limit: whiteboardSearchLimit,
	})
	if err != nil {
		if errors.Is(err, core.ErrBotHistoryEmptyQuery) {
			data.mainErr = "关键词没有可搜索的字符"
			return data
		}
		data.mainErr = err.Error()
		return data
	}
	for _, hit := range hits {
		if hit.ChatID == whiteboardSearchMainChatID {
			item, ok := mainByItem[whiteboardSearchMainChatID+"\x1f"+hit.ItemID]
			if !ok {
				continue
			}
			data.hits = append(data.hits, whiteboardSearchHit{
				key: "whiteboard search main " + item.ID, main: true,
				itemID: item.ID, mainItem: item, sourceLabel: whiteboardSearchSourceMain,
				title: firstNonEmpty(item.Text, item.ID), snippet: hit.Snippet, when: hit.Time,
			})
			continue
		}
		base, ok := chatByItem[hit.ChatID+"\x1f"+hit.ItemID]
		if !ok {
			continue
		}
		base.key = "whiteboard search chat " + hit.ChatID + " " + hit.ItemID
		base.title = firstNonEmpty(chatTitles[hit.ChatID], hit.ChatID)
		base.snippet = hit.Snippet
		base.when = hit.Time
		data.hits = append(data.hits, base)
	}
	return data
}

func (a *App) applyWhiteboardSearch(seq int, projectID, query string, data whiteboardSearchData) {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteSearch || p.searchSeq != seq ||
		p.searchProject != projectID || p.searchQuery != query ||
		a.whiteboardProjectID() != projectID {
		return
	}
	p.searchLoading = false
	p.searchHits = data.hits
	p.searchMainCount = data.mainCount
	p.searchChatCount = data.chatCount
	p.searchBounded = data.bounded
	p.searchErr = ""
	p.searchNote = ""
	switch {
	case data.mainErr != "" && data.chatCount == 0:
		p.searchErr = data.mainErr
	case data.mainErr != "":
		p.searchNote = data.mainErr + "；仅搜索了任务历史"
	case data.bounded:
		p.searchNote = "已搜索最近 " + strconv.Itoa(data.mainCount) + " 条主群消息与 " +
			strconv.Itoa(data.chatCount) + " 条任务消息；更早内容未包含"
	default:
		p.searchNote = "范围：当前项目主群组与任务历史"
	}
	if p.cursor >= len(p.searchHits) {
		p.cursor = max(0, len(p.searchHits)-1)
	}
	if p.reveal {
		p.cursor = 0
	}
}

func (a *App) whiteboardSearchPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if p.searchLoading {
		ui.Row(c).FillWidth().Padding(10, 10).Gap(7).AlignItems(ui.Center).Children(func() {
			a.spinner(c, "whiteboard search", t.TextMuted)
			ui.Text(c, "正在搜索主群组与任务历史…").FontSize(textSize(textInterface, 0)).
				TextColor(t.TextMuted).SingleLine()
		})
		return
	}
	if p.searchErr != "" {
		ui.Row(c).FillWidth().Padding(10, 10).Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
			ui.Text(c, p.searchErr).FontSize(textSize(textInterface, -0.5)).TextColor(t.Danger).
				SingleLine().Tooltip(p.searchErr)
		})
		return
	}
	if len(p.searchHits) == 0 {
		message := "没有匹配内容"
		if strings.TrimSpace(p.query) == "" {
			message = "输入关键词搜索当前项目的主群组与任务历史"
		}
		ui.Text(c, message).FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		if p.searchNote != "" {
			ui.Text(c, p.searchNote).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).Padding(0, 10, 8, 10)
		}
		return
	}
	now := time.Now()
	for i, hit := range p.searchHits {
		i, hit := i, hit
		b := ui.ButtonBase(c).Key(hit.key).FillWidth().Height(46).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(hit.key).Tooltip(hit.snippet)
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, hit.sourceLabel).FontSize(textSize(textInterface, -1)).
						TextColor(t.TextMuted).Shrink(0).SingleLine()
					ui.Text(c, firstNonEmpty(hit.title, hit.chatID)).FontSize(textSize(textInterface, -1)).
						TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
					if !hit.when.IsZero() {
						if age := relativeTime(hit.when.Unix(), now); age != "" {
							ui.Text(c, age).FontSize(textSize(textInterface, -2)).
								TextColor(inkTertiaryColor(t)).Shrink(0)
						}
					}
				})
				ui.Text(c, hit.snippet).FontSize(textSize(textInterface, -2)).
					TextColor(t.TextMuted).SingleLine().MinWidth(0)
			})
			ui.Icon(c, iconSearch).FontSize(11).TextColor(inkTertiaryColor(t)).Shrink(0)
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
			a.chooseWhiteboardSearch()
		}
	}
	if p.searchNote != "" {
		ui.Text(c, p.searchNote).FontSize(textSize(textInterface, -2)).
			TextColor(t.TextMuted).Padding(8, 10, 4, 10).FillWidth()
	}
}

func (a *App) chooseWhiteboardSearch() {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteSearch || p.cursor < 0 || p.cursor >= len(p.searchHits) {
		return
	}
	hit := p.searchHits[p.cursor]
	projectID := p.searchProject
	if a.whiteboardProjectID() != projectID {
		a.setWhiteboardCommandError("项目已切换，搜索结果已失效")
		p.open = false
		return
	}
	if hit.main {
		if strings.TrimSpace(hit.mainItem.Target.ProjectID) != "" &&
			strings.TrimSpace(hit.mainItem.Target.ProjectID) != projectID {
			a.setWhiteboardCommandError("这条结果属于另一个项目")
			return
		}
		p.open = false
		a.clearWhiteboardPaletteSource(p)
		a.openWhiteboardMainGroupItem(projectID, hit.mainItem)
		return
	}
	if !a.openWhiteboardVisit(hit.chatID, hit.itemID) {
		a.setWhiteboardCommandError("来源对话不可用或不属于当前项目")
		return
	}
	p.open = false
	a.clearWhiteboardPaletteSource(p)
	a.whiteboard.restoreFocus = true
}

func (a *App) openWhiteboardMainGroupItem(projectID string, item maingroup.Item) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || a.whiteboardProjectID() != projectID {
		a.setWhiteboardCommandError("项目已切换，无法打开这条主群消息")
		return
	}
	state := a.whiteboardProject()
	items := a.mainGroupItemsFor(projectID)
	found := false
	for _, current := range items {
		if current.ID == item.ID {
			found = true
			break
		}
	}
	if found || !a.guiClient {
		a.whiteboardHome()
		a.whiteboardProject().anchorItem = item.ID
		a.refresh()
		return
	}
	a.whiteboardHome()
	state = a.whiteboardProject()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupSnapshotResult
		err := a.mainGroupCall(ctx, "main-group.snapshot", remote.MainGroupSnapshotParams{
			ProjectID: projectID, BeforeMS: item.Time.UnixMilli() + 1,
			Limit: remote.MainGroupEntriesMax,
		}, &result)
		a.submit(func() {
			if a.stopping || a.whiteboardProjectID() != projectID {
				return
			}
			if err != nil || strings.TrimSpace(result.ProjectID) != projectID {
				a.setWhiteboardCommandError("无法读取这条主群消息的上下文")
				return
			}
			page := make([]maingroup.Item, 0, len(result.Entries))
			for _, entry := range result.Entries {
				if entry.ProjectID != "" && entry.ProjectID != projectID {
					continue
				}
				page = append(page, mainGroupItemFromWire(entry))
			}
			a.group.remoteItems[projectID] = page
			a.group.lastRefresh[projectID] = time.Now()
			a.group.hostDown[projectID] = false
			if a.group.projectID == projectID {
				a.group.err = ""
				a.rebuildMainGroupItems()
			}
			state.anchorItem = item.ID
			a.refresh()
		})
	}()
}

func (a *App) runWhiteboardChanges(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	target, err := a.whiteboardChangesTarget(project, arg)
	if err != nil {
		a.setWhiteboardCommandError(err.Error())
		return false
	}
	state := a.whiteboardProject()
	tool, ok := state.tools.openGitChanges(target)
	if !ok {
		a.setWhiteboardCommandError("无法打开工作区改动")
		return false
	}
	if old, ok := state.layout.gitTool(); ok && old.key() != tool.key() {
		state.tools.close(old)
	}
	state.layout.openTool(tool)
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) whiteboardChangesTarget(project Project, arg string) (whiteboardGitTarget, error) {
	arg = strings.TrimSpace(arg)
	if arg == "" || arg == "." ||
		strings.EqualFold(arg, strings.TrimSpace(project.ID)) ||
		strings.EqualFold(arg, strings.TrimSpace(project.Name)) ||
		(project.Path != "" && strings.EqualFold(arg, filepath.Base(project.Path))) ||
		(arg != "" && samePath(arg, project.Path)) {
		target, ok := a.whiteboardGitTargetForRepo(project, "")
		if !ok {
			return whiteboardGitTarget{}, errors.New("当前项目没有可读的 Git 目录")
		}
		return target, nil
	}
	chat, err := a.whiteboardChangesChat(project, arg)
	if err != nil {
		return whiteboardGitTarget{}, err
	}
	if chat != nil {
		cwd, ok := a.whiteboardTaskRepo(project, chat.meta.ID)
		if !ok {
			return whiteboardGitTarget{}, errors.New("这个任务没有关联的仓库或 worktree")
		}
		target, ok := a.whiteboardGitTargetForRepo(project, cwd)
		if !ok {
			return whiteboardGitTarget{}, errors.New("任务关联的仓库不可用")
		}
		return target, nil
	}
	if filepath.IsAbs(arg) {
		if cwd, ok := a.whiteboardAssociatedRepo(project, arg); ok {
			target, ok := a.whiteboardGitTargetForRepo(project, cwd)
			if !ok {
				return whiteboardGitTarget{}, errors.New("仓库不可用")
			}
			return target, nil
		}
		return whiteboardGitTarget{}, errors.New("找不到与当前项目关联的仓库：" + arg)
	}
	return whiteboardGitTarget{}, errors.New("找不到匹配的任务或仓库：" + arg)
}

func (a *App) whiteboardChangesChat(project Project, arg string) (*chatState, error) {
	projectID := strings.TrimSpace(project.ID)
	var exact []*chatState
	var partial []*chatState
	for _, chat := range a.chats {
		if chat == nil || a.chatDeleting(chat.meta.ID) {
			continue
		}
		if strings.TrimSpace(chat.meta.ProjectID) != projectID {
			continue
		}
		title := sidebarChatTitle(chat.meta.Title)
		if strings.EqualFold(strings.TrimSpace(chat.meta.ID), arg) ||
			(title != "" && strings.EqualFold(title, arg)) {
			exact = append(exact, chat)
			continue
		}
		if strings.Contains(strings.ToLower(title), strings.ToLower(arg)) ||
			strings.Contains(strings.ToLower(chat.meta.ID), strings.ToLower(arg)) {
			partial = append(partial, chat)
		}
	}
	if len(exact) == 1 {
		return exact[0], nil
	}
	if len(exact) > 1 {
		return nil, errors.New("找到多个同名任务，请用任务 ID：" + arg)
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) > 1 {
		return nil, errors.New("找到多个匹配任务，请用任务 ID：" + arg)
	}
	return nil, nil
}

func (a *App) whiteboardTaskRepo(project Project, chatID string) (string, bool) {
	var best *Run
	for i := range a.runs {
		run := &a.runs[i]
		if strings.TrimSpace(run.ChatID) != strings.TrimSpace(chatID) {
			continue
		}
		if strings.TrimSpace(run.Cwd) == "" || !MatchRun(project, *run) {
			continue
		}
		if best == nil || runActivityMS(*run) >= runActivityMS(*best) {
			best = run
		}
	}
	if best == nil {
		return "", false
	}
	return strings.TrimSpace(best.Cwd), true
}

func runActivityMS(run Run) uint64 {
	if run.FinishedMS > 0 {
		return run.FinishedMS
	}
	return run.CreatedMS
}

func (a *App) whiteboardAssociatedRepo(project Project, path string) (string, bool) {
	for _, run := range a.runs {
		if strings.TrimSpace(run.Cwd) == "" || !samePath(run.Cwd, path) || !MatchRun(project, run) {
			continue
		}
		return strings.TrimSpace(run.Cwd), true
	}
	if samePath(project.Path, path) {
		return "", true
	}
	return "", false
}

func (a *App) whiteboardGitTargetForRepo(project Project, repo string) (whiteboardGitTarget, bool) {
	repo = strings.TrimSpace(repo)
	cwd := strings.TrimSpace(project.Path)
	if repo != "" {
		cwd = repo
	}
	if cwd == "" {
		return whiteboardGitTarget{}, false
	}
	h, ref, ok := a.whiteboardProjectHost(project)
	if !ok || h.Git() == nil {
		return whiteboardGitTarget{}, false
	}
	on := strings.TrimSpace(project.Machine)
	return newWhiteboardGitTarget(h.Git(), ref, on, cwd, repo)
}

func (a *App) runWhiteboardMemory(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	bots := ProjectBots(project)
	if len(bots) == 0 {
		a.setWhiteboardCommandError("当前项目还没有 Bot")
		return false
	}
	arg = strings.TrimSpace(arg)
	keyword := arg
	if strings.HasPrefix(arg, "@") {
		token, rest := splitWhiteboardToken(arg)
		name := strings.TrimSpace(strings.TrimPrefix(token, "@"))
		matches := whiteboardBotsByToken(bots, name)
		if len(matches) == 0 {
			a.setWhiteboardCommandError("当前项目找不到这个 Bot：" + token)
			return false
		}
		if len(matches) > 1 {
			return a.openWhiteboardMemoryBots(project, matches, strings.TrimSpace(rest))
		}
		return a.loadWhiteboardMemory(project, []Bot{matches[0]}, strings.TrimSpace(rest))
	}
	if keyword != "" {
		return a.loadWhiteboardMemory(project, bots, keyword)
	}
	if len(bots) == 1 {
		return a.loadWhiteboardMemory(project, bots, "")
	}
	return a.openWhiteboardMemoryBots(project, bots, "")
}

func splitWhiteboardToken(text string) (string, string) {
	text = strings.TrimSpace(text)
	if i := strings.IndexAny(text, " \t"); i >= 0 {
		return text[:i], text[i:]
	}
	return text, ""
}

func whiteboardBotsByToken(bots []Bot, token string) []Bot {
	token = strings.ToLower(strings.TrimSpace(token))
	if token == "" {
		return nil
	}
	var matches []Bot
	for _, bot := range bots {
		if strings.ToLower(strings.TrimSpace(bot.Key())) == token ||
			strings.ToLower(strings.TrimSpace(bot.ID)) == token ||
			strings.ToLower(strings.TrimSpace(bot.Name)) == token {
			matches = append(matches, bot)
		}
	}
	return matches
}

func (a *App) openWhiteboardMemoryBots(project Project, bots []Bot, query string) bool {
	if len(bots) == 0 {
		a.setWhiteboardCommandError("当前项目没有可查看的 Bot")
		return false
	}
	p := &a.whiteboard.palette
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteMemoryBots, draft: a.whiteboardDraftValue(),
		memoryBots: bots, memoryProject: project.ID, memoryQuery: strings.TrimSpace(query),
		reveal: true, pinned: true,
		sourceVisit: a.whiteboardProject().layout.inVisit(), sourceChat: a.activeChatID,
		sourceDraft: a.whiteboardDraftValue(),
	}
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) chooseWhiteboardMemoryBot() {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteMemoryBots || p.cursor < 0 || p.cursor >= len(p.memoryBots) {
		return
	}
	project, ok := a.projectByID(p.memoryProject)
	if !ok || a.whiteboardProjectID() != p.memoryProject {
		a.setWhiteboardCommandError("项目已切换，记忆列表已失效")
		p.open = false
		return
	}
	bot := p.memoryBots[p.cursor]
	sourceDraft, sourceVisit, sourceChat := p.sourceDraft, p.sourceVisit, p.sourceChat
	a.loadWhiteboardMemory(project, []Bot{bot}, p.memoryQuery)
	p = &a.whiteboard.palette
	p.sourceDraft, p.sourceVisit, p.sourceChat = sourceDraft, sourceVisit, sourceChat
}

func (a *App) loadWhiteboardMemory(project Project, bots []Bot, query string) bool {
	if a.whiteboardProjectID() != strings.TrimSpace(project.ID) {
		a.setWhiteboardCommandError("项目已切换，记忆列表已失效")
		return false
	}
	projectID := strings.TrimSpace(project.ID)
	rowsByID := make(map[string]whiteboardMemoryRow)
	var order []string
	projectName := firstNonEmpty(project.Name, project.ID)
	var readErr error
	readOK := false
	for _, bot := range bots {
		result, err := a.BotMemory(projectID, bot.Key())
		if err != nil {
			if readErr == nil {
				readErr = err
			}
			continue
		}
		readOK = true
		botName := firstNonEmpty(bot.Name, BotDefaultName)
		for _, entry := range result.Entries {
			if !entry.Active {
				continue
			}
			scopeLabel := ""
			switch entry.Scope {
			case string(memory.ScopeProject):
				scopeLabel = "Bot 私有 · " + botName
			case string(memory.ScopeProjectShared):
				scopeLabel = "项目共享 · " + projectName
			default:
				continue
			}
			key := "memory:" + entry.ID
			if _, exists := rowsByID[key]; !exists {
				order = append(order, key)
			}
			rowsByID[key] = whiteboardMemoryRow{
				key: key, body: entry.Body, kind: entry.Kind, scopeLabel: scopeLabel,
				botKey: bot.Key(), botName: botName, source: entry.Source,
				tags: append([]string(nil), entry.Tags...), updatedMS: entry.UpdatedMS,
			}
		}
	}
	if !readOK {
		message := "无法读取记忆"
		if readErr != nil {
			message += "：" + readErr.Error()
		}
		a.setWhiteboardCommandError(message)
		return false
	}
	needle := strings.ToLower(strings.TrimSpace(query))
	rows := make([]whiteboardMemoryRow, 0, len(order))
	for _, key := range order {
		row := rowsByID[key]
		if needle != "" && !whiteboardMemoryMatches(row, needle) {
			continue
		}
		rows = append(rows, row)
	}
	sort.SliceStable(rows, func(i, j int) bool {
		if rows[i].updatedMS != rows[j].updatedMS {
			return rows[i].updatedMS > rows[j].updatedMS
		}
		return rows[i].key < rows[j].key
	})
	p := &a.whiteboard.palette
	sourceDraft := p.sourceDraft
	sourceVisit, sourceChat := p.sourceVisit, p.sourceChat
	if sourceDraft == "" {
		sourceDraft = a.whiteboardDraftValue()
		sourceVisit = a.whiteboardProject().layout.inVisit()
		sourceChat = a.activeChatID
	}
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteMemory, draft: a.whiteboardDraftValue(),
		memoryRows: rows, memoryQuery: strings.TrimSpace(query), memoryProject: projectID,
		reveal: true, pinned: true, sourceDraft: sourceDraft,
		sourceVisit: sourceVisit, sourceChat: sourceChat,
		memoryNotice: "未包含全局偏好；只显示当前项目记忆",
	}
	if len(rows) > 0 {
		p.cursor = 0
	}
	a.whiteboard.restoreFocus = true
	return true
}

func whiteboardMemoryMatches(row whiteboardMemoryRow, needle string) bool {
	fields := []string{row.body, row.kind, row.source, row.scopeLabel, row.botName}
	fields = append(fields, row.tags...)
	for _, field := range fields {
		if strings.Contains(strings.ToLower(field), needle) {
			return true
		}
	}
	return false
}

func (a *App) whiteboardMemoryBotPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.memoryBots) == 0 {
		ui.Text(c, "当前项目没有 Bot").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		return
	}
	for i, bot := range p.memoryBots {
		i, bot := i, bot
		key := "whiteboard memory bot " + bot.Key()
		b := ui.ButtonBase(c).Key(key).FillWidth().Height(40).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(key)
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, firstNonEmpty(bot.Name, BotDefaultName)).FontSize(textSize(textInterface, -0.5)).
					TextColor(t.Text).SingleLine()
				ui.Text(c, bot.Key()).Font("monospace").FontSize(textSize(textCode, -1.5)).
					TextColor(t.TextMuted).SingleLine()
			})
			ui.Icon(c, iconMemory).FontSize(12).TextColor(t.TextMuted).Shrink(0)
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
			a.chooseWhiteboardMemoryBot()
		}
	}
}

func (a *App) whiteboardMemoryPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	if len(p.memoryRows) == 0 {
		ui.Text(c, "没有匹配的记忆").FontSize(textSize(textInterface, 0)).
			TextColor(t.TextMuted).Padding(10, 10)
		if p.memoryNotice != "" {
			ui.Text(c, p.memoryNotice).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.TextMuted).Padding(0, 10, 8, 10)
		}
		return
	}
	for i, row := range p.memoryRows {
		i, row := i, row
		b := ui.ButtonBase(c).Key(row.key).FillWidth().Height(46).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(row.key).Tooltip(row.body)
		b.Children(func() {
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, row.scopeLabel).FontSize(textSize(textInterface, -2)).
						TextColor(t.TextMuted).Shrink(0).SingleLine()
					ui.Text(c, botMemoryOneLine(row.body, 72)).FontSize(textSize(textInterface, -0.5)).
						TextColor(t.Text).SingleLine().Shrink(1).MinWidth(0)
				})
				detail := botMemoryKindLabel(memory.Kind(row.kind))
				if row.source != "" {
					detail += " · " + row.source
				}
				ui.Text(c, detail).Font("monospace").FontSize(textSize(textCode, -2)).
					TextColor(inkTertiaryColor(t)).SingleLine().MinWidth(0)
			})
			ui.Icon(c, iconMemory).FontSize(11).TextColor(inkTertiaryColor(t)).Shrink(0)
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
			a.chooseWhiteboardMemory()
		}
	}
	if p.memoryNotice != "" {
		ui.Text(c, p.memoryNotice).FontSize(textSize(textInterface, -2)).
			TextColor(t.TextMuted).Padding(8, 10, 4, 10).FillWidth()
	}
}

func (a *App) chooseWhiteboardMemory() {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteMemory || p.cursor < 0 || p.cursor >= len(p.memoryRows) {
		return
	}
	row := p.memoryRows[p.cursor]
	if a.whiteboardProjectID() != p.memoryProject {
		a.setWhiteboardCommandError("项目已切换，记忆来源已失效")
		p.open = false
		return
	}
	target, err := a.whiteboardMemorySourceTarget(p.memoryProject, row.source)
	if err != nil {
		p.memoryNotice = err.Error()
		return
	}
	p.open = false
	a.clearWhiteboardPaletteSource(p)
	if target.inMain {
		a.openWhiteboardMainGroupItem(p.memoryProject, target.mainItem)
		return
	}
	if target.chatID == "" {
		a.setWhiteboardCommandError("这条记忆没有可打开的来源")
		return
	}
	if !a.openWhiteboardVisit(target.chatID, target.itemID) {
		a.setWhiteboardCommandError("来源对话不可用或不属于当前项目")
		return
	}
	a.whiteboard.restoreFocus = true
}

func (a *App) whiteboardMemorySourceTarget(projectID, source string) (whiteboardMemorySourceTarget, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return whiteboardMemorySourceTarget{}, errors.New("这条记忆没有来源")
	}
	if source == "manual" {
		return whiteboardMemorySourceTarget{}, errors.New("手动写入的记忆没有可打开的来源")
	}
	if rest, ok := strings.CutPrefix(source, "maingroup/"); ok {
		parts := strings.Split(rest, "/")
		if len(parts) < 3 {
			return whiteboardMemorySourceTarget{}, errors.New("来源格式无法识别：" + source)
		}
		sourceProject := strings.TrimSpace(parts[1])
		if sourceProject != projectID {
			return whiteboardMemorySourceTarget{}, errors.New("来源属于另一个项目：" + sourceProject)
		}
		itemID := strings.TrimSpace(parts[2])
		var found maingroup.Item
		for _, item := range a.mainGroupItemsFor(projectID) {
			if item.ID == itemID {
				found = item
				break
			}
		}
		if found.ID == "" {
			return whiteboardMemorySourceTarget{}, errors.New("来源消息不可用：" + itemID)
		}
		chatID := strings.TrimSpace(found.ChatID)
		if chatID != "" {
			chat := a.chatByID(chatID)
			if chat == nil {
				return whiteboardMemorySourceTarget{}, errors.New("来源对话不可用：" + chatID)
			}
			if pid := strings.TrimSpace(chat.meta.ProjectID); pid != "" && pid != projectID {
				return whiteboardMemorySourceTarget{}, errors.New("来源对话属于另一个项目")
			}
			return whiteboardMemorySourceTarget{chatID: chatID, itemID: strings.TrimSpace(found.RowID)}, nil
		}
		return whiteboardMemorySourceTarget{inMain: true, mainItem: found}, nil
	}
	if rest, ok := strings.CutPrefix(source, "chat/"); ok {
		chatID := strings.TrimSpace(strings.Fields(rest)[0])
		chat := a.chatByID(chatID)
		if chat == nil {
			return whiteboardMemorySourceTarget{}, errors.New("来源对话不可用：" + chatID)
		}
		if pid := strings.TrimSpace(chat.meta.ProjectID); pid != "" && pid != projectID {
			return whiteboardMemorySourceTarget{}, errors.New("来源对话属于另一个项目")
		}
		return whiteboardMemorySourceTarget{chatID: chatID}, nil
	}
	return whiteboardMemorySourceTarget{}, errors.New("来源格式无法识别：" + source)
}

func (a *App) runWhiteboardRemember(arg string) bool {
	project, ok := a.whiteboardCurrentProject()
	if !ok {
		a.setWhiteboardCommandError("请先选择一个项目")
		return false
	}
	bots := ProjectBots(project)
	if len(bots) == 0 {
		a.setWhiteboardCommandError("当前项目还没有 Bot")
		return false
	}
	text := strings.TrimSpace(arg)
	botKey := ""
	if strings.HasPrefix(text, "@") {
		token, rest := splitWhiteboardToken(text)
		name := strings.TrimSpace(strings.TrimPrefix(token, "@"))
		matches := whiteboardBotsByToken(bots, name)
		if len(matches) == 0 {
			a.setWhiteboardCommandError("当前项目找不到这个 Bot：" + token)
			return false
		}
		text = strings.TrimSpace(rest)
		if len(matches) == 1 {
			botKey = matches[0].Key()
		}
	}
	source := whiteboardRememberSource{}
	if text == "" {
		source = a.whiteboardRememberSelectedSource(project.ID)
		if source.itemID != "" {
			text = source.text
		}
	}
	if text == "" {
		a.setWhiteboardCommandError("请在 /remember 后写内容，或先打开一条带来源的消息")
		return false
	}
	if botKey == "" && len(bots) == 1 {
		botKey = bots[0].Key()
	}
	p := &a.whiteboard.palette
	*p = whiteboardPaletteState{
		open: true, mode: whiteboardPaletteRemember, draft: a.whiteboardDraftValue(),
		rememberText: text, rememberSource: source, rememberProject: project.ID,
		rememberBots: bots, rememberBotKey: botKey, rememberScope: whiteboardRememberScopeBot,
		reveal: true, pinned: true,
		sourceVisit: a.whiteboardProject().layout.inVisit(), sourceChat: a.activeChatID,
		sourceDraft: a.whiteboardDraftValue(),
	}
	a.refreshWhiteboardRememberRows(p)
	a.whiteboard.restoreFocus = true
	return true
}

func (a *App) whiteboardRememberSelectedSource(projectID string) whiteboardRememberSource {
	state := a.whiteboardProject()
	items := a.mainGroupItemsFor(projectID)
	if state.layout.inVisit() {
		chatID := state.layout.chatID()
		for i := len(items) - 1; i >= 0; i-- {
			item := items[i]
			if strings.TrimSpace(item.ChatID) != chatID || strings.TrimSpace(item.Text) == "" {
				continue
			}
			return whiteboardRememberSource{
				itemID: item.ID, text: item.Text, chatID: item.ChatID, rowID: item.RowID,
			}
		}
		return whiteboardRememberSource{}
	}
	if state.anchorItem != "" {
		for _, item := range items {
			if item.ID == state.anchorItem && strings.TrimSpace(item.Text) != "" {
				return whiteboardRememberSource{
					itemID: item.ID, text: item.Text, chatID: item.ChatID, rowID: item.RowID,
				}
			}
		}
	}
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if !item.Target.Valid() || strings.TrimSpace(item.Text) == "" {
			continue
		}
		return whiteboardRememberSource{
			itemID: item.ID, text: item.Text, chatID: item.ChatID, rowID: item.RowID,
		}
	}
	return whiteboardRememberSource{}
}

func (a *App) refreshWhiteboardRememberRows(p *whiteboardPaletteState) {
	var rows []whiteboardRememberRow
	for _, bot := range p.rememberBots {
		key := bot.Key()
		rows = append(rows, whiteboardRememberRow{
			kind: whiteboardRememberKindBot, key: "remember bot " + key,
			title: firstNonEmpty(bot.Name, BotDefaultName), hint: key,
			botKey: key, selected: key == p.rememberBotKey,
		})
	}
	for _, def := range []struct {
		key, title, hint string
	}{
		{whiteboardRememberScopeBot, "Bot 私有", "只对选中的 Bot 生效"},
		{whiteboardRememberScopeShared, "项目共享", "当前项目的 Bot 都可以读取"},
	} {
		rows = append(rows, whiteboardRememberRow{
			kind: whiteboardRememberKindScope, key: "remember scope " + def.key,
			title: def.title, hint: def.hint, scope: def.key,
			selected: def.key == p.rememberScope,
		})
	}
	hint := "还没有选择 Bot"
	if p.rememberBotKey != "" {
		hint = "写入 " + whiteboardRememberBotName(p.rememberBots, p.rememberBotKey) +
			" · " + whiteboardRememberScopeLabel(p.rememberScope)
	}
	if p.rememberSource.itemID != "" {
		hint += " · 来源主群消息"
	} else {
		hint += " · 新建记住条目"
	}
	rows = append(rows, whiteboardRememberRow{
		kind: whiteboardRememberKindSave, key: "remember save", title: "保存记忆",
		hint: hint, disabled: p.rememberBotKey == "" || strings.TrimSpace(p.rememberText) == "",
	})
	p.rememberRows = rows
	if p.cursor >= len(rows) {
		p.cursor = max(0, len(rows)-1)
	}
}

func whiteboardRememberBotName(bots []Bot, key string) string {
	for _, bot := range bots {
		if bot.Key() == key {
			return firstNonEmpty(bot.Name, BotDefaultName)
		}
	}
	return key
}

func whiteboardRememberScopeLabel(scope string) string {
	if scope == whiteboardRememberScopeShared {
		return "项目共享"
	}
	return "Bot 私有"
}

func (a *App) chooseWhiteboardRemember() {
	p := &a.whiteboard.palette
	if p.mode != whiteboardPaletteRemember || p.cursor < 0 || p.cursor >= len(p.rememberRows) {
		return
	}
	row := p.rememberRows[p.cursor]
	switch row.kind {
	case whiteboardRememberKindBot:
		p.rememberBotKey = row.botKey
		p.rememberErr = ""
		a.refreshWhiteboardRememberRows(p)
	case whiteboardRememberKindScope:
		p.rememberScope = row.scope
		p.rememberErr = ""
		a.refreshWhiteboardRememberRows(p)
	case whiteboardRememberKindSave:
		if !row.disabled {
			a.saveWhiteboardRemember()
		}
	}
}

func (a *App) saveWhiteboardRemember() {
	p := &a.whiteboard.palette
	if p.rememberSaving {
		return
	}
	project, ok := a.projectByID(p.rememberProject)
	if !ok || a.whiteboardProjectID() != p.rememberProject {
		p.rememberErr = "项目已切换，这条记忆没有保存"
		return
	}
	bot, ok := whiteboardRememberBotByKey(p.rememberBots, p.rememberBotKey)
	if !ok {
		p.rememberErr = "请选择一个目标 Bot"
		return
	}
	scope, err := memory.ParseScope(p.rememberScope)
	if err != nil {
		p.rememberErr = err.Error()
		return
	}
	if !bottools.MayWriteMemoryScope(bot.MemoryScope, scope) {
		p.rememberErr = "该 Bot 不能写入这个范围的记忆"
		return
	}
	text := strings.TrimSpace(p.rememberText)
	if text == "" {
		p.rememberErr = "记忆内容不能为空"
		return
	}
	target := maingroup.Target{
		ProjectID: project.ID, BotID: bot.Key(), BotName: bot.Name,
		ProjectName: project.Name, HostID: project.HostID,
	}
	source := p.rememberSource
	if source.itemID != "" {
		if err := a.rememberWhiteboardSource(project.ID, source, string(scope)); err != nil {
			p.rememberErr = err.Error()
			return
		}
		p.open = false
		a.clearWhiteboardPaletteSource(p)
		a.whiteboard.palette = whiteboardPaletteState{}
		a.whiteboard.restoreFocus = true
		return
	}
	if a.guiClient {
		a.saveWhiteboardRememberRemote(project.ID, target, text, string(scope))
		p.open = false
		a.clearWhiteboardPaletteSource(p)
		a.whiteboard.palette = whiteboardPaletteState{}
		a.whiteboard.restoreFocus = true
		return
	}
	svc := a.mainGroupServiceFor(project.ID)
	if svc == nil {
		p.rememberErr = "主群组不可用：" + a.group.err
		return
	}
	item, err := svc.RememberNote("", newMainGroupID(), text, target, string(scope))
	if err != nil {
		p.rememberErr = "记忆保存失败：" + err.Error()
		return
	}
	state := a.whiteboardProject()
	state.anchorItem = item.ID
	p.open = false
	a.clearWhiteboardPaletteSource(p)
	a.whiteboard.palette = whiteboardPaletteState{}
	a.whiteboard.restoreFocus = true
	a.refresh()
}

func whiteboardRememberBotByKey(bots []Bot, key string) (Bot, bool) {
	for _, bot := range bots {
		if bot.Key() == key {
			return bot, true
		}
	}
	return Bot{}, false
}

func (a *App) rememberWhiteboardSource(projectID string, source whiteboardRememberSource, scope string) error {
	item, ok := a.mainGroupItemForProject(projectID, source.itemID)
	if !ok {
		return errors.New("来源消息已不可用，记忆没有保存")
	}
	if id := strings.TrimSpace(item.Target.ProjectID); id != "" && id != projectID {
		return errors.New("来源消息属于另一个项目")
	}
	if a.guiClient {
		a.rememberWhiteboardSourceRemote(projectID, item, scope)
		return nil
	}
	svc := a.mainGroupServiceFor(projectID)
	if svc == nil {
		return errors.New("主群组不可用：" + a.group.err)
	}
	if _, err := svc.Remember(item.ID, scope); err != nil {
		return errors.New("记忆保存失败：" + err.Error())
	}
	return nil
}

func (a *App) rememberWhiteboardSourceRemote(projectID string, item maingroup.Item, scope string) {
	item.MemoryScope = scope
	item.MemoryState = maingroup.MemoryPending
	item.MemoryError = ""
	a.upsertPendingMainGroup(projectID, item)
	if a.group.projectID == projectID {
		a.rebuildMainGroupItems()
		a.refresh()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupRememberResult
		err := a.mainGroupCall(ctx, "main-group.remember", remote.MainGroupRememberParams{
			ProjectID: projectID, ID: item.ID, Scope: scope,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err == nil && result.Accepted {
				if a.group.projectID == projectID {
					a.refreshMainGroupRemote(true)
				}
				return
			}
			reason := ""
			if err != nil {
				reason = err.Error()
			} else {
				reason = mainGroupSendRefusal(result.Error)
			}
			item.MemoryState = maingroup.MemoryFailed
			item.MemoryError = reason
			a.upsertPendingMainGroup(projectID, item)
			if a.group.projectID == projectID {
				a.rebuildMainGroupItems()
				a.refresh()
			}
			a.notify("记忆保存失败："+reason, true)
		})
	}()
}

func (a *App) mainGroupItemForProject(projectID, itemID string) (maingroup.Item, bool) {
	for _, item := range a.mainGroupItemsFor(projectID) {
		if item.ID == itemID {
			return item, true
		}
	}
	return maingroup.Item{}, false
}

func (a *App) saveWhiteboardRememberRemote(projectID string, target maingroup.Target, text, scope string) {
	item := maingroup.Item{
		ID: newMainGroupID(), Kind: maingroup.ItemKindUser, Text: text, Author: "local",
		Time: time.Now(), State: maingroup.StateRecorded, Target: target,
		MemoryScope: scope, MemoryState: maingroup.MemoryPending,
	}
	a.group.pending[projectID] = append(a.group.pending[projectID], item)
	if a.group.projectID == projectID {
		a.group.err = ""
		a.rebuildMainGroupItems()
		a.refresh()
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupRememberResult
		err := a.mainGroupCall(ctx, "main-group.remember-note", remote.MainGroupRememberNoteParams{
			ProjectID: projectID, ID: item.ID, Text: text, BotID: target.BotID, Scope: scope,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err == nil && result.Accepted {
				if a.group.projectID == projectID {
					a.refreshMainGroupRemote(true)
				}
				return
			}
			reason := ""
			if err != nil {
				reason = err.Error()
			} else {
				reason = mainGroupSendRefusal(result.Error)
			}
			item.MemoryState = maingroup.MemoryFailed
			item.MemoryError = reason
			a.upsertPendingMainGroup(projectID, item)
			if a.group.projectID == projectID {
				a.rebuildMainGroupItems()
				a.refresh()
			}
			a.notify("记忆保存失败："+reason, true)
		})
	}()
}

func (a *App) whiteboardRememberPaletteRows(c *ui.Context, p *whiteboardPaletteState) {
	t := c.Theme()
	ui.Text(c, botMemoryOneLine(p.rememberText, 120)).FontSize(textSize(textInterface, -0.5)).
		TextColor(t.Text).Padding(6, 10, 4, 10).FillWidth()
	if p.rememberSource.itemID != "" {
		ui.Text(c, "来源：主群组消息 "+p.rememberSource.itemID).Font("monospace").
			FontSize(textSize(textCode, -1.5)).TextColor(t.TextMuted).
			Padding(0, 10, 6, 10).FillWidth()
	} else {
		ui.Text(c, "来源：新建记住条目，不会作为提示词执行").FontSize(textSize(textInterface, -1.5)).
			TextColor(t.TextMuted).Padding(0, 10, 6, 10).FillWidth()
	}
	if p.rememberErr != "" {
		ui.Row(c).FillWidth().Padding(2, 10).Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, iconAlert).FontSize(11).TextColor(t.Danger).Shrink(0)
			ui.Text(c, p.rememberErr).FontSize(textSize(textInterface, -1.5)).
				TextColor(t.Danger).SingleLine().Tooltip(p.rememberErr)
		})
	}
	for i, row := range p.rememberRows {
		i, row := i, row
		b := ui.ButtonBase(c).Key(row.key).FillWidth().Height(34).Radius(7).
			Padding(4, 9).Gap(8).AlignItems(ui.Center).Label(row.key)
		b.Children(func() {
			switch row.kind {
			case whiteboardRememberKindBot:
				ui.Icon(c, iconBot).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			case whiteboardRememberKindScope:
				ui.Icon(c, iconMemory).FontSize(12).TextColor(t.TextMuted).Shrink(0)
			case whiteboardRememberKindSave:
				ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Success).Shrink(0)
			}
			ui.Column(c).Grow(1).MinWidth(0).Gap(1).Children(func() {
				ui.Text(c, row.title).FontSize(textSize(textInterface, -0.5)).TextColor(t.Text).SingleLine()
				ui.Text(c, row.hint).FontSize(textSize(textInterface, -2)).
					TextColor(t.TextMuted).SingleLine()
			})
			if row.selected {
				ui.Icon(c, iconCheck).FontSize(12).TextColor(t.Success).Shrink(0)
			}
		})
		if row.disabled {
			b.Opacity(0.4)
		}
		if i == p.cursor {
			b.Background(t.SurfaceHover)
			if p.reveal {
				b.ScrollIntoView()
			}
		} else if b.Hovered() && !row.disabled {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() && !row.disabled {
			p.cursor = i
			a.chooseWhiteboardRemember()
		}
	}
}

func (a *App) clearWhiteboardPaletteSource(p *whiteboardPaletteState) {
	source := strings.TrimSpace(p.sourceDraft)
	if p.sourceVisit {
		if c := a.chatByID(p.sourceChat); c != nil && strings.TrimSpace(c.draft) == source {
			c.draft = ""
		}
		if a.activeChatID == p.sourceChat && strings.TrimSpace(a.draft) == source {
			a.draft = ""
		}
		return
	}
	state := a.whiteboardProject()
	if strings.TrimSpace(state.draft) == source {
		state.draft = ""
		a.group.drafts[state.id] = ""
	}
}
