package core

import (
	"sort"
	"strings"
)

// The project board's four groups, in display order. Every group always
// exists, so a caller can draw the four headers without checking its data.
//
// The board is deterministic by decision (docs/project-bot.md 9.3): a group
// and a one-line status are derived from chat and run state alone. No model
// writes them, so they cannot lag behind the thing they describe, and a frame
// that changes nothing redraws nothing.
const (
	BoardGroupRunning = "running"
	BoardGroupWaiting = "waiting"
	BoardGroupDone    = "done"
	BoardGroupAnomaly = "anomaly"
)

// BoardGroupOrder is the display order the design names: 进行中, 等你, 完成,
// 异常. A slice, not a map, so the order is fixed.
var BoardGroupOrder = []string{
	BoardGroupRunning,
	BoardGroupWaiting,
	BoardGroupDone,
	BoardGroupAnomaly,
}

// BoardGroupTitle is the group's Chinese heading.
func BoardGroupTitle(key string) string {
	switch key {
	case BoardGroupRunning:
		return "进行中"
	case BoardGroupWaiting:
		return "等你"
	case BoardGroupDone:
		return "完成"
	case BoardGroupAnomaly:
		return "异常"
	}
	return key
}

// BoardChat is one chat's contribution to the board: the chat record plus the
// runtime facts the board is allowed to read. It holds plain data, so the
// board can be computed and tested without a sidecar, a UI or a model.
type BoardChat struct {
	ID        string
	Title     string
	Role      string
	ProjectID string
	// BotID names the bot that owns the chat. Empty means the chat belongs
	// to no bot: the person's own chat, which never enters a bot's board.
	BotID string
	// UpdatedMS is the chat's last recorded change in unix milliseconds.
	UpdatedMS int64
	// Running says the chat's own turn is in flight.
	Running bool
	// Waiting says a person owes the chat an answer: an approval card or an
	// AskUserQuestion card is pending.
	Waiting bool
	// WaitKind names what is pending: permission, question, auth. Empty means
	// the chat is waiting but does not say why.
	WaitKind string
	// Error is the chat's last settled failure. A chat whose last turn ended
	// normally keeps it empty.
	Error string
	// Turns is how many turns the chat has settled. Zero means nothing has
	// started yet, so the chat is not work and stays off the board.
	Turns int
}

// BoardRun is one run's contribution, from the app's run list. State is the
// terminal's live / finished / lost / removed; Status is the program's own
// OSC 7501 state, and StatusKind says what a blocked program waits for.
type BoardRun struct {
	ChatID     string
	State      string
	Status     string
	StatusKind string
	Message    string
	CreatedMS  uint64
	FinishedMS uint64
}

// BoardRow is one board line: the three things the design allows, plus the
// chat the row jumps to.
type BoardRow struct {
	// ChatID is the jump target: opening the row opens this chat.
	ChatID string
	Title  string
	// Status is the deterministic one-line state, the same template the
	// sidebar's subtitle uses (ChatStatusSubtitle).
	Status string
	// LastActivity is when this row's chat or run last moved, in unix
	// milliseconds. Zero means unknown.
	LastActivity int64
}

// BoardGroup is one heading and its rows.
type BoardGroup struct {
	Key   string
	Title string
	Rows  []BoardRow
}

// ProjectBoard is one project's board: the four groups in display order.
type ProjectBoard struct {
	ProjectID string
	// BotID identifies whose board this is. Each bot of a project has its
	// own board; there is deliberately no project-wide aggregate.
	BotID  string
	Groups []BoardGroup
}

// Group returns one group by key. A missing key yields an empty group with its
// title, so a caller never has to nil-check a heading.
func (b ProjectBoard) Group(key string) BoardGroup {
	for _, g := range b.Groups {
		if g.Key == key {
			return g
		}
	}
	return BoardGroup{Key: key, Title: BoardGroupTitle(key)}
}

// Rows returns every row in display order, for a caller that draws one list.
func (b ProjectBoard) Rows() []BoardRow {
	var out []BoardRow
	for _, g := range b.Groups {
		out = append(out, g.Rows...)
	}
	return out
}

// BuildBoard groups one bot's chats by their real state. It is a pure
// function of its arguments and the input order does not matter: runs are
// matched to chats by id, and rows are sorted by last activity then chat id.
//
// A chat is on the board when it belongs to the project, is owned by that bot,
// is not a bot's own chat and has started some work. An untouched chat, a chat
// of another project, another bot's chat and the person's own chat (which has
// no BotID) are left out; the sidebar's subtitle (ChatStatusSubtitle) still
// describes them.
func BuildBoard(projectID, botID string, chats []BoardChat, runs []BoardRun) ProjectBoard {
	projectID = strings.TrimSpace(projectID)
	return buildBoard(projectID, map[string]string{projectID: ""}, botID, chats, runs)
}

// BuildBotBoard is one bot's board across every project assigned to it. Rows
// from more than one project name their project in the title, because the
// board has no other way to say where a chat lives.
func BuildBotBoard(projects []Project, homeID, botID string, chats []BoardChat, runs []BoardRun) ProjectBoard {
	homeID = strings.TrimSpace(homeID)
	names := make(map[string]string)
	for _, project := range BotProjects(projects, homeID, botID) {
		names[project.ID] = strings.TrimSpace(project.Name)
	}
	return buildBoard(homeID, names, botID, chats, runs)
}

func buildBoard(projectID string, projectNames map[string]string, botID string, chats []BoardChat, runs []BoardRun) ProjectBoard {
	botID = strings.TrimSpace(botID)
	board := ProjectBoard{ProjectID: projectID, BotID: botID, Groups: make([]BoardGroup, 0, len(BoardGroupOrder))}

	rows := make(map[string][]BoardRow, len(BoardGroupOrder))
	for _, key := range BoardGroupOrder {
		rows[key] = nil
	}
	for _, chat := range chats {
		facts, ok := boardChatFacts(projectNames, botID, chat, runs)
		if !ok {
			continue
		}
		rows[facts.group] = append(rows[facts.group], facts.row)
	}
	for _, key := range BoardGroupOrder {
		groupRows := rows[key]
		sort.SliceStable(groupRows, func(i, j int) bool {
			if groupRows[i].LastActivity != groupRows[j].LastActivity {
				return groupRows[i].LastActivity > groupRows[j].LastActivity
			}
			return groupRows[i].ChatID < groupRows[j].ChatID
		})
		board.Groups = append(board.Groups, BoardGroup{
			Key:   key,
			Title: BoardGroupTitle(key),
			Rows:  groupRows,
		})
	}
	return board
}

// boardFacts is the derived state of one chat.
type boardFacts struct {
	group string
	row   BoardRow
}

// boardChatFacts derives one chat's group, status and last activity from the
// chat's own facts and the runs that belong to it. ok is false when the chat
// is not board material.
func boardChatFacts(projectNames map[string]string, botID string, chat BoardChat, runs []BoardRun) (boardFacts, bool) {
	chatID := strings.TrimSpace(chat.ID)
	if chatID == "" {
		return boardFacts{}, false
	}
	if NormalizeChatRole(chat.Role) == ChatRoleBot {
		// The board lives in the project's bot chat; it does not list itself.
		return boardFacts{}, false
	}
	projectID := strings.TrimSpace(chat.ProjectID)
	if _, ok := projectNames[projectID]; !ok {
		return boardFacts{}, false
	}
	if strings.TrimSpace(chat.BotID) != botID {
		return boardFacts{}, false
	}

	activity := chat.UpdatedMS
	hasRun := false
	var failed, blocked, working *BoardRun
	for i := range runs {
		run := runs[i]
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		hasRun = true
		if at := boardRunActivity(run); at > activity {
			activity = at
		}
		switch {
		case boardRunFailed(run):
			if failed == nil || boardRunActivity(*failed) <= boardRunActivity(run) {
				failed = &runs[i]
			}
		case boardRunBlocked(run):
			if blocked == nil || boardRunActivity(*blocked) <= boardRunActivity(run) {
				blocked = &runs[i]
			}
		case boardRunWorking(run):
			if working == nil || boardRunActivity(*working) <= boardRunActivity(run) {
				working = &runs[i]
			}
		}
	}
	// Work started when the chat has settled a turn or has a run of its
	// own. A finished run is evidence too, so it counts here.
	started := chat.Turns > 0 || hasRun

	title := SidebarChatTitle(chat.Title)
	if len(projectNames) > 1 {
		if name := projectNames[projectID]; name != "" {
			title = name + " · " + title
		}
	}
	row := BoardRow{
		ChatID:       chatID,
		Title:        title,
		LastActivity: activity,
	}
	switch {
	case chat.Error != "" || failed != nil:
		// 异常 outranks everything: a chat that broke while something waits
		// must not read as "等你", or the failure would be ignored.
		row.Status = boardAnomalyStatus(chat, failed)
		return boardFacts{group: BoardGroupAnomaly, row: row}, true
	case chat.Waiting || blocked != nil:
		row.Status = boardWaitingStatus(chat, blocked)
		return boardFacts{group: BoardGroupWaiting, row: row}, true
	case chat.Running || working != nil:
		row.Status = "进行中"
		return boardFacts{group: BoardGroupRunning, row: row}, true
	case started:
		row.Status = "完成"
		return boardFacts{group: BoardGroupDone, row: row}, true
	}
	return boardFacts{}, false
}

// boardRunActivity is when a run last moved, in unix milliseconds.
func boardRunActivity(run BoardRun) int64 {
	if run.FinishedMS > 0 {
		return int64(run.FinishedMS)
	}
	return int64(run.CreatedMS)
}

func boardRunEnded(run BoardRun) bool {
	switch strings.ToLower(strings.TrimSpace(run.State)) {
	case "finished", "lost", "removed":
		return true
	}
	return false
}

// boardRunFailed reports a run that ended badly. "removed" is not a failure:
// a person removed the terminal and nothing is owed.
func boardRunFailed(run BoardRun) bool {
	if strings.ToLower(strings.TrimSpace(run.State)) == "lost" {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(run.Status)) {
	case "error", "failed", "failure", "interrupted", "lost", "timeout":
		return true
	}
	return false
}

// boardRunBlocked reports a live run whose program waits for a person.
func boardRunBlocked(run BoardRun) bool {
	if boardRunEnded(run) {
		return false
	}
	return strings.ToLower(strings.TrimSpace(run.Status)) == "blocked"
}

// boardRunWorking reports a live run that is doing something. A live terminal
// with no state report counts: the worker exists, so the chat is not done. A
// live terminal whose program already reported a settled state does not.
func boardRunWorking(run BoardRun) bool {
	if boardRunEnded(run) {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(run.Status)) {
	case "working", "running":
		return true
	case "done", "finished", "complete", "completed", "success", "succeeded", "ok", "idle":
		return false
	}
	return strings.ToLower(strings.TrimSpace(run.State)) == "live"
}

// boardWaitingStatus is the 等你 line. What the person has to do decides the
// word, and an unknown reason still says 等你处理 instead of guessing.
func boardWaitingStatus(chat BoardChat, blocked *BoardRun) string {
	kind := strings.ToLower(strings.TrimSpace(chat.WaitKind))
	if blocked != nil {
		runKind := strings.ToLower(strings.TrimSpace(blocked.StatusKind))
		if runKind != "" {
			kind = runKind
		}
	}
	switch kind {
	case "permission":
		return "等你批准"
	case "question":
		return "等你回答"
	case "auth":
		return "等你登录"
	}
	return "等你处理"
}

// boardAnomalyStatus is the 异常 line: the shortest true reason available,
// from the chat's error first and the failed run second. The words are fixed
// templates, so the same state always renders the same line.
func boardAnomalyStatus(chat BoardChat, failed *BoardRun) string {
	if reason := boardOneLine(chat.Error); reason != "" {
		return "异常：" + reason
	}
	reason := "worker 出错"
	if failed != nil {
		status := strings.ToLower(strings.TrimSpace(failed.Status))
		state := strings.ToLower(strings.TrimSpace(failed.State))
		switch {
		case status == "lost" || state == "lost":
			reason = boardWithMessage("worker 已丢失", failed.Message)
		case status == "interrupted":
			reason = boardWithMessage("worker 被中断", failed.Message)
		case status == "timeout":
			reason = boardWithMessage("worker 超时", failed.Message)
		default:
			reason = boardWithMessage("worker 出错", failed.Message)
		}
	}
	return "异常：" + reason
}

// boardWithMessage puts a run's own words behind a fixed reason, clipped so a
// status line stays one short line.
func boardWithMessage(reason, message string) string {
	if text := boardOneLine(message); text != "" {
		return reason + "（" + text + "）"
	}
	return reason
}

// BoardStatusClipRunes bounds the diagnostic text inside a status line.
const BoardStatusClipRunes = 40

// boardOneLine flattens text to a single clipped line, so a multi-line error
// can never break a board row or a sidebar subtitle.
func boardOneLine(text string) string {
	text = strings.Join(strings.Fields(strings.ReplaceAll(text, "\r", " ")), " ")
	runes := []rune(text)
	if len(runes) > BoardStatusClipRunes {
		return string(runes[:BoardStatusClipRunes]) + "…"
	}
	return text
}

// ChatStatusSubtitle is the one-line status a sidebar chat row shows. It reads
// the same deterministic state the board does (the row status is exactly this
// string), so the sidebar and the board never disagree and no model call is
// involved.
func ChatStatusSubtitle(chat BoardChat, runs []BoardRun) string {
	chatID := strings.TrimSpace(chat.ID)
	if chatID == "" {
		return ""
	}
	relevant := make([]BoardRun, 0, len(runs))
	for _, run := range runs {
		if strings.TrimSpace(run.ChatID) == chatID {
			relevant = append(relevant, run)
		}
	}
	facts, ok := boardChatFacts(map[string]string{strings.TrimSpace(chat.ProjectID): ""}, strings.TrimSpace(chat.BotID), chat, relevant)
	if !ok {
		// A bot chat, another project's chat or an untouched chat still gets a
		// line: its own state, without a board group.
		switch {
		case chat.Error != "":
			return boardAnomalyStatus(chat, nil)
		case chat.Waiting:
			return boardWaitingStatus(chat, nil)
		case chat.Running:
			return "进行中"
		}
		return "空闲"
	}
	return facts.row.Status
}
