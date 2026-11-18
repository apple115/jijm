package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/review"
)

func reviewFixture(t *testing.T) (ReviewRequest, review.Result) {
	t.Helper()
	owner := review.Owner{ProjectID: "project", ChatID: "chat", Machine: "remote", Repo: "/captured/repo", Worktree: "/captured/repo"}
	content := "frozen\n"
	snapshot := review.ReviewSnapshot{ID: "snapshot", Request: review.Request{Owner: owner, Mode: review.Workspace}, Files: []review.File{{
		ID: "file", Old: review.Version{Path: "file.go", Content: content, Hash: review.Hash(content), Complete: true},
		New: review.Version{Path: "file.go", Content: content, Hash: review.Hash(content), Complete: true}, PatchComplete: true,
		Hunks: []review.Hunk{{OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 1}},
	}}, Coverage: review.Coverage{Complete: true}}
	task := review.Task{ID: "review", SnapshotID: snapshot.ID, Owner: owner, Generation: 1}
	ref, err := snapshot.Evidence("file", review.New, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	result := review.Result{
		SchemaVersion: 1, Task: task,
		Explanations: []review.Explanation{{ID: "explanation", Title: "Behavior", Before: "Before", After: "After", EvidenceIDs: []string{ref.ID}}},
		Findings:     []review.Finding{}, Evidence: []review.ResultEvidence{{EvidenceRef: ref, Path: "file.go", Hunk: 0}},
		Coverage: review.ResultCoverage{Complete: true, ReviewedFileIDs: []string{"file"}, Omitted: []review.Omission{}},
		Errors:   []review.AnalysisError{}, Limitations: []string{},
	}
	return ReviewRequest{Task: task, Snapshot: snapshot}, result
}

func reviewFrame(t *testing.T, task review.Task, result review.Result) string {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "result", "task": task, "result": result})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The configured "node" is /bin/sh and review.mjs is an inert shell fixture.
// It cannot import a real SDK, inspect credentials, or contact an AI service.
func startFakeReview(t *testing.T, request ReviewRequest, body string, timeout time.Duration) *ReviewJob {
	t.Helper()
	return startFakeReviewWith(t, request, body, ReviewOptions{Timeout: timeout}, "")
}

// startFakeReviewWith additionally controls the review options and the
// settings.json the sidecar environment is built from.
func startFakeReviewWith(t *testing.T, request ReviewRequest, body string, opts ReviewOptions, settings string) *ReviewJob {
	t.Helper()
	directory := t.TempDir()
	main := filepath.Join(directory, "main.mjs")
	if err := os.WriteFile(main, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "review.mjs"), []byte("#!/bin/sh\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	if settings != "" {
		if err := os.WriteFile(filepath.Join(directory, "settings.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("JIJM_NODE", "/bin/sh")
	t.Setenv("JIJM_SIDECAR", main)
	t.Setenv("CLAUDE_CONFIG_DIR", directory)
	job, err := StartReview(context.Background(), request, opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		job.Cancel()
		select {
		case <-job.Done():
		case <-time.After(5 * time.Second):
			t.Error("fake review process was not reaped")
		}
	})
	return job
}

func finishFakeReview(t *testing.T, job *ReviewJob) ReviewEvent {
	t.Helper()
	var events []ReviewEvent
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, ok := <-job.Events():
			if !ok {
				if len(events) != 2 || events[0].Status != "running" {
					t.Fatalf("expected running and one terminal event: %+v", events)
				}
				for _, event := range events {
					if event.Task != job.Task() {
						t.Fatal("event escaped its task identity")
					}
				}
				return events[1]
			}
			events = append(events, event)
		case <-deadline:
			t.Fatal("review event stream did not terminate")
		}
	}
}

func shellQuote(text string) string {
	return "'" + strings.ReplaceAll(text, "'", "'\"'\"'") + "'"
}

func TestReviewStartUsesInheritedEffort(t *testing.T) {
	request, result := reviewFixture(t)
	for _, test := range []struct {
		name      string
		explicit  string
		inherited string
		want      string
	}{
		{name: "inherited", inherited: "xhigh", want: "xhigh"},
		{name: "explicit wins", explicit: "low", inherited: "xhigh", want: "low"},
		{name: "none"},
	} {
		t.Run(test.name, func(t *testing.T) {
			capture := filepath.Join(t.TempDir(), "start.json")
			settings := "{}"
			if test.inherited != "" {
				settings = `{"env":{"CLAUDE_CODE_EFFORT_LEVEL":"` + test.inherited + `"}}`
			}
			body := "IFS= read -r input\nprintf '%s\\n' \"$input\" > " + shellQuote(capture) +
				"\nprintf '%s\\n' " + shellQuote(reviewFrame(t, request.Task, result)) + "\n"
			job := startFakeReviewWith(t, request, body, ReviewOptions{Timeout: 3 * time.Second, Effort: test.explicit}, settings)
			if final := finishFakeReview(t, job); final.Status != "completed" {
				t.Fatalf("review failed: %+v", final)
			}
			raw, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			var start struct {
				Effort string `json:"effort"`
			}
			if err := json.Unmarshal(raw, &start); err != nil {
				t.Fatalf("start frame %q: %v", raw, err)
			}
			if start.Effort != test.want {
				t.Fatalf("start effort = %q, want %q", start.Effort, test.want)
			}
		})
	}
}

func TestReviewJobFreezesInputAndValidatesSuccess(t *testing.T) {
	request, result := reviewFixture(t)
	frame := reviewFrame(t, request.Task, result)
	job := startFakeReview(t, request, "IFS= read -r input\nprintf '%s\\n' "+shellQuote(frame)+"\n", 3*time.Second)
	request.Snapshot.Files[0].New.Content = "live file changed\n"
	request.Snapshot.Files[0].Hunks[0].NewStart = 999
	final := finishFakeReview(t, job)
	if final.Status != "completed" || final.Result == nil || final.Error != "" {
		t.Fatalf("frozen result: %+v", final)
	}
	<-job.Done()
	if job.cmd.Dir == request.Snapshot.Request.Owner.Repo || filepath.Base(job.cmd.Dir) == "sidecar" {
		t.Fatal("review used a live repository working directory")
	}
	if _, err := os.Stat(job.cmd.Dir); !os.IsNotExist(err) {
		t.Fatalf("review isolation directory was not cleaned: %v", err)
	}
}

func TestReviewJobRejectsCrossTaskAndInvalidResult(t *testing.T) {
	for _, test := range []struct {
		name   string
		mutate func(*review.Task, *review.Result)
	}{
		{"task", func(task *review.Task, _ *review.Result) { task.ID = "other" }},
		{"generation", func(task *review.Task, _ *review.Result) { task.Generation++ }},
		{"snapshot", func(task *review.Task, _ *review.Result) { task.SnapshotID = "other" }},
		{"project", func(task *review.Task, _ *review.Result) { task.Owner.ProjectID = "other" }},
		{"machine", func(task *review.Task, _ *review.Result) { task.Owner.Machine = "other" }},
		{"repo", func(task *review.Task, _ *review.Result) { task.Owner.Repo = "/other" }},
		{"result identity", func(_ *review.Task, result *review.Result) { result.Task.Generation++ }},
		{"evidence", func(_ *review.Task, result *review.Result) { result.Evidence[0].EndLine = 99 }},
		{"incomplete", func(_ *review.Task, result *review.Result) { result.Errors = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			request, result := reviewFixture(t)
			task := request.Task
			test.mutate(&task, &result)
			frame := reviewFrame(t, task, result)
			job := startFakeReview(t, request, "IFS= read -r input\nprintf '%s\\n' "+shellQuote(frame)+"\n", 3*time.Second)
			final := finishFakeReview(t, job)
			if final.Status != "failed" || final.Result != nil || final.Error == "" {
				t.Fatalf("invalid response accepted: %+v", final)
			}
		})
	}
}

func TestReviewJobErrorsAndBounds(t *testing.T) {
	request, result := reviewFixture(t)
	frame := reviewFrame(t, request.Task, result)
	failure, _ := json.Marshal(map[string]any{"type": "error", "task": request.Task, "error": "Review authentication unavailable"})
	for _, test := range []struct{ name, body, contains string }{
		{"auth", "printf '%s\\n' " + shellQuote(string(failure)), "authentication unavailable"},
		{"missing result", "exit 0", "without a result"},
		{"exit", "exit 7", "exited"},
		{"malformed", "printf '%s\\n' broken", "protocol"},
		{"duplicate", "printf '%s\\n' " + shellQuote(frame) + " " + shellQuote(frame), "multiple terminal"},
		{"trailing data", "printf '%s\\n' " + shellQuote(frame+" {}"), "trailing data"},
		{"oversized", "dd if=/dev/zero bs=2048 count=520 2>/dev/null | tr '\\000' x", "protocol read failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			job := startFakeReview(t, request, "IFS= read -r input\n"+test.body+"\n", 3*time.Second)
			final := finishFakeReview(t, job)
			if final.Status != "failed" || final.Result != nil || !strings.Contains(final.Error, test.contains) {
				t.Fatalf("failure: %+v", final)
			}
		})
	}
}

func TestReviewJobCancellationDiscardsLateResult(t *testing.T) {
	request, result := reviewFixture(t)
	frame := reviewFrame(t, request.Task, result)
	// A fixture-owned marker ensures TERM arrives after the trap is installed.
	ready := filepath.Join(t.TempDir(), "ready")
	late := filepath.Join(t.TempDir(), "late")
	body := "trap " + shellQuote("printf '%s\\n' "+shellQuote(frame)+"; : > "+shellQuote(late)+"; exit 0") + " TERM\nIFS= read -r input\n: > " + shellQuote(ready) + "\nwhile :; do IFS= read -r ignored; done\n"
	job := startFakeReview(t, request, body, 3*time.Second)
	waitReviewMarker(t, ready)
	job.Cancel()
	job.Cancel()
	final := finishFakeReview(t, job)
	if final.Status != "canceled" || final.Result != nil {
		t.Fatalf("late result escaped cancellation: %+v", final)
	}
	if _, err := os.Stat(late); err != nil {
		t.Fatalf("fixture did not emit its late result: %v", err)
	}
}

func waitReviewMarker(t *testing.T, marker string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("fixture did not become ready")
}

func TestReviewJobTimeoutAndUnresponsiveStdin(t *testing.T) {
	request, _ := reviewFixture(t)
	// An uncooperative child never consumes the large start frame and ignores
	// TERM. The process-group fallback must unblock both stdout and the writer.
	content := strings.Repeat("fixture\n", 80000)
	request.Snapshot.Files[0].New.Content = content
	request.Snapshot.Files[0].New.Hash = review.Hash(content)
	job := startFakeReview(t, request, "trap '' TERM\nwhile :; do sleep 10; done\n", 80*time.Millisecond)
	final := finishFakeReview(t, job)
	if final.Status != "failed" || final.Result != nil || !strings.Contains(final.Error, "timed out") {
		t.Fatalf("timeout: %+v", final)
	}
}

func TestReviewInputValidationAndEnvironment(t *testing.T) {
	request, _ := reviewFixture(t)
	for _, mode := range []review.Mode{review.Workspace, review.Staged, review.Commit, review.Range} {
		request.Snapshot.Request.Mode = mode
		if err := validateReviewRequest(request); err != nil {
			t.Fatal(err)
		}
	}
	request.Snapshot.Request.Mode = review.Mode("unknown")
	if err := validateReviewRequest(request); err == nil {
		t.Fatal("unknown mode accepted")
	}
	request, _ = reviewFixture(t)
	request.Task.Owner.ProjectID = "other"
	if err := validateReviewRequest(request); err == nil {
		t.Fatal("different project accepted")
	}
	got := reviewEnvironment([]string{"ANTHROPIC_AUTH_TOKEN=fixture", "PATH=/bin", "HC_TERMINAL=t1", "NODE_OPTIONS=--import injected", "NODE_PATH=injected", "CLAUDE_CODE_FORCE_SESSION_PERSISTENCE=1", "CLAUDE_CODE_RESUME_INTERRUPTED_TURN=1", "CLAUDECODE=1"})
	if strings.Join(got, "\n") != "ANTHROPIC_AUTH_TOKEN=fixture\nPATH=/bin" {
		t.Fatalf("inherited unsafe controls: %v", got)
	}
}

func TestReviewJobPopulatesEvidenceHashesFromRawStructuredOutput(t *testing.T) {
	request, _ := reviewFixture(t)
	request.Snapshot.Request.Mode = review.Range
	request.Snapshot.Request.Base = "oldsha"
	request.Snapshot.Request.Target = "newsha"

	rawOutput := map[string]any{
		"snapshotID": request.Snapshot.ID,
		"explanations": []map[string]any{{
			"id": "explanation", "title": "Behavior", "before": "Before", "after": "After",
			"evidenceIDs": []string{"ev-1"},
		}},
		"findings": []map[string]any{},
		"evidence": []map[string]any{{
			"id": "ev-1", "snapshotID": request.Snapshot.ID, "fileID": "file",
			"path": "file.go", "side": "new", "startLine": 1, "endLine": 1, "hunk": 0,
		}},
		"coverage": map[string]any{
			"complete": true, "reviewedFileIDs": []string{"file"}, "omitted": []map[string]any{},
		},
		"errors":      []map[string]any{},
		"limitations": []string{},
	}
	frameBytes, err := json.Marshal(map[string]any{
		"type":   "result",
		"task":   request.Task,
		"result": rawOutput,
	})
	if err != nil {
		t.Fatal(err)
	}
	job := startFakeReview(t, request, "IFS= read -r input\nprintf '%s\\n' "+shellQuote(string(frameBytes))+"\n", 3*time.Second)
	final := finishFakeReview(t, job)
	if final.Status != "completed" || final.Result == nil {
		t.Fatalf("raw structured_output failed: %+v", final)
	}
	if len(final.Result.Evidence) != 1 {
		t.Fatalf("evidence = %+v", final.Result.Evidence)
	}
	ev := final.Result.Evidence[0]
	if ev.ComparisonPart != review.Range {
		t.Fatalf("comparisonPart = %q, want %q", ev.ComparisonPart, review.Range)
	}
	if ev.ContentHash != review.Hash("frozen\n") || ev.ExcerptHash != review.Hash("frozen") {
		t.Fatalf("hashes = (%q, %q), want (%q, %q)", ev.ContentHash, ev.ExcerptHash, review.Hash("frozen\n"), review.Hash("frozen"))
	}
	if err := review.ValidateResult(request.Snapshot, *final.Result); err != nil {
		t.Fatalf("ValidateResult failed on populated result: %v", err)
	}
}
