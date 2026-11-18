package remote

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// noBotBackend hides BotBackend behind the plain Backend interface, so the
// host answers bot.* with unsupported exactly like an older build.
type noBotBackend struct{ Backend }

func TestServerBotBoardRoundTrip(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.botBoard = BotBoardResult{
		ProjectID: "proj-1",
		Groups: []BotBoardGroup{
			// The backend's own order and titles must not reach the wire:
			// the four groups are fixed.
			{Key: "done", Title: "whatever", Rows: []BotBoardRow{
				{ChatID: "c-done", Title: "部署", Status: "完成", LastActivityMS: 1_000},
			}},
			{Key: "anomaly", Title: "broken", Rows: []BotBoardRow{
				{ChatID: "c-bad", Title: "挂了", Status: "异常：worker 出错", LastActivityMS: 2_000},
			}},
			{Key: "running", Rows: []BotBoardRow{
				{ChatID: "c-run", Title: "修登录", Status: "进行中", LastActivityMS: 4_000},
				{ChatID: "  ", Title: "no id", Status: "进行中"},
			}},
		},
	}
	backend.mu.Unlock()

	resp := client.request(t, "bot.board", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("bot.board failed: %+v", resp.Error)
	}
	var result BotBoardResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.ProjectID != "proj-1" {
		t.Fatalf("project id = %q", result.ProjectID)
	}
	if len(result.Groups) != 4 {
		t.Fatalf("groups = %d, want 4", len(result.Groups))
	}
	wantKeys := []string{"running", "waiting", "done", "anomaly"}
	wantTitles := []string{"进行中", "等你", "完成", "异常"}
	for i, group := range result.Groups {
		if group.Key != wantKeys[i] || group.Title != wantTitles[i] {
			t.Fatalf("group %d = %+v, want %s/%s", i, group, wantKeys[i], wantTitles[i])
		}
	}
	if len(result.Groups[0].Rows) != 1 || result.Groups[0].Rows[0].ChatID != "c-run" {
		t.Fatalf("running rows = %+v", result.Groups[0].Rows)
	}
	if len(result.Groups[1].Rows) != 0 || result.Groups[1].Rows == nil {
		t.Fatalf("an empty group must still carry an empty rows array: %+v", result.Groups[1].Rows)
	}
	if len(result.Groups[3].Rows) != 1 || result.Groups[3].Rows[0].LastActivityMS != 2_000 {
		t.Fatalf("anomaly rows = %+v", result.Groups[3].Rows)
	}

	backend.mu.Lock()
	calls := append([]botCall(nil), backend.botCalls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (botCall{method: "board", projectID: "proj-1"}) {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestServerBotBoardCapsRows(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	rows := make([]BotBoardRow, 0, 150)
	for i := 0; i < 150; i++ {
		rows = append(rows, BotBoardRow{
			ChatID: fmt.Sprintf("chat-%03d", i), Title: "任务", Status: "进行中",
		})
	}
	backend.mu.Lock()
	backend.botBoard = BotBoardResult{
		ProjectID: "proj-1",
		Groups:    []BotBoardGroup{{Key: "running", Rows: rows}},
	}
	backend.mu.Unlock()

	resp := client.request(t, "bot.board", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("bot.board failed: %+v", resp.Error)
	}
	var result BotBoardResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if got := len(result.Groups[0].Rows); got != BotBoardRowsPerGroup {
		t.Fatalf("rows = %d, want %d", got, BotBoardRowsPerGroup)
	}
}

func TestServerBotRequestsRejectBadProjectID(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, method := range []string{"bot.board", "bot.goals", "bot.memory"} {
		for _, params := range []any{nil, map[string]any{}, map[string]any{"project_id": "   "}} {
			resp := client.request(t, method, params)
			if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
				t.Fatalf("%s params=%v = %+v, want bad_request", method, params, resp.Error)
			}
		}
		// Malformed params (a number where the id belongs) are bad_request
		// too, never a backend call.
		resp := client.request(t, method, map[string]any{"project_id": 7})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s malformed = %+v, want bad_request", method, resp.Error)
		}
	}
}

func TestServerBotUnknownProjectMapsToWireCode(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.botErr = ErrUnknownProject
	backend.mu.Unlock()

	for _, method := range []string{"bot.board", "bot.goals", "bot.memory"} {
		resp := client.request(t, method, map[string]any{"project_id": "nope"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_project" {
			t.Fatalf("%s = %+v, want unknown_project", method, resp.Error)
		}
	}
}

func TestServerBotUnsupportedWithoutBackend(t *testing.T) {
	srv, device, certPEM := newTestServerWith(t, noBotBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, method := range []string{"bot.board", "bot.goals", "bot.memory"} {
		resp := client.request(t, method, map[string]any{"project_id": "proj-1"})
		if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
			t.Fatalf("%s = %+v, want unsupported", method, resp.Error)
		}
	}
}

func TestServerBotGoalsCaps(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	goals := make([]BotGoal, 0, BotGoalsMax+5)
	for i := 0; i < BotGoalsMax+5; i++ {
		plan := make([]BotGoalStep, 0, BotGoalPlanMax+3)
		for step := 0; step < BotGoalPlanMax+3; step++ {
			plan = append(plan, BotGoalStep{Text: fmt.Sprintf("step %d", step)})
		}
		goals = append(goals, BotGoal{
			ID:     fmt.Sprintf("g-%03d", i),
			Title:  "目标",
			Status: "active",
			Plan:   plan,
			Progress: []BotGoalProgress{
				{AtMS: 1, Conclusion: strings.Repeat("长", 3000)},
			},
			Chats: []string{"c1"}, Runs: []string{},
			UpdatedMS: 5,
		})
	}
	backend.mu.Lock()
	backend.botGoals = BotGoalsResult{ProjectID: "proj-1", Goals: goals}
	backend.mu.Unlock()

	resp := client.request(t, "bot.goals", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("bot.goals failed: %+v", resp.Error)
	}
	var result BotGoalsResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Goals) != BotGoalsMax {
		t.Fatalf("goals = %d, want %d", len(result.Goals), BotGoalsMax)
	}
	if !result.Truncated {
		t.Fatal("truncated = false, want true")
	}
	first := result.Goals[0]
	if len(first.Plan) != BotGoalPlanMax {
		t.Fatalf("plan = %d, want %d", len(first.Plan), BotGoalPlanMax)
	}
	if len(first.Progress) != 1 || len(first.Progress[0].Conclusion) > botProgressMax+len("…") {
		t.Fatalf("progress conclusion not clipped: %d bytes", len(first.Progress[0].Conclusion))
	}
	if first.Runs == nil || first.Chats == nil {
		t.Fatalf("goal lists must be arrays, got chats=%v runs=%v", first.Chats, first.Runs)
	}
}

func TestServerBotMemoryCapsAndBudget(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// Every entry carries a body just under the per-entry cap, so the total
	// encoded reply is far past the wire budget and the trimming loop has to
	// run.
	body := strings.Repeat("记", BotBodyMaxBytes/3)
	entries := make([]BotMemoryEntry, 0, BotMemoryEntriesMax+20)
	for i := 0; i < BotMemoryEntriesMax+20; i++ {
		entries = append(entries, BotMemoryEntry{
			ID: fmt.Sprintf("m-%03d", i), Scope: "project", Kind: "note",
			Body: body, Active: true, Core: true, UpdatedMS: int64(i),
		})
	}
	backend.mu.Lock()
	backend.botMemory = BotMemoryResult{
		ProjectID: "proj-1",
		Entries:   entries,
		Pending: []BotMemoryPending{{
			ID: "pending-1", Scope: "project", Kind: "note", Body: strings.Repeat("p", 40<<10),
		}},
		Tombstones: []BotMemoryTombstone{{ID: "m-old", Body: "旧结论"}},
	}
	backend.mu.Unlock()

	resp := client.request(t, "bot.memory", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("bot.memory failed: %+v", resp.Error)
	}
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > BotResultBudgetBytes {
		t.Fatalf("encoded memory reply is %d bytes, budget %d", len(raw), BotResultBudgetBytes)
	}
	var result BotMemoryResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if !result.Truncated {
		t.Fatal("truncated = false, want true")
	}
	if len(result.Entries) == 0 || len(result.Entries) > BotMemoryEntriesMax {
		t.Fatalf("entries = %d, want 1..%d", len(result.Entries), BotMemoryEntriesMax)
	}
	if len(result.Entries[0].Body) > BotBodyMaxBytes+len("…") {
		t.Fatalf("entry body = %d bytes, cap %d", len(result.Entries[0].Body), BotBodyMaxBytes)
	}
	if len(result.Pending) != 1 || len(result.Pending[0].Body) > BotBodyMaxBytes+len("…") {
		t.Fatalf("pending = %+v", result.Pending)
	}
	if result.Goals == nil || result.Tombstones == nil {
		t.Fatal("memory lists must be arrays, not null")
	}
}

func TestServerBotMemoryKeepsFlags(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.botMemory = BotMemoryResult{
		ProjectID: "proj-1",
		Entries: []BotMemoryEntry{
			{ID: "m-1", Scope: "project", Kind: "instruction", Body: "用中文", Tags: []string{"reporting"}, Active: true, Core: true},
			{ID: "m-2", Scope: "project", Kind: "decision", Body: "定了", Active: true, Fact: true},
			{ID: "m-3", Scope: "project", Kind: "instruction", Body: "旧", Active: false, Core: true},
		},
	}
	backend.mu.Unlock()

	resp := client.request(t, "bot.memory", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("bot.memory failed: %+v", resp.Error)
	}
	var result BotMemoryResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 3 {
		t.Fatalf("entries = %d, want 3", len(result.Entries))
	}
	if !result.Entries[0].Core || result.Entries[0].Fact {
		t.Fatalf("entry 0 flags = %+v", result.Entries[0])
	}
	if !result.Entries[1].Fact || result.Entries[1].Core {
		t.Fatalf("entry 1 flags = %+v", result.Entries[1])
	}
	if result.Entries[2].Active {
		t.Fatalf("entry 2 active = true, want the superseded entry to read inactive")
	}
}

func TestChatSummaryCarriesRoleAndBotID(t *testing.T) {
	summary := ChatSummary{ID: "c1", Role: "bot", BotID: "proj-1"}
	raw, err := json.Marshal(summary)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["role"] != "bot" || fields["bot_id"] != "proj-1" {
		t.Fatalf("fields = %v", fields)
	}
	// An older host omits both; they must not travel as empty strings, so a
	// client can tell "no role stored" from "user".
	raw, err = json.Marshal(ChatSummary{ID: "c2"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"role"`) || strings.Contains(string(raw), `"bot_id"`) {
		t.Fatalf("empty role/bot_id should be omitted: %s", raw)
	}
}

// renamingBotBackend serves the read-only bot surface from the fake backend and
// adds RenameBot, the optional write interface. It is defined here rather than
// on fakeBackend so a test can pick whether the host can rename at all.
type renamingBotBackend struct {
	Backend
	mu    sync.Mutex
	calls []botRenameCall
	err   error
}

// botRenameCall is one RenameBot request as the backend saw it.
type botRenameCall struct {
	chatID string
	name   string
}

func (b *renamingBotBackend) RenameBot(chatID, name string) (BotRenameResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls = append(b.calls, botRenameCall{chatID: chatID, name: name})
	if b.err != nil {
		return BotRenameResult{}, b.err
	}
	return BotRenameResult{ChatID: chatID, Name: name}, nil
}

func TestServerBotRenameRoundTrip(t *testing.T) {
	backend := &renamingBotBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "bot.rename", map[string]any{"chat_id": "bot-1", "name": "PM"})
	if !resp.OK {
		t.Fatalf("bot.rename failed: %+v", resp.Error)
	}
	var result BotRenameResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.ChatID != "bot-1" || result.Name != "PM" {
		t.Fatalf("result = %+v, want bot-1/PM", result)
	}
	backend.mu.Lock()
	calls := append([]botRenameCall(nil), backend.calls...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0] != (botRenameCall{chatID: "bot-1", name: "PM"}) {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestServerBotRenameUnsupportedWithoutRenamer(t *testing.T) {
	// noBotBackend hides BotBackend; a read-only backend without RenameBot
	// must answer unsupported, not fail to compile or reach a backend.
	srv, device, certPEM := newTestServerWith(t, noBotBackend{newFakeBackend()})
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "bot.rename", map[string]any{"chat_id": "bot-1", "name": "PM"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("bot.rename = %+v, want unsupported", resp.Error)
	}
}

func TestServerBotRenameRejectsMissingChatID(t *testing.T) {
	backend := &renamingBotBackend{Backend: newFakeBackend()}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	for _, params := range []any{nil, map[string]any{}, map[string]any{"chat_id": "   "}} {
		resp := client.request(t, "bot.rename", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("bot.rename params=%v = %+v, want bad_request", params, resp.Error)
		}
	}
	// The server refuses the missing id itself; the backend never runs.
	backend.mu.Lock()
	calls := len(backend.calls)
	backend.mu.Unlock()
	if calls != 0 {
		t.Fatalf("backend calls = %d, want 0", calls)
	}
}

func TestServerBotRenameMapsBackendErrors(t *testing.T) {
	cases := []struct {
		name string
		err  error
		code string
	}{
		{"invalid name", fmt.Errorf("%w: bot name is empty", ErrBotInvalid), "bad_request"},
		{"not a bot chat", fmt.Errorf("%w: chat is not a bot chat", ErrBotInvalid), "bad_request"},
		{"unknown chat", ErrUnknownChat, "unknown_chat"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			backend := &renamingBotBackend{Backend: newFakeBackend(), err: tc.err}
			srv, device, certPEM := newTestServerWith(t, backend)
			client := dialTestClient(t, srv.Addr().String(), certPEM, device)

			resp := client.request(t, "bot.rename", map[string]any{"chat_id": "bot-1", "name": "PM"})
			if resp.OK || resp.Error == nil || resp.Error.Code != tc.code {
				t.Fatalf("bot.rename = %+v, want %s", resp.Error, tc.code)
			}
		})
	}
}
