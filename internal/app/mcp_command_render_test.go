package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"jijm/internal/claude"
)

func TestMCPCommandRenderEvidence(t *testing.T) {
	outDir := renderEvidenceDir(t)
	a, chat, fake := mcpReportFixture(t)
	tt := ui.NewTester(a.View, 1100, 720)
	tt.Type("/mc")
	tt.Frame()
	if !tt.HasText("/mcp") || !tt.HasText("显示当前聊天已连接的 MCP") {
		t.Fatalf("slash menu does not offer /mcp: %q", tt.Texts())
	}
	captureRenderEvidence(t, outDir, "mcp-slash.png", tt)
	tt.Key(0, ui.KeyEnter)
	if a.draft != "/mcp " {
		t.Fatalf("completion draft = %q", a.draft)
	}
	tt.Key(0, ui.KeyEnter)
	call := waitManagedControl(t, fake.calls)
	if call.kind != "status" {
		t.Fatalf("MCP refresh = %+v", call)
	}
	a.onMCPCapability(chat, claude.Message{Type: "mcp_status", RequestID: call.request, Servers: []claude.MCPServerStatus{
		{Name: "search", Status: "connected"},
		{Name: "docs", Status: "needs-auth"},
		{Name: "local", Status: "failed"},
	}})
	tt.Frame()
	for _, want := range []string{"search  connected", "docs  needs-auth", "local  failed"} {
		if !tt.HasText(want) {
			t.Fatalf("rendered report misses %q: %q", want, tt.Texts())
		}
	}
	captureRenderEvidence(t, outDir, "mcp-report.png", tt)
}
