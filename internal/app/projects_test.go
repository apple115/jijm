package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"jijm/internal/hc"
)

type fakeDocStore struct {
	projects []Project
	getErr   error
	setErrs  []error
	upserts  []Project
	removes  []string
}

func (f *fakeDocStore) LoadChats(context.Context) ([]Chat, error) { return nil, nil }
func (f *fakeDocStore) UpdateChatFields(Chat) error               { return nil }
func (f *fakeDocStore) RemoveChat(string) error                   { return nil }

func (f *fakeDocStore) LoadProjects(_ context.Context) ([]Project, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return cloneProjects(f.projects), nil
}

func (f *fakeDocStore) UpsertProject(p Project) error {
	f.upserts = append(f.upserts, p)
	if len(f.setErrs) > 0 {
		err := f.setErrs[0]
		f.setErrs = f.setErrs[1:]
		return err
	}
	for i := range f.projects {
		if f.projects[i].ID == p.ID {
			f.projects[i] = p
			return nil
		}
	}
	f.projects = append(f.projects, p)
	return nil
}

func (f *fakeDocStore) RemoveProject(id string) error {
	f.removes = append(f.removes, id)
	if len(f.setErrs) > 0 {
		err := f.setErrs[0]
		f.setErrs = f.setErrs[1:]
		return err
	}
	out := f.projects[:0]
	for _, p := range f.projects {
		if p.ID != id {
			out = append(out, p)
		}
	}
	f.projects = out
	return nil
}

func TestLoadProjectsDefaultsName(t *testing.T) {
	store := &fakeDocStore{
		projects: []Project{
			{ID: "abcdef01", Machine: "box", Path: "/srv/app", Created: 5},
			{ID: "abcdef02", Name: " docs ", Path: "/srv/docs"},
		},
	}
	projects, err := LoadProjects(context.Background(), store)
	if err != nil {
		t.Fatal(err)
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
		{"empty", &fakeDocStore{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projects, err := LoadProjects(context.Background(), tc.store)
			if err != nil {
				t.Fatal(err)
			}
			if len(projects) != 0 {
				t.Errorf("projects = %+v", projects)
			}
		})
	}
}

func TestFakeDocStoreKeepsError(t *testing.T) {
	boom := errors.New("connection lost")
	store := &fakeDocStore{setErrs: []error{boom}}
	err := store.UpsertProject(Project{ID: "abcdef01", Path: "/srv/app"})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if len(store.upserts) != 1 {
		t.Fatalf("upserts = %+v", store.upserts)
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

func TestRunsFromCarriesTheProjectLabel(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	term.Labels["jijm.project"] = " abcdef01 "
	runs := runsFrom(hc.StateFrom(1, []hc.Terminal{term}))
	if len(runs) != 1 || runs[0].Project != "abcdef01" {
		t.Fatalf("runs = %+v", runs)
	}
}
