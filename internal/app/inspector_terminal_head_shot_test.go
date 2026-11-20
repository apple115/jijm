package app

import (
	"testing"
)

// TestInspectorTerminalHeadShot is the visual evidence for the Terminal head's
// new-terminal +: it renders the head with no run attached and again on the
// page the button opened. When JIJM_RENDER_OUT names a directory, both frames
// are written as PNGs a person can inspect.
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
	h.waitFor("the personal terminal is live", func() bool { return selectedPhase(a) == shellLive })
	tt.Frame()
	if !a.terminalPageOpen() {
		t.Fatal("the + did not open the terminal page")
	}
	captureRenderEvidence(t, outDir, "inspector-terminal-page.png", tt)
}
