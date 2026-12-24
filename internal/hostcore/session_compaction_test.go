package hostcore

import (
	"testing"

	"jijm/internal/engine"
)

func TestChatRuntimeCompactionSummaryPersistsAsAssistantRow(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "11111111")
	loop := newSessionLoop()
	defer loop.stop()
	r, fakes, _ := newFakeSessionRuntime(t, svc, loop)
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		if err := r.Send(meta.ID, "hello", "", nil, nil); err != nil {
			t.Fatalf("Send: %v", err)
		}
	})
	waitRuntime(t, loop, "assistant reply", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), "reply to hello")
	})

	const summary = "This session is being continued from a previous conversation that ran out of context.\n\nSummary:\n1. Primary Request and Intent"
	fakes.at(0).events <- engine.Event{Kind: engine.TextFinal, ReplyID: "compact:compact-1", Text: summary}
	waitRuntime(t, loop, "compaction summary row", func() bool {
		return hasAssistant(stateItems(t, r, meta.ID), summary)
	})

	items, err := svc.LoadChatItems(meta.ID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if !hasAssistant(items, summary) {
		t.Fatalf("compaction summary was not persisted: %+v", items)
	}
}
