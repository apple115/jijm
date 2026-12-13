package hostcore

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
)

func TestBotToolsRoutesAuthorizedProjects(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	if err := f.docs.UpsertProject(core.Project{
		ID: botToolsOtherID, Name: "Beta", Path: t.TempDir(),
		OwnerHomeID: botToolsProjectID, OwnerBotID: botToolsProjectID,
	}); err != nil {
		t.Fatal(err)
	}
	const unrelated = "eeff0011"
	if err := f.docs.UpsertProject(core.Project{ID: unrelated, Name: "Private", Path: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		op   string
		args map[string]any
	}{
		{bottools.OpProjectBoard, nil},
		{bottools.OpChatList, nil},
		{bottools.OpChatNew, map[string]any{"title": "Setup", "brief": "Set up CI"}},
		{bottools.OpRemember, map[string]any{"kind": "note", "text": "Use cached builds"}},
		{bottools.OpMemorySearch, map[string]any{"query": "cached"}},
		{bottools.OpHistorySearch, map[string]any{"terms": "auth"}},
		{bottools.OpGoalUpdate, map[string]any{"title": "Set up CI"}},
		{bottools.OpTerminalRead, map[string]any{"terminal": "t1"}},
	} {
		if _, err := f.handle(tc.op, tc.args); !errors.Is(err, ErrBotToolScope) || !strings.Contains(err.Error(), "project_id") {
			t.Errorf("%s without a project = %v", tc.op, err)
		}
	}
	if _, err := f.handle(bottools.OpChatNew, map[string]any{
		"project_id": unrelated, "title": "Setup", "brief": "Set up CI",
	}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("unrelated project = %v", err)
	}
	if len(f.sends) != 0 {
		t.Fatalf("refused calls sent %+v", f.sends)
	}
	value, err := f.handle(bottools.OpChatNew, map[string]any{
		"project_id": botToolsOtherID, "title": "Beta task", "brief": "Set up CI",
	})
	if err != nil {
		t.Fatal(err)
	}
	created := value.(botToolChatNewResult)
	meta, ok := f.docs.ChatMeta(created.ChatID)
	if !ok || created.ProjectID != botToolsOtherID || created.ProjectName != "Beta" ||
		meta.ProjectID != botToolsOtherID || meta.Role != core.ChatRoleWork ||
		meta.BotID != botToolsProjectID || meta.ParentChat != botToolsBotChatID {
		t.Fatalf("created = %+v, chat row = %+v", created, meta)
	}
	if len(f.sends) != 1 || f.sends[0].chatID != created.ChatID || f.sends[0].sourceBotID != meta.BotID {
		t.Fatalf("send calls = %+v", f.sends)
	}
	if _, err := f.handle(bottools.OpChatSend, map[string]any{"chat_id": created.ChatID, "text": "Run CI"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpChatRead, map[string]any{
		"chat_id": created.ChatID, "project_id": botToolsProjectID,
	}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("mismatched chat read = %v", err)
	}
	if _, err := f.handle(bottools.OpChatArchive, map[string]any{
		"chat_ids": []string{botToolsWorkChatID, created.ChatID},
	}); !errors.Is(err, ErrBotToolScope) || !strings.Contains(err.Error(), "project_id") {
		t.Fatalf("ambiguous archive = %v", err)
	}
	for _, id := range []string{botToolsWorkChatID, created.ChatID} {
		if chat, _ := f.docs.ChatMeta(id); chat.ArchivedAt != 0 {
			t.Fatalf("ambiguous archive changed chat %+v", chat)
		}
	}
	if _, err := f.docs.AppendChatItem(created.ChatID, core.ChatItem{
		Kind: core.ChatUser, Text: "Beta pipeline", Time: timeNow(),
	}); err != nil {
		t.Fatal(err)
	}
	history, err := f.handle(bottools.OpHistorySearch, map[string]any{"chat_id": created.ChatID, "terms": "pipeline"})
	if err != nil || history.(botToolHistoryResult).Count != 1 {
		t.Fatalf("inferred history = %+v, %v", history, err)
	}
	board, err := f.handle(bottools.OpProjectBoard, map[string]any{"project_id": botToolsOtherID})
	if err != nil || board.(botToolBoardResult).ProjectID != botToolsOtherID || board.(botToolBoardResult).Rows != 1 {
		t.Fatalf("Beta board = %+v, %v", board, err)
	}
	if err := f.docs.RebindChatHost(created.ChatID, "deadbeefdeadbeef"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpChatRead, map[string]any{"chat_id": created.ChatID}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("remote chat = %v", err)
	}
	if _, err := f.docs.RebindProjectHost(botToolsOtherID, "deadbeefdeadbeef"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpProjectBoard, map[string]any{"project_id": botToolsOtherID}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("remote target = %v", err)
	}
}

func TestBotToolsStandaloneAndHomeRuntime(t *testing.T) {
	var notifications []string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Notify = func(_ context.Context, title, body, url string) error {
			notifications = append(notifications, title, body, url)
			return nil
		}
	})
	if err := f.docs.UpsertProject(core.Project{ID: botToolsProjectID, Name: "Alpha", BotHome: true}); err != nil {
		t.Fatal(err)
	}
	rt := NewBotRuntime(BotRuntimeConfig{Docs: f.docs})
	f.tools.cfg.UpsertTimer = rt.UpsertTimer
	f.tools.cfg.CancelTimer = rt.CancelTimer
	f.tools.cfg.CronTimers = rt.CronTimers
	for _, tc := range []struct {
		op   string
		args map[string]any
	}{
		{bottools.OpChatList, nil},
		{bottools.OpChatRead, map[string]any{"chat_id": botToolsBotChatID}},
		{bottools.OpNotify, map[string]any{"body": "Hello"}},
		{bottools.OpWait, map[string]any{"in_minutes": 5, "reason": "Check again"}},
		{bottools.OpCron, map[string]any{"action": "save", "title": "Check in", "expression": "0 9 * * *", "zone": "UTC", "instruction": "Check in."}},
		{bottools.OpRemember, map[string]any{"scope": "bot", "kind": "note", "text": "Prefer compact tables"}},
	} {
		got, err := f.handle(tc.op, tc.args)
		if err != nil {
			t.Fatalf("standalone %s: %v", tc.op, err)
		}
		if tc.op == bottools.OpChatList {
			chats := got.(botToolChatListResult).Chats
			if len(chats) != 1 || chats[0].ChatID != botToolsBotChatID {
				t.Fatalf("standalone chats = %+v", chats)
			}
		}
	}
	if _, err := f.handle(bottools.OpChatNew, map[string]any{"title": "Setup", "brief": "Set up CI"}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("standalone work = %v", err)
	}
	if _, err := f.handle(bottools.OpProjectBoard, map[string]any{"project_id": botToolsProjectID}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("standalone board = %v", err)
	}
	if _, err := f.handle(bottools.OpChatRead, map[string]any{"chat_id": botToolsWorkChatID}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("work chat in standalone namespace = %v", err)
	}
	if err := f.docs.UpsertProject(core.Project{
		ID: botToolsOtherID, Name: "Beta", Path: t.TempDir(),
		OwnerHomeID: botToolsProjectID, OwnerBotID: botToolsProjectID,
	}); err != nil {
		t.Fatal(err)
	}
	created, err := f.handle(bottools.OpChatNew, map[string]any{"title": "Beta task", "brief": "Set up CI"})
	if err != nil || created.(botToolChatNewResult).ProjectID != botToolsOtherID {
		t.Fatalf("single connected project = %+v, %v", created, err)
	}
	workID := created.(botToolChatNewResult).ChatID
	if _, err := f.handle(bottools.OpWait, map[string]any{"chat_id": workID, "in_minutes": 5, "reason": "Check CI"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpChatWatch, map[string]any{"chat_id": botToolsOtherChatID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpNotify, map[string]any{"project_id": botToolsOtherID, "body": "Work update"}); err != nil {
		t.Fatal(err)
	}
	if len(notifications) != 6 || notifications[3] != "Alpha Bot" || notifications[5] != "jijm://chat/"+botToolsBotChatID {
		t.Fatalf("notifications = %v", notifications)
	}
	if got, err := f.handle(bottools.OpMemorySearch, map[string]any{
		"project_id": botToolsOtherID, "scope": "bot", "query": "compact",
	}); err != nil || got.(botToolMemoryResult).Count != 1 || got.(botToolMemoryResult).Entries[0].ProjectID != botToolsProjectID {
		t.Fatalf("cross-project preferences = %+v, %v", got, err)
	}
	if _, err := f.handle(bottools.OpRemember, map[string]any{"kind": "note", "text": "Prefer cached builds"}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.handle(bottools.OpMemorySearch, map[string]any{"query": "cached"}); err != nil ||
		got.(botToolMemoryResult).Count != 1 || got.(botToolMemoryResult).Entries[0].ProjectID != botToolsOtherID {
		t.Fatalf("target project memory = %+v, %v", got, err)
	}
	goal, err := f.handle(bottools.OpGoalUpdate, map[string]any{"title": "Ship CI", "plan": []map[string]any{{"text": "Write tests"}}})
	if err != nil || goal.(botToolGoalResult).ProjectID != botToolsOtherID {
		t.Fatalf("target goal = %+v, %v", goal, err)
	}
	goalID := goal.(botToolGoalResult).GoalID
	timers, err := rt.CronTimers(botToolsProjectID, botToolsProjectID)
	if err != nil {
		t.Fatal(err)
	}
	var workWake, goalCheck, cron bool
	for _, timer := range timers.All() {
		switch timer.ID {
		case "wake-" + workID:
			workWake = timer.ChatID == workID
		case "goal-" + goalID:
			var payload struct {
				ProjectID string `json:"project_id"`
			}
			goalCheck = timer.ChatID == botToolsBotChatID && json.Unmarshal(timer.Payload, &payload) == nil &&
				payload.ProjectID == botToolsOtherID
		default:
			cron = cron || (timer.Cron != nil && timer.ChatID == botToolsBotChatID)
		}
	}
	if !workWake || !goalCheck || !cron {
		t.Fatalf("home timers = %+v", timers.All())
	}
	if _, err := f.handle(bottools.OpGoalUpdate, map[string]any{"goal_id": goalID, "status": "done", "progress": "Tests pass"}); err != nil {
		t.Fatal(err)
	}
	for _, timer := range timers.All() {
		if timer.ID == "goal-"+goalID {
			t.Fatalf("completed goal retained its home timer: %+v", timer)
		}
	}
	root, err := core.BotRuntimeRoot(botToolsProjectID)
	if err != nil {
		t.Fatal(err)
	}
	if watches, err := core.LoadBotWatches(root); err != nil || len(watches) != 1 ||
		watches[0].ProjectID != botToolsProjectID || watches[0].ChatID != botToolsOtherChatID {
		t.Fatalf("home watches = %+v, %v", watches, err)
	}
	if chat, _ := f.docs.ChatMeta(botToolsBotChatID); chat.ProjectID != botToolsProjectID {
		t.Fatalf("bot chat moved from home: %+v", chat)
	}
}
