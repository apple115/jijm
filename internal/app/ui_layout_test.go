package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSidebarResizeKeepsComposerActionsWithinChat(t *testing.T) {
	for name, sidebar := range map[string]float32{"default": 224, "wide": 400, "oversized": 900} {
		t.Run(name, func(t *testing.T) {
			a, chat, tt := composerFixture(t)
			a.sidebarWidth = sidebar
			a.git.open = true
			chat.orch, chat.orchWorking, chat.orchQueued = &fakeOrch{}, true, 12
			a.mirrorActive(chat)
			a.draft = "Continue"
			tt.SetSize(820, 520)
			tt.Frame()
			composer, ok := tt.Find("composer")
			rail := toolRailWidth + toolRailInset + 8
			if !ok || composer.W < minChatPaneWidth-2*chatMessagePadding-rail || composer.X < a.sidebarWidth {
				t.Fatalf("sidebar=%v composer=%+v", a.sidebarWidth, composer)
			}
			var previous ui.Rect
			for _, label := range []string{"chat model", "chat effort", "chat permission", "stop", "send"} {
				bounds, ok := tt.Find(label)
				if !ok || bounds.W <= 0 || bounds.X < composer.X || bounds.X+bounds.W > composer.X+composer.W || bounds.X < previous.X+previous.W {
					t.Fatalf("%s overlaps or leaves composer: bounds=%+v previous=%+v composer=%+v", label, bounds, previous, composer)
				}
				previous = bounds
			}
			if err := tt.Click("toggle inspector"); err != nil {
				t.Fatal(err)
			}
			if a.git.open {
				t.Fatal("inspector did not close")
			}
		})
	}
}
