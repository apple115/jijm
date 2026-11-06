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
			chat.currentModel = "custom"
			chat.models[0].Value = "custom"
			chat.models[0].DisplayName = "team/production/long-custom-model-name"
			a.mirrorActive(chat)
			a.draft = "Continue"
			tt.SetSize(820, 520)
			tt.Frame()
			composer, ok := tt.Find("composer")
			if !ok || composer.W < minChatPaneWidth-32 || composer.X < a.sidebarWidth {
				t.Fatalf("sidebar=%v composer=%+v", a.sidebarWidth, composer)
			}
			var previous ui.Rect
			for _, label := range []string{"chat model", "attach image", "paste image", "stop", "send"} {
				bounds, ok := tt.Find(label)
				if !ok || bounds.W <= 0 || bounds.X < composer.X || bounds.X+bounds.W > composer.X+composer.W || bounds.X < previous.X+previous.W {
					t.Fatalf("%s overlaps or leaves composer: bounds=%+v previous=%+v composer=%+v", label, bounds, previous, composer)
				}
				previous = bounds
			}
			if err := tt.Click("chat model"); err != nil {
				t.Fatal(err)
			}
			if _, ok := tt.Find("model palette"); !ok {
				t.Fatal("model picker cannot open after resizing")
			}
			if err := tt.Click("close inspector"); err != nil {
				t.Fatal(err)
			}
			if a.git.open {
				t.Fatal("inspector did not close")
			}
		})
	}
}
