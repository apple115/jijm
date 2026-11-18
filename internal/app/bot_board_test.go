package app

import (
	"strings"
	"testing"
)

// boardTestChats is one project's chats: a running one, one waiting on a
// permission card, one waiting on a blocked worker, a finished one, a chat
// whose last turn failed, a chat whose worker was lost, plus the rows that must
// stay off the board.
func boardTestChats() []BoardChat {
	return []BoardChat{
		{ID: "aaaa0001", Title: "修登录", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 2, Running: true, UpdatedMS: 5000},
		{ID: "aaaa0002", Title: "跑测试", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 1, Waiting: true, WaitKind: "permission", UpdatedMS: 4000},
		{ID: "aaaa0003", Title: "部署", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 1, UpdatedMS: 3000},
		{ID: "aaaa0004", Title: "改文档", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 1, Error: "诊断失败", UpdatedMS: 2000},
		{ID: "aaaa0005", Title: "等登录的 worker", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 1, UpdatedMS: 1000},
		{ID: "aaaa0006", Title: "断了", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1",
			Turns: 1, UpdatedMS: 900},
		{ID: "aaaa0007", Title: "pm", Role: ChatRoleBot, ProjectID: "p1", BotID: "p1",
			Turns: 4, Running: true, UpdatedMS: 8000},
		{ID: "aaaa0008", Title: "别的项目", Role: ChatRoleWork, ProjectID: "p2",
			Turns: 1, UpdatedMS: 7000},
		{ID: "aaaa0009", Title: "还没开始", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1"},
	}
}

func boardTestRuns() []BoardRun {
	return []BoardRun{
		{ChatID: "aaaa0005", State: "live", Status: "blocked", StatusKind: "auth",
			CreatedMS: 1200},
		{ChatID: "aaaa0006", State: "lost", Status: "lost", Message: "terminal went away",
			CreatedMS: 1100, FinishedMS: 1300},
		// A finished run is work that happened; it must not hide the chat.
		{ChatID: "aaaa0003", State: "finished", Status: "done", CreatedMS: 2500, FinishedMS: 3500},
	}
}

// TestBuildBoardGroups is the deterministic board: four groups in the design's
// order, each row a jump target with a title, a status line and a last
// activity, driven only by chat and run state.
func TestBuildBoardGroups(t *testing.T) {
	board := BuildBoard("p1", "p1", boardTestChats(), boardTestRuns())

	if board.ProjectID != "p1" {
		t.Fatalf("project %q", board.ProjectID)
	}
	if len(board.Groups) != 4 {
		t.Fatalf("groups %+v", board.Groups)
	}
	wantGroups := []string{BoardGroupRunning, BoardGroupWaiting, BoardGroupDone, BoardGroupAnomaly}
	wantTitles := []string{"进行中", "等你", "完成", "异常"}
	for i, key := range wantGroups {
		if board.Groups[i].Key != key || board.Groups[i].Title != wantTitles[i] {
			t.Fatalf("group %d = %+v, want %s/%s", i, board.Groups[i], key, wantTitles[i])
		}
	}

	rows := func(key string) []BoardRow { return board.Group(key).Rows }
	ids := func(key string) []string {
		var out []string
		for _, row := range rows(key) {
			out = append(out, row.ChatID)
		}
		return out
	}

	if got := strings.Join(ids(BoardGroupRunning), ","); got != "aaaa0001" {
		t.Fatalf("running rows %q", got)
	}
	if got := strings.Join(ids(BoardGroupWaiting), ","); got != "aaaa0002,aaaa0005" {
		t.Fatalf("waiting rows %q", got)
	}
	if got := strings.Join(ids(BoardGroupDone), ","); got != "aaaa0003" {
		t.Fatalf("done rows %q", got)
	}
	// A broken chat outranks everything, including the run that carried the
	// failure; newest activity first inside the group.
	if got := strings.Join(ids(BoardGroupAnomaly), ","); got != "aaaa0004,aaaa0006" {
		t.Fatalf("anomaly rows %q", got)
	}
	if total := len(board.Rows()); total != 6 {
		t.Fatalf("board rows %d, want the bot chat, the other project and the untouched chat left out", total)
	}

	row := board.Group(BoardGroupRunning).Rows[0]
	if row.Title != "修登录" || row.Status != "进行中" || row.LastActivity != 5000 {
		t.Fatalf("running row %+v", row)
	}
	if waiting := board.Group(BoardGroupWaiting).Rows[0]; waiting.Status != "等你批准" {
		t.Fatalf("permission row %+v", waiting)
	}
	if auth := board.Group(BoardGroupWaiting).Rows[1]; auth.Status != "等你登录" ||
		auth.LastActivity != 1200 {
		t.Fatalf("auth row %+v", auth)
	}
	if anomaly := board.Group(BoardGroupAnomaly).Rows[0]; anomaly.Status != "异常：诊断失败" {
		t.Fatalf("chat error row %+v", anomaly)
	}
	if lost := board.Group(BoardGroupAnomaly).Rows[1]; lost.Status != "异常：worker 已丢失（terminal went away）" {
		t.Fatalf("lost row %+v", lost)
	}
}

// TestBuildBoardIsOrderIndependent keeps the function pure: the same chats and
// runs produce the same board whatever order they arrive in.
func TestBuildBoardIsOrderIndependent(t *testing.T) {
	chats := boardTestChats()
	runs := boardTestRuns()
	want := BuildBoard("p1", "p1", chats, runs)

	reversedChats := make([]BoardChat, len(chats))
	for i, chat := range chats {
		reversedChats[len(chats)-1-i] = chat
	}
	reversedRuns := make([]BoardRun, len(runs))
	for i, run := range runs {
		reversedRuns[len(runs)-1-i] = run
	}
	got := BuildBoard("p1", "p1", reversedChats, reversedRuns)

	if len(got.Groups) != len(want.Groups) {
		t.Fatalf("groups %+v, want %+v", got.Groups, want.Groups)
	}
	for i := range want.Groups {
		if got.Groups[i].Key != want.Groups[i].Key ||
			len(got.Groups[i].Rows) != len(want.Groups[i].Rows) {
			t.Fatalf("group %d %+v, want %+v", i, got.Groups[i], want.Groups[i])
		}
		for j := range want.Groups[i].Rows {
			if got.Groups[i].Rows[j] != want.Groups[i].Rows[j] {
				t.Fatalf("row %d/%d %+v, want %+v", i, j,
					got.Groups[i].Rows[j], want.Groups[i].Rows[j])
			}
		}
	}
}

// TestBuildBoardRunStates covers the run-only states a chat's own flags do not
// carry: a running worker, a blocked worker of an unknown kind and a worker
// that errored.
func TestBuildBoardRunStates(t *testing.T) {
	chats := []BoardChat{
		{ID: "bbbb0001", Title: "worker 在跑", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1", Turns: 1},
		{ID: "bbbb0002", Title: "worker 阻塞", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1", Turns: 1},
		{ID: "bbbb0003", Title: "worker 出错", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1", Turns: 1},
		{ID: "bbbb0004", Title: "worker 跑完", Role: ChatRoleWork, ProjectID: "p1", BotID: "p1", Turns: 1},
	}
	runs := []BoardRun{
		{ChatID: "bbbb0001", State: "live", Status: "working", CreatedMS: 10},
		{ChatID: "bbbb0002", State: "live", Status: "blocked", CreatedMS: 20},
		{ChatID: "bbbb0003", State: "finished", Status: "error", Message: "exit 1",
			CreatedMS: 30, FinishedMS: 40},
		// A terminal that stays open after its program reported done is not
		// still running.
		{ChatID: "bbbb0004", State: "live", Status: "done", CreatedMS: 50},
	}
	board := BuildBoard("p1", "p1", chats, runs)

	if got := board.Group(BoardGroupRunning).Rows; len(got) != 1 || got[0].ChatID != "bbbb0001" {
		t.Fatalf("running %+v", got)
	}
	if got := board.Group(BoardGroupWaiting).Rows; len(got) != 1 ||
		got[0].ChatID != "bbbb0002" || got[0].Status != "等你处理" {
		t.Fatalf("waiting %+v", got)
	}
	if got := board.Group(BoardGroupAnomaly).Rows; len(got) != 1 ||
		got[0].Status != "异常：worker 出错（exit 1）" {
		t.Fatalf("anomaly %+v", got)
	}
	if got := board.Group(BoardGroupDone).Rows; len(got) != 1 || got[0].ChatID != "bbbb0004" {
		t.Fatalf("done %+v", got)
	}
}

// TestChatStatusSubtitleIsDeterministic is the sidebar rule: the subtitle is a
// template over real state, the same words the board uses, and the same input
// always renders the same line. No model writes it.
func TestChatStatusSubtitleIsDeterministic(t *testing.T) {
	cases := []struct {
		name string
		chat BoardChat
		runs []BoardRun
		want string
	}{
		{
			name: "running turn",
			chat: BoardChat{ID: "cccc0001", ProjectID: "p1", Turns: 1, Running: true},
			want: "进行中",
		},
		{
			name: "running worker",
			chat: BoardChat{ID: "cccc0002", ProjectID: "p1", Turns: 1},
			runs: []BoardRun{{ChatID: "cccc0002", State: "live", Status: "working"}},
			want: "进行中",
		},
		{
			name: "permission card",
			chat: BoardChat{ID: "cccc0003", ProjectID: "p1", Turns: 1, Waiting: true,
				WaitKind: "permission"},
			want: "等你批准",
		},
		{
			name: "question card",
			chat: BoardChat{ID: "cccc0004", ProjectID: "p1", Turns: 1, Waiting: true,
				WaitKind: "question"},
			want: "等你回答",
		},
		{
			name: "blocked without a reason",
			chat: BoardChat{ID: "cccc0005", ProjectID: "p1", Turns: 1},
			runs: []BoardRun{{ChatID: "cccc0005", State: "live", Status: "blocked"}},
			want: "等你处理",
		},
		{
			name: "done",
			chat: BoardChat{ID: "cccc0006", ProjectID: "p1", Turns: 3},
			want: "完成",
		},
		{
			name: "multi-line error is one line",
			chat: BoardChat{ID: "cccc0007", ProjectID: "p1", Turns: 1,
				Error: "boom\nsecond\tline"},
			want: "异常：boom second line",
		},
		{
			name: "long error is clipped",
			chat: BoardChat{ID: "cccc0008", ProjectID: "p1", Turns: 1,
				Error: strings.Repeat("长", BoardStatusClipRunes+10)},
			want: "异常：" + strings.Repeat("长", BoardStatusClipRunes) + "…",
		},
		{
			name: "lost worker",
			chat: BoardChat{ID: "cccc0009", ProjectID: "p1", Turns: 1},
			runs: []BoardRun{{ChatID: "cccc0009", State: "lost", Status: "lost"}},
			want: "异常：worker 已丢失",
		},
		{
			name: "untouched chat",
			chat: BoardChat{ID: "cccc000a", ProjectID: "p1"},
			want: "空闲",
		},
		{
			name: "bot chat",
			chat: BoardChat{ID: "cccc000b", ProjectID: "p1", Role: ChatRoleBot, Turns: 2},
			want: "空闲",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first := ChatStatusSubtitle(tc.chat, tc.runs)
			if first != tc.want {
				t.Fatalf("subtitle %q, want %q", first, tc.want)
			}
			if second := ChatStatusSubtitle(tc.chat, tc.runs); second != first {
				t.Fatalf("second call %q, first %q", second, first)
			}
		})
	}
}

// TestBoardRowStatusMatchesSubtitle keeps the two surfaces on one source: a
// chat's board row status and its sidebar subtitle are the same string.
func TestBoardRowStatusMatchesSubtitle(t *testing.T) {
	chats := boardTestChats()
	runs := boardTestRuns()
	board := BuildBoard("p1", "p1", chats, runs)
	byID := make(map[string]BoardChat, len(chats))
	for _, chat := range chats {
		byID[chat.ID] = chat
	}
	for _, row := range board.Rows() {
		if got := ChatStatusSubtitle(byID[row.ChatID], runs); got != row.Status {
			t.Fatalf("chat %s: subtitle %q, row %q", row.ChatID, got, row.Status)
		}
	}
}
