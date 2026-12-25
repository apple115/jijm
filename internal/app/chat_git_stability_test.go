package app

import (
	"image"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/model"
)

func chatGitFixture(t *testing.T, history bool) (*App, *ui.Tester) {
	a, tt, _ := composerChatFixture(t)
	now := time.Now().Unix()
	a.git.req = gitRequest{seq: 1, runID: "project:p1", cwd: "/code/jijm"}
	a.git.open = true
	a.inspector.tab = inspectorGit
	a.git.historyTab = history
	a.git.data = gitData{
		Status: git.Status{Branch: "main", Entries: []git.Entry{{X: " ", Y: "M", Path: "a.go"}}},
		Log: git.Log{Commits: []git.Commit{
			{Hash: "1111111111111111111111111111111111111111", Short: "1111111", Subject: "first commit", Author: "Ada", Time: now - 60},
			{Hash: "2222222222222222222222222222222222222222", Short: "2222222", Subject: "second commit", Author: "Lin", Time: now - 120},
		}},
	}
	a.publishUI()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	return a, tt
}

func cloneRGBA(img *image.RGBA) *image.RGBA {
	out := image.NewRGBA(img.Rect)
	copy(out.Pix, img.Pix)
	return out
}

func diffRGBARect(a, b *image.RGBA, r image.Rectangle) int {
	r = r.Intersect(a.Rect).Intersect(b.Rect)
	diff := 0
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			i := a.PixOffset(x, y)
			j := b.PixOffset(x, y)
			if a.Pix[i] != b.Pix[j] || a.Pix[i+1] != b.Pix[j+1] || a.Pix[i+2] != b.Pix[j+2] || a.Pix[i+3] != b.Pix[j+3] {
				diff++
			}
		}
	}
	return diff
}

func chatToolsRect(t *testing.T, tt *ui.Tester) image.Rectangle {
	t.Helper()
	rect, ok := tt.Find("chat tools")
	if !ok {
		t.Fatalf("chat tools card missing: %q", tt.Texts())
	}
	return image.Rect(int(rect.X), int(rect.Y), int(rect.X+rect.W), int(rect.Y+rect.H))
}

func TestChatGitHistorySelectionKeepsListAndDoesNotRemake(t *testing.T) {
	a, tt := chatGitFixture(t, true)
	if _, ok := tt.Find("chat git history"); !ok {
		t.Fatalf("missing history list")
	}
	mark := len(tt.Remakes())
	if err := tt.Click("commit 1111111111111111111111111111111111111111"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, r := range tt.Remakes()[mark:] {
		if r.Remade() {
			t.Fatalf("selecting commit remade %+v", r)
		}
	}
	if a.git.selectedCommit.Hash != "1111111111111111111111111111111111111111" {
		t.Fatalf("selected = %q", a.git.selectedCommit.Hash)
	}
}

func TestChatGitHistoryUpdateDoesNotAnimate(t *testing.T) {
	a, tt := chatGitFixture(t, true)
	rect := chatToolsRect(t, tt)
	mark := len(tt.Remakes())
	a.git.data.Log.Commits = append([]git.Commit{{
		Hash: "3333333333333333333333333333333333333333", Short: "3333333", Subject: "new commit", Author: "Ada", Time: time.Now().Unix(),
	}}, a.git.data.Log.Commits...)
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("commit 3333333333333333333333333333333333333333"); !ok {
		t.Fatalf("new commit row missing: %q", tt.Texts())
	}
	for _, r := range tt.Remakes()[mark:] {
		if r.Remade() {
			t.Fatalf("git history update remade %+v", r)
		}
	}
	first := cloneRGBA(tt.Image())
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	second := tt.Image()
	if diff := diffRGBARect(first, second, rect); diff != 0 {
		t.Fatalf("history update kept animating: %d pixels changed in sidebar after settling", diff)
	}
}

func TestChatGitChangesUpdateDoesNotAnimate(t *testing.T) {
	a, tt := chatGitFixture(t, false)
	rect := chatToolsRect(t, tt)
	mark := len(tt.Remakes())
	a.git.data.Status.Entries = append(a.git.data.Status.Entries, model.Entry{X: " ", Y: "A", Path: "b.go"})
	a.publishUI()
	tt.Frame()
	if _, ok := tt.Find("git change row b.go"); !ok {
		t.Fatalf("new change row missing: %q", tt.Texts())
	}
	for _, r := range tt.Remakes()[mark:] {
		if r.Remade() && (strings.Contains(r.At, "chat_tools_view.go") || strings.Contains(r.At, "git_panel_view.go")) {
			t.Fatalf("git status update remade sidebar %+v", r)
		}
	}
	first := cloneRGBA(tt.Image())
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	second := tt.Image()
	if diff := diffRGBARect(first, second, rect); diff != 0 {
		t.Fatalf("status update kept animating: %d pixels changed in sidebar after settling", diff)
	}
}

func TestChatGitHistoryRefreshKeepsSelectedCommitDiff(t *testing.T) {
	a, tt := chatGitFixture(t, true)
	commit := a.git.data.Log.Commits[0]
	a.git.selectedCommit = commit
	a.git.diffSeq = 3
	a.git.diffReq = gitDiffRequest{
		seq: 3, runID: a.git.req.runID, on: a.git.req.on, cwd: a.git.req.cwd, repo: a.git.req.repo,
		commit: commit.Hash, context: a.git.contextLines,
	}
	sections, err := buildGitCommitSections(git.Diff{Text: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) == 0 || sections[0].state == nil {
		t.Fatal("fixture commit diff has no state")
	}
	a.git.sections = sections
	a.git.diffLoaded = true
	a.publishUI()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	rect := chatToolsRect(t, tt)
	before := cloneRGBA(tt.Image())
	mark := len(tt.Remakes())

	next := a.git.data
	next.Status.Entries = append(next.Status.Entries, model.Entry{X: " ", Y: "A", Path: "other.go"})
	a.applyGitResult(a.git.seq, next)
	a.publishUI()
	tt.Frame()

	if len(a.git.sections) == 0 || a.git.sections[0].state != sections[0].state {
		t.Fatalf("selected commit diff was cleared or rebuilt: sections=%d", len(a.git.sections))
	}
	if a.git.diffLoading {
		t.Fatal("commit diff reloaded into a loading state")
	}
	if diff := diffRGBARect(before, tt.Image(), rect); diff != 0 {
		t.Fatalf("selected commit diff changed visually after status refresh: %d pixels", diff)
	}
	for _, r := range tt.Remakes()[mark:] {
		if r.Remade() && (strings.Contains(r.At, "chat_tools_view.go") || strings.Contains(r.At, "git_panel_view.go")) {
			t.Fatalf("status refresh remade commit diff: %+v", r)
		}
	}
}

func TestChatGitChangesRefreshKeepsSelectedFileDiff(t *testing.T) {
	a, tt := chatGitFixture(t, false)
	entry := a.git.data.Status.Entries[0]
	a.git.selectedPath = entry.Path
	a.git.diffSeq = 4
	a.git.diffReq = gitDiffRequest{
		seq: 4, runID: a.git.req.runID, on: a.git.req.on, cwd: a.git.req.cwd, repo: a.git.req.repo,
		entry: entry, context: a.git.contextLines,
	}
	fd := git.FileDiff{Path: entry.Path, Work: git.Diff{Text: "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-old\n+new\n"}}
	sections, err := buildGitDiffSections(fd)
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) == 0 || sections[0].state == nil {
		t.Fatal("fixture file diff has no state")
	}
	a.git.sections = sections
	a.git.diffLoaded = true
	a.publishUI()
	tt.Frame()
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	rect := chatToolsRect(t, tt)
	before := cloneRGBA(tt.Image())
	mark := len(tt.Remakes())

	next := a.git.data
	a.applyGitResult(a.git.seq, next)
	a.publishUI()
	tt.Frame()

	if len(a.git.sections) == 0 || a.git.sections[0].state != sections[0].state {
		t.Fatalf("selected file diff was cleared or rebuilt: sections=%d", len(a.git.sections))
	}
	if a.git.diffLoading {
		t.Fatal("selected file diff reloaded into a loading state")
	}
	if diff := diffRGBARect(before, tt.Image(), rect); diff != 0 {
		t.Fatalf("selected file diff changed visually after status refresh: %d pixels", diff)
	}
	for _, r := range tt.Remakes()[mark:] {
		if r.Remade() && (strings.Contains(r.At, "chat_tools_view.go") || strings.Contains(r.At, "git_panel_view.go")) {
			t.Fatalf("status refresh remade file diff: %+v", r)
		}
	}

	// A quiet refresh that returns the same patch must keep the existing
	// editor state instead of remounting the diff view.
	a.applyGitDiffResult(a.git.diffSeq, fd, "")
	a.publishUI()
	tt.Frame()
	if len(a.git.sections) == 0 || a.git.sections[0].state != sections[0].state {
		t.Fatal("same diff result replaced the diff editor state")
	}
	if diff := diffRGBARect(before, tt.Image(), rect); diff != 0 {
		t.Fatalf("same diff result changed pixels: %d", diff)
	}
}
