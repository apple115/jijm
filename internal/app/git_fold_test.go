package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

const appVendoredPatch = `diff --git a/vendor/lib.min.js b/vendor/lib.min.js
index 111..222 100644
--- a/vendor/lib.min.js
+++ b/vendor/lib.min.js
@@ -1,2 +1,2 @@
 one
-two
+added
`

const appRenamedPatch = `diff --git a/old.txt b/new.txt
similarity index 90%
rename from old.txt
rename to new.txt
--- a/old.txt
+++ b/new.txt
@@ -1 +1 @@
-old
+new
`

func TestGitDiffSectionsCarryFoldMarks(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Staged: git.Diff{Text: appVendoredPatch},
		Folds:  map[string]string{"vendor/lib.min.js": git.FoldVendored},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].fold != git.FoldVendored {
		t.Fatalf("sections = %+v, want the vendored mark", sections)
	}

	// A rename keeps the mark its old path carries.
	sections, err = buildGitDiffSections(git.FileDiff{
		Work:  git.Diff{Text: appRenamedPatch},
		Folds: map[string]string{"old.txt": git.FoldBinary},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].fold != git.FoldBinary {
		t.Fatalf("renamed sections = %+v, want the old path's mark", sections)
	}
}

func TestGitDiffSectionsWithoutFoldMarks(t *testing.T) {
	sections, err := buildGitDiffSections(git.FileDiff{
		Work: git.Diff{Text: appVendoredPatch},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(sections) != 1 || sections[0].fold != "" {
		t.Fatalf("sections = %+v, want no mark", sections)
	}
}

func TestFoldedSectionStartsCollapsed(t *testing.T) {
	const path = "vendor/lib.min.js"
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: path, Fold: git.FoldVendored})
	a.git.allChanges = true
	a.applyGitDiffResult(a.git.diffSeq, git.FileDiff{
		Work: git.Diff{Text: appVendoredPatch},
	}, "")
	if len(a.git.sections) != 1 || a.git.sections[0].fold != git.FoldVendored {
		t.Fatalf("sections = %+v, want the vendored mark from the status entry", a.git.sections)
	}

	tt := ui.NewTester(a.View, 1400, 800)
	tt.Frame()
	if tt.HasText("@@ -1,2 +1,2 @@") {
		t.Fatalf("a folded section painted its patch: %v", tt.Texts())
	}
	if !tt.HasText(path) {
		t.Fatalf("the folded band lost its path: %v", tt.Texts())
	}
	if err := tt.Click(gitDiffFoldLabel(&a.git.sections[0])); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("@@ -1,2 +1,2 @@") {
		t.Fatalf("the expanded section has no patch: %v", tt.Texts())
	}
}

func TestSelectedFilePatchNeverFolds(t *testing.T) {
	const path = "vendor/lib.min.js"
	a := gitAppWithEntries(git.Entry{X: " ", Y: "M", Path: path, Fold: git.FoldVendored})
	a.git.selectedPath = path
	a.applyGitDiffResult(a.git.diffSeq, git.FileDiff{
		Path: path, Work: git.Diff{Text: appVendoredPatch},
	}, "")
	if len(a.git.sections) != 1 || a.git.sections[0].fold != "" {
		t.Fatalf("sections = %+v, want the explicitly opened file unfolded", a.git.sections)
	}
}
