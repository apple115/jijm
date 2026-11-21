package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestInspectorRailRenderWithoutCapabilities(t *testing.T) {
	outDir := renderEvidenceDir(t)
	a := New("")
	a.git.open = true
	a.inspector.docked = true
	tt := ui.NewTester(a.View, 1400, 860)
	tt.Frame()
	if _, ok := tt.Find("rail tool capabilities"); ok {
		t.Fatalf("the rail still offers 技能与 MCP: %q", tt.Texts())
	}
	captureRenderEvidence(t, outDir, "rail-docked.png", tt)
	a.git.open = false
	tt.Frame()
	captureRenderEvidence(t, outDir, "rail-folded.png", tt)
}
