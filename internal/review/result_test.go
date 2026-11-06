package review

import (
	"encoding/json"
	"strings"
	"testing"
)

func resultFixture(t *testing.T) (ReviewSnapshot, Result) {
	t.Helper()
	owner := Owner{ProjectID: "project", ChatID: "chat", Machine: "remote", Repo: "/repo", Worktree: "/repo"}
	old, next := "old\nvalue\n", "new\nvalue\n"
	snapshot := ReviewSnapshot{ID: "snapshot", Request: Request{Owner: owner, Mode: Workspace}, Coverage: Coverage{Complete: true}, Files: []File{{
		ID: "file", Status: "R", Old: Version{Path: "old.go", Content: old, Hash: Hash(old), Complete: true},
		New: Version{Path: "new.go", Content: next, Hash: Hash(next), Complete: true}, PatchComplete: true,
		Hunks: []Hunk{{OldStart: 1, OldLines: 2, NewStart: 1, NewLines: 2}},
	}}}
	ref, err := snapshot.Evidence("file", Old, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	result := Result{
		SchemaVersion: ResultSchemaVersion, Task: Task{ID: "review", SnapshotID: snapshot.ID, Owner: owner, Generation: 1},
		Explanations: []Explanation{{ID: "explain", Title: "Behavior", Before: "old", After: "new", EvidenceIDs: []string{ref.ID}}},
		Findings:     []Finding{{ID: "finding", Severity: "medium", Claim: "Claim", Trigger: "Trigger", Impact: "Impact", Verification: "unverified", EvidenceIDs: []string{ref.ID}}},
		Evidence:     []ResultEvidence{{EvidenceRef: ref, Path: "old.go", Hunk: 0}},
		Coverage:     ResultCoverage{Complete: true, ReviewedFileIDs: []string{"file"}, Omitted: []Omission{}}, Errors: []AnalysisError{}, Limitations: []string{},
	}
	return snapshot, result
}

func TestReviewResultEvidenceAndIdentity(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(*ReviewSnapshot, *Result)
	}{
		{"other snapshot", func(_ *ReviewSnapshot, r *Result) { r.Task.SnapshotID = "other" }},
		{"other project", func(_ *ReviewSnapshot, r *Result) { r.Task.Owner.ProjectID = "other" }},
		{"other machine", func(_ *ReviewSnapshot, r *Result) { r.Task.Owner.Machine = "other" }},
		{"other repo", func(_ *ReviewSnapshot, r *Result) { r.Task.Owner.Repo = "/other" }},
		{"other evidence snapshot", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].SnapshotID = "other" }},
		{"other comparison", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].ComparisonPart = Staged }},
		{"rename wrong path", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].Path = "new.go" }},
		{"wrong side", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].Side = New }},
		{"beyond source", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].EndLine = 3 }},
		{"wrong content", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].ContentHash = "wrong" }},
		{"wrong excerpt", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].ExcerptHash = "wrong" }},
		{"wrong hunk", func(_ *ReviewSnapshot, r *Result) { r.Evidence[0].Hunk = 2 }},
		{"outside hunk", func(s *ReviewSnapshot, _ *Result) { s.Files[0].Hunks[0].OldStart = 2 }},
		{"binary", func(s *ReviewSnapshot, _ *Result) { s.Files[0].Old.Binary = true }},
		{"incomplete", func(s *ReviewSnapshot, _ *Result) { s.Files[0].Old.Complete = false }},
		{"unlocated finding", func(_ *ReviewSnapshot, r *Result) { r.Findings[0].EvidenceIDs = nil }},
		{"unknown evidence", func(_ *ReviewSnapshot, r *Result) { r.Explanations[0].EvidenceIDs = []string{"missing"} }},
		{"claims reproduced", func(_ *ReviewSnapshot, r *Result) { r.Findings[0].Verification = "reproduced" }},
		{"missing trigger", func(_ *ReviewSnapshot, r *Result) { r.Findings[0].Trigger = "" }},
		{"missing errors", func(_ *ReviewSnapshot, r *Result) { r.Errors = nil }},
		{"duplicate ID", func(_ *ReviewSnapshot, r *Result) { r.Findings[0].ID = r.Explanations[0].ID }},
		{"missing coverage file", func(_ *ReviewSnapshot, r *Result) { r.Coverage.ReviewedFileIDs = []string{} }},
		{"unknown coverage file", func(_ *ReviewSnapshot, r *Result) { r.Coverage.ReviewedFileIDs = []string{"other"} }},
		{"partial claimed complete", func(s *ReviewSnapshot, _ *Result) { s.Coverage.Complete = false }},
		{"lost collection omission", func(s *ReviewSnapshot, r *Result) {
			s.Coverage.Complete, r.Coverage.Complete = false, false
			s.Coverage.Omitted = []Omission{{Reason: "file enumeration limit"}}
		}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			snapshot, result := resultFixture(t)
			if err := ValidateResult(snapshot, result); err != nil {
				t.Fatalf("valid fixture: %v", err)
			}
			test.mutate(&snapshot, &result)
			if err := ValidateResult(snapshot, result); err == nil {
				t.Fatal("invalid result accepted")
			}
		})
	}
}

func TestReviewResultDeletionAndPartialCoverage(t *testing.T) {
	snapshot, result := resultFixture(t)
	snapshot.Files[0].New = Version{Content: "", Hash: Hash(""), Complete: true}
	snapshot.Files[0].Status = "D"
	snapshot.Files[0].Hunks[0].NewLines = 0
	if err := ValidateResult(snapshot, result); err != nil {
		t.Fatalf("deleted-file old evidence rejected: %v", err)
	}
	snapshot.Coverage = Coverage{Omitted: []Omission{{Reason: "enumeration limit"}}}
	result.Coverage.Complete = false
	result.Coverage.Omitted = []Omission{{Reason: "enumeration limit"}}
	result.Limitations = []string{"Only captured files were analyzed"}
	if err := ValidateResult(snapshot, result); err != nil {
		t.Fatalf("honest partial coverage rejected: %v", err)
	}
}

func TestReviewResultDecodeBoundedSchema(t *testing.T) {
	snapshot, result := resultFixture(t)
	raw, _ := json.Marshal(result)
	decoded, err := DecodeResult(raw)
	if err != nil || ValidateResult(snapshot, decoded) != nil {
		t.Fatalf("round trip: %v", err)
	}
	for _, raw := range [][]byte{
		[]byte(`{"schemaVersion":1,"commands":["rm"]}`),
		[]byte(`{} {}`),
		[]byte(strings.Repeat(" ", MaxResultBytes+1)),
		[]byte(`{"findings":`),
	} {
		if _, err := DecodeResult(raw); err == nil {
			t.Fatal("invalid schema decoded")
		}
	}
}
