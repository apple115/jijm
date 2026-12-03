package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSidebarIconsStayInOneDrawingLanguage(t *testing.T) {
	frames := map[string]sidebarIconFrames{
		"section runs":     sbSectionRuns,
		"section chats":    sbSectionChats,
		"section projects": sbSectionProjects,
		"section bots":     sbSectionBots,
		"new":              sbNew,
		"working":          sbWorking,
		"question":         sbQuestion,
		"approval":         sbApproval,
		"error":            sbError,
		"blocked":          sbBlocked,
		"done":             sbDone,
		"idle":             sbIdle,
		"plug":             sbPlugIcon,
		"plug off":         sbPlugOffIcon,
		"search":           sbSearch,
	}
	banned := map[string]string{
		"plus":     "M5 12h14",
		"check":    "M20 6 9 17l-5-5",
		"close":    "M18 6 6 18",
		"chevron":  "m6 9 6 6 6-6",
		"folder":   "M20 20a2 2 0 0 0 2-2V8",
		"triangle": "m21.73 18-8-14",
	}
	for name, f := range frames {
		if f.rest == nil || f.hover == nil {
			t.Fatalf("%s has no rest/hover frames", name)
		}
		w, h := f.rest.Size()
		if w != 24 || h != 24 {
			t.Fatalf("%s rest is %vx%v, want a 24 grid", name, w, h)
		}
		for _, src := range []string{f.restSource, f.hoverSource} {
			if !strings.Contains(src, `stroke="currentColor"`) {
				t.Fatalf("%s has a stroke that does not follow the text color: %s", name, src)
			}
			if strings.Contains(src, "#") {
				t.Fatalf("%s hardcodes a color: %s", name, src)
			}
			for glyph, path := range banned {
				if strings.Contains(src, path) {
					t.Fatalf("%s uses the banned %s glyph: %s", name, glyph, src)
				}
			}
		}
		if name != "working" && name != "plug off" && f.restSource == f.hoverSource {
			t.Fatalf("%s has no hover pose", name)
		}
	}
}

func TestRunStatusGlyphsMapToSidebarSet(t *testing.T) {
	for _, sample := range []struct {
		status string
		want   *ui.SVG
	}{
		{"working", sbWorking.rest},
		{"blocked", sbBlocked.rest},
		{"done", sbDone.rest},
		{"error", sbError.rest},
		{"lost", sbError.rest},
		{"removed", sbError.rest},
		{"idle", sbIdle.rest},
		{"unknown", sbIdle.rest},
	} {
		r := Run{Status: sample.status}
		if got := statusIcon(r); got != sample.want {
			t.Fatalf("statusIcon(%q) is not the sidebar glyph", sample.status)
		}
		if got := sidebarRunStatusIcon(r).rest; got != sample.want {
			t.Fatalf("sidebarRunStatusIcon(%q) is not the sidebar glyph", sample.status)
		}
	}
	if !strings.Contains(sbError.restSource, sbCrack) {
		t.Fatal("the error glyph lost its crack")
	}
	if !strings.Contains(sbBlocked.restSource, "M6.8 15.8") {
		t.Fatal("the blocked glyph lost its roadblock")
	}
}
