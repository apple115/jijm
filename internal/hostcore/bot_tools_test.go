package hostcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/localstore"
	"jijm/internal/memory"
)

const (
	botToolsProjectID   = "a1b2c3d4"
	botToolsOtherID     = "b2c3d4e5"
	botToolsBotChatID   = "10101010"
	botToolsWorkChatID  = "20202020"
	botToolsOtherChatID = "30303030"
	botToolsBot2ChatID  = "40404040"
	botToolsPersonChat  = "50505050"
)

type botToolSendCall struct {
	chatID      string
	sourceBotID string
	text        string
	images      []core.ChatImage
}

type botToolsFixture struct {
	t        *testing.T
	docs     *localstore.Service
	tools    *BotTools
	mem      *memory.Store
	sends    []botToolSendCall
	reads    []string
	stops    int
	sendErr  error
	cfg      BotToolConfig
	settings string
}

func openBotToolsDocs(t *testing.T) *localstore.Service {
	t.Helper()
	svc, err := localstore.OpenService(t.TempDir())
	if err != nil {
		t.Fatalf("OpenService: %v", err)
	}
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func newBotToolsFixture(t *testing.T, mutate func(*BotToolConfig)) *botToolsFixture {
	t.Helper()
	settings := filepath.Join(t.TempDir(), "settings.json")
	t.Setenv("JIJM_SETTINGS", settings)
	docs := openBotToolsDocs(t)
	if err := docs.UpsertProject(core.Project{ID: botToolsProjectID, Name: "Alpha", Path: t.TempDir(), Created: 1762764000}); err != nil {
		t.Fatal(err)
	}
	if err := docs.UpsertProject(core.Project{ID: botToolsOtherID, Name: "Beta", Path: t.TempDir(), Created: 1762764000}); err != nil {
		t.Fatal(err)
	}
	now := timeNowMillis()
	for _, chat := range []core.Chat{
		{ID: botToolsBotChatID, Title: "Alpha Bot", ProjectID: botToolsProjectID, Role: core.ChatRoleBot, BotID: botToolsProjectID, Mode: "auto", Created: now / 1000, Updated: now},
		{ID: botToolsWorkChatID, Title: "Fix auth", ProjectID: botToolsProjectID, Role: core.ChatRoleWork, BotID: botToolsProjectID, ParentChat: botToolsBotChatID, Mode: "auto", Created: now / 1000, Updated: now},
		{ID: botToolsPersonChat, Title: "Mine", ProjectID: botToolsProjectID, Created: now / 1000, Updated: now},
		{ID: botToolsOtherChatID, Title: "Other project", ProjectID: botToolsOtherID, Created: now / 1000, Updated: now},
		{ID: botToolsBot2ChatID, Title: "Beta Bot", ProjectID: botToolsOtherID, Role: core.ChatRoleBot, BotID: botToolsOtherID, Mode: "auto", Created: now / 1000, Updated: now},
	} {
		if err := docs.CreateChatRow(chat); err != nil {
			t.Fatalf("CreateChatRow %s: %v", chat.ID, err)
		}
	}
	if _, err := docs.AppendChatItem(botToolsWorkChatID, core.ChatItem{Kind: core.ChatUser, Text: "fix the auth flow", Time: timeNow()}); err != nil {
		t.Fatal(err)
	}
	if _, err := docs.AppendChatItem(botToolsWorkChatID, core.ChatItem{Kind: core.ChatAssistant, Text: "auth is done", Time: timeNow()}); err != nil {
		t.Fatal(err)
	}
	mem, err := memory.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &botToolsFixture{t: t, docs: docs, mem: mem, settings: settings}
	f.cfg = BotToolConfig{
		Memory: func() (*memory.Store, error) { return f.mem, nil },
		Now:    func() time.Time { return timeNow() },
		Send: func(_ context.Context, chatID, sourceBotID, text string, images []core.ChatImage) (bool, error) {
			f.sends = append(f.sends, botToolSendCall{chatID: chatID, sourceBotID: sourceBotID, text: text, images: images})
			return false, f.sendErr
		},
		Interrupt: func(context.Context, string) ([]string, error) {
			return nil, nil
		},
	}
	if mutate != nil {
		mutate(&f.cfg)
	}
	f.tools = NewBotTools(docs, f.cfg)
	return f
}

func (f *botToolsFixture) handle(op string, args any) (any, error) {
	f.t.Helper()
	var raw json.RawMessage
	switch v := args.(type) {
	case nil:
		raw = nil
	case json.RawMessage:
		raw = v
	case string:
		raw = json.RawMessage(v)
	default:
		encoded, err := json.Marshal(v)
		if err != nil {
			f.t.Fatalf("marshal %s: %v", op, err)
		}
		raw = encoded
	}
	return f.tools.Handle(context.Background(), botToolsBotChatID, op, raw)
}

func timeNow() time.Time   { return time.Now() }
func timeNowMillis() int64 { return time.Now().UnixMilli() }

func TestBotToolsProjectSelector(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	for _, tc := range []struct {
		name string
		args any
		want error
	}{
		{"authorized", map[string]any{"project_id": botToolsProjectID}, nil},
		{"unauthorized", map[string]any{"project_id": botToolsOtherID}, ErrBotToolScope},
		{"wrong type", `{"project_id":42}`, ErrBotToolPolicy},
		{"unknown argument", map[string]any{"project_id": botToolsProjectID, "extra": true}, ErrBotToolPolicy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := f.handle(bottools.OpProjectBoard, tc.args)
			if !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if err == nil && value.(botToolBoardResult).ProjectID != botToolsProjectID {
				t.Fatalf("board = %+v", value)
			}
		})
	}
}

func TestBotToolsBotPreferenceIsSeparateFromHomeProjectMemory(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	for _, scope := range []string{"bot", "project"} {
		value, err := f.handle(bottools.OpRemember, map[string]any{
			"scope": scope, "kind": "note", "text": "Use concise headings for " + scope,
		})
		if err != nil {
			t.Fatal(err)
		}
		if result := value.(botToolRememberResult); result.Scope != scope || result.ProjectID != botToolsProjectID {
			t.Errorf("remember %s = %+v", scope, result)
		}
	}
	for _, scope := range []string{"bot", "project"} {
		value, err := f.handle(bottools.OpMemorySearch, map[string]any{"query": "headings", "scope": scope})
		if err != nil {
			t.Fatal(err)
		}
		result := value.(botToolMemoryResult)
		if result.Scope != scope || result.Count != 1 || result.Entries[0].Scope != scope ||
			result.Entries[0].Body != "Use concise headings for "+scope {
			t.Errorf("search %s = %+v", scope, result)
		}
	}
}

func TestBotToolsRejectsCrossProjectAndNonBotChat(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	cross := map[string]any{
		bottools.OpChatRead:      `{"chat_id":"` + botToolsOtherChatID + `"}`,
		bottools.OpChatRename:    `{"chat_id":"` + botToolsOtherChatID + `","title":"x"}`,
		bottools.OpChatInterrupt: `{"chat_id":"` + botToolsOtherChatID + `"}`,
		bottools.OpChatWatch:     `{"chat_id":"` + botToolsOtherChatID + `"}`,
	}
	for op, args := range cross {
		if _, err := f.handle(op, args); !errors.Is(err, ErrBotToolScope) {
			t.Fatalf("%s err = %v, want ErrBotToolScope", op, err)
		}
	}
	raw, err := f.handle(bottools.OpChatArchive, `{"chat_ids":["`+botToolsOtherChatID+`"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if archive := raw.(botToolChatArchiveResult); archive.Failed != 1 || archive.Succeeded != 0 {
		t.Fatalf("cross-project archive = %+v", archive)
	}
	if _, err := f.handle(bottools.OpChatSend, `{"chat_id":"`+botToolsOtherChatID+`","text":"x"}`); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("chat_send err = %v, want ErrBotToolScope", err)
	}
	if _, err := f.tools.Handle(context.Background(), botToolsWorkChatID, bottools.OpProjectBoard, nil); !errors.Is(err, ErrBotToolNotBotChat) {
		t.Fatalf("non-bot caller err = %v, want ErrBotToolNotBotChat", err)
	}
	if len(f.sends) != 0 {
		t.Fatalf("cross-project calls sent %+v", f.sends)
	}
}

func TestBotToolsRequiresLocalBotProjectAndChat(t *testing.T) {
	other := "deadbeefdeadbeef"
	t.Run("project bound elsewhere", func(t *testing.T) {
		f := newBotToolsFixture(t, nil)
		if _, err := f.docs.RebindProjectHost(botToolsProjectID, other); err != nil {
			t.Fatal(err)
		}
		if _, err := f.handle(bottools.OpProjectBoard, nil); !errors.Is(err, ErrBotToolScope) {
			t.Fatalf("err = %v, want ErrBotToolScope", err)
		}
	})
	t.Run("bot chat bound elsewhere", func(t *testing.T) {
		f := newBotToolsFixture(t, nil)
		if err := f.docs.RebindChatHost(botToolsBotChatID, other); err != nil {
			t.Fatal(err)
		}
		if got, _ := f.docs.ChatMeta(botToolsBotChatID); got.HostID != other {
			t.Fatalf("host binding = %q", got.HostID)
		}
		if _, err := f.handle(bottools.OpProjectBoard, nil); !errors.Is(err, ErrBotToolScope) {
			t.Fatalf("err = %v, want ErrBotToolScope", err)
		}
	})
	t.Run("legacy empty chat binding", func(t *testing.T) {
		if !bottools.LocalChat(core.Chat{}, "0123456789abcdef") {
			t.Fatal("an empty legacy chat binding must count as local")
		}
	})
}

func TestBotToolsWorkChatStateOverridesStoredState(t *testing.T) {
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.WorkChatState = func(chatID string) (BotToolChatState, bool) {
			if chatID != botToolsWorkChatID {
				return BotToolChatState{}, false
			}
			return BotToolChatState{Running: true, Waiting: true, WaitKind: "question"}, true
		}
	})
	raw, err := f.handle(bottools.OpChatRead, `{"chat_id":"`+botToolsWorkChatID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if summary := raw.(botToolChatReadResult).Chat; !summary.Running || !summary.Waiting || summary.WaitKind != "question" {
		t.Fatalf("summary = %+v", summary)
	}
	raw, err = f.handle(bottools.OpChatArchive, `{"chat_ids":["`+botToolsWorkChatID+`"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if archive := raw.(botToolChatArchiveResult); archive.Failed != 0 || !archive.Results[0].Archived {
		t.Fatalf("busy chat archive = %+v", archive)
	}
	if meta, _ := f.docs.ChatMeta(botToolsWorkChatID); meta.ArchivedAt == 0 {
		t.Fatalf("busy chat was not archived: %+v", meta)
	}
	raw, err = f.handle(bottools.OpChatInterrupt, `{"chat_id":"`+botToolsWorkChatID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolChatInterruptResult); !got.Interrupted {
		t.Fatalf("interrupt = %+v", got)
	}
}

func TestBotToolsWorkChatStateDoesNotClobberStoredRunning(t *testing.T) {
	meta := core.Chat{ID: botToolsWorkChatID, Role: core.ChatRoleWork}
	stored := core.BoardChat{ID: botToolsWorkChatID, Role: core.ChatRoleWork, Running: true, Waiting: true, WaitKind: "permission"}

	idle := &BotTools{cfg: BotToolConfig{WorkChatState: func(string) (BotToolChatState, bool) {
		return BotToolChatState{Running: false, Waiting: false}, true
	}}}
	if got := idle.applyWorkChatState(meta, stored); !got.Running || !got.Waiting || got.WaitKind != "permission" {
		t.Fatalf("idle live state clobbered stored state: %+v", got)
	}

	busy := &BotTools{cfg: BotToolConfig{WorkChatState: func(string) (BotToolChatState, bool) {
		return BotToolChatState{Running: true, Waiting: true, WaitKind: "question"}, true
	}}}
	quiet := core.BoardChat{ID: botToolsWorkChatID, Role: core.ChatRoleWork}
	if got := busy.applyWorkChatState(meta, quiet); !got.Running || !got.Waiting || got.WaitKind != "question" {
		t.Fatalf("busy live state lost: %+v", got)
	}
}

func TestBotToolsChatNewWritesWorkRowAndBrief(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpChatNew, map[string]any{"title": "  Fix   auth ", "brief": "state the goal"})
	if err != nil {
		t.Fatal(err)
	}
	result, ok := raw.(botToolChatNewResult)
	if !ok {
		t.Fatalf("result = %T", raw)
	}
	if result.Title != "Fix auth" || result.Role != core.ChatRoleWork || result.ProjectID != botToolsProjectID || result.Placement != "project/"+botToolsProjectID {
		t.Fatalf("result = %+v", result)
	}
	meta, ok := f.docs.ChatMeta(result.ChatID)
	if !ok {
		t.Fatal("the new chat row was not stored")
	}
	if meta.Role != core.ChatRoleWork || meta.BotID != botToolsProjectID || meta.ParentChat != botToolsBotChatID || meta.Mode != "auto" {
		t.Fatalf("stored chat = %+v", meta)
	}
	if meta.ProjectID != botToolsProjectID || meta.HostID != f.docs.DeviceID() {
		t.Fatalf("stored placement = %+v", meta)
	}
	if len(f.sends) != 1 || f.sends[0].chatID != result.ChatID || f.sends[0].sourceBotID != botToolsProjectID || f.sends[0].text != "state the goal" {
		t.Fatalf("sends = %+v", f.sends)
	}
}

func TestBotToolsChatReadAndBoardUseStoredRows(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpChatRead, `{"chat_id":"`+botToolsWorkChatID+`","limit":10}`)
	if err != nil {
		t.Fatal(err)
	}
	read := raw.(botToolChatReadResult)
	if read.Chat.ChatID != botToolsWorkChatID || read.Chat.Role != core.ChatRoleWork || read.Chat.ProjectID != botToolsProjectID {
		t.Fatalf("summary = %+v", read.Chat)
	}
	if len(read.Messages) != 2 || read.Messages[0].Text != "fix the auth flow" || read.Messages[1].Text != "auth is done" {
		t.Fatalf("messages = %+v", read.Messages)
	}
	raw, err = f.handle(bottools.OpProjectBoard, nil)
	if err != nil {
		t.Fatal(err)
	}
	board := raw.(botToolBoardResult)
	found := false
	for _, group := range board.Groups {
		for _, row := range group.Rows {
			if row.ChatID == botToolsWorkChatID {
				found = true
			}
			if row.ChatID == botToolsOtherChatID {
				t.Fatalf("board leaked another project: %+v", group.Rows)
			}
		}
	}
	if !found || board.ProjectID != botToolsProjectID || board.ProjectName != "Alpha" {
		t.Fatalf("board = %+v", board)
	}
}

func TestBotToolsRenameArchiveAndInterruptScope(t *testing.T) {
	live := []core.Run{{ID: "run1", ChatID: botToolsWorkChatID, Project: botToolsProjectID, State: "live"}}
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Runs = func() []core.Run { return live }
		cfg.Interrupt = func(_ context.Context, chatID string) ([]string, error) {
			return []string{"run1"}, nil
		}
	})
	if _, err := f.handle(bottools.OpChatRename, `{"chat_id":"`+botToolsWorkChatID+`","title":"  New   title "}`); err != nil {
		t.Fatal(err)
	}
	if meta, _ := f.docs.ChatMeta(botToolsWorkChatID); meta.Title != "New title" {
		t.Fatalf("title = %q", meta.Title)
	}
	if _, err := f.handle(bottools.OpChatRename, `{"chat_id":"`+botToolsBotChatID+`","title":"x"}`); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("bot rename err = %v, want ErrBotToolPolicy", err)
	}
	live = nil
	if _, err := f.handle(bottools.OpChatArchive, `{"chat_ids":["`+botToolsWorkChatID+`"]}`); err != nil {
		t.Fatal(err)
	}
	meta, _ := f.docs.ChatMeta(botToolsWorkChatID)
	if meta.ArchivedAt == 0 {
		t.Fatal("archive did not persist")
	}
	raw, err := f.handle(bottools.OpChatArchive, `{"chat_ids":["`+botToolsWorkChatID+`"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if second := raw.(botToolChatArchiveResult); second.Failed != 0 || second.Results[0].Changed || !second.Results[0].Archived {
		t.Fatalf("second archive = %+v", second)
	}
	raw, err = f.handle(bottools.OpChatArchive, `{"chat_ids":["`+botToolsWorkChatID+`"],"archived":false}`)
	if err != nil {
		t.Fatal(err)
	}
	if restored := raw.(botToolChatArchiveResult); restored.Failed != 0 || !restored.Results[0].Changed || restored.Results[0].Archived {
		t.Fatalf("restore = %+v", restored)
	}
	if meta, _ = f.docs.ChatMeta(botToolsWorkChatID); meta.ArchivedAt != 0 {
		t.Fatalf("restore did not persist: %+v", meta)
	}
	live = []core.Run{{ID: "run1", ChatID: botToolsWorkChatID, Project: botToolsProjectID, State: "live"}}
	raw, err = f.handle(bottools.OpChatInterrupt, `{"chat_id":"`+botToolsWorkChatID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolChatInterruptResult); !got.Interrupted || len(got.Runs) != 1 || got.Runs[0] != "run1" {
		t.Fatalf("interrupt = %+v", got)
	}
	if _, err := f.handle(bottools.OpChatInterrupt, `{"chat_id":"`+botToolsPersonChat+`"}`); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("person interrupt err = %v, want ErrBotToolPolicy", err)
	}
}

func TestBotToolsRemembersRealProjectMemory(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpRemember, map[string]any{"kind": "note", "text": "Keep auth errors short"})
	if err != nil {
		t.Fatal(err)
	}
	entry := raw.(botToolRememberResult)
	if entry.ProjectID != botToolsProjectID || entry.Scope != string(memory.ScopeProject) || entry.Source != "chat/"+botToolsBotChatID+" turn 1" {
		t.Fatalf("entry = %+v", entry)
	}
	raw, err = f.handle(bottools.OpMemorySearch, map[string]any{"query": "auth errors"})
	if err != nil {
		t.Fatal(err)
	}
	search := raw.(botToolMemoryResult)
	if search.Count != 1 || search.Entries[0].Body != "Keep auth errors short" || search.Entries[0].ProjectID != botToolsProjectID {
		t.Fatalf("search = %+v", search)
	}
	other := NewBotTools(f.docs, f.cfg)
	raw, err = other.Handle(context.Background(), botToolsBot2ChatID, bottools.OpMemorySearch, json.RawMessage(`{"query":"auth errors"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolMemoryResult); got.Count != 0 {
		t.Fatalf("other project saw %+v", got.Entries)
	}
}

func TestBotToolsWaitSchedulesAndReplaces(t *testing.T) {
	type timerCall struct {
		projectID string
		botID     string
		chatID    string
		timerID   string
		eventType string
		at        time.Time
		payload   json.RawMessage
	}
	var upserts []timerCall
	var cancels []string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.UpsertTimer = func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error {
			upserts = append(upserts, timerCall{projectID, botID, chatID, timerID, eventType, at, payload})
			return nil
		}
		cfg.CancelTimer = func(projectID, botID, timerID string) error {
			cancels = append(cancels, projectID+"/"+botID+"/"+timerID)
			return nil
		}
	})

	raw, err := f.handle("wait", map[string]any{"in_minutes": 10, "reason": "回来看 CI"})
	if err != nil {
		t.Fatal(err)
	}
	result := raw.(botToolWaitResult)
	if result.TimerID != "wake-"+botToolsBotChatID || result.ChatID != botToolsBotChatID || result.InMinutes != 10 {
		t.Fatalf("wait result = %+v", result)
	}
	if len(upserts) != 1 || upserts[0].timerID != result.TimerID ||
		upserts[0].projectID != botToolsProjectID || upserts[0].botID != botToolsProjectID ||
		upserts[0].chatID != botToolsBotChatID || upserts[0].eventType != "" {
		t.Fatalf("upserts = %+v", upserts)
	}
	if d := upserts[0].at.Sub(time.Now()); d < 9*time.Minute || d > 11*time.Minute {
		t.Fatalf("fire time is %v away", d)
	}
	if !strings.Contains(string(upserts[0].payload), "回来看 CI") {
		t.Fatalf("payload = %s", upserts[0].payload)
	}

	if _, err := f.handle("wait", map[string]any{"in_minutes": 5, "reason": "再看", "chat_id": botToolsWorkChatID}); err != nil {
		t.Fatal(err)
	}
	if len(upserts) != 2 || upserts[1].timerID != "wake-"+botToolsWorkChatID || upserts[1].chatID != botToolsWorkChatID {
		t.Fatalf("upserts after work wait = %+v", upserts)
	}
	if _, err := f.handle("wait", map[string]any{"in_minutes": 20, "reason": "再看一次"}); err != nil {
		t.Fatal(err)
	}
	if len(upserts) != 3 || upserts[2].timerID != "wake-"+botToolsBotChatID || upserts[2].chatID != botToolsBotChatID {
		t.Fatalf("upserts after replacing wait = %+v", upserts)
	}
	if _, err := f.handle("wait", map[string]any{"in_minutes": 5, "reason": "越界", "chat_id": botToolsOtherChatID}); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("foreign chat err = %v, want ErrBotToolScope", err)
	}
	if _, err := f.handle("wait", map[string]any{"in_minutes": 0, "reason": "太短"}); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("zero minutes err = %v, want ErrBotToolPolicy", err)
	}
	if _, err := f.handle("wait", map[string]any{"in_minutes": 5}); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("missing reason err = %v, want ErrBotToolPolicy", err)
	}
	if len(cancels) != 0 {
		t.Fatalf("unexpected cancels = %v", cancels)
	}
}

func TestBotToolsGoalUpdateSchedulesAndCancelsCheck(t *testing.T) {
	var upserts []string
	var cancels []string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.UpsertTimer = func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error {
			upserts = append(upserts, timerID+"|"+eventType+"|"+string(payload))
			return nil
		}
		cfg.CancelTimer = func(projectID, botID, timerID string) error {
			cancels = append(cancels, timerID)
			return nil
		}
	})

	raw, err := f.handle(bottools.OpGoalUpdate, map[string]any{
		"title": "Ship auth",
		"plan":  []map[string]any{{"text": "write tests"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	created := raw.(botToolGoalResult)
	if len(upserts) != 1 || !strings.HasPrefix(upserts[0], "goal-"+created.GoalID+"|goal.check|") ||
		!strings.Contains(upserts[0], created.GoalID) {
		t.Fatalf("upserts after active goal = %v", upserts)
	}
	if created.NextCheck == "" {
		t.Fatalf("goal result has no next_check: %+v", created)
	}

	if _, err := f.handle(bottools.OpGoalUpdate, map[string]any{
		"goal_id": created.GoalID, "status": "done", "progress": "tests pass",
	}); err != nil {
		t.Fatal(err)
	}
	if len(cancels) != 1 || cancels[0] != "goal-"+created.GoalID {
		t.Fatalf("cancels after done = %v", cancels)
	}
}

func TestBotRuntimeUpsertAndCancelTimer(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	br := NewBotRuntime(BotRuntimeConfig{Docs: f.docs})
	at := time.Now().Add(10 * time.Minute).Round(time.Second)
	if err := br.UpsertTimer(botToolsProjectID, botToolsProjectID, botToolsBotChatID, "wake-x", "", at, json.RawMessage(`{"reason":"x"}`)); err != nil {
		t.Fatal(err)
	}
	rt, err := br.runtimeFor(botToolsProjectID, botToolsProjectID)
	if err != nil {
		t.Fatal(err)
	}
	timers := rt.Engine().Timers().All()
	if len(timers) != 1 || timers[0].ID != "wake-x" || timers[0].ChatID != botToolsBotChatID ||
		!timers[0].FireAt.Equal(at) || timers[0].EventType != "timer.follow_up" {
		t.Fatalf("timers = %+v", timers)
	}
	if err := br.CancelTimer(botToolsProjectID, botToolsProjectID, "wake-x"); err != nil {
		t.Fatal(err)
	}
	if timers = rt.Engine().Timers().All(); len(timers) != 0 {
		t.Fatalf("timers after cancel = %+v", timers)
	}
}

func TestBotToolsGoalUpdatePersistsPerBot(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpGoalUpdate, map[string]any{"title": "Ship auth", "plan": []map[string]any{{"text": "write tests", "done": false}}})
	if err != nil {
		t.Fatal(err)
	}
	created := raw.(botToolGoalResult)
	if created.ProjectID != botToolsProjectID || !created.CreatedNew || created.Source != "chat/"+botToolsBotChatID+" turn 1" {
		t.Fatalf("goal = %+v", created)
	}
	if _, err := f.handle(bottools.OpGoalUpdate, map[string]any{"goal_id": created.GoalID, "status": "done"}); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("done without progress err = %v, want ErrBotToolPolicy", err)
	}
	if _, err := f.handle(bottools.OpGoalUpdate, map[string]any{"goal_id": created.GoalID, "status": "done", "progress": "tests pass"}); err != nil {
		t.Fatal(err)
	}
	goals, err := f.mem.Goals(botToolsProjectID, botToolsProjectID)
	if err != nil || len(goals) != 1 || string(goals[0].Status) != "done" {
		t.Fatalf("goals = %+v, err = %v", goals, err)
	}
}

func TestBotToolsHistorySearchCitations(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpHistorySearch, map[string]any{"terms": "auth"})
	if err != nil {
		t.Fatal(err)
	}
	history := raw.(botToolHistoryResult)
	if history.Count == 0 {
		t.Fatal("no history hits")
	}
	for _, hit := range history.Hits {
		if hit.ChatID != botToolsWorkChatID || !strings.HasPrefix(hit.Citation, "jijm://chat/"+botToolsWorkChatID+"/message/") {
			t.Fatalf("hit = %+v", hit)
		}
	}
}

func TestBotToolsWatchWritesIntoBotRuntime(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpChatWatch, `{"chat_id":"`+botToolsWorkChatID+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(core.BotWatchResult); !got.Watching || got.Added {
		t.Fatalf("child watch = %+v", got)
	}
	raw, err = f.handle(bottools.OpChatWatch, `{"chat_id":"`+botToolsPersonChat+`"}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(core.BotWatchResult); !got.Watching || !got.Added || got.Watched != 1 {
		t.Fatalf("watch = %+v", got)
	}
	root, err := core.BotRuntimeRoot(botToolsProjectID)
	if err != nil {
		t.Fatal(err)
	}
	watches, err := core.LoadBotWatches(root)
	if err != nil || len(watches) != 1 || watches[0].ChatID != botToolsPersonChat {
		t.Fatalf("watches = %+v, err = %v", watches, err)
	}
}

func TestBotToolsWatchUsesTheProjectRegistryForASecondaryBot(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	projects := f.docs.ProjectList()
	var project core.Project
	for _, candidate := range projects {
		if candidate.ID == botToolsProjectID {
			project = candidate
			break
		}
	}
	secondary := core.Bot{ID: "d4d4d4d4", ProjectID: botToolsProjectID, Name: "Second"}
	project.Bots = append(project.Bots, secondary)
	if err := f.docs.UpsertProject(project); err != nil {
		t.Fatal(err)
	}
	const secondaryBotChatID = "60606060"
	if err := f.docs.CreateChatRow(core.Chat{ID: secondaryBotChatID, Title: "Second Bot",
		ProjectID: botToolsProjectID, Role: core.ChatRoleBot, BotID: secondary.ID,
		Mode: "auto", Created: timeNowMillis() / 1000, Updated: timeNowMillis()}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.Handle(context.Background(), secondaryBotChatID, bottools.OpChatWatch,
		json.RawMessage(`{"chat_id":"`+botToolsPersonChat+`"}`)); err != nil {
		t.Fatal(err)
	}
	root, err := core.BotRuntimeRoot(botToolsProjectID)
	if err != nil {
		t.Fatal(err)
	}
	watches, err := core.LoadBotWatches(root)
	if err != nil || len(watches) != 1 || watches[0].ChatID != botToolsPersonChat || watches[0].BotID != secondary.ID {
		t.Fatalf("project watches = %+v, err = %v", watches, err)
	}
	perBot, err := core.BotRuntimeRootFor(botToolsProjectID, secondary.ID)
	if err != nil {
		t.Fatal(err)
	}
	if watches, err := core.LoadBotWatches(perBot); err != nil || len(watches) != 0 {
		t.Fatalf("per-bot watches = %+v, err = %v", watches, err)
	}
}

func TestBotToolsChatSendUsesOwnerCallback(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	raw, err := f.handle(bottools.OpChatSend, `{"chat_id":"`+botToolsWorkChatID+`","text":"  keep going  "}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolChatSendResult); !got.Sent || got.ChatID != botToolsWorkChatID {
		t.Fatalf("send result = %+v", got)
	}
	if len(f.sends) != 1 || f.sends[0].text != "keep going" || f.sends[0].chatID != botToolsWorkChatID || f.sends[0].sourceBotID != botToolsProjectID {
		t.Fatalf("sends = %+v", f.sends)
	}
	if _, err := f.handle(bottools.OpChatSend, `{"chat_id":"`+botToolsWorkChatID+`","text":"x"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpChatSend, `{"chat_id":"`+botToolsBotChatID+`","text":"x"}`); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("bot chat send err = %v, want ErrBotToolPolicy", err)
	}
}

func TestBotToolsStoppingRefusesMutations(t *testing.T) {
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Stopping = func() bool { return true }
	})
	if _, err := f.handle(bottools.OpChatNew, map[string]any{"title": "x", "brief": "y"}); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("chat_new err = %v, want ErrBotToolPolicy", err)
	}
	if _, err := f.handle(bottools.OpChatSend, `{"chat_id":"`+botToolsWorkChatID+`","text":"x"}`); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("chat_send err = %v, want ErrBotToolPolicy", err)
	}
	if len(f.sends) != 0 {
		t.Fatalf("stopped tools sent %+v", f.sends)
	}
}

func TestBotToolsImagesAreValidatedBeforeCreate(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	dir := t.TempDir()
	picture := filepath.Join(dir, "shot.png")
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(picture, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := f.handle(bottools.OpChatNew, map[string]any{"title": "Picture", "brief": "look", "images": []string{picture}})
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sends) != 1 || len(f.sends[0].images) != 1 || f.sends[0].images[0].MediaType != "image/png" {
		t.Fatalf("sent images = %+v", f.sends)
	}
	_ = raw
	before := len(f.sends)
	if _, err := f.handle(bottools.OpChatNew, map[string]any{"title": "Bad", "brief": "look", "images": []string{"relative.png"}}); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("relative image err = %v, want ErrBotToolPolicy", err)
	}
	if len(f.sends) != before {
		t.Fatalf("a refused image still created/sent: %+v", f.sends)
	}
}

func TestBotToolsChatListIncludesAllProjectChats(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	userChat := core.Chat{ID: "user0001", Title: "User Chat", ProjectID: botToolsProjectID, Updated: 3000}
	otherBotChat := core.Chat{ID: "bot2work", Title: "Other Bot Work", ProjectID: botToolsProjectID, Role: core.ChatRoleWork, BotID: "other-bot", Updated: 2000}
	archivedChat := core.Chat{ID: "arch0001", Title: "Archived", ProjectID: botToolsProjectID, Updated: 1000}
	for _, chat := range []core.Chat{userChat, otherBotChat, archivedChat} {
		if err := f.docs.CreateChatRow(chat); err != nil {
			t.Fatal(err)
		}
	}
	archRaw, err := f.handle(bottools.OpChatArchive, map[string]any{"chat_ids": []string{archivedChat.ID}, "archived": true})
	if err != nil {
		t.Fatal(err)
	}
	if archRes := archRaw.(botToolChatArchiveResult); archRes.Failed != 0 || !archRes.Results[0].Archived {
		t.Fatalf("archive failed: %+v", archRes)
	}

	raw, err := f.handle(bottools.OpChatList, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := raw.(botToolChatListResult)
	seen := map[string]bool{}
	for _, c := range res.Chats {
		seen[c.ChatID] = true
		if c.ChatID == botToolsOtherChatID {
			t.Fatalf("chat_list leaked another project: %+v", c)
		}
		if c.ChatID == archivedChat.ID {
			t.Fatalf("chat_list included archived chat by default: %+v", c)
		}
	}
	for _, want := range []string{botToolsBotChatID, botToolsWorkChatID, userChat.ID, otherBotChat.ID} {
		if !seen[want] {
			t.Fatalf("missing chat %q in chat_list: %+v", want, res.Chats)
		}
	}

	rawAll, err := f.handle(bottools.OpChatList, map[string]any{"include_archived": true, "limit": 2, "offset": 1})
	if err != nil {
		t.Fatal(err)
	}
	paged := rawAll.(botToolChatListResult)
	if paged.Total != 6 || len(paged.Chats) != 2 || !paged.HasMore || paged.Offset != 1 {
		t.Fatalf("paged chat_list = %+v", paged)
	}
}

func TestBotToolNotifyUsesChatDefaults(t *testing.T) {
	var got []string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Notify = func(_ context.Context, title, body, url string) error {
			got = append(got, title, body, url)
			return nil
		}
	})
	value, err := f.handle(bottools.OpNotify, map[string]any{"body": "部署完成"})
	if err != nil {
		t.Fatalf("notify: %v", err)
	}
	result, ok := value.(botToolNotifyResult)
	if !ok || !result.Sent {
		t.Fatalf("result = %#v", value)
	}
	want := []string{"Alpha Bot", "部署完成", "jijm://chat/" + botToolsBotChatID}
	if len(got) != len(want) {
		t.Fatalf("sender calls = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("call = %#v, want %#v", got, want)
		}
	}
}

func TestBotToolNotifyReportsUnavailableWithoutSender(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	if _, err := f.handle(bottools.OpNotify, map[string]any{"body": "x"}); !errors.Is(err, ErrBotToolUnavailable) {
		t.Fatalf("err = %v, want ErrBotToolUnavailable", err)
	}
}

func TestBotToolNotifyReportsSenderError(t *testing.T) {
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Notify = func(context.Context, string, string, string) error {
			return errors.New("bark down")
		}
	})
	if _, err := f.handle(bottools.OpNotify, map[string]any{"body": "x"}); err == nil || !strings.Contains(err.Error(), "bark down") {
		t.Fatalf("err = %v", err)
	}
}

func TestBotCronToolManagesOnlyItsOwnSchedules(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	runtime := NewBotRuntime(BotRuntimeConfig{Docs: f.docs})
	f.tools.cfg.CronTimers = runtime.CronTimers

	set := json.RawMessage(`{"action":"save","title":"Brief","expression":"0 9 * * MON-FRI","zone":"Asia/Shanghai","instruction":"Check the project board."}`)
	value, err := f.tools.Handle(context.Background(), botToolsBotChatID, "cron", set)
	if err != nil {
		t.Fatal(err)
	}
	var saved struct {
		ID string `json:"id"`
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(encoded, &saved); err != nil || saved.ID == "" {
		t.Fatalf("saved rule = %s, error = %v", encoded, err)
	}

	list := json.RawMessage(`{"action":"list"}`)
	cancel, err := json.Marshal(map[string]string{"action": "cancel", "id": saved.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.tools.Handle(context.Background(), botToolsBot2ChatID, "cron", cancel); err == nil {
		t.Fatal("another bot could cancel the schedule")
	}
	if _, err := f.tools.Handle(context.Background(), botToolsWorkChatID, "cron", set); !errors.Is(err, ErrBotToolNotBotChat) {
		t.Fatalf("work chat save error = %v, want ErrBotToolNotBotChat", err)
	}
	value, err = f.tools.Handle(context.Background(), botToolsBotChatID, "cron", list)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || !bytes.Contains(encoded, []byte(saved.ID)) {
		t.Fatalf("owner list = %s, error = %v", encoded, err)
	}
	edit, err := json.Marshal(map[string]string{
		"action": "save", "id": saved.ID, "title": "Brief",
		"expression": "0 10 * * MON-FRI", "zone": "Asia/Shanghai",
		"instruction": "Review today's open work.",
	})
	if err != nil {
		t.Fatal(err)
	}
	value, err = f.tools.Handle(context.Background(), botToolsBotChatID, "cron", edit)
	if err != nil {
		t.Fatal(err)
	}
	updated := value.(bottools.CronResult)
	if updated.ID != saved.ID || updated.Expression != "0 10 * * MON-FRI" || updated.Next.Hour() != 2 {
		t.Fatalf("updated rule = %+v", updated)
	}
	if _, err := f.tools.Handle(context.Background(), botToolsBotChatID, "cron", cancel); err != nil {
		t.Fatal(err)
	}
	value, err = f.tools.Handle(context.Background(), botToolsBotChatID, "cron", list)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(value)
	if err != nil || bytes.Contains(encoded, []byte(saved.ID)) {
		t.Fatalf("owner list after cancel = %s, error = %v", encoded, err)
	}
}

func TestBotToolsChatNewForwardsActiveUserQuote(t *testing.T) {
	var sentTexts []string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Send = func(_ context.Context, _ string, _ string, text string, _ []core.ChatImage) (bool, error) {
			sentTexts = append(sentTexts, text)
			return false, nil
		}
	})
	if _, err := f.docs.AppendChatItem(botToolsBotChatID, core.ChatItem{
		Kind:      core.ChatUser,
		Text:      "帮我查一下审批页 H5 地址，不要改旧接口",
		ExecState: "running",
		Time:      time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := f.handle(bottools.OpChatNew, map[string]any{
		"title": "修复审批页 H5 地址",
		"brief": "排查审批页 H5 地址问题并保留旧接口兼容",
	})
	if err != nil {
		t.Fatal(err)
	}
	res := raw.(botToolChatNewResult)
	if res.Title != "修复审批页 H5 地址" {
		t.Fatalf("title = %q, want %q", res.Title, "修复审批页 H5 地址")
	}
	if len(sentTexts) != 1 {
		t.Fatalf("sent count = %d, want 1", len(sentTexts))
	}
	if !strings.Contains(sentTexts[0], "【用户原话】\n帮我查一下审批页 H5 地址，不要改旧接口") ||
		!strings.Contains(sentTexts[0], "【Bot 理解与任务要求】\n排查审批页 H5 地址问题并保留旧接口兼容") {
		t.Fatalf("brief did not compose user quote + bot framing:\n%s", sentTexts[0])
	}

	// Explicit forward_user: false disables forwarding even on an active user turn.
	if _, err := f.handle(bottools.OpChatNew, map[string]any{
		"title":        "后台巡检任务",
		"brief":        "仅执行例行检查",
		"forward_user": false,
	}); err != nil {
		t.Fatal(err)
	}
	if sentTexts[1] != "仅执行例行检查" {
		t.Fatalf("forward_user=false still forwarded quote: %q", sentTexts[1])
	}

	// chat_send forwards when forward_user: true.
	if _, err := f.handle(bottools.OpChatSend, map[string]any{
		"chat_id":      res.ChatID,
		"text":         "顺便补充回归测试",
		"forward_user": true,
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sentTexts[2], "【用户原话】\n帮我查一下审批页 H5 地址，不要改旧接口") ||
		!strings.Contains(sentTexts[2], "【Bot 理解与补充】\n顺便补充回归测试") {
		t.Fatalf("chat_send forward_user=true did not compose quote:\n%s", sentTexts[2])
	}
}

func TestBotToolsChatNewSkipsForwardingOnSettledTurn(t *testing.T) {
	var sent string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.Send = func(_ context.Context, _ string, _ string, text string, _ []core.ChatImage) (bool, error) {
			sent = text
			return false, nil
		}
	})
	if _, err := f.docs.AppendChatItem(botToolsBotChatID, core.ChatItem{
		Kind:      core.ChatUser,
		Text:      "昨天聊过的旧需求",
		ExecState: "done",
		Time:      time.Now().Add(-time.Hour),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.handle(bottools.OpChatNew, map[string]any{
		"title": "定时巡检",
		"brief": "检查今天的构建状态",
	}); err != nil {
		t.Fatal(err)
	}
	if sent != "检查今天的构建状态" {
		t.Fatalf("settled user turn leaked into background chat_new: %q", sent)
	}
}

func TestBotToolsChatNewForwardsUserQuoteAcrossMultiRoundToolTurn(t *testing.T) {
	var sent string
	f := newBotToolsFixture(t, func(cfg *BotToolConfig) {
		cfg.ActiveUserText = func(chatID string) (string, bool) {
			if chatID == botToolsBotChatID {
				return "看下这条 slowcall：{\"duration\":\"30000.0ms\"}", true
			}
			return "", false
		}
		cfg.Send = func(_ context.Context, _ string, _ string, text string, _ []core.ChatImage) (bool, error) {
			sent = text
			return false, nil
		}
	})
	// Simulate round 1 already having appended a user message (empty ExecState on desktop) + an assistant ack bubble.
	if _, err := f.docs.AppendChatItem(botToolsBotChatID, core.ChatItem{
		Kind: core.ChatUser, Text: "看下这条 slowcall：{\"duration\":\"30000.0ms\"}", Time: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.docs.AppendChatItem(botToolsBotChatID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "收到，我先查一下历史记录。", Time: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := f.handle(bottools.OpChatNew, map[string]any{
		"title": "排查慢调用根因",
		"brief": "定位并修复 30s slowcall",
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "【用户原话】\n看下这条 slowcall：{\"duration\":\"30000.0ms\"}") ||
		!strings.Contains(sent, "【Bot 理解与任务要求】\n定位并修复 30s slowcall") {
		t.Fatalf("multi-round chat_new missed live user quote:\n%s", sent)
	}
}

func TestBotToolsChatReadCollapsesRoutineToolsAndKeepsFailures(t *testing.T) {
	f := newBotToolsFixture(t, nil)
	for i := 0; i < 6; i++ {
		if _, err := f.docs.AppendChatItem(botToolsWorkChatID, core.ChatItem{
			Kind: core.ChatTool, ToolName: "Read", ToolDone: true, ToolOK: true, Time: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.docs.AppendChatItem(botToolsWorkChatID, core.ChatItem{
		Kind: core.ChatTool, ToolName: "Bash", ToolDetail: "go test ./...", ToolDone: true, ToolOK: false, Time: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.docs.AppendChatItem(botToolsWorkChatID, core.ChatItem{
		Kind: core.ChatAssistant, Text: "测试失败了，缺少依赖", Time: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}

	raw, err := f.handle(bottools.OpChatRead, map[string]any{"chat_id": botToolsWorkChatID, "limit": 10})
	if err != nil {
		t.Fatal(err)
	}
	msgs := raw.(botToolChatReadResult).Messages
	sawSummary, sawFailedBash, sawFinalReply := false, false, false
	for _, m := range msgs {
		if m.Kind == "tool_summary" && strings.Contains(m.Text, "ran 6 tool call(s)") {
			sawSummary = true
		}
		if m.Kind == string(core.ChatTool) && m.Tool == "Bash" && m.IsError {
			sawFailedBash = true
		}
		if m.Kind == string(core.ChatAssistant) && m.Text == "测试失败了，缺少依赖" {
			sawFinalReply = true
		}
	}
	if !sawSummary || !sawFailedBash || !sawFinalReply {
		t.Fatalf("filtered chat_read = %+v (summary=%v failed=%v final=%v)", msgs, sawSummary, sawFailedBash, sawFinalReply)
	}

	rawFull, err := f.handle(bottools.OpChatRead, map[string]any{"chat_id": botToolsWorkChatID, "limit": 20, "include_tools": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(rawFull.(botToolChatReadResult).Messages) <= len(msgs) {
		t.Fatalf("include_tools=true did not expand tools: full=%d filtered=%d",
			len(rawFull.(botToolChatReadResult).Messages), len(msgs))
	}
}
