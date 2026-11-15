package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/hc"
)

// testHome stands in for an absolute home from os.UserHomeDir or a remote
// machine's $HOME.
const testHome = "/home/worker"

// The absolute agent paths the fake machine.exec reports. They live outside
// hc's minimal PATH, which is the point of resolving them.
const (
	testClaudeBin = "/home/worker/.local/bin/claude"
	testCodexBin  = "/home/worker/.local/bin/codex"
	testPiBin     = "/home/worker/.local/bin/pi"
)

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
// a transport failure. Exec answers machine.exec from execPaths by agent
// name; an agent with no path exits 1 as command -v does.
type fakeTemplateFiles struct {
	files     map[string]string
	readErrs  map[string]error
	writeErrs map[string]error
	execPaths map[string]string
	execErrs  map[string]error
	reads     []templateRead
	writes    []templateWrite
	execs     []hc.ExecSpec
}

func (f *fakeTemplateFiles) FileRead(_ context.Context, on, path string) (string, error) {
	f.reads = append(f.reads, templateRead{on: on, path: path})
	if err := f.readErrs[path]; err != nil {
		return "", err
	}
	content, ok := f.files[path]
	if !ok {
		return "", &hc.RPCError{
			Code: -32000, Message: "no file " + path,
			Data: json.RawMessage(`{"kind":"not_found","hint":"check the path, or hc exec ls"}`),
		}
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

func (f *fakeTemplateFiles) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.execs = append(f.execs, spec)
	agent := ""
	if i := strings.LastIndex(spec.Line, "command -v "); i >= 0 {
		agent = strings.TrimSpace(spec.Line[i+len("command -v "):])
	}
	if err := f.execErrs[agent]; err != nil {
		return hc.ExecResult{}, err
	}
	path := f.execPaths[agent]
	if path == "" {
		code := int32(1)
		return hc.ExecResult{Code: &code, Stderr: "sh: " + agent + ": command not found"}, nil
	}
	code := int32(0)
	return hc.ExecResult{Code: &code, Stdout: path + "\n"}, nil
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

func TestPrecheckTemplatesErrorKinds(t *testing.T) {
	missing := &hc.RPCError{Code: -32000, Message: "no file /template.md", Data: json.RawMessage(`{"kind":"not_found"}`)}
	for _, tc := range []struct {
		name    string
		err     error
		missing bool
	}{
		{"structured missing", missing, true},
		{"wrapped missing", fmt.Errorf("read: %w", missing), true},
		{"legacy missing", &hc.RPCError{Code: -32000, Message: "not_found"}, true},
		{"permission", &hc.RPCError{Code: -32000, Message: "permission denied", Data: json.RawMessage(`{"kind":"io"}`)}, false},
		{"io mentioning not_found", &hc.RPCError{Code: -32000, Message: "cannot read /not_found/template.md", Data: json.RawMessage(`{"kind":"io"}`)}, false},
		{"structured kind takes precedence", &hc.RPCError{Code: -32000, Message: "not_found", Data: json.RawMessage(`{"kind":"unavailable"}`)}, false},
		{"malformed data", &hc.RPCError{Code: -32000, Message: "no file /template.md", Data: json.RawMessage(`{"kind":`)}, false},
		{"method missing", &hc.RPCError{Code: -32601, Message: "method not found"}, false},
		{"transport", errors.New("dial box: connection refused"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := &fakeTemplateFiles{
				files:    map[string]string{},
				readErrs: map[string]error{TemplatePath(testHome, TemplateClaude): tc.err},
			}
			precheck := PrecheckTemplates(context.Background(), files, "box", testHome)
			status := precheck.Statuses[0]
			if status.Missing != tc.missing {
				t.Fatalf("status %+v, missing want %v", status, tc.missing)
			}
			if tc.missing {
				if status.Err != nil {
					t.Fatalf("missing treated as read failure: %v", status.Err)
				}
			} else if !errors.Is(status.Err, tc.err) {
				t.Fatalf("lost read error: %v, want %v", status.Err, tc.err)
			}
			if enabled := installEnabled(summarizePrecheck(precheck, ""), false, false); enabled != tc.missing {
				t.Fatalf("install enabled = %v, want %v", enabled, tc.missing)
			}
			if !tc.missing {
				_, err := InstallTemplates(context.Background(), files, "box", testHome)
				if !errors.Is(err, tc.err) || len(files.writes) != 0 {
					t.Fatalf("read failure must prevent writes: err=%v writes=%+v", err, files.writes)
				}
			}
		})
	}
}

func TestInstallTemplatesWritesOnlyMissing(t *testing.T) {
	claudePath := TemplatePath(testHome, TemplateClaude)
	codexPath := TemplatePath(testHome, TemplateCodex)
	piPath := TemplatePath(testHome, TemplatePi)
	files := &fakeTemplateFiles{
		files:     map[string]string{claudePath: "user edited"},
		execPaths: map[string]string{"codex": testCodexBin, "pi": testPiBin},
	}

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
	// codex keeps --no-daemon, and only the resolved path replaces the
	// bare command in the front matter.
	wantCodex := TemplateContentForCommand(TemplateCodex, testCodexBin+" --no-daemon")
	wantPi := TemplateContentForCommand(TemplatePi, testPiBin)
	if files.writes[0] != (templateWrite{on: "box", path: codexPath, content: wantCodex}) {
		t.Fatalf("codex write %+v", files.writes[0])
	}
	if files.writes[1] != (templateWrite{on: "box", path: piPath, content: wantPi}) {
		t.Fatalf("pi write %+v", files.writes[1])
	}
	if !strings.Contains(files.writes[0].content, "command: "+testCodexBin+" --no-daemon\n") {
		t.Fatalf("codex lost the absolute path or --no-daemon: %q", files.writes[0].content)
	}
	// An installed template is never overwritten.
	if files.files[claudePath] != "user edited" {
		t.Fatalf("claude overwritten: %q", files.files[claudePath])
	}
	if files.files[codexPath] != wantCodex {
		t.Fatalf("codex content %q", files.files[codexPath])
	}
	// Only the missing templates were resolved, each on box.
	if len(files.execs) != 2 {
		t.Fatalf("execs %+v", files.execs)
	}
	for _, spec := range files.execs {
		if spec.On != "box" || !strings.Contains(spec.Line, `/usr/local/bin`) {
			t.Fatalf("exec spec %+v", spec)
		}
	}
}

func TestInstallTemplatesUnresolvedAgentWritesNothing(t *testing.T) {
	files := &fakeTemplateFiles{files: map[string]string{}, execPaths: map[string]string{}}

	installed, err := InstallTemplates(context.Background(), files, "box", testHome)
	if err == nil || !strings.Contains(err.Error(), "claude") || !strings.Contains(err.Error(), "box") {
		t.Fatalf("error %v, want claude on box", err)
	}
	if len(installed) != 0 || len(files.writes) != 0 {
		t.Fatalf("unresolved agent wrote templates: installed=%v writes=%+v", installed, files.writes)
	}
	// The first missing kind is resolved, then the install stops before
	// writing anything, so no bare command can reach a template.
	if len(files.execs) != 1 || files.execs[0].On != "box" ||
		!strings.Contains(files.execs[0].Line, "command -v claude") {
		t.Fatalf("execs %+v", files.execs)
	}
}

func TestInstallTemplatesPreservesExistingFiles(t *testing.T) {
	for _, content := range []string{"user edited", ""} {
		files := &fakeTemplateFiles{files: map[string]string{}}
		for _, kind := range templateKinds {
			files.files[TemplatePath(testHome, kind)] = content
		}
		installed, err := InstallTemplates(context.Background(), files, "", testHome)
		if err != nil || len(installed) != 0 || len(files.writes) != 0 {
			t.Fatalf("existing files must not be written: installed=%v writes=%+v err=%v", installed, files.writes, err)
		}
		for _, kind := range templateKinds {
			if got := files.files[TemplatePath(testHome, kind)]; got != content {
				t.Fatalf("%s overwritten: %q", kind, got)
			}
		}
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
		execPaths: map[string]string{"claude": testClaudeBin, "codex": testCodexBin, "pi": testPiBin},
	}

	installed, err := InstallTemplates(context.Background(), files, "box", testHome)
	if err == nil || !strings.Contains(err.Error(), "write template") {
		t.Fatalf("error %v", err)
	}
	if len(installed) != 2 || installed[0] != TemplateClaude || installed[1] != TemplateCodex {
		t.Fatalf("installed %v", installed)
	}
}
