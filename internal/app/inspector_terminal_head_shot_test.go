package app

import (
	"testing"
)

func TestInspectorTerminalHeadShot(t *testing.T) {
	outDir := renderEvidenceDir(t)
	h, tt := terminalsUIFixture(t)
	a := h.app
	a.inspector.tab = inspectorTerminal
	tt.Frame()
	if _, ok := tt.Find("new terminal inspector"); !ok {
		t.Fatalf("the head has no new-terminal +: %q", tt.Texts())
	}
	captureRenderEvidence(t, outDir, "inspector-terminal-head-new.png", tt)

	if err := tt.Click("new terminal inspector"); err != nil {
		t.Fatalf("new terminal inspector: %v", err)
	}
	h.waitFor("the personal terminal is live", func() bool {
		return len(a.terminals.items) == 1 && a.terminals.items[0].phase == shellLive
	})
	tt.Frame()
	if a.terminals.panel == nil || a.terminalPageOpen() {
		t.Fatal("the + did not show the terminal in the panel")
	}
	captureRenderEvidence(t, outDir, "inspector-terminal-panel.png", tt)
}
