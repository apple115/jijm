package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// TestComposerChipNamesTheModelTheEngineRuns pins the difference between a
// selection and what the engine actually runs. A chat that never picked a
// model still has one, and the chip shows it instead of "Default", which
// would hide the model the next turn uses.
func TestComposerChipNamesTheModelTheEngineRuns(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{
		Engine:         "pi",
		ModelsLoaded:   true,
		Models:         []remote.ChatSettingsChoice{{Value: "fixture/run", Name: "Run Model"}},
		EffectiveModel: "fixture/run",
		ModelName:      "Run Model",
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Run Model") {
		t.Fatalf("the chip does not name the model the engine runs: %q", tt.Texts())
	}
	if tt.HasText("Default") {
		t.Fatalf("a named model still reads as Default: %q", tt.Texts())
	}
}

// TestComposerChipKeepsDefaultWhenTheHostNamesNothing covers hosts that do not
// report an effective model: the chip keeps its own word rather than borrowing
// the host's placeholder.
func TestComposerChipKeepsDefaultWhenTheHostNamesNothing(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSettings(remote.ChatSettings{
		Engine:       "pi",
		ModelsLoaded: true,
		Models:       []remote.ChatSettingsChoice{{Value: "fixture/run", Name: "Run Model"}},
		ModelName:    "默认",
	})
	f.ui.do(t, func() { f.app.syncRemoteChatLink() })
	f.waitOnline()

	tt := ui.NewTester(f.app.View, float32(1100), float32(720))
	tt.Frame()
	if !tt.HasText("Default") {
		t.Fatalf("an unreported model = %q, want Default", tt.Texts())
	}
}
