package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func renderNotice(t *testing.T, item ChatItem) *ui.Tester {
	t.Helper()
	a := &App{}
	return ui.NewTester(func() {
		a.noticeMessage(item)
	}, float32(900), float32(200))
}

func TestErrorNoticeRendersAsPlainInfo(t *testing.T) {
	item := ChatItem{
		Kind:   ChatNotice,
		Text:   "Claude 错误：error_during_execution / [ede_diagnostic]",
		IsErr:  true,
		Action: chatActionOpenLog,
	}
	tt := renderNotice(t, item)
	if !tt.HasText("error_during_execution") {
		t.Fatalf("notice text missing: %q", tt.Texts())
	}
	for _, info := range tt.AccessAll() {
		if info.Role == ui.RoleButton {
			t.Fatalf("error notice renders a button: %+v", info)
		}
	}
	for _, label := range []string{"open logs", "new session"} {
		if _, ok := tt.AccessNamed(label); ok {
			t.Fatalf("error notice exposes %q", label)
		}
	}
}

func TestPlainNoticeKeepsItsActionControl(t *testing.T) {
	item := ChatItem{
		Kind:   ChatNotice,
		Text:   "sidecar log ready",
		Action: chatActionNewSession,
	}
	tt := renderNotice(t, item)
	if !tt.HasText("sidecar log ready") {
		t.Fatalf("notice text missing: %q", tt.Texts())
	}
	info, ok := tt.AccessNamed("new session")
	if !ok || info.Role != ui.RoleButton {
		t.Fatalf("plain notice lost its action control: %+v ok=%v", info, ok)
	}
}
