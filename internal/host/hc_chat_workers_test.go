package host

import (
	"context"
	"sort"
	"testing"

	"jijm/internal/hc"
)

func sortedKeys(v []string) []string {
	out := append([]string(nil), v...)
	sort.Strings(out)
	return out
}

func TestCloseChatWorkersKillsLiveAndRemovesOnlyThatChatsWorkers(t *testing.T) {
	client := newFakeChatTermHC()
	client.terms["t1"] = hc.Terminal{Address: "t1", State: "live", Labels: map[string]string{
		"jijm.chat": "chat-a", "jijm.run": "r1", "jijm.kind": "claude",
	}}
	client.terms["t2"] = hc.Terminal{Address: "t2", State: "finished", Labels: map[string]string{
		"jijm.chat": "chat-a", "jijm.run": "r2", "jijm.kind": "codex",
	}}
	client.terms["t3"] = hc.Terminal{Address: "t3", State: "live", Labels: map[string]string{
		"jijm.chat": "chat-a", "jijm.wait": "1",
	}}
	client.terms["dock"] = hc.Terminal{Address: "dock", State: "live", Labels: map[string]string{
		"jijm.chat": "chat-a", "jijm.chat.terminal": "1",
	}}
	client.terms["t4"] = hc.Terminal{Address: "t4", State: "live", Labels: map[string]string{
		"jijm.chat": "chat-b", "jijm.run": "r4",
	}}

	if err := CloseChatWorkers(context.Background(), client, "chat-a"); err != nil {
		t.Fatalf("CloseChatWorkers: %v", err)
	}
	if got, want := sortedKeys(client.killed), []string{"t1", "t3"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("killed = %v, want %v", got, want)
	}
	if got, want := sortedKeys(client.removed), []string{"t1", "t2", "t3"}; len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("removed = %v, want %v", got, want)
	}
	for _, keep := range []string{"dock", "t4"} {
		if _, ok := client.terms[keep]; !ok {
			t.Fatalf("CloseChatWorkers touched %s: %+v", keep, client.terms)
		}
	}
	for _, gone := range []string{"t1", "t2", "t3"} {
		if _, ok := client.terms[gone]; ok {
			t.Fatalf("%s survived the cleanup: %+v", gone, client.terms)
		}
	}
}

func TestCloseChatWorkersWithoutClientIsNoop(t *testing.T) {
	if err := CloseChatWorkers(context.Background(), nil, "chat-a"); err != nil {
		t.Fatalf("nil client: %v", err)
	}
}
