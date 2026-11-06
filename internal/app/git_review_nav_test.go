package app

import (
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"jijm/internal/review"
)

func TestGitReviewDiffPrototype(t *testing.T) {
	patch := "diff --git a/旧.go b/新.go\nrename from 旧.go\nrename to 新.go\n--- a/旧.go\n+++ b/新.go\n@@ -10,5 +10,5 @@\n 保留\n-旧一\n+新一\n 中间\n-旧二\n+新二\n 结尾\n@@ -100,2 +100,2 @@\n-旧中文长行abcdefghijklmnopqrstuvwxyz\n+新中文长行abcdefghijklmnopqrstuvwxyz\n 最后\n"
	ps, err := editor.ParsePatch(patch)
	if err != nil || len(ps) != 1 {
		t.Fatalf("parse: %v, %d", err, len(ps))
	}
	p := ps[0]
	d := newGitDiffState()
	d.SetPatch(p)
	if len(d.Hunks()) != 3 {
		t.Fatalf("GoToHunk must count change runs: %+v", d.Hunks())
	}
	m := gitReviewLineMap(p)
	view := ui.NewTester(func(c *ui.Context) { editor.DiffView(c, d).FillWidth().FillHeight() }, 380, 240)
	view.Frame()
	for _, side := range []review.Side{review.Old, review.New} {
		s, err := m.selection(review.EvidenceRef{Side: side, StartLine: 100, EndLine: 101})
		if err != nil || s.Start != 5 || s.End != 6 {
			t.Fatalf("source line mapping: %+v %v", s, err)
		}
		gitReviewGoToSelection(d, s)
		view.Frame()
		if got, ok := d.SelectedLines(); !ok || got != s {
			t.Fatalf("selection: %+v %t", got, ok)
		}
		if pos := d.CursorPos(); pos.Line != 5 {
			t.Fatalf("GoToHunk cursor: %+v", pos)
		}
	}
	if _, err := m.selection(review.EvidenceRef{Side: review.New, StartLine: 14, EndLine: 100}); err == nil {
		t.Fatal("accepted a range spanning uncaptured patch context")
	}
}

func TestGitReviewEvidenceSource(t *testing.T) {
	text := strings.Repeat("unchanged\n", 80) + "中文证据\n第二行\nlast\n"
	snapshot := &review.ReviewSnapshot{ID: "frozen", Request: review.Request{Mode: review.Workspace}, Files: []review.File{{
		ID: "renamed", Old: review.Version{Path: "deleted.go", Content: text, Hash: review.Hash(text), Complete: true},
	}}}
	e, err := snapshot.Evidence("renamed", review.Old, 81, 82)
	if err != nil {
		t.Fatal(err)
	}
	state, err := gitReviewEvidenceSource(snapshot, e)
	if err != nil || !state.ReadOnly {
		t.Fatalf("source: %v", err)
	}
	view := ui.NewTester(func(c *ui.Context) { editor.View(c, state).FillWidth().FillHeight() }, 380, 240)
	view.Frame()
	if got := state.SelectedText(); got != "中文证据\n第二行" {
		t.Fatalf("original source selection = %q", got)
	}
	if state.ScrollY() <= 0 {
		t.Fatal("source evidence did not scroll into view")
	}
	e.ContentHash = "current-file"
	if _, err := gitReviewEvidenceSource(snapshot, e); err == nil {
		t.Fatal("opened a mismatched evidence version")
	}
}

func TestGitReviewDeletedPatchNavigation(t *testing.T) {
	p := editor.FilePatch{OldName: "deleted.txt", Hunks: []editor.PatchHunk{{OldStart: 1, OldLines: 2, Lines: []string{"-第一行", "-第二行"}}}}
	d := newGitDiffState()
	d.SetPatch(p)
	view := ui.NewTester(func(c *ui.Context) { editor.DiffView(c, d).FillWidth().FillHeight() }, 380, 240)
	view.Frame()
	sel, err := gitReviewLineMap(p).selection(review.EvidenceRef{Side: review.Old, StartLine: 2, EndLine: 2})
	if err != nil {
		t.Fatal(err)
	}
	gitReviewGoToSelection(d, sel)
	view.Frame()
	if got, ok := d.SelectedLines(); !ok || got.Side != editor.DiffOld || got.Start != 1 {
		t.Fatalf("deleted evidence = %+v %t", got, ok)
	}
}
