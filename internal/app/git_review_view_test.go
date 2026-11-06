package app

import "testing"

func TestGitReviewUIDisplayLimitVersusOmission(t *testing.T) {
	a, snapshot, _ := reviewUIFixture(t)
	f := &snapshot.Files[0]
	f.PatchComplete, f.PatchOmission = false, "patch display truncated"
	tt := reviewUITester(a, 380)
	tt.Frame()
	if !tt.HasText("显示限制：patch display truncated") {
		t.Fatalf("display limit missing: %q", tt.Texts())
	}
	if tt.HasText("未完整覆盖") {
		t.Fatalf("display limit reported as omitted content: %q", tt.Texts())
	}
	f.Omission = "unresolved conflict"
	f.Old.Omission = "unresolved conflict"
	f.New.Omission = "unresolved conflict"
	tt.Frame()
	if !tt.HasText("未完整覆盖：unresolved conflict") {
		t.Fatalf("omission missing: %q", tt.Texts())
	}
	if tt.HasText("显示限制：") {
		t.Fatalf("omitted content also shown as display-limited: %q", tt.Texts())
	}
}
