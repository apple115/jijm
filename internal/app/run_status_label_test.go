package app

import "testing"

func TestRunStatusLabelNamesFinished(t *testing.T) {
	if got := runStatusLabel("finished"); got != "已结束" {
		t.Fatalf("runStatusLabel(finished) = %q, want 已结束", got)
	}
}

func TestChatRunStateLabelNamesFinished(t *testing.T) {
	if got := chatRunStateLabel(Run{Status: "finished"}); got != "已结束" {
		t.Fatalf("chatRunStateLabel(finished) = %q, want 已结束", got)
	}
}

func TestSidebarRunStatusIconSettlesFinished(t *testing.T) {
	got := sidebarRunStatusIcon(Run{Status: "finished"})
	if got.restSource != sbDone.restSource {
		t.Fatalf("a finished run drew the idle glyph")
	}
}
