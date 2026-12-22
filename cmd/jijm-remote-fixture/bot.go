package main

import (
	"fmt"
	"strings"
	"time"

	"jijm/internal/remote"
)

// The fixture's bot surface: two project bots, a board whose four groups each
// have rows, goals with a plan and progress, and memory entries across every
// kind the phone filters on. It is all canned data, exactly like the rest of
// the fixture, so the smoke test exercises the real encrypted frames without
// depending on a settings directory.
//
// BotBoard, BotGoals and BotMemory are the fixture's remote.BotBackend
// implementation; RenameBot is its remote.BotRenamer.

// fixtureBotProjectIDs are the two projects that have a bot chat.
var fixtureBotProjectIDs = []string{"jijm", "design-system"}

// fixtureBotChats are the bot chats the chat list also shows. Role and BotID
// are the additive fields an older client ignores.
func fixtureBotChats(todayAt func(hour, minute int) int64) []remote.ChatSummary {
	return []remote.ChatSummary{
		{
			ID: "bot-jijm", Title: "Bot",
			ProjectID: "jijm", ProjectName: "jijm",
			UpdatedMS: todayAt(15, 20), Preview: "看板已更新，两个 chat 等你处理",
			Status: "idle", Role: "bot", BotID: "jijm",
		},
		{
			ID: "bot-design-system", Title: "Bot",
			ProjectID: "design-system", ProjectName: "design-system",
			UpdatedMS: todayAt(14, 45), Preview: "图标审计还有一个 chat 在跑",
			Status: "idle", Role: "bot", BotID: "design-system",
		},
	}
}

// fixtureBoard builds one project's board. Every row names a chat the fixture
// also serves, so a tap from the Bot tab opens a real conversation.
func fixtureBoard(projectID string, now time.Time) remote.BotBoardResult {
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	row := func(chatID, title, status string, at time.Time) remote.BotBoardRow {
		return remote.BotBoardRow{ChatID: chatID, Title: title, Status: status, LastActivityMS: ms(at)}
	}
	groups := []remote.BotBoardGroup{
		{Key: "running", Title: "进行中", Rows: nil},
		{Key: "waiting", Title: "等你", Rows: nil},
		{Key: "done", Title: "完成", Rows: nil},
		{Key: "anomaly", Title: "异常", Rows: nil},
	}
	if projectID == "design-system" {
		groups[0].Rows = []remote.BotBoardRow{
			row("icon-audit", "Icon audit", "进行中", now.Add(-6*time.Minute)),
		}
		groups[2].Rows = []remote.BotBoardRow{
			row("sidebar-counts", "Sidebar counts", "完成", now.Add(-26*time.Hour)),
		}
		return remote.BotBoardResult{ProjectID: projectID, Groups: groups}
	}
	groups[0].Rows = []remote.BotBoardRow{
		row("refine-workspace", "Refine the workspace", "进行中", now.Add(-4*time.Minute)),
		row("answer-question", "Answer the question", "进行中", now.Add(-11*time.Minute)),
	}
	groups[1].Rows = []remote.BotBoardRow{
		row("ship-preview-2", "Ship preview.2", "等你批准", now.Add(-3*time.Minute)),
		row("docs-pass", "Docs pass", "等你处理", now.Add(-40*time.Minute)),
	}
	groups[2].Rows = []remote.BotBoardRow{
		row("review-the-git-split", "Review the git split", "完成", now.Add(-55*time.Minute)),
	}
	groups[3].Rows = []remote.BotBoardRow{
		row("flaky-deploy", "Flaky deploy", "异常：worker 退出码 1", now.Add(-18*time.Minute)),
	}
	return remote.BotBoardResult{ProjectID: projectID, Groups: groups}
}

func denseFixtureBoard(now time.Time) remote.BotBoardResult {
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	row := func(chatID, title, status string, at time.Time) remote.BotBoardRow {
		return remote.BotBoardRow{ChatID: chatID, Title: title, Status: status, LastActivityMS: ms(at)}
	}
	doneTitles := []string{
		"会话尾部持久化",
		"图片附件归一化",
		"流式回复尾段",
		"侧栏项目归属",
		"连接诊断导出",
		"同步分歧合并",
		"评审面板虚拟化",
		"跨端文档导入",
		"本地优先门禁",
		"终端投影",
		"文档渲染",
		"图标审计",
		"预览隧道重连",
		"移动端配对",
		"语音输入",
		"电池诊断",
		"工作区变更",
		"文件浏览",
		"diff 折叠",
		"侧栏计数",
		"Bot 记忆",
		"目标面板",
		"看板分组",
		"运行卡片",
		"审批卡片",
		"多主机切换",
	}
	doneAges := []time.Duration{
		30 * time.Minute,
		14 * time.Hour,
		26 * time.Hour,
		3 * 24 * time.Hour,
		5 * 24 * time.Hour,
	}
	for day := 8; day <= 28; day++ {
		doneAges = append(doneAges, time.Duration(day)*24*time.Hour)
	}
	done := make([]remote.BotBoardRow, 0, len(doneTitles))
	for index, title := range doneTitles {
		done = append(done, row(fmt.Sprintf("done-%02d", index), title, "完成", now.Add(-doneAges[index])))
	}
	return remote.BotBoardResult{ProjectID: "jijm", Groups: []remote.BotBoardGroup{
		{Key: "running", Title: "进行中", Rows: []remote.BotBoardRow{
			row("refine-workspace", "iOS 聊天底部「新消息」提示与「编排器运行中/终止」胶囊重叠", "进行中", now.Add(-2*time.Minute)),
		}},
		{Key: "waiting", Title: "等你", Rows: nil},
		{Key: "done", Title: "完成", Rows: done},
		{Key: "anomaly", Title: "异常", Rows: []remote.BotBoardRow{
			row("8dea3ed6", "看板刷新后丢行", "异常：快照解析失败", now.Add(-14*time.Hour)),
			row("2122e914", "预览隧道断开重连", "异常：worker 退出码 1", now.Add(-26*time.Hour)),
		}},
	}}
}

// fixtureGoals is one project's canned goals, with a plan and progress so the
// phone's Goals sheet has every part to draw.
func fixtureGoals(projectID string, now time.Time) remote.BotGoalsResult {
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	if projectID == "design-system" {
		return remote.BotGoalsResult{ProjectID: projectID, Goals: []remote.BotGoal{
			{
				ID: "g-ds-01", Title: "对齐图标描边", Status: "active",
				Plan: []remote.BotGoalStep{
					{Text: "盘点全部图标", Done: true},
					{Text: "统一到 1.6px 描边", Done: false},
				},
				Progress: []remote.BotGoalProgress{
					{AtMS: ms(now.Add(-3 * time.Hour)), Conclusion: "26 个图标里有 18 个仍用 1.5px"},
				},
				Chats:     []string{"icon-audit"},
				Runs:      []string{},
				UpdatedMS: ms(now.Add(-3 * time.Hour)),
			},
		}}
	}
	return remote.BotGoalsResult{ProjectID: projectID, Goals: []remote.BotGoal{
		{
			ID: "g-jijm-01", Title: "上线项目 bot v1", Status: "active",
			Plan: []remote.BotGoalStep{
				{Text: "看板能在 bot chat 顶部显示", Done: true},
				{Text: "十一个会话工具全部带项目校验", Done: true},
				{Text: "记忆 core 控制在 8 KiB 以内", Done: false},
			},
			Progress: []remote.BotGoalProgress{
				{AtMS: ms(now.Add(-26 * time.Hour)), Conclusion: "看板与侧栏状态已经同源"},
				{AtMS: ms(now.Add(-90 * time.Minute)), Conclusion: "工具作用域校验补完，只剩 core 上限要复核"},
			},
			Chats:     []string{"bot-jijm", "refine-workspace"},
			Runs:      []string{"t7"},
			UpdatedMS: ms(now.Add(-90 * time.Minute)),
		},
		{
			ID: "g-jijm-02", Title: "整理移动端看板", Status: "done",
			Plan: []remote.BotGoalStep{
				{Text: "四个分组固定顺序", Done: true},
			},
			Progress: []remote.BotGoalProgress{
				{AtMS: ms(now.Add(-48 * time.Hour)), Conclusion: "手机端看板已上线"},
			},
			Chats:     []string{"review-the-git-split"},
			Runs:      []string{},
			UpdatedMS: ms(now.Add(-48 * time.Hour)),
		},
	}}
}

// fixtureMemory is one project's canned memory: a behavior entry, a fact, a
// decision, a superseded entry, a global core entry, one pending candidate and
// one tombstone, so every filter chip in the phone's Memory sheet has content.
func fixtureMemory(projectID string, now time.Time) remote.BotMemoryResult {
	ms := func(t time.Time) int64 { return t.UnixMilli() }
	entries := []remote.BotMemoryEntry{
		{
			ID: "m-jijm-01", Scope: "project", Kind: "instruction",
			Body: "汇报用中文，先给结论，再给理由。",
			Tags: []string{"reporting"}, Active: true, Core: true, Fact: false,
			UpdatedMS: ms(now.Add(-30 * time.Hour)),
		},
		{
			ID: "m-jijm-02", Scope: "project", Kind: "note",
			Body: "这个仓库用 Go 1.27，纯 Go 依赖，不开 cgo。",
			Tags: []string{"fact", "toolchain"}, Active: true, Core: false, Fact: true,
			UpdatedMS: ms(now.Add(-20 * time.Hour)),
		},
		{
			ID: "m-jijm-03", Scope: "project", Kind: "decision",
			Body: "看板状态由 chat 与 run 推出，模型不负责书写。",
			Tags: []string{"board"}, Active: true, Core: false, Fact: true,
			UpdatedMS: ms(now.Add(-12 * time.Hour)),
		},
		{
			ID: "m-jijm-04", Scope: "project", Kind: "instruction",
			Body: "旧规则：每次完成都发一条消息。",
			Tags: []string{"reporting"}, Active: false, Core: true, Fact: false,
			UpdatedMS: ms(now.Add(-96 * time.Hour)),
		},
		{
			ID: "m-global-01", Scope: "global", Kind: "note",
			Body: "回答尽量简短，不要重复已经说过的内容。",
			Tags: []string{"style"}, Active: true, Core: true, Fact: false,
			UpdatedMS: ms(now.Add(-72 * time.Hour)),
		},
	}
	if projectID == "design-system" {
		entries = []remote.BotMemoryEntry{
			{
				ID: "m-ds-01", Scope: "project", Kind: "note",
				Body: "图标画布统一 24px，描边 1.6px。",
				Tags: []string{"fact", "design"}, Active: true, Core: false, Fact: true,
				UpdatedMS: ms(now.Add(-40 * time.Hour)),
			},
			{
				ID: "m-ds-02", Scope: "project", Kind: "decision",
				Body: "图标只提交 SVG 源文件，不提交导出的 PNG。",
				Tags: []string{"assets"}, Active: true, Core: false, Fact: true,
				UpdatedMS: ms(now.Add(-30 * time.Hour)),
			},
			{
				ID: "m-global-01", Scope: "global", Kind: "note",
				Body: "回答尽量简短，不要重复已经说过的内容。",
				Tags: []string{"style"}, Active: true, Core: true, Fact: false,
				UpdatedMS: ms(now.Add(-72 * time.Hour)),
			},
		}
	}
	return remote.BotMemoryResult{
		ProjectID: projectID,
		Entries:   entries,
		Goals:     fixtureGoals(projectID, now).Goals,
		Pending: []remote.BotMemoryPending{
			{
				ID: "pending-1", Scope: "project", Kind: "note",
				Body:      "提交信息用中文写，第一行不超过 50 字。",
				CreatedMS: ms(now.Add(-2 * time.Hour)),
			},
		},
		Tombstones: []remote.BotMemoryTombstone{
			{
				ID: "m-old-09", Body: "被取代的旧结论", DeletedMS: ms(now.Add(-120 * time.Hour)),
			},
		},
	}
}

// fixtureHasBotProject reports whether a project id belongs to the fixture's
// bot surface. An unknown id answers unknown_project, exactly as the desktop
// does for a project it does not know.
func (b *fixtureBackend) fixtureHasBotProject(projectID string) bool {
	for _, id := range fixtureBotProjectIDs {
		if id == projectID {
			return true
		}
	}
	return false
}

// BotBoard implements remote.BotBackend.
func (b *fixtureBackend) BotBoard(projectID string, _ ...string) (remote.BotBoardResult, error) {
	projectID = strings.TrimSpace(projectID)
	if !b.fixtureHasBotProject(projectID) {
		return remote.BotBoardResult{}, remote.ErrUnknownProject
	}
	var res remote.BotBoardResult
	if b.denseBoard && projectID == "jijm" {
		res = denseFixtureBoard(time.Now())
	} else {
		res = fixtureBoard(projectID, time.Now())
	}
	for i := range res.Groups {
		for j := range res.Groups[i].Rows {
			res.Groups[i].Rows[j].ChatID = b.mapChatID(res.Groups[i].Rows[j].ChatID)
		}
	}
	return res, nil
}

// BotGoals implements remote.BotBackend.
func (b *fixtureBackend) BotGoals(projectID string, _ ...string) (remote.BotGoalsResult, error) {
	projectID = strings.TrimSpace(projectID)
	if !b.fixtureHasBotProject(projectID) {
		return remote.BotGoalsResult{}, remote.ErrUnknownProject
	}
	res := fixtureGoals(projectID, time.Now())
	for i := range res.Goals {
		for j := range res.Goals[i].Chats {
			res.Goals[i].Chats[j] = b.mapChatID(res.Goals[i].Chats[j])
		}
	}
	return res, nil
}

// BotMemory implements remote.BotBackend.
func (b *fixtureBackend) BotMemory(projectID string, _ ...string) (remote.BotMemoryResult, error) {
	projectID = strings.TrimSpace(projectID)
	if !b.fixtureHasBotProject(projectID) {
		return remote.BotMemoryResult{}, remote.ErrUnknownProject
	}
	res := fixtureMemory(projectID, time.Now())
	for i := range res.Goals {
		for j := range res.Goals[i].Chats {
			res.Goals[i].Chats[j] = b.mapChatID(res.Goals[i].Chats[j])
		}
	}
	return res, nil
}

// fixtureBotNameMaxRunes is the bot name limit the desktop applies. The
// fixture restates it because the app package is not linked into the fixture.
const fixtureBotNameMaxRunes = 60

// RenameBot implements remote.BotRenamer. It changes the bot chat's title in
// the fixture's chat list and bumps the version, so the server pushes the new
// title on its next chats snapshot — the same path chat.send takes. The name is
// trimmed and refused rather than cut, matching the desktop.
func (b *fixtureBackend) RenameBot(chatID, name string) (remote.BotRenameResult, error) {
	chatID = strings.TrimSpace(chatID)
	name = strings.TrimSpace(name)
	b.mu.Lock()
	defer b.mu.Unlock()
	index := -1
	for i := range b.chats {
		if b.chats[i].ID == chatID {
			index = i
			break
		}
	}
	if index < 0 {
		return remote.BotRenameResult{}, remote.ErrUnknownChat
	}
	if b.chats[index].Role != "bot" {
		return remote.BotRenameResult{}, remote.ErrBotInvalid
	}
	if name == "" || len([]rune(name)) > fixtureBotNameMaxRunes {
		return remote.BotRenameResult{}, remote.ErrBotInvalid
	}
	b.chats[index].Title = name
	b.chats[index].UpdatedMS = time.Now().UnixMilli()
	b.version++
	return remote.BotRenameResult{ChatID: chatID, Name: name}, nil
}
