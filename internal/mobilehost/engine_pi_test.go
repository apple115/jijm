package mobilehost

import (
	"testing"

	"jijm/internal/chatengine"
	"jijm/internal/core"
)

func TestRuntimeEngineAcceptsPi(t *testing.T) {
	if got := runtimeEngine(core.Chat{Engine: "pi"}); got != chatengine.Pi {
		t.Fatalf("pi engine = %q", got)
	}
	found := false
	for _, id := range runtimeEngineChoices {
		if id == chatengine.Pi {
			found = true
		}
	}
	if !found {
		t.Fatalf("pi missing from runtime engine choices: %v", runtimeEngineChoices)
	}
}
