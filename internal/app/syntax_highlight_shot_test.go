package app

import (
	"image/png"
	"os"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/git"
)

func TestSyntaxHighlightShots(t *testing.T) {
	if os.Getenv("JIJM_SYNTAX_SHOTS") == "" {
		t.Skip("set JIJM_SYNTAX_SHOTS to write screenshots")
	}
	const src = `package main

import "fmt"

// greet prints a greeting.
func greet(name string) string {
	return fmt.Sprintf("hello, %s", name)
}

func main() {
	greet("jijm")
}
`
	fileShot := ui.NewTester(func() {
		c := ui.Current()
		st := &editor.State{
			Buffer:         editor.NewBuffer(src),
			ReadOnly:       true,
			LineNumbers:    editor.LineNumbersOn,
			NoFolding:      true,
			NoIndentGuides: true,
			NoActiveLine:   true,
			Font:           editor.Font{Family: "monospace", Size: textSize(textCode, 0)},
			Theme:          filesEditorTheme(c.Theme()),
		}
		st.Buffer.SetLanguage(limnEditorLanguage("main.go"))
		editor.View(st).Style(s.Width(s.Fill), s.Grow(1))
	}, float32(1200), float32(800))
	fileShot.Frame()
	writeShot(t, "/tmp/jijm-syntax-file.png", fileShot)
	fileShot.SetDark(true)
	fileShot.Frame()
	writeShot(t, "/tmp/jijm-syntax-file-dark.png", fileShot)

	const patch = `diff --git a/main.go b/main.go
--- a/main.go
+++ b/main.go
@@ -1,8 +1,10 @@
 package main

-import "fmt"
+import (
+	"fmt"
+)

 // greet prints a greeting.
 func greet(name string) string {
-	return fmt.Sprintf("hello", name)
+	return fmt.Sprintf("hello, %s", name)
 }
`
	parsed, err := editor.ParsePatch(patch)
	if err != nil {
		t.Fatal(err)
	}
	diffShot := ui.NewTester(func() {
		c := ui.Current()
		st := newGitDiffState()
		st.Theme = gitDiffTheme(c.Theme())
		st.SetPatch(parsed[0])
		language := limnEditorLanguage("main.go")
		st.Old.SetLanguage(language)
		st.New.SetLanguage(language)
		editor.DiffView(st).Style(s.Width(s.Fill), s.Grow(1))
	}, float32(1200), float32(800))
	diffShot.Frame()
	writeShot(t, "/tmp/jijm-syntax-diff.png", diffShot)
	diffShot.SetDark(true)
	diffShot.Frame()
	writeShot(t, "/tmp/jijm-syntax-diff-dark.png", diffShot)

	a, panel := workbenchFixture(t)
	a.setWorkbenchPage(pageGit)
	a.git.open = true
	a.git.historyTab = false
	a.git.data = gitData{Status: git.Status{Branch: "master", Entries: []git.Entry{{Path: "main.go", X: " ", Y: "M"}}}}
	sections, err := buildGitDiffSections(git.FileDiff{Work: git.Diff{Text: patch}})
	if err != nil {
		t.Fatal(err)
	}
	a.git.sections = sections
	a.git.selectedPath = "main.go"
	panel.Frame()
	writeShot(t, "/tmp/jijm-syntax-git-panel.png", panel)
}

func writeShot(t *testing.T, path string, tt *ui.Tester) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, tt.Image()); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s", path)
}
