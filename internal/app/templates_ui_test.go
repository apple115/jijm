package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

func TestCleanHome(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"/home/worker\n", "/home/worker", true},
		{"  /home/worker/  ", "/home/worker", true},
		{"/", "/", true},
		{"", "", false},
		{"   \n", "", false},
		{"~", "", false},
		{"relative/home", "", false},
		{".", "", false},
	}
	for _, tc := range tests {
		got, err := cleanHome(tc.in)
		if tc.ok {
			if err != nil {
				t.Errorf("cleanHome(%q): %v", tc.in, err)
				continue
			}
			if got != tc.want {
				t.Errorf("cleanHome(%q) = %q, want %q", tc.in, got, tc.want)
			}
			continue
		}
		if err == nil {
			t.Errorf("cleanHome(%q) = %q, want error", tc.in, got)
		}
	}
}

func TestHomeFromExec(t *testing.T) {
	ok := int32(0)
	bad := int32(1)

	home, err := homeFromExec(hc.ExecResult{Stdout: "/home/box\n", Code: &ok}, nil)
	if err != nil || home != "/home/box" {
		t.Fatalf("home %q, err %v", home, err)
	}

	failures := []struct {
		name   string
		result hc.ExecResult
		err    error
	}{
		{"transport", hc.ExecResult{}, errors.New("dial box")},
		{"timeout", hc.ExecResult{TimedOut: true, Code: &ok}, nil},
		{"no exit code", hc.ExecResult{Stdout: "/home/box"}, nil},
		{"nonzero", hc.ExecResult{Stderr: "no home\n", Code: &bad}, nil},
		{"empty", hc.ExecResult{Code: &ok}, nil},
		{"relative", hc.ExecResult{Stdout: "~", Code: &ok}, nil},
	}
	for _, tc := range failures {
		if home, err := homeFromExec(tc.result, tc.err); err == nil {
			t.Errorf("%s: home %q, want error", tc.name, home)
		}
	}
}

func TestSummarizePrecheck(t *testing.T) {
	readErr := errors.New("dial box")
	precheck := TemplatePrecheck{Statuses: []TemplateStatus{
		{Kind: TemplateClaude},
		{Kind: TemplateCodex, Missing: true},
		{Kind: TemplatePi, Err: readErr},
	}}

	summary := summarizePrecheck(precheck, "")
	if len(summary.Installed) != 1 || summary.Installed[0] != TemplateClaude {
		t.Fatalf("installed %v", summary.Installed)
	}
	if len(summary.Missing) != 1 || summary.Missing[0] != TemplateCodex {
		t.Fatalf("missing %v", summary.Missing)
	}
	if len(summary.Failed) != 1 || summary.Failed[0] != TemplatePi {
		t.Fatalf("failed %v", summary.Failed)
	}
	if !summary.hasIssue() {
		t.Fatal("a missing template is not an issue")
	}
	// A failed read blocks install even when something is missing.
	if summary.canInstall() {
		t.Fatal("install offered after a read failure")
	}

	allMissing := summarizePrecheck(TemplatePrecheck{Statuses: []TemplateStatus{
		{Kind: TemplateClaude, Missing: true},
		{Kind: TemplateCodex, Missing: true},
		{Kind: TemplatePi, Missing: true},
	}}, "")
	if !allMissing.canInstall() {
		t.Fatalf("all missing: %+v", allMissing)
	}

	// A home failure makes every kind unreadable, with or without rows.
	homeFailed := summarizePrecheck(TemplatePrecheck{}, "no home")
	if len(homeFailed.Failed) != len(templateKinds) {
		t.Fatalf("home failure failed %v", homeFailed.Failed)
	}
	homeFailed = summarizePrecheck(precheck, "no home")
	if len(homeFailed.Failed) != 3 {
		t.Fatalf("home failure over statuses: %+v", homeFailed)
	}
}

func TestInstallEnabled(t *testing.T) {
	missing := templateSummary{Missing: []TemplateKind{TemplateClaude}}
	if !installEnabled(missing, false, false) {
		t.Fatal("install disabled with missing templates")
	}
	if installEnabled(missing, true, false) {
		t.Fatal("install enabled while prechecking")
	}
	if installEnabled(missing, false, true) {
		t.Fatal("install enabled while installing")
	}
	if installEnabled(templateSummary{Installed: []TemplateKind{TemplateClaude}}, false, false) {
		t.Fatal("install enabled with nothing missing")
	}
	withFailure := templateSummary{
		Missing: []TemplateKind{TemplateClaude},
		Failed:  []TemplateKind{TemplateCodex},
	}
	if installEnabled(withFailure, false, false) {
		t.Fatal("install enabled after a read failure")
	}
}

func TestKindState(t *testing.T) {
	readErr := errors.New("dial box")
	tests := []struct {
		status  TemplateStatus
		homeErr string
		want    templateKindState
	}{
		{TemplateStatus{Kind: TemplateClaude}, "", templateInstalled},
		{TemplateStatus{Kind: TemplateClaude, Missing: true}, "", templateMissing},
		{TemplateStatus{Kind: TemplateClaude, Err: readErr}, "", templateFailed},
		{TemplateStatus{Kind: TemplateClaude}, "no home", templateFailed},
	}
	for _, tc := range tests {
		if got := kindState(tc.status, tc.homeErr); got != tc.want {
			t.Errorf("%+v homeErr %q: got %v, want %v", tc.status, tc.homeErr, got, tc.want)
		}
	}
}

func TestMachineTemplateKey(t *testing.T) {
	if got := machineTemplateKey(Machine{Local: true, Name: "local"}); got != localTemplateKey {
		t.Fatalf("local key %q", got)
	}
	if got := machineTemplateKey(Machine{Name: "box"}); got != "box" {
		t.Fatalf("remote key %q", got)
	}
	// A remote named "local" must not share this machine's cache.
	if got := machineTemplateKey(Machine{Name: "local"}); got == localTemplateKey {
		t.Fatalf("remote local key collides: %q", got)
	}
	if got := templateOn(localTemplateKey); got != "" {
		t.Fatalf("local on %q", got)
	}
	if got := templateOn("box"); got != "box" {
		t.Fatalf("remote on %q", got)
	}
}

func TestEmptyPrecheckNamesEveryKind(t *testing.T) {
	precheck := emptyPrecheck("box")
	if precheck.On != "box" || len(precheck.Statuses) != len(templateKinds) {
		t.Fatalf("precheck %+v", precheck)
	}
	for i, kind := range templateKinds {
		status := precheck.Statuses[i]
		if status.Kind != kind || status.Missing || status.Err != nil {
			t.Fatalf("status %+v", status)
		}
	}
	summary := summarizePrecheck(precheck, "no home")
	if len(summary.Failed) != len(templateKinds) {
		t.Fatalf("summary %+v", summary)
	}
}

func TestTemplateButtonStateFor(t *testing.T) {
	tests := []struct {
		name    string
		summary templateSummary
		checked bool
		want    templateButtonState
	}{
		{"unchecked", templateSummary{}, false, templateButtonClean},
		{"clean", templateSummary{Installed: []TemplateKind{TemplateClaude}}, true, templateButtonClean},
		{"missing", templateSummary{Missing: []TemplateKind{TemplateClaude}}, true, templateButtonWarning},
		{"failed", templateSummary{Failed: []TemplateKind{TemplatePi}}, true, templateButtonDanger},
		{
			"both",
			templateSummary{
				Missing: []TemplateKind{TemplateClaude},
				Failed:  []TemplateKind{TemplatePi},
			},
			true,
			templateButtonDanger,
		},
	}
	for _, tc := range tests {
		if got := templateButtonStateFor(tc.summary, tc.checked); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestInstallResultText(t *testing.T) {
	writeErr := errors.New("write template: disk full")
	text, isErr := installResultText([]TemplateKind{TemplateClaude, TemplateCodex}, writeErr)
	if !isErr {
		t.Fatal("partial install reported as success")
	}
	for _, want := range []string{"jijm-claude", "jijm-codex", "disk full"} {
		if !strings.Contains(text, want) {
			t.Fatalf("partial text %q missing %q", text, want)
		}
	}

	text, isErr = installResultText(nil, writeErr)
	if !isErr || !strings.Contains(text, "disk full") {
		t.Fatalf("failure text %q isErr %v", text, isErr)
	}

	text, isErr = installResultText([]TemplateKind{TemplatePi}, nil)
	if isErr || !strings.Contains(text, "jijm-pi") {
		t.Fatalf("success text %q isErr %v", text, isErr)
	}

	text, isErr = installResultText(nil, nil)
	if isErr || text == "" {
		t.Fatalf("empty success text %q isErr %v", text, isErr)
	}
}

func TestTemplateDetailsShowsReadContent(t *testing.T) {
	ctx := context.Background()
	custom := "---\ncommand: custom-claude --model custom\n---\nUser instructions.\n"
	files := &fakeTemplateFiles{
		files: map[string]string{
			TemplatePath(testHome, TemplateClaude): custom,
		},
		execPaths: map[string]string{"codex": testCodexBin, "pi": testPiBin},
	}
	precheck := PrecheckTemplates(ctx, files, "", testHome)
	if precheck.Statuses[0].Content != custom {
		t.Fatalf("custom content lost: %+v", precheck.Statuses[0])
	}
	a := New("")
	a.templateModalOn, a.templateModalOpen = localTemplateKey, true
	state := a.templateState(localTemplateKey)
	state.home, state.checked, state.precheck = testHome, true, precheck
	tt := ui.NewTester(a.templatesView, 800, 600)
	tt.Frame()
	if !tt.HasText("未安装") {
		t.Fatal("missing template needs an actionable installation hint")
	}
	if tt.HasText(TemplateCodexContent) {
		t.Fatal("missing template displayed built-in content as installed")
	}

	installed, err := InstallTemplates(ctx, files, "", testHome)
	if err != nil || len(installed) != 2 {
		t.Fatalf("install missing templates: %v, %v", installed, err)
	}
	state.precheck = PrecheckTemplates(ctx, files, "", testHome)
	if summary := summarizePrecheck(state.precheck, ""); summary.hasIssue() || len(summary.Installed) != 3 {
		t.Fatalf("templates unavailable after install: %+v", summary)
	}
	for _, kind := range templateKinds {
		if err := tt.Click("select template " + string(kind)); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		want := files.files[TemplatePath(testHome, kind)]
		if want == "" || !tt.HasText(want) || !tt.HasText(TemplatePath(testHome, kind)) {
			t.Fatalf("%s details did not show file content and path (selected=%s): %q", kind, state.selected, tt.Texts())
		}
		if kind == TemplateClaude && (want != custom || tt.HasText(TemplateClaudeContent)) {
			t.Fatal("custom template was replaced by built-in content")
		}
	}

	files.files[TemplatePath(testHome, TemplatePi)] = ""
	state.precheck = PrecheckTemplates(ctx, files, "", testHome)
	tt.Frame()
	if !tt.HasText("模板文件为空") || tt.HasText(TemplatePiContent) {
		t.Fatal("empty user file must not fall back to built-in content")
	}
	readErr := errors.New("permission denied (EACCES)")
	files.readErrs = map[string]error{TemplatePath(testHome, TemplatePi): readErr}
	state.precheck = PrecheckTemplates(ctx, files, "", testHome)
	tt.Frame()
	if !tt.HasText(readErr.Error()) || tt.HasText("模板文件为空") {
		t.Fatal("read failure must remain visible instead of content")
	}
}

func TestTemplateIssueTipNamesKinds(t *testing.T) {
	summary := templateSummary{
		Missing: []TemplateKind{TemplateClaude, TemplateCodex},
		Failed:  []TemplateKind{TemplatePi},
	}
	tip := templateIssueTip(summary)
	for _, want := range []string{"jijm-claude", "jijm-codex", "jijm-pi"} {
		if !strings.Contains(tip, want) {
			t.Fatalf("tip %q missing %q", tip, want)
		}
	}
	if tip := templateIssueTip(templateSummary{}); tip != "" {
		t.Fatalf("clean tip %q", tip)
	}
}
