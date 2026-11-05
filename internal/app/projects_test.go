package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"jijm/internal/hc"
)

// fakeDocStore is an in-memory DocStore. setErrs are consumed one per
// DocSet call, so a test can make the first write conflict and the retry
// succeed.
type fakeDocStore struct {
	value   json.RawMessage
	version uint64
	getErr  error
	setErrs []error
	sets    []docSetCall
}

type docSetCall struct {
	name    string
	value   any
	version uint64
}

func (f *fakeDocStore) DocGet(_ context.Context, name string) (json.RawMessage, uint64, error) {
	if f.getErr != nil {
		return nil, 0, f.getErr
	}
	if name != ProjectsDoc {
		return nil, 0, &hc.RPCError{Code: -32000, Message: "not_found"}
	}
	return f.value, f.version, nil
}

func (f *fakeDocStore) DocSet(_ context.Context, name string, value any, version uint64) (uint64, error) {
	f.sets = append(f.sets, docSetCall{name: name, value: value, version: version})
	if len(f.setErrs) > 0 {
		err := f.setErrs[0]
		f.setErrs = f.setErrs[1:]
		return 0, err
	}
	f.version = version + 1
	f.value, _ = json.Marshal(value)
	return f.version, nil
}

func TestLoadProjectsDefaultsNameAndKeepsVersion(t *testing.T) {
	store := &fakeDocStore{
		version: 4,
		value: json.RawMessage(`{"projects":[
			{"id":"abcdef01","machine":"box","path":"/srv/app","created":5},
			{"id":"abcdef02","name":" docs ","path":"/srv/docs"}
		]}`),
	}
	projects, version, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatal(err)
	}
	if version != 4 {
		t.Errorf("version = %d", version)
	}
	if len(projects) != 2 {
		t.Fatalf("projects = %+v", projects)
	}
	if projects[0].Name != "app" || projects[0].Machine != "box" ||
		projects[0].Path != "/srv/app" || projects[0].Created != 5 {
		t.Errorf("project = %+v", projects[0])
	}
	if projects[1].Name != "docs" {
		t.Errorf("name = %q, want docs", projects[1].Name)
	}
}

func TestLoadProjectsMissingAndEmptyDocuments(t *testing.T) {
	for _, tc := range []struct {
		name  string
		store *fakeDocStore
	}{
		{"missing", &fakeDocStore{getErr: &hc.RPCError{Message: "not_found"}}},
		{"null", &fakeDocStore{value: json.RawMessage("null"), version: 2}},
		{"empty", &fakeDocStore{value: nil}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projects, version, err := LoadProjects(context.Background(), tc.store)
			if err != nil {
				t.Fatal(err)
			}
			if len(projects) != 0 {
				t.Errorf("projects = %+v", projects)
			}
			if tc.name != "null" && version != 0 {
				t.Errorf("version = %d", version)
			}
			if tc.name == "null" && version != 2 {
				t.Errorf("null version = %d, want the document's version", version)
			}
		})
	}
}

func TestLoadProjectsRejectsMalformedAndOversized(t *testing.T) {
	malformed := &fakeDocStore{value: json.RawMessage(`{"projects":`)}
	if _, _, err := LoadProjects(context.Background(), malformed); err == nil {
		t.Fatal("malformed JSON must fail")
	}

	oversized := &fakeDocStore{value: json.RawMessage(
		`{"projects":["` + strings.Repeat("x", projectsDocLimit) + `"]}`)}
	if _, _, err := LoadProjects(context.Background(), oversized); err == nil ||
		!strings.Contains(err.Error(), "limit") {
		t.Fatalf("oversized err = %v", err)
	}
}

func TestSaveProjectsWritesVersionAndValue(t *testing.T) {
	store := &fakeDocStore{version: 3}
	projects := []Project{{ID: "abcdef01", Name: "app", Path: "/srv/app"}}
	result, err := SaveProjects(context.Background(), store, projects, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Version != 4 {
		t.Errorf("version = %d", result.Version)
	}
	if len(store.sets) != 1 {
		t.Fatalf("sets = %+v", store.sets)
	}
	if store.sets[0].name != ProjectsDoc || store.sets[0].version != 3 {
		t.Errorf("set = %+v", store.sets[0])
	}
	body, ok := store.sets[0].value.(projectsDoc)
	if !ok || len(body.Projects) != 1 || body.Projects[0].ID != "abcdef01" {
		t.Errorf("value = %+v", store.sets[0].value)
	}
}

func TestSaveProjectsRetriesAVersionConflictOnce(t *testing.T) {
	conflict := &hc.RPCError{Code: -32000, Message: "doc version conflict"}
	store := &fakeDocStore{version: 9, setErrs: []error{conflict}}
	projects := []Project{{ID: "abcdef01", Path: "/srv/app"}}

	result, err := SaveProjects(context.Background(), store, projects, 3, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(store.sets) != 2 {
		t.Fatalf("sets = %+v", store.sets)
	}
	if store.sets[0].version != 3 {
		t.Errorf("first version = %d", store.sets[0].version)
	}
	if store.sets[1].version != 9 {
		t.Errorf("retry must use the version read again: %d", store.sets[1].version)
	}
	if result.Version != 10 {
		t.Errorf("version = %d", result.Version)
	}
}

func TestSaveProjectsGivesUpAfterThreeConflictRetries(t *testing.T) {
	conflict := &hc.RPCError{Code: -32000, Message: "version_conflict"}
	// The first write plus the three bounded retries all conflict.
	store := &fakeDocStore{version: 9, setErrs: []error{conflict, conflict, conflict, conflict}}
	projects := []Project{{ID: "abcdef01", Path: "/srv/app"}}
	result, err := SaveProjects(context.Background(), store, projects, 3, nil)
	if err == nil {
		t.Fatal("a conflict past the retry limit must be reported")
	}
	if len(store.sets) != docSaveRetries+1 {
		t.Fatalf("sets = %d, want %d", len(store.sets), docSaveRetries+1)
	}
	// The local list is kept for a later save.
	if len(result.Items) != 1 || result.Items[0].ID != "abcdef01" {
		t.Fatalf("the unsaved local list must be kept: %+v", result.Items)
	}
}

func TestSaveProjectsKeepsANonConflictError(t *testing.T) {
	boom := errors.New("connection lost")
	store := &fakeDocStore{setErrs: []error{boom}}
	_, err := SaveProjects(context.Background(), store,
		[]Project{{ID: "abcdef01", Path: "/srv/app"}}, 1, nil)
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if len(store.sets) != 1 {
		t.Fatalf("a transport error must not retry: %+v", store.sets)
	}
}

func TestSaveProjectsEnforcesTheDocumentLimit(t *testing.T) {
	store := &fakeDocStore{}
	projects := []Project{{ID: "abcdef01", Name: strings.Repeat("x", projectsDocLimit)}}
	if _, err := SaveProjects(context.Background(), store, projects, 0, nil); err == nil ||
		!strings.Contains(err.Error(), "limit") {
		t.Fatalf("err = %v", err)
	}
	if len(store.sets) != 0 {
		t.Fatal("an oversized document must not reach doc.set")
	}
}

type fakeProjectExec struct {
	calls int
	spec  hc.ExecSpec
	res   hc.ExecResult
	err   error
}

func (f *fakeProjectExec) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.calls++
	f.spec = spec
	return f.res, f.err
}

func TestValidateProjectChecksTheDirectoryOnItsMachine(t *testing.T) {
	code := int32(0)
	exec := &fakeProjectExec{res: hc.ExecResult{Code: &code}}
	p := Project{ID: "abcdef01", Machine: "box", Path: "/srv/app"}

	if err := ValidateProject(context.Background(), exec, p); err != nil {
		t.Fatal(err)
	}
	if exec.calls != 1 {
		t.Fatalf("calls = %d", exec.calls)
	}
	if exec.spec.On != "box" || exec.spec.Timeout != projectExecTimeout {
		t.Errorf("spec = %+v", exec.spec)
	}
	if len(exec.spec.Argv) != 3 || exec.spec.Argv[0] != "test" ||
		exec.spec.Argv[1] != "-d" || exec.spec.Argv[2] != "/srv/app" {
		t.Errorf("argv = %q", exec.spec.Argv)
	}
}

func TestValidateProjectLocalOmitsOn(t *testing.T) {
	code := int32(0)
	exec := &fakeProjectExec{res: hc.ExecResult{Code: &code}}
	if err := ValidateProject(context.Background(), exec, Project{Path: "/srv/app"}); err != nil {
		t.Fatal(err)
	}
	if exec.spec.On != "" {
		t.Errorf("on = %q", exec.spec.On)
	}
}

func TestValidateProjectFailures(t *testing.T) {
	nonzero := int32(1)
	tests := []struct {
		name string
		p    Project
		exec *fakeProjectExec
		want string
	}{
		{
			name: "empty path",
			p:    Project{Path: "  "},
			exec: &fakeProjectExec{},
			want: "empty",
		},
		{
			name: "relative path",
			p:    Project{Path: "srv/app"},
			exec: &fakeProjectExec{},
			want: "absolute",
		},
		{
			name: "not a directory",
			p:    Project{Path: "/srv/app"},
			exec: &fakeProjectExec{res: hc.ExecResult{
				Code: &nonzero, Stderr: "no such file\n",
			}},
			want: "no such file",
		},
		{
			name: "signal",
			p:    Project{Path: "/srv/app"},
			exec: &fakeProjectExec{res: hc.ExecResult{}},
			want: "exit code",
		},
		{
			name: "timeout",
			p:    Project{Path: "/srv/app"},
			exec: &fakeProjectExec{res: hc.ExecResult{TimedOut: true}},
			want: "timed out",
		},
		{
			name: "transport",
			p:    Project{Path: "/srv/app"},
			exec: &fakeProjectExec{err: errors.New("machine unreachable")},
			want: "machine unreachable",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateProject(context.Background(), tc.exec, tc.p)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if tc.name == "empty path" || tc.name == "relative path" {
				if tc.exec.calls != 0 {
					t.Errorf("path %q reached machine.exec", tc.p.Path)
				}
			}
		})
	}
}

func TestMatchRunPrefersTheProjectLabel(t *testing.T) {
	p := Project{ID: "abcdef01", Machine: "box", Path: "/srv/app"}

	if !MatchRun(p, Run{Project: "abcdef01", Host: "other", Cwd: "/elsewhere"}) {
		t.Error("the project label must match regardless of path and machine")
	}
	// A label for another project is not decisive: the machine and path
	// fallback still decides, as the project rule specifies.
	if !MatchRun(p, Run{Project: "abcdef02", Host: "box", Cwd: "/srv/app"}) {
		t.Error("a different label must still fall back to machine and path")
	}
	if MatchRun(p, Run{Project: "abcdef02", Host: "other", Cwd: "/elsewhere"}) {
		t.Error("neither the label nor the machine and path match")
	}
}

func TestMatchRunFallsBackToMachineAndPath(t *testing.T) {
	p := Project{ID: "abcdef01", Machine: "box", Path: "/srv/app"}
	tests := []struct {
		name string
		run  Run
		want bool
	}{
		{"same path", Run{Host: "box", Cwd: "/srv/app"}, true},
		{"below", Run{Host: "box", Cwd: "/srv/app/sub"}, true},
		{"sibling prefix", Run{Host: "box", Cwd: "/srv/application"}, false},
		{"parent", Run{Host: "box", Cwd: "/srv"}, false},
		{"other machine", Run{Host: "gpu", Cwd: "/srv/app"}, false},
		{"local is not box", Run{Cwd: "/srv/app"}, false},
	}
	for _, tc := range tests {
		if got := MatchRun(p, tc.run); got != tc.want {
			t.Errorf("%s: MatchRun = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMatchRunRootPath(t *testing.T) {
	p := Project{ID: "abcdef01", Path: "/"}
	if !MatchRun(p, Run{Cwd: "/srv/app"}) {
		t.Error("a root project contains every absolute path")
	}
	if MatchRun(p, Run{Cwd: "relative"}) {
		t.Error("a relative cwd must not match")
	}
}

func TestMatchRunCleansTrailingSeparators(t *testing.T) {
	p := Project{ID: "abcdef01", Path: "/srv/app/"}
	if !MatchRun(p, Run{Cwd: "/srv/app"}) {
		t.Error("a trailing separator must not change the root")
	}
	if MatchRun(p, Run{Cwd: "/srv/apps"}) {
		t.Error("/srv/app must not claim /srv/apps")
	}
}

func TestProjectPromptNamesTheProjectRules(t *testing.T) {
	p := Project{ID: "abcdef01", Name: "jijm", Machine: "box", Path: "/srv/app"}
	got := ProjectPrompt(p)
	for _, want := range []string{
		"Active project: jijm",
		"Project machine: box",
		"Project cwd: /srv/app",
		"--cwd /srv/app",
		"--on box",
		"--label jijm.project=abcdef01",
		"hc ls --label jijm.project=abcdef01",
		"never leave it",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt %q does not contain %q", got, want)
		}
	}
}

func TestProjectPromptLocalOmitsOn(t *testing.T) {
	got := ProjectPrompt(Project{ID: "abcdef01", Name: "app", Path: "/srv/app"})
	if strings.Contains(got, "--on") {
		t.Errorf("a local project must not tell the orchestrator to add --on: %q", got)
	}
	if !strings.Contains(got, "Project machine: local") {
		t.Errorf("prompt %q", got)
	}
	if ProjectPrompt(Project{Name: "no id"}) != "" {
		t.Error("a project without an id has no prompt")
	}
}

func TestNewProjectIDIsEightLowercaseHex(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 32; i++ {
		id := newProjectID()
		if len(id) != 8 {
			t.Fatalf("id = %q", id)
		}
		for _, c := range id {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				t.Fatalf("id = %q", id)
			}
		}
		if seen[id] {
			t.Fatalf("duplicate id %q", id)
		}
		seen[id] = true
	}
}

func TestProjectsWithoutCopies(t *testing.T) {
	projects := []Project{{ID: "a"}, {ID: "b"}, {ID: "c"}}
	got := projectsWithout(projects, "b")
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != "c" {
		t.Fatalf("got %+v", got)
	}
	if len(projects) != 3 {
		t.Fatal("projectsWithout must not modify its input")
	}
}

func TestRunsFromCarriesTheProjectLabel(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.Labels["jijm.project"] = " abcdef01 "
	runs := runsFrom(hc.StateFrom(1, []hc.Terminal{term}))
	if len(runs) != 1 || runs[0].Project != "abcdef01" {
		t.Fatalf("runs = %+v", runs)
	}
}
