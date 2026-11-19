package app

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"jijm/internal/claude"
	"jijm/internal/git"
	"jijm/internal/hc"
	"jijm/internal/review"
)

type reviewUIJob struct {
	task    review.Task
	events  chan claude.ReviewEvent
	done    chan struct{}
	cancels int
}

func (j *reviewUIJob) Task() review.Task                 { return j.task }
func (j *reviewUIJob) Events() <-chan claude.ReviewEvent { return j.events }
func (j *reviewUIJob) Done() <-chan struct{}             { return j.done }
func (j *reviewUIJob) Cancel()                           { j.cancels++ }

func reviewUIFixture(t *testing.T) (*App, *review.ReviewSnapshot, *review.Result) {
	t.Helper()
	a := gitWideFixture()
	a.active().meta.ProjectID = a.selectedProjectID
	a.active().meta.Model, a.active().meta.Effort = "fixture-model", "high"
	a.openGitReview()
	owner := a.git.review.owner
	owner.Repo, owner.Worktree = "/workspace/.git", "/workspace"
	old := "package p\nimport \"fmt\"\n" + strings.Repeat("// frozen context 中文\n", 97) + "func oldName() {}\n"
	next := "package p\nimport \"io\"\n" + strings.Repeat("// frozen context 中文\n", 97) + "func newName() {}\n"
	patch := "diff --git a/old.go b/new.go\nrename from old.go\nrename to new.go\n--- a/old.go\n+++ b/new.go\n@@ -1,3 +1,3 @@\n package p\n-import \"fmt\"\n+import \"io\"\n // frozen context 中文\n@@ -99,2 +99,2 @@\n // frozen context 中文\n-func oldName() {}\n+func newName() {}\n"
	snapshot := &review.ReviewSnapshot{ID: "ui-snapshot", Request: review.Request{Owner: owner, Mode: review.Workspace}, BaseSHA: strings.Repeat("a", 40), TargetSHA: "worktree", CapturedAt: time.Now(), Coverage: review.Coverage{Complete: true}, Files: []review.File{
		{ID: "renamed", Status: "R", Old: review.Version{Path: "old.go", Mode: "100644", Content: old, Hash: review.Hash(old), Complete: true}, New: review.Version{Path: "new.go", Mode: "100644", Content: next, Hash: review.Hash(next), Complete: true}, Patch: patch, PatchComplete: true, Hunks: []review.Hunk{{OldStart: 1, OldLines: 3, NewStart: 1, NewLines: 3}, {OldStart: 99, OldLines: 2, NewStart: 99, NewLines: 2}}},
		{ID: "deleted", Status: "D", Old: review.Version{Path: "deleted.txt", Content: "旧行\n", Hash: review.Hash("旧行\n"), Complete: true}, New: review.Version{Hash: review.Hash(""), Complete: true}, Patch: "diff --git a/deleted.txt b/deleted.txt\n--- a/deleted.txt\n+++ /dev/null\n@@ -1 +0,0 @@\n-旧行\n", PatchComplete: true, Hunks: []review.Hunk{{OldStart: 1, OldLines: 1}}},
	}}
	a.git.review.capturedRequest = snapshot.Request
	a.applyGitReviewSnapshot(a.git.review.generation, snapshot, nil)
	result := &review.Result{SchemaVersion: review.ResultSchemaVersion, Task: review.Task{ID: "ui-job", SnapshotID: snapshot.ID, Owner: owner, Generation: a.git.review.generation}, Explanations: []review.Explanation{}, Findings: []review.Finding{}, Evidence: []review.ResultEvidence{}, Coverage: review.ResultCoverage{Complete: true, ReviewedFileIDs: []string{"renamed", "deleted"}, Omitted: []review.Omission{}}, Errors: []review.AnalysisError{}, Limitations: []string{}}
	for i, side := range []review.Side{review.Old, review.New} {
		e, err := snapshot.Evidence("renamed", side, 100, 100)
		if err != nil {
			t.Fatal(err)
		}
		path := "new.go"
		if side == review.Old {
			path = "old.go"
		}
		result.Evidence = append(result.Evidence, review.ResultEvidence{EvidenceRef: e, Path: path, Hunk: 1})
		result.Findings = append(result.Findings, review.Finding{ID: fmt.Sprintf("finding-%d", i), Severity: "medium", Claim: fmt.Sprintf("风险 %d", i), Trigger: "输入为空", Impact: "操作失败", Verification: "unverified", EvidenceIDs: []string{e.ID}})
	}
	result.Explanations = append(result.Explanations, review.Explanation{ID: "explain", Title: "行为变化", Before: "旧行为", After: "新行为", EvidenceIDs: []string{result.Evidence[1].ID}})
	if err := review.ValidateResult(*snapshot, *result); err != nil {
		t.Fatal(err)
	}
	return a, snapshot, result
}

func reviewUITester(a *App, width float32) *ui.Tester {
	// The review page in the docked column: its width picks the narrow file
	// picker or the wide list and split.
	a.inspector.docked = true
	a.inspector.width = width
	return ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Width(width).FillHeight().Children(func() {
			a.gitPanelHeader(c)
			a.gitPanelBody(c)
		})
	}, 1800, 760)
}

func reviewClick(t *testing.T, tt *ui.Tester, id string) {
	t.Helper()
	if err := tt.Click(id); err != nil {
		t.Fatalf("click %s: %v; texts=%v", id, err, tt.Texts())
	}
}

func TestGitReviewUINativeEvidenceAndWidths(t *testing.T) {
	for _, width := range []float32{380, 480, 980} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			a, _, result := reviewUIFixture(t)
			a.git.review.result = result
			tt := reviewUITester(a, width)
			tt.Frame()
			if _, ok := tt.Find("review snapshot diff"); !ok {
				t.Fatalf("no diff: %v", tt.Texts())
			}
			if width < 720 {
				if _, ok := tt.Find("review file"); !ok {
					t.Fatal("narrow file picker missing")
				}
				if a.git.review.currentFile().diff.Layout != editor.DiffUnified {
					t.Fatal("narrow diff split")
				}
			} else if _, ok := tt.Find("review file navigation"); !ok {
				t.Fatal("wide file list missing")
			}
			for _, e := range result.Evidence {
				reviewClick(t, tt, "review view 问题")
				reviewClick(t, tt, "review evidence "+e.ID)
				d := a.git.review.currentFile().diff
				selected, ok := d.SelectedLines()
				wantSide := editor.DiffNew
				if e.Side == review.Old {
					wantSide = editor.DiffOld
				}
				if !ok || selected.Start != 4 || selected.Side != wantSide || d.CursorPos().Line != 4 {
					t.Fatalf("evidence navigation=%+v cursor=%+v", selected, d.CursorPos())
				}
				reviewClick(t, tt, "review back to source")
				if a.git.review.view != "问题" {
					t.Fatal("did not restore source tab")
				}
			}
			reviewClick(t, tt, "review view Diff")
			if width < 720 {
				reviewClick(t, tt, "review file")
			}
			reviewClick(t, tt, "review file deleted")
			if a.git.review.fileID != "deleted" {
				t.Fatal("file switch failed")
			}
			if width < 720 {
				reviewClick(t, tt, "review file")
			}
			reviewClick(t, tt, "review file renamed")
			if selected, ok := a.git.review.currentFile().diff.SelectedLines(); !ok || selected.Side != editor.DiffNew {
				t.Fatal("file switch lost selection")
			}
		})
	}
}

func TestGitReviewUILongResultsScrollAndReturn(t *testing.T) {
	a, _, result := reviewUIFixture(t)
	for i := 0; i < 40; i++ {
		result.Explanations = append(result.Explanations, review.Explanation{ID: fmt.Sprint(i), Title: fmt.Sprintf("讲解条目 %d", i), Before: strings.Repeat("旧行为 ", 20), After: strings.Repeat("新行为 ", 20), EvidenceIDs: []string{result.Evidence[1].ID}})
	}
	a.git.review.result = result
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "review view 讲解")
	r, ok := tt.Find("review explanations scroll")
	if !ok || r.H < 100 {
		t.Fatalf("scroll viewport=%+v", r)
	}
	tt.Scroll(r.X+r.W/2, r.Y+r.H/2, 0, 600)
	tt.Frame()
	position := a.git.review.scroll[1].Y
	if position <= 0 {
		t.Fatalf("long explanation did not scroll, max=%v", a.git.review.scroll[1].MaxY)
	}
	if !a.showGitReviewEvidence(result.Evidence[1].EvidenceRef) {
		t.Fatal(a.git.review.err)
	}
	tt.Frame()
	reviewClick(t, tt, "review back to source")
	if a.git.review.scroll[1].Y != position {
		t.Fatalf("source position lost: %v -> %v", position, a.git.review.scroll[1].Y)
	}
}

func TestGitReviewUIRelationsAndFrozenContext(t *testing.T) {
	a, snapshot, _ := reviewUIFixture(t)
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "review view 关系")
	if len(a.git.review.graph.Relations) != 2 {
		t.Fatalf("relations=%+v", a.git.review.graph)
	}
	for _, edge := range a.git.review.graph.Relations {
		reviewClick(t, tt, "review node "+edge.From)
		if a.git.review.fileID != "renamed" || a.git.review.view != "Diff" {
			t.Fatal("relation file node did not navigate")
		}
		reviewClick(t, tt, "review view 关系")
	}
	e := a.git.review.graph.Evidence[0]
	reviewClick(t, tt, "review evidence "+e.ID)
	if a.git.review.view != "Diff" || a.git.review.evidence.Side != e.Side {
		t.Fatal("relation evidence did not navigate")
	}
	contextRef, err := snapshot.Evidence("renamed", review.Old, 80, 81)
	if err != nil {
		t.Fatal(err)
	}
	if !a.showGitReviewEvidence(contextRef) {
		t.Fatal(a.git.review.err)
	}
	tt.Frame()
	source := a.git.review.source
	if source == nil || !source.ReadOnly || source.SelectedText() != "// frozen context 中文\n// frozen context 中文" || source.ScrollY() <= 0 {
		t.Fatalf("source not selected/scrolled: %+v", source)
	}
	if _, ok := tt.Find("review snapshot source"); !ok {
		t.Fatal("frozen source missing")
	}
	reviewClick(t, tt, "review return patch")
	if a.git.review.source != nil {
		t.Fatal("did not return to patch")
	}
}

func TestGitReviewUIExplicitAnalysisCancelAndLateIsolation(t *testing.T) {
	a, snapshot, result := reviewUIFixture(t)
	var jobs []*reviewUIJob
	old := startGitReviewJob
	startGitReviewJob = func(ctx context.Context, req claude.ReviewRequest, opts claude.ReviewOptions) (gitReviewJob, error) {
		if opts.Model != "fixture-model" || opts.Effort != "high" || req.Snapshot.ID != snapshot.ID {
			t.Fatalf("analysis input=%+v opts=%+v", req.Task, opts)
		}
		j := &reviewUIJob{task: req.Task, events: make(chan claude.ReviewEvent), done: make(chan struct{})}
		jobs = append(jobs, j)
		return j, nil
	}
	t.Cleanup(func() {
		startGitReviewJob = old
		for _, j := range jobs {
			close(j.events)
			close(j.done)
		}
	})
	tt := reviewUITester(a, 380)
	tt.Frame()
	if len(jobs) != 0 {
		t.Fatal("analysis auto-started")
	}
	reviewClick(t, tt, "analyze review")
	a.startGitReviewAnalysis()
	if len(jobs) != 1 {
		t.Fatal("duplicate start")
	}
	first := jobs[0]
	reviewClick(t, tt, "cancel review analysis")
	if first.cancels != 1 || a.git.review.status != "canceling" {
		t.Fatal("cancel did not stay pending")
	}
	result.Task = first.task
	a.applyGitReviewEvent(claude.ReviewEvent{Task: first.task, Status: "completed", Result: result})
	if a.git.review.result != nil || a.git.review.status != "canceled" {
		t.Fatal("late completion after cancel installed")
	}
	tt.Frame()
	reviewClick(t, tt, "analyze review")
	second := jobs[1]
	a.projects = append(a.projects, Project{ID: "other", Machine: "box", Path: "/other"})
	a.selectedProjectID = "other"
	a.active().meta.ProjectID = "other"
	a.syncGitPanel()
	if a.git.review.open || second.cancels != 1 {
		t.Fatal("project switch did not isolate/cancel")
	}
	result.Task = second.task
	a.applyGitReviewEvent(claude.ReviewEvent{Task: second.task, Status: "completed", Result: result})
	if a.git.review.result != nil {
		t.Fatal("other-project late result applied")
	}
}

func TestGitReviewUITaskAllFieldsAndDraftPreservation(t *testing.T) {
	a, _, result := reviewUIFixture(t)
	s := &a.git.review
	s.task = result.Task
	j := &reviewUIJob{task: result.Task}
	s.job = j
	for _, mutate := range []func(*review.Task){
		func(x *review.Task) { x.ID += "old" }, func(x *review.Task) { x.SnapshotID += "old" }, func(x *review.Task) { x.Generation++ },
		func(x *review.Task) { x.Owner.ProjectID += "old" }, func(x *review.Task) { x.Owner.ChatID += "old" }, func(x *review.Task) { x.Owner.Machine += "old" }, func(x *review.Task) { x.Owner.Repo += "old" }, func(x *review.Task) { x.Owner.Worktree += "old" },
	} {
		task := result.Task
		mutate(&task)
		a.applyGitReviewEvent(claude.ReviewEvent{Task: task, Status: "completed", Result: result})
		if s.result != nil || s.job != j {
			t.Fatal("mismatched task applied")
		}
	}
	a.applyGitReviewEvent(claude.ReviewEvent{Task: result.Task, Status: "completed", Result: result})
	if s.result != result {
		t.Fatalf("valid result not applied: %s", s.err)
	}
	a.draft = "保留草稿 中文"
	a.draftImages = []ChatImage{{}}
	chat := a.active()
	chat.images = []ChatImage{{}}
	chat.pending = []pendingTurn{{text: "already queued"}}
	chat.orchQueued = 3
	images, queue := append([]ChatImage(nil), a.draftImages...), append([]pendingTurn(nil), chat.pending...)
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "review view 问题")
	for _, f := range result.Findings {
		reviewClick(t, tt, "review finding "+f.ID)
	}
	reviewClick(t, tt, "review append draft")
	if !strings.HasPrefix(a.draft, "保留草稿 中文\n\n") || !strings.Contains(a.draft, "风险 0") || !strings.Contains(a.draft, "风险 1") || chat.draft != a.draft {
		t.Fatalf("draft=%s", a.draft)
	}
	if !reflect.DeepEqual(a.draftImages, images) || !reflect.DeepEqual(chat.pending, queue) || chat.orchQueued != 3 || chat.sending || chat.orch != nil || len(chat.items) != 0 {
		t.Fatal("draft action changed images/queue or sent a turn")
	}
	before := a.draft
	a.chats = nil
	tt.Frame()
	if a.appendGitReviewDraft() || a.draft != before {
		t.Fatal("lost owner accepted draft")
	}
}

func TestGitReviewUIDiscardsCrossProjectLateCaptureAndFreshness(t *testing.T) {
	// A project switch closes the review and bumps its generation. Capture and
	// freshness callbacks that were already in flight must not land in the new
	// project's state.
	a, snapshot, _ := reviewUIFixture(t)
	a.hc = &hc.Client{}
	callbacks := make(chan func(), 2)
	a.post = func(fn func()) { callbacks <- fn }
	started, release := make(chan struct{}), make(chan struct{})
	oldCapture, oldSave := captureGitReviewSnapshot, saveGitReviewSnapshot
	captureGitReviewSnapshot = func(context.Context, execCaller, gitRequest, review.Request) (*review.ReviewSnapshot, error) {
		close(started)
		<-release
		late := *snapshot
		late.ID = "late-snapshot"
		return &late, nil
	}
	saveGitReviewSnapshot = func(*review.ReviewSnapshot) error { return nil }
	t.Cleanup(func() { captureGitReviewSnapshot, saveGitReviewSnapshot = oldCapture, oldSave })
	a.captureGitReview()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("capture did not start")
	}
	a.projects = append(a.projects, Project{ID: "other", Machine: "box", Path: "/other"})
	a.selectedProjectID = "other"
	a.active().meta.ProjectID = "other"
	a.syncGitReview()
	close(release)
	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(time.Second):
		t.Fatal("late capture not posted")
	}
	if a.git.review.open || a.git.review.loading || a.git.review.snapshot != snapshot || a.git.review.err != "" {
		t.Fatalf("cross-project capture landed: open=%v loading=%v snapshot=%v err=%q",
			a.git.review.open, a.git.review.loading, a.git.review.snapshot, a.git.review.err)
	}

	a, snapshot, _ = reviewUIFixture(t)
	a.hc = &hc.Client{}
	callbacks = make(chan func(), 2)
	a.post = func(fn func()) { callbacks <- fn }
	checkStarted, checkRelease := make(chan struct{}), make(chan struct{})
	oldCheck := checkGitReviewSnapshot
	checkGitReviewSnapshot = func(context.Context, execCaller, *review.ReviewSnapshot) (git.ReviewFreshness, error) {
		close(checkStarted)
		<-checkRelease
		return git.ReviewStale, nil
	}
	t.Cleanup(func() { checkGitReviewSnapshot = oldCheck })
	a.checkGitReview()
	select {
	case <-checkStarted:
	case <-time.After(time.Second):
		t.Fatal("freshness check did not start")
	}
	a.projects = append(a.projects, Project{ID: "other", Machine: "box", Path: "/other"})
	a.selectedProjectID = "other"
	a.active().meta.ProjectID = "other"
	a.syncGitReview()
	close(checkRelease)
	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(time.Second):
		t.Fatal("late freshness not posted")
	}
	if a.git.review.freshness != git.ReviewCurrent || a.git.review.checking || a.git.review.freshErr != "" || a.git.review.snapshot != snapshot {
		t.Fatalf("cross-project freshness landed: freshness=%s checking=%v err=%q snapshot=%v",
			a.git.review.freshness, a.git.review.checking, a.git.review.freshErr, a.git.review.snapshot)
	}
}

func TestGitReviewUIDraftAppendOnlyTouchesOwningChat(t *testing.T) {
	a, snapshot, result := reviewUIFixture(t)
	active := a.active()
	owner := result.Task.Owner
	other := newChatState("other", owner.ProjectID)
	a.chats = append(a.chats, other)
	snapshot.Request.Owner.ChatID = other.meta.ID
	result.Task.Owner.ChatID = other.meta.ID
	s := &a.git.review
	s.result = result
	for _, f := range result.Findings {
		s.selected[f.ID] = true
	}
	a.draft = "当前草稿 中文"
	a.draftImages = []ChatImage{{}}
	active.draft = a.draft
	active.images = []ChatImage{{}}
	active.pending = []pendingTurn{{text: "active queue"}}
	active.orchQueued = 2
	other.draft = "所属聊天草稿"
	other.images = []ChatImage{{}}
	other.pending = []pendingTurn{{text: "other queue"}}
	other.orchQueued = 1
	images := append([]ChatImage(nil), a.draftImages...)
	activeImages := append([]ChatImage(nil), active.images...)
	queue := append([]pendingTurn(nil), active.pending...)
	otherImages := append([]ChatImage(nil), other.images...)
	otherQueue := append([]pendingTurn(nil), other.pending...)
	if !a.appendGitReviewDraft() {
		t.Fatalf("draft append failed: %s", s.notice)
	}
	if !strings.HasPrefix(other.draft, "所属聊天草稿\n\n") || !strings.Contains(other.draft, "风险 0") || !strings.Contains(other.draft, "风险 1") {
		t.Fatalf("owning chat draft=%q", other.draft)
	}
	if a.draft != "当前草稿 中文" || active.draft != "当前草稿 中文" {
		t.Fatalf("active draft changed: app=%q chat=%q", a.draft, active.draft)
	}
	if !reflect.DeepEqual(a.draftImages, images) || !reflect.DeepEqual(active.images, activeImages) ||
		!reflect.DeepEqual(active.pending, queue) || active.orchQueued != 2 || active.sending || active.orch != nil || len(active.items) != 0 {
		t.Fatal("draft append touched the active chat or sent a turn")
	}
	if !reflect.DeepEqual(other.images, otherImages) || !reflect.DeepEqual(other.pending, otherQueue) || other.orchQueued != 1 || other.sending || other.orch != nil {
		t.Fatal("draft append changed the owning chat images/queue")
	}
}

func TestGitReviewUIScopeCaptureRefreshAndLateCapture(t *testing.T) {
	a, snapshot, _ := reviewUIFixture(t)
	a.closeGitReview()
	tt := reviewUITester(a, 380)
	reviewClick(t, tt, "open git review")
	reviewClick(t, tt, "review scope")
	reviewClick(t, tt, "review comparison")
	reviewClick(t, tt, gitReviewModeLabel(review.Range))
	reviewClick(t, tt, "review base")
	reviewClick(t, tt, "review base root123")
	reviewClick(t, tt, "review target")
	reviewClick(t, tt, "review target merge123456")
	reviewClick(t, tt, "review merge base")
	if got := a.git.review.request; got.Mode != review.Range || got.Base != "root123" || got.Target != "merge123456" || !got.MergeBase {
		t.Fatalf("scope=%+v", got)
	}
	old := captureGitReviewSnapshot
	requests := make(chan review.Request, 1)
	callbacks := make(chan func(), 2)
	release := make(chan struct{})
	captureGitReviewSnapshot = func(ctx context.Context, caller execCaller, target gitRequest, req review.Request) (*review.ReviewSnapshot, error) {
		requests <- req
		<-release
		return snapshot, nil
	}
	t.Cleanup(func() { captureGitReviewSnapshot = old })
	a.post = func(fn func()) { callbacks <- fn }
	a.hc = &hc.Client{}
	reviewClick(t, tt, "capture review")
	select {
	case req := <-requests:
		if req.Base != "root123" {
			t.Fatal("wrong range")
		}
	case <-time.After(time.Second):
		t.Fatal("capture did not start")
	}
	if a.git.review.snapshot != snapshot {
		t.Fatal("refresh discarded previous snapshot")
	}
	a.closeGitReview()
	close(release)
	select {
	case fn := <-callbacks:
		fn()
	case <-time.After(time.Second):
		t.Fatal("capture did not return")
	}
	if a.git.review.open || a.git.review.snapshot != snapshot {
		t.Fatal("closed capture changed state")
	}
}
