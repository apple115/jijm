package core

import (
	"strings"
	"testing"
)

func TestParsePatchHunksPreservesZeroAndContext(t *testing.T) {
	patch := strings.Join([]string{
		"--- a/new.go",
		"+++ b/new.go",
		"@@ -0,0 +1,2 @@",
		"+package p",
		"+func a() {}",
		"@@ -10,2 +0,0 @@",
		"-old1",
		"-old2",
		"@@ func foo()",
		"-before",
		"+after",
		"*** Add File: extra.go",
		"+package extra",
		"+const x = 1",
		"*** End Patch",
	}, "\n")
	hunks := ParsePatchHunks(patch)
	if len(hunks) != 4 {
		t.Fatalf("len(hunks) = %d, want 4: %+v", len(hunks), hunks)
	}
	if !hunks[0].HasRange || hunks[0].OldStart != 0 || hunks[0].OldLines != 0 || hunks[0].NewStart != 1 || hunks[0].NewLines != 2 {
		t.Fatalf("hunk 0 = %+v", hunks[0])
	}
	if !hunks[1].HasRange || hunks[1].OldStart != 10 || hunks[1].OldLines != 2 || hunks[1].NewStart != 0 || hunks[1].NewLines != 0 {
		t.Fatalf("hunk 1 = %+v", hunks[1])
	}
	if hunks[2].HasRange || len(hunks[2].Lines) != 2 {
		t.Fatalf("context hunk = %+v", hunks[2])
	}
	if hunks[3].HasRange || len(hunks[3].Lines) != 2 {
		t.Fatalf("add-file hunk = %+v", hunks[3])
	}
	added, deleted := CountPatchLines(patch)
	if added != 5 || deleted != 3 {
		t.Fatalf("counts = +%d -%d, want +5 -3", added, deleted)
	}
}

func TestUnifiedPatchAndLineDiffCounts(t *testing.T) {
	patch, added, deleted := UnifiedPatch("a.go", "one\ntwo\n", "one\nthree\nadded\n")
	if added != 2 || deleted != 1 || !strings.Contains(patch, "@@ -1,2 +1,3 @@") {
		t.Fatalf("patch=%s (+%d -%d)", patch, added, deleted)
	}
	a, d := LineDiffCounts("a\nb\n", "a\nc\nd\n")
	if a != 2 || d != 1 {
		t.Fatalf("LineDiffCounts = +%d -%d, want +2 -1", a, d)
	}
	if a, d = LineDiffCounts("a\nb\n", "a\nb"); a != 0 || d != 1 {
		t.Fatalf("trailing newline removed = +%d -%d, want +0 -1", a, d)
	}
	if a, d = LineDiffCounts("a\nb", "a\nb\n"); a != 1 || d != 0 {
		t.Fatalf("trailing newline added = +%d -%d, want +1 -0", a, d)
	}
}

func TestLineDiffCountsEmptySides(t *testing.T) {
	cases := []struct {
		oldText, newText string
		added, deleted   int
	}{
		{"", "", 0, 0},
		{"", "one\ntwo\n", 2, 0},
		{"one\ntwo\n", "", 0, 2},
		{"", "\n", 1, 0},
		{"\n", "", 0, 1},
	}
	for _, c := range cases {
		a, d := LineDiffCounts(c.oldText, c.newText)
		if a != c.added || d != c.deleted {
			t.Fatalf("LineDiffCounts(%q, %q) = +%d -%d, want +%d -%d", c.oldText, c.newText, a, d, c.added, c.deleted)
		}
	}
}
