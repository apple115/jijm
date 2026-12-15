package hostcore

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/engine"
)

// Switching engines must carry the chat's history even when the new engine's
// session is restarted before its first turn: a model change closes the
// session that held the handoff, and the next start has to rebuild it instead
// of resuming a session that has read nothing.
func TestEngineSwitchCarriesHistoryAcrossRestartBeforeTheFirstTurn(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "chat-engine-handoff")
	meta.Engine = string(engine.Pi)
	if err := svc.UpdateChatFields(meta); err != nil {
		t.Fatalf("UpdateChatFields: %v", err)
	}
	if _, err := svc.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatUser, Text: "之前的用户消息"}); err != nil {
		t.Fatalf("AppendChatItem(user): %v", err)
	}
	replyID, err := svc.AppendChatItem(meta.ID, core.ChatItem{Kind: core.ChatAssistant, Text: "之前的助手回复"})
	if err != nil {
		t.Fatalf("AppendChatItem(assistant): %v", err)
	}

	loop := newSessionLoop()
	t.Cleanup(loop.stop)
	r, _, starts := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	t.Cleanup(func() { loop.do(t, r.Stop) })

	loop.do(t, func() {
		store := loadRuntimeEngineStore(r.settingsPath())
		record := store.record(meta.ID)
		record.Engines[string(engine.Pi)] = runtimeEngineRef{
			ID: "pi-session", Through: core.DocRowPrefix + replyID, Turns: 1,
		}
		if err := saveRuntimeEngineStore(r.settingsPath(), store); err != nil {
			t.Fatal(err)
		}
		if err := r.SubscribeChat(meta.ID); err != nil {
			t.Fatal(err)
		}
	})

	loop.do(t, func() {
		if err := r.SetChatEngine(meta.ID, string(engine.Agy)); err != nil {
			t.Fatalf("SetChatEngine(agy): %v", err)
		}
	})
	waitRuntime(t, loop, "the agy session", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch != nil && c.ready && len(*starts) == 1
	})
	if got := (*starts)[0]; got.opts.Resume != "" || !strings.Contains(got.opts.Handoff, "之前的助手回复") {
		t.Fatalf("switch start = resume %q, handoff %q", got.opts.Resume, got.opts.Handoff)
	}

	// A model pick restarts the engine before the chat's first agy turn.
	loop.do(t, func() { _ = r.SetChatModel(meta.ID, "gemini-pro") })
	waitRuntime(t, loop, "the released agy session", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.orch == nil
	})

	loop.do(t, func() { _ = r.Send(meta.ID, "继续吧", "", nil, nil) })
	waitRuntime(t, loop, "the restarted agy session", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.ready && len(*starts) == 2
	})
	if got := (*starts)[1]; !strings.Contains(got.opts.Handoff, "之前的用户消息") || !strings.Contains(got.opts.Handoff, "之前的助手回复") {
		t.Fatalf("the restarted session lost the handoff: resume %q, handoff %q", got.opts.Resume, got.opts.Handoff)
	}

	waitRuntime(t, loop, "the agy reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to 继续吧")
	})

	// Reopening the chat reloads rows from the document, whose ids differ
	// from the live ones the engine reported. The watermark must still match.
	loop.do(t, func() {
		c := r.chat(meta.ID)
		c.dirty = true
		r.loadItems(c)
	})
	loop.do(t, func() { r.restartIdle(r.chat(meta.ID)) })

	loop.do(t, func() { _ = r.Send(meta.ID, "再来", "", nil, nil) })
	waitRuntime(t, loop, "the hibernated session", func() bool {
		c := r.chat(meta.ID)
		return c != nil && c.ready && len(*starts) == 3
	})
	got := (*starts)[2]
	if strings.Contains(got.opts.Handoff, "之前的") || strings.Contains(got.opts.Handoff, "继续吧") {
		t.Fatalf("a session that already read the chat got its history again: %q", got.opts.Handoff)
	}
	if got.opts.Resume == "" {
		t.Fatalf("the hibernated session was not resumed: %+v", got.opts)
	}
}

func TestEngineStoreV1TreatsRecordedSessionsAsSeen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "chat-engines.json")
	raw := `{"version":1,"chats":{"c1":{"engines":{"agy":{"id":"old"},"pi":{"id":"","through":"doc:x"}}}}}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store := loadRuntimeEngineStore(path)
	if store.Version != runtimeEngineStoreVersion {
		t.Fatalf("store version = %d, want %d", store.Version, runtimeEngineStoreVersion)
	}
	ref := store.record("c1").Engines["agy"]
	if ref.Turns == 0 {
		t.Fatalf("a recorded session from a v1 store was not marked seen: %+v", ref)
	}
}

func TestRuntimeHandoffMarksTheRowsItDropped(t *testing.T) {
	items := []core.ChatItem{{ID: "u1", DocID: "u1", Kind: core.ChatUser, Text: "最早的需求"}}
	for i := 0; i < 40; i++ {
		items = append(items,
			core.ChatItem{ID: "u" + strconv.Itoa(i+2), DocID: "u" + strconv.Itoa(i+2), Kind: core.ChatUser, Text: strings.Repeat("问题", 60)},
			core.ChatItem{ID: "a" + strconv.Itoa(i+2), DocID: "a" + strconv.Itoa(i+2), Kind: core.ChatAssistant, Text: strings.Repeat("回答", 90)},
		)
	}
	got := runtimeHandoff(items, "", false)
	if !strings.HasPrefix(got, handoffOmittedMarker) {
		t.Fatalf("truncated handoff did not say what it dropped: %q", got[:min(len(got), 80)])
	}
	if strings.Contains(got, "最早的需求") {
		t.Fatal("the tail kept a row beyond its budget")
	}
	body := strings.TrimPrefix(got, handoffOmittedMarker+"\n")
	if n := utf8.RuneCountInString(body); n > runtimeHandoffRunes {
		t.Fatalf("handoff tail = %d runes, want at most %d", n, runtimeHandoffRunes)
	}
}

func TestRuntimeHandoffCarriesTheLatestContextSummary(t *testing.T) {
	summary := core.ContextSummaryPreamble + "\n\nSummary:\n" +
		"1. Primary Request and Intent\n" +
		"2. Key Technical Concepts\n" +
		"3. Files and Code Sections\n" +
		"4. Errors and Fixes\n" +
		"5. Problem Solving\n" +
		"6. All User Messages\n" +
		"7. Pending Tasks\n" +
		"8. Current Work\n" +
		"9. Optional Next Step\n" +
		"Restore the engine handoff."
	items := []core.ChatItem{{ID: "s1", DocID: "s1", Kind: core.ChatAssistant, Text: summary}}
	for i := 0; i < 40; i++ {
		items = append(items,
			core.ChatItem{ID: "u" + strconv.Itoa(i+2), DocID: "u" + strconv.Itoa(i+2), Kind: core.ChatUser, Text: strings.Repeat("问题", 60)},
			core.ChatItem{ID: "a" + strconv.Itoa(i+2), DocID: "a" + strconv.Itoa(i+2), Kind: core.ChatAssistant, Text: strings.Repeat("回答", 90)},
		)
	}
	got := runtimeHandoff(items, "", false)
	if !strings.Contains(got, "更早的对话摘要：") || !strings.Contains(got, "Restore the engine handoff.") {
		t.Fatalf("the handoff did not carry the older summary: %q", got[:min(len(got), 200)])
	}
	if !strings.HasPrefix(got, handoffOmittedMarker) {
		t.Fatalf("truncated handoff did not say what it dropped")
	}
}

func TestRuntimeHandoffClipsAnOversizedMessage(t *testing.T) {
	items := []core.ChatItem{{ID: "u1", DocID: "u1", Kind: core.ChatUser, Text: strings.Repeat("长", 20000)}}
	got := runtimeHandoff(items, "", false)
	if !strings.Contains(got, "…") {
		t.Fatal("the oversized message was not clipped")
	}
	if n := utf8.RuneCountInString(got); n > runtimeHandoffRunes {
		t.Fatalf("handoff = %d runes, want at most %d", n, runtimeHandoffRunes)
	}
}

func TestRuntimeHandoffKeepsTheMessageBeingSentOut(t *testing.T) {
	items := []core.ChatItem{
		{ID: "u1", DocID: "u1", Kind: core.ChatUser, Text: "之前的问题"},
		{ID: "a1", DocID: "a1", Kind: core.ChatAssistant, Text: "之前的回答"},
		{ID: "u2", DocID: "u2", Kind: core.ChatUser, Text: "现在这句"},
	}
	got := runtimeHandoff(items, "", false, "u2")
	if strings.Contains(got, "现在这句") || !strings.Contains(got, "之前的问题") {
		t.Fatalf("handoff = %q", got)
	}
}

func TestRuntimeHandoffBudgetsRunesNotBytes(t *testing.T) {
	items := []core.ChatItem{
		{ID: "u1", DocID: "u1", Kind: core.ChatUser, Text: strings.Repeat("问", 2000)},
		{ID: "a1", DocID: "a1", Kind: core.ChatAssistant, Text: strings.Repeat("答", 3000)},
	}
	got := runtimeHandoff(items, "", false)
	if strings.Contains(got, handoffOmittedMarker) {
		t.Fatal("a 5000-rune chat was treated as too long")
	}
	if !strings.Contains(got, strings.Repeat("问", 2000)) {
		t.Fatal("the oldest message was dropped from a chat within the budget")
	}
}
