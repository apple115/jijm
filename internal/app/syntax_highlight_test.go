package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui/editor"
	"github.com/ekesti/limn"
)

func TestLimnGrammarForPath(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"main.go", "go"},
		{"App.swift", "swift"},
		{"view.tsx", "tsx"},
		{"view.jsx", "jsx"},
		{"app.mjs", "js"},
		{"script.py", "py"},
		{"lib.rs", "rs"},
		{"README.md", "md"},
		{"config.yaml", "yaml"},
		{"Cargo.toml", "toml"},
		{"run.sh", "bash"},
		{"page.html", "html"},
		{"style.css", "css"},
		{"query.sql", "sql"},
		{"main.c", "c"},
		{"main.cpp", "cpp"},
		{"main.mm", "cpp"},
		{"run.ps1", "powershell"},
		{"style.less", "scss"},
		{"App.xaml", "xml"},
		{"app.csproj", "xml"},
		{"page.phtml", "php"},
		{"query.plsql", "sql"},
		{"Main.java", "java"},
		{"app.rb", "rb"},
		{"Main.kt", "kt"},
		{"change.diff", "diff"},
		{"change.patch", "diff"},
		{"service.proto", "proto"},
		{"layout.xml", "xml"},
		{"app.ini", "ini"},
		{"main.zig", "zig"},
		{"App.vue", "vue"},
		{"App.svelte", "svelte"},
		{"Makefile", "make"},
		{"GNUmakefile", "make"},
		{"Dockerfile", "docker"},
		{"CMakeLists.txt", "cmake"},
		{"go.mod", "go"},
		{"go.work", "go"},
		{".gitignore", "ini"},
		{".dockerignore", "ini"},
		{".env", "ini"},
		{".env.local", "ini"},
		{".npmrc", "ini"},
		{"nginx.conf", "nginx"},
		{"Jenkinsfile", "groovy"},
		{"Gemfile", "rb"},
		{"go.sum", ""},
		{"README", ""},
		{"data.unknown", ""},
	}
	for _, tc := range cases {
		g := limnGrammarFor(tc.path)
		got := ""
		if g != nil {
			got = g.Name()
		}
		if got != tc.want {
			t.Errorf("limnGrammarFor(%q) = %q, want %q", tc.path, got, tc.want)
		}
	}
}

func TestLimnEditorKindMapping(t *testing.T) {
	cases := map[limn.TokenKind]editor.TokenKind{
		limn.Plain:       editor.TokenText,
		limn.Keyword:     editor.TokenKeyword,
		limn.Type:        editor.TokenType,
		limn.Constant:    editor.TokenConstant,
		limn.Number:      editor.TokenNumber,
		limn.String:      editor.TokenString,
		limn.Escape:      editor.TokenEscape,
		limn.Comment:     editor.TokenComment,
		limn.Func:        editor.TokenFunction,
		limn.Variable:    editor.TokenVariable,
		limn.Property:    editor.TokenProperty,
		limn.Operator:    editor.TokenOperator,
		limn.Punctuation: editor.TokenPunctuation,
		limn.Section:     editor.TokenMeta,
		limn.Inserted:    editor.TokenInserted,
		limn.Deleted:     editor.TokenDeleted,
		limn.Error:       editor.TokenInvalid,
	}
	for in, want := range cases {
		if got := limnEditorKind(in); got != want {
			t.Errorf("limnEditorKind(%v) = %v, want %v", in, got, want)
		}
	}
}

func TestLimnTokensSplitGoLines(t *testing.T) {
	src := "package main\n\n// hi\nfunc main() { s := \"x\"; n := 42 }\n"
	lines := limnTokens(src, limnGrammarFor("main.go"))
	if len(lines) != 5 {
		t.Fatalf("lines = %d, want 5", len(lines))
	}
	want0 := []editor.Token{{End: 7, Kind: editor.TokenKeyword}}
	if !tokensEqual(lines[0], want0) {
		t.Errorf("line 0 = %v, want %v", lines[0], want0)
	}
	if len(lines[1]) != 0 {
		t.Errorf("line 1 = %v, want none", lines[1])
	}
	want2 := []editor.Token{{End: 5, Kind: editor.TokenComment}}
	if !tokensEqual(lines[2], want2) {
		t.Errorf("line 2 = %v, want %v", lines[2], want2)
	}
	want3 := []editor.Token{
		{End: 4, Kind: editor.TokenKeyword},
		{End: 9, Kind: editor.TokenFunction},
		{End: 11, Kind: editor.TokenPunctuation},
		{End: 13, Kind: editor.TokenPunctuation},
		{End: 18, Kind: editor.TokenOperator},
		{End: 22, Kind: editor.TokenString},
		{End: 23, Kind: editor.TokenPunctuation},
		{End: 28, Kind: editor.TokenOperator},
		{End: 31, Kind: editor.TokenNumber},
		{End: 33, Kind: editor.TokenPunctuation},
	}
	if !tokensEqual(lines[3], want3) {
		t.Errorf("line 3 = %v, want %v", lines[3], want3)
	}
}

func TestLimnTokensSkipLargeText(t *testing.T) {
	if got := limnTokens(strings.Repeat("x", limnMaxBytes+1), limnGrammarFor("main.go")); got != nil {
		t.Errorf("over-byte text produced %d lines", len(got))
	}
	if got := limnTokens(strings.Repeat("x\n", limnMaxLines+1), limnGrammarFor("main.go")); got != nil {
		t.Errorf("over-line text produced %d lines", len(got))
	}
	if got := limnTokens(strings.Repeat("x\n", limnMaxLines)+"x", limnGrammarFor("main.go")); got != nil {
		t.Errorf("text with %d lines produced %d lines", limnMaxLines+1, len(got))
	}
}

func TestLimnHighlighterServesTokensAndFollowsEdits(t *testing.T) {
	oldBuf := editor.NewBuffer("package old\n")
	newBuf := editor.NewBuffer("package new\n")
	h := newLimnHighlighter(limnGrammarFor("main.go"), oldBuf.Snapshot(), nil)
	if !h.Highlight(0, time.Second) {
		t.Fatal("highlighter not ready for a small text")
	}
	toks, exact := h.Tokens(0, "package old", nil)
	if !exact || !tokensEqual(toks, []editor.Token{{End: 7, Kind: editor.TokenKeyword}}) {
		t.Fatalf("before edit: %v exact=%v", toks, exact)
	}
	h.Edit(oldBuf.Snapshot(), newBuf.Snapshot(), nil)
	if !h.Highlight(0, time.Second) {
		t.Fatal("highlighter not ready after edit")
	}
	toks, exact = h.Tokens(0, "package new", nil)
	if !exact || !tokensEqual(toks, []editor.Token{{End: 7, Kind: editor.TokenKeyword}}) {
		t.Fatalf("after edit: %v exact=%v", toks, exact)
	}
}

func TestLimnTokensSplitSwiftLines(t *testing.T) {
	src := "import SwiftUI\n\n// greet the user\nstruct Greeter {\n    let name: String\n    func greet() -> String {\n        \"hello, \\(name)\"\n    }\n}\n"
	lines := limnTokens(src, limnGrammarFor("App.swift"))
	if len(lines) < 6 {
		t.Fatalf("lines = %d, want at least 6", len(lines))
	}
	if !tokensEqual(lines[0], []editor.Token{{End: 6, Kind: editor.TokenKeyword}}) {
		t.Errorf("line 0 = %v", lines[0])
	}
	if !tokensEqual(lines[2], []editor.Token{{End: 17, Kind: editor.TokenComment}}) {
		t.Errorf("line 2 = %v", lines[2])
	}
	want3 := []editor.Token{
		{End: 6, Kind: editor.TokenKeyword},
		{End: 14, Kind: editor.TokenType},
		{End: 16, Kind: editor.TokenPunctuation},
	}
	if !tokensEqual(lines[3], want3) {
		t.Errorf("line 3 = %v, want %v", lines[3], want3)
	}
	want5 := []editor.Token{
		{End: 8, Kind: editor.TokenKeyword},
		{End: 14, Kind: editor.TokenFunction},
		{End: 16, Kind: editor.TokenPunctuation},
		{End: 19, Kind: editor.TokenOperator},
		{End: 26, Kind: editor.TokenType},
		{End: 28, Kind: editor.TokenPunctuation},
	}
	if !tokensEqual(lines[5], want5) {
		t.Errorf("line 5 = %v, want %v", lines[5], want5)
	}
}

func TestLimnHighlighterBackground(t *testing.T) {
	src := strings.Repeat("package main // comment\n", 3000)
	buf := editor.NewBuffer(src)
	h := newLimnHighlighter(limnGrammarFor("main.go"), buf.Snapshot(), nil)
	deadline := time.Now().Add(5 * time.Second)
	for !h.Highlight(0, time.Second) {
		if time.Now().After(deadline) {
			t.Fatal("background tokenization did not finish")
		}
		time.Sleep(time.Millisecond)
	}
	toks, exact := h.Tokens(0, "package main // comment", nil)
	want := []editor.Token{
		{End: 7, Kind: editor.TokenKeyword},
		{End: 23, Kind: editor.TokenComment},
	}
	if !exact || !tokensEqual(toks, want) {
		t.Fatalf("tokens = %v exact=%v, want %v", toks, exact, want)
	}
}

func TestLimnTokenCacheReusesByContentAndLanguage(t *testing.T) {
	src := "package main\n"
	goLines := limnTokens(src, limnGrammarFor("main.go"))
	again := limnTokens(src, limnGrammarFor("main.go"))
	if len(goLines) == 0 || len(again) == 0 {
		t.Fatal("expected tokens")
	}
	if &goLines[0][0] != &again[0][0] {
		t.Error("same content and language did not reuse cached tokens")
	}
	shLines := limnTokens(src, limnGrammarFor("run.sh"))
	if len(shLines) == 0 || len(shLines[0]) == 0 {
		t.Fatal("expected shell tokens")
	}
	if &shLines[0][0] == &goLines[0][0] {
		t.Error("different languages shared cached tokens")
	}
}

func TestLimnEditorLanguageEnablesHighlighter(t *testing.T) {
	for _, path := range []string{"main.go", "App.swift", "go.mod", ".gitignore", "Makefile"} {
		l := limnEditorLanguage(path)
		if l == nil || l.Highlighter == nil {
			t.Errorf("limnEditorLanguage(%q) has no limn highlighter", path)
		}
	}
	if l := limnEditorLanguage("data.unknown"); l != nil {
		t.Errorf("unknown path got language %q", l.Name)
	}
}

func TestSectionForPatchUsesLimnLanguage(t *testing.T) {
	p := editor.FilePatch{
		NewName: "main.go",
		Hunks: []editor.PatchHunk{{
			OldStart: 1, OldLines: 1, NewStart: 1, NewLines: 2,
			Lines: []string{" package main", "+import \"fmt\""},
		}},
	}
	sec := sectionForPatch("working tree", p, false, nil)
	if sec.state == nil {
		t.Fatal("no diff state")
	}
	for name, b := range map[string]*editor.Buffer{"old": sec.state.Old, "new": sec.state.New} {
		l := b.Language()
		if l == nil || l.Highlighter == nil {
			t.Errorf("%s buffer has no limn language", name)
		}
	}
}

func tokensEqual(got, want []editor.Token) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}
