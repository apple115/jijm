package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/hc"
)

// testHome stands in for an absolute home from os.UserHomeDir or a remote
// machine's $HOME.
const testHome = "/home/worker"

type templateRead struct {
	on   string
	path string
}

type templateWrite struct {
	on      string
	path    string
	content string
}

// fakeTemplateFiles is an in-memory TemplateFileClient. A path not in
// files reads as hc's not_found, and readErrs/writeErrs replace that with
// a transport failure.
type fakeTemplateFiles struct {
	files     map[string]string
	readErrs  map[string]error
	writeErrs map[string]error
	reads     []templateRead
	writes    []templateWrite
}

func (f *fakeTemplateFiles) FileRead(_ context.Context, on, path string) (string, error) {
	f.reads = append(f.reads, templateRead{on: on, path: path})
	if err := f.readErrs[path]; err != nil {
		return "", err
	}
	content, ok := f.files[path]
	if !ok {
		return "", &hc.RPCError{Code: -32000, Message: "not_found"}
	}
	return content, nil
}

func (f *fakeTemplateFiles) FileWrite(_ context.Context, on, path, content string) error {
	f.writes = append(f.writes, templateWrite{on: on, path: path, content: content})
	if err := f.writeErrs[path]; err != nil {
		return err
	}
	f.files[path] = content
	return nil
}

func TestTemplatePathAndContent(t *testing.T) {
	want := map[TemplateKind]string{
		TemplateClaude: "/home/worker/.config/herdr-core/templates/jijm-claude.md",
		TemplateCodex:  "/home/worker/.config/herdr-core/templates/jijm-codex.md",
		TemplatePi:     "/home/worker/.config/herdr-core/templates/jijm-pi.md",
	}
	for kind, wantPath := range want {
		got := TemplatePath(testHome, kind)
		if got != wantPath {
			t.Fatalf("%s path %q", kind, got)
		}
		// hc does not expand ~, so the path must already be absolute and
		// stay under the home the caller supplied.
		if !filepath.IsAbs(got) {
			t.Fatalf("%s path %q is not absolute", kind, got)
		}
		if !strings.HasPrefix(got, testHome+string(filepath.Separator)) {
			t.Fatalf("%s path %q is outside home", kind, got)
		}
		if strings.Contains(got, "~") {
			t.Fatalf("%s path %q still contains ~", kind, got)
		}
	}
	// A trailing separator is cleaned, not doubled.
	if got, want := TemplatePath(testHome+"/", TemplateClaude), TemplatePath(testHome, TemplateClaude); got != want {
		t.Fatalf("trailing slash path %q, want %q", got, want)
	}
	if !strings.Contains(TemplateClaudeContent, "command: claude") {
		t.Fatalf("claude template %q", TemplateClaudeContent)
	}
	// codex must run in the foreground inside hc.
	if !strings.Contains(TemplateCodexContent, "command: codex --no-daemon") {
		t.Fatalf("codex template %q", TemplateCodexContent)
	}
	// pi must stay an interactive TUI.
	if !strings.Contains(TemplatePiContent, "command: pi\n") || strings.Contains(TemplatePiContent, "pi -p") {
		t.Fatalf("pi template %q", TemplatePiContent)
	}
	for _, kind := range templateKinds {
		if TemplateContent(kind) == "" {
			t.Fatalf("no content for %s", kind)
		}
	}
}

func TestPrecheckTemplates(t *testing.T) {
	claudePath := TemplatePath(testHome, TemplateClaude)
	piPath := TemplatePath(testHome, TemplatePi)
	dialErr := errors.New("dial box: connection refused")
	files := &fakeTemplateFiles{
		files:    map[string]string{claudePath: TemplateClaudeContent},
		readErrs: map[string]error{piPath: dialErr},
	}

	precheck := PrecheckTemplates(context.Background(), files, "box", testHome)

	if precheck.On != "box" {
		t.Fatalf("on %q", precheck.On)
	}
	if len(precheck.Statuses) != 3 {
		t.Fatalf("statuses %+v", precheck.Statuses)
	}
	if precheck.Statuses[0].Kind != TemplateClaude || precheck.Statuses[0].Missing || precheck.Statuses[0].Err != nil {
		t.Fatalf("claude status %+v", precheck.Statuses[0])
	}
	if precheck.Statuses[1].Kind != TemplateCodex || !precheck.Statuses[1].Missing || precheck.Statuses[1].Err != nil {
		t.Fatalf("codex status %+v", precheck.Statuses[1])
	}
	if precheck.Statuses[2].Kind != TemplatePi || precheck.Statuses[2].Missing || !errors.Is(precheck.Statuses[2].Err, dialErr) {
		t.Fatalf("pi status %+v", precheck.Statuses[2])
	}
	if missing := precheck.Missing(); len(missing) != 1 || missing[0] != TemplateCodex {
		t.Fatalf("missing %v", missing)
	}

	// Every read went to box, unchanged, and precheck wrote nothing.
	if len(files.writes) != 0 {
		t.Fatalf("precheck wrote %+v", files.writes)
	}
	for _, read := range files.reads {
		if read.on != "box" {
			t.Fatalf("read on %q", read.on)
		}
		// file.read does not expand ~: every path must be absolute and
		// under the supplied home.
		if !filepath.IsAbs(read.path) {
			t.Fatalf("read path %q is not absolute", read.path)
		}
		if !strings.HasPrefix(read.path, testHome+string(filepath.Separator)) {
			t.Fatalf("read path %q is outside home", read.path)
		}
		if strings.Contains(read.path, "~") {
			t.Fatalf("read path %q still contains ~", read.path)
		}
	}
	for _, status := range precheck.Statuses {
		if status.Path != TemplatePath(testHome, status.Kind) {
			t.Fatalf("%s status path %q", status.Kind, status.Path)
		}
	}
}

func TestPrecheckTemplatesLocalPassesEmptyOn(t *testing.T) {
	files := &fakeTemplateFiles{files: map[string]string{}}

	precheck := PrecheckTemplates(context.Background(), files, "", testHome)

	if precheck.On != "" {
		t.Fatalf("on %q", precheck.On)
	}
	if len(precheck.Missing()) != 3 {
		t.Fatalf("missing %v", precheck.Missing())
	}
	for _, read := range files.reads {
		if read.on != "" {
			t.Fatalf("read on %q", read.on)
		}
	}
}

func TestInstallTemplatesWritesOnlyMissing(t *testing.T) {
	claudePath := TemplatePath(testHome, TemplateClaude)
	codexPath := TemplatePath(testHome, TemplateCodex)
	piPath := TemplatePath(testHome, TemplatePi)
	files := &fakeTemplateFiles{files: map[string]string{claudePath: "user edited"}}

	installed, err := InstallTemplates(context.Background(), files, "box", testHome)
	if err != nil {
		t.Fatal(err)
	}
	if len(installed) != 2 || installed[0] != TemplateCodex || installed[1] != TemplatePi {
		t.Fatalf("installed %v", installed)
	}
	if len(files.writes) != 2 {
		t.Fatalf("writes %+v", files.writes)
	}
	if files.writes[0] != (templateWrite{on: "box", path: codexPath, content: TemplateCodexContent}) {
		t.Fatalf("codex write %+v", files.writes[0])
	}
	if files.writes[1] != (templateWrite{on: "box", path: piPath, content: TemplatePiContent}) {
		t.Fatalf("pi write %+v", files.writes[1])
	}
	// An installed template is never overwritten.
	if files.files[claudePath] != "user edited" {
		t.Fatalf("claude overwritten: %q", files.files[claudePath])
	}
	if files.files[codexPath] != TemplateCodexContent {
		t.Fatalf("codex content %q", files.files[codexPath])
	}
}

func TestInstallTemplatesStopsOnReadError(t *testing.T) {
	codexPath := TemplatePath(testHome, TemplateCodex)
	files := &fakeTemplateFiles{
		files:    map[string]string{},
		readErrs: map[string]error{codexPath: errors.New("dial box: connection refused")},
	}

	installed, err := InstallTemplates(context.Background(), files, "box", testHome)
	if err == nil || !strings.Contains(err.Error(), "read template") {
		t.Fatalf("error %v", err)
	}
	if installed != nil {
		t.Fatalf("installed %v", installed)
	}
	if len(files.writes) != 0 {
		t.Fatalf("writes %+v", files.writes)
	}
}

func TestInstallTemplatesReportsPartialWrite(t *testing.T) {
	piPath := TemplatePath(testHome, TemplatePi)
	files := &fakeTemplateFiles{
		files:     map[string]string{},
		writeErrs: map[string]error{piPath: errors.New("disk full")},
	}

	installed, err := InstallTemplates(context.Background(), files, "box", testHome)
	if err == nil || !strings.Contains(err.Error(), "write template") {
		t.Fatalf("error %v", err)
	}
	if len(installed) != 2 || installed[0] != TemplateClaude || installed[1] != TemplateCodex {
		t.Fatalf("installed %v", installed)
	}
}
