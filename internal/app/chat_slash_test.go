package app

import (
	"strings"
	"testing"

	"jijm/internal/chatengine"
	"jijm/internal/claude"
)

func TestParseSlashCommand(t *testing.T) {
	cases := []struct {
		in       string
		wantName string
		wantArgs string
		wantOK   bool
	}{
		{"/context", "context", "", true},
		{"  /Usage  ", "usage", "", true},
		{"/resume sess-1", "resume", "sess-1", true},
		{"/Users/apple115/file.go", "", "", false},
		{"/tmp/a/b", "", "", false},
		{"hello /context", "", "", false},
		{"/", "", "", false},
	}
	for _, tc := range cases {
		name, args, ok := parseSlashCommand(tc.in)
		if name != tc.wantName || args != tc.wantArgs || ok != tc.wantOK {
			t.Errorf("parseSlashCommand(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.in, name, args, ok, tc.wantName, tc.wantArgs, tc.wantOK)
		}
	}
}

func TestWithBuiltinSlashCommandsFiltersAndDeduplicates(t *testing.T) {
	in := []claude.SlashCommand{
		{Name: "compact"},
		{Name: "resume"},
		{Name: "clear"},
		{Name: "context", Description: "Native context"},
		{Name: "doctor"},
	}
	filtered := filterSupportedSlashCommands(in)
	got := withBuiltinSlashCommands(filtered)
	names := make(map[string]int)
	for _, cmd := range got {
		names[cmd.Name]++
	}
	for _, forbidden := range []string{"resume", "clear", "doctor"} {
		if names[forbidden] != 0 {
			t.Fatalf("expected %q to be filtered, got %+v", forbidden, got)
		}
	}
	for _, required := range []string{"btw", "context", "usage", "compact"} {
		if names[required] != 1 {
			t.Fatalf("expected %q once, got count=%d in %+v", required, names[required], got)
		}
	}
}

func TestLocalSlashCommandsAcrossEngines(t *testing.T) {
	for _, eng := range []chatengine.ID{chatengine.Codex, chatengine.Agy, chatengine.Pi} {
		t.Run(string(eng), func(t *testing.T) {
			a := New("")
			chat := a.active()
			chat.meta.Engine = string(eng)

			// /context without snapshot gives clear engine-specific notice, never sends to model.
			a.send("/context")
			if len(chat.items) != 2 {
				t.Fatalf("expected 2 items for /context, got %d: %+v", len(chat.items), chat.items)
			}
			if chat.items[0].Kind != ChatUser || chat.items[0].Text != "/context" {
				t.Fatalf("unexpected user item: %+v", chat.items[0])
			}
			if chat.items[1].Kind != ChatAssistant || !strings.Contains(chat.items[1].Text, eng.ErrorLabel()) {
				t.Fatalf("unexpected /context reply: %+v", chat.items[1])
			}

			// /usage with accumulated usage outputs formatted summary.
			chat.usageSummary = chatUsageSummary{
				Turns:           2,
				InputTokens:     1200,
				OutputTokens:    350,
				CacheReadTokens: 800,
				TotalCostUSD:    0.0123,
			}
			a.send("/usage")
			last := chat.items[len(chat.items)-1]
			if !strings.Contains(last.Text, "$0.0123") || !strings.Contains(last.Text, "1.2k input") {
				t.Fatalf("unexpected /usage reply: %+v", last)
			}

			// /resume is intercepted with an explicit message.
			a.send("/resume")
			last = chat.items[len(chat.items)-1]
			if !strings.Contains(last.Text, "终端 TUI") {
				t.Fatalf("unexpected /resume reply: %+v", last)
			}
		})
	}
}

func TestLocalSlashContextSnapshotFormatting(t *testing.T) {
	a := New("")
	chat := a.active()
	chat.contextUsage.loaded = true
	chat.contextUsage.snapshots = []chatContextSnapshot{{
		ID:    "ctx-1",
		Round: 1,
		ContextUsage: claude.ContextUsage{
			UsedTokens: 25600,
			MaxTokens:  200000,
			Categories: []claude.ContextCategory{{Name: "System prompt", Tokens: 2100}},
		},
	}}

	a.send("/context")
	last := chat.items[len(chat.items)-1]
	if !strings.Contains(last.Text, "25.6k / 200.0k") || !strings.Contains(last.Text, "System prompt") {
		t.Fatalf("unexpected context snapshot reply: %q", last.Text)
	}
}

func TestClaudeLiveSidecarReceivesContextAndUsage(t *testing.T) {
	a := New("")
	chat := a.active()
	chat.meta.Engine = string(chatengine.Claude)
	chat.orch = &fakeOrch{}

	if a.handleLocalSlashCommand(chat, "/context") {
		t.Fatal("expected live Claude sidecar to handle /context natively")
	}
	if a.handleLocalSlashCommand(chat, "/usage") {
		t.Fatal("expected live Claude sidecar to handle /usage natively")
	}
	if !a.handleLocalSlashCommand(chat, "/resume") {
		t.Fatal("expected /resume to be intercepted even when Claude sidecar is live")
	}
}
