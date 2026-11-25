package app

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	githubpkg "jijm/internal/github"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// parityFilesLink speaks the wire shapes files.list and files.read speak by
// forwarding to one LocalHost and round-tripping every result through JSON.
type parityFilesLink struct {
	local *host.LocalHost
	root  string
}

func (l *parityFilesLink) Call(ctx context.Context, method string, params, result any) error {
	p, _ := params.(map[string]any)
	projectID, _ := p["project_id"].(string)
	ref := host.ProjectRef{ProjectID: projectID, Cwd: l.root}
	var out any
	var err error
	switch method {
	case "files.list":
		dir, _ := p["dir"].(string)
		out, err = l.local.Files().List(ctx, ref, dir)
	case "files.read":
		file, _ := p["path"].(string)
		out, err = l.local.Files().Read(ctx, ref, file)
	default:
		return host.ErrNotReady
	}
	if err != nil {
		return err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// TestFilesPanelLocalAndRemoteStateMatch is the Files parity contract: one
// fixture yields one panel state through both hosts. Only the transport
// differs; the loader, the path mapping and the staleness rule are shared.
func TestFilesPanelLocalAndRemoteStateMatch(t *testing.T) {
	ctx := context.Background()
	fake := &fakeFilesRPC{execRes: okExec("src/\nREADME.md\n")}
	target := filesTarget{Key: "run:1", On: "box", Root: "/work"}
	local := localFilesSource(fake, target)
	remoteTarget := filesTarget{Key: "remote:c\x00p", Root: "/work"}
	remoteHost := host.NewRemoteHost("box", &parityFilesLink{local: localHostForFiles(fake), root: "/work"},
		host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll})
	remote := filesSource{
		files: remoteHost.Files(),
		ref:   host.ProjectRef{ProjectID: "proj", Machine: "box"},
	}

	listReq := filesRequest{target: target, dir: "/work"}
	remoteListReq := filesRequest{target: remoteTarget, dir: "/work"}
	localData := fetchFilesFrom(ctx, local, listReq)
	remoteData := fetchFilesFrom(ctx, remote, remoteListReq)
	if len(localData.entries) != 2 || localData.err != "" {
		t.Fatalf("local list = %+v", localData)
	}
	if !reflect.DeepEqual(localData.entries, remoteData.entries) {
		t.Fatalf("list differs:\nlocal  = %+v\nremote = %+v", localData.entries, remoteData.entries)
	}

	// A text read: the wire now carries the revision as well, so a remote
	// document saves back through the same compare-and-swap as a local one.
	fake.execRes = okExec(`{"text":"# hello\n","size":8,"revision":"rev-1"}`)
	localRead := fetchFilesFrom(ctx, local, filesRequest{target: target, file: "/work/README.md"})
	remoteRead := fetchFilesFrom(ctx, remote, filesRequest{target: remoteTarget, file: "/work/README.md"})
	if localRead.text != remoteRead.text || localRead.size != remoteRead.size ||
		localRead.binary != remoteRead.binary || localRead.truncated != remoteRead.truncated {
		t.Fatalf("read differs:\nlocal  = %+v\nremote = %+v", localRead, remoteRead)
	}
	if localRead.revision == "" || remoteRead.revision != localRead.revision {
		t.Fatalf("revisions local=%q remote=%q", localRead.revision, remoteRead.revision)
	}

	// A missing file says so identically.
	fake.execRes = okExec(`{"error":"路径不存在"}`)
	localMiss := fetchFilesFrom(ctx, local, filesRequest{target: target, file: "/work/gone.txt"})
	remoteMiss := fetchFilesFrom(ctx, remote, filesRequest{target: remoteTarget, file: "/work/gone.txt"})
	if localMiss.err != remoteMiss.err || !strings.Contains(localMiss.err, "路径不存在") {
		t.Fatalf("missing file local=%q remote=%q", localMiss.err, remoteMiss.err)
	}
}

// localHostForFiles is the LocalHost one machine.exec caller answers.
func localHostForFiles(client filesRPC) *host.LocalHost {
	return host.NewLocalHost("local", nil, nil, host.Caps{}).
		WithFiles(hcFilesRunner{exec: client, timeout: filesTimeout})
}

// TestRemotePanelsNeverRunLocalCommands is the boundary: a remote Files or
// GitHub panel reads its host and never touches this machine's machine.exec,
// filesystem or gh.
func TestRemotePanelsNeverRunLocalCommands(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{
		{Name: "main.go", Path: "main.go"},
	}})
	f.backend.setFilesRead("main.go", remote.FilesReadResult{
		Path: "main.go", Size: 13, Text: "package main\n",
	})
	f.backend.setGitRepos(remote.GitReposResult{
		ProjectID: remoteGitFilesProjectID, Root: "/work", Paths: []string{"/work/repoA"},
	})
	f.backend.setGitHubSnapshot("/work/repoA", remoteGitHubWireSnapshot("octocat"))
	f.online()
	forbidden := &forbiddenFilesRPC{t: t}
	f.ui.do(t, func() {
		f.app.files.rpc = forbidden
		f.app.execOverride = forbidden
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
		f.app.loadFiles()
	})
	f.waitFiles("the host's root listing", func(a *App) bool {
		return len(a.files.data.entries) == 1 && !a.files.loading
	})
	f.ui.do(t, func() { f.app.openFilesFile("main.go") })
	f.waitFiles("the host's file", func(a *App) bool {
		return a.files.data.text == "package main\n" && !a.files.loading
	})
	f.ui.do(t, func() {
		f.app.inspector.tab = inspectorGitHub
		f.app.ensureGitHubLoaded()
	})
	f.waitGitHub("the host's snapshot", func(a *App) bool {
		return a.github.data.login == "octocat"
	})
}

// TestFilesPanelSaveIsGatedByHostCapability pins the write gate: a remote
// Files target never saves into this machine's filesystem, and a local one
// still does.
func TestFilesPanelSaveIsGatedByHostCapability(t *testing.T) {
	a := New("")
	a.files.req.target = filesTarget{Key: "remote:c\x00p", Root: remoteFilesRoot}
	a.files.workspace.document = filesDocument{
		target: a.files.req.target, path: remoteFilesRoot + "/README.md",
		original: "a", text: "b", revision: "rev-1",
	}
	if a.filesCanWrite() {
		t.Fatal("a remote Files target reports CanWrite true")
	}
	a.saveFilesDocument()
	if a.files.workspace.saving {
		t.Fatal("a remote Files target started a save")
	}
	if !strings.Contains(a.files.workspace.saveErr, "只读") {
		t.Fatalf("save error = %q, want the read-only reason", a.files.workspace.saveErr)
	}

	a.files.req.target = filesTarget{Key: "run:1", On: "box", Root: "/work"}
	if !a.filesCanWrite() {
		t.Fatal("a local Files target reports CanWrite false")
	}
}

// parityGitHubRunner answers one snapshot's gh and git commands, so a local
// and a remote read are fed identical GitHub state.
type parityGitHubRunner struct{}

func (parityGitHubRunner) Run(_ context.Context, _ string, argv []string) (githubpkg.Result, error) {
	line := strings.Join(argv, " ")
	ok := func(stdout string) (githubpkg.Result, error) { return githubpkg.Result{Stdout: stdout}, nil }
	isGit := strings.HasSuffix(argv[0], "git")
	switch {
	case isGit && strings.Contains(line, " remote get-url origin"):
		return ok("git@github.com:o/repoA.git\n")
	case isGit && strings.Contains(line, " branch --show-current"):
		return ok("feat/parity\n")
	case strings.HasSuffix(line, " api user"):
		return ok(`{"login":"octocat"}`)
	case strings.Contains(line, " pr list "):
		return ok(`[{"number":12,"title":"Fix the thing","state":"OPEN","author":{"login":"ada"},` +
			`"url":"https://github.com/o/repoA/pull/12","updatedAt":"2026-11-13T10:00:00Z",` +
			`"headRefName":"feat/parity","baseRefName":"main","statusCheckRollup":[]}]`)
	case strings.Contains(line, " pr checks "):
		return ok(`[{"name":"CI","state":"SUCCESS","bucket":"pass","event":"push"}]`)
	case strings.Contains(line, " run list "):
		return ok(`[{"databaseId":99,"displayTitle":"Fix the thing","workflowName":"CI",` +
			`"headBranch":"feat/parity","status":"completed","conclusion":"success",` +
			`"event":"push","createdAt":"2026-11-12T09:00:00Z","url":"https://ci/99"}]`)
	case strings.Contains(line, " issue list "):
		return ok(`[{"number":7,"title":"Crash","url":"https://gh/7","labels":[{"name":"bug"}],` +
			`"comments":3,"updatedAt":"2026-11-11T08:00:00Z"}]`)
	}
	return githubpkg.Result{Code: 1, Stderr: "unexpected " + line}, nil
}

// parityGitHubLink forwards github.snapshot to one LocalHost through JSON.
type parityGitHubLink struct{ local *host.LocalHost }

func (l *parityGitHubLink) Call(ctx context.Context, method string, params, result any) error {
	p, _ := params.(map[string]any)
	projectID, _ := p["project_id"].(string)
	repo, _ := p["repo"].(string)
	if method != "github.snapshot" {
		return host.ErrNotReady
	}
	out, err := l.local.GitHub().Snapshot(ctx, host.ProjectRef{ProjectID: projectID, Cwd: "/work/repoA"}, repo)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// TestGitHubPanelLocalAndRemoteStateMatch is the GitHub parity contract: the
// same fixture data produces the same panel state through both hosts, because
// both go through the one snapshot loader and mapping.
func TestGitHubPanelLocalAndRemoteStateMatch(t *testing.T) {
	ctx := context.Background()
	deps := host.GitHubDeps{
		Runner:  func(string) githubpkg.Runner { return parityGitHubRunner{} },
		FindGH:  func(string) (string, error) { return "/opt/gh", nil },
		FindGit: func() (string, error) { return "/usr/bin/git", nil },
		Timeout: time.Second,
	}
	localHost := host.NewLocalHost("local", nil, nil, host.Caps{}).WithGitHub(deps)
	remoteHost := host.NewRemoteHost("box", &parityGitHubLink{local: localHost},
		host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll})

	localRes, err := localHost.GitHub().Snapshot(ctx, host.ProjectRef{Cwd: "/work/repoA"}, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteRes, err := remoteHost.GitHub().Snapshot(ctx, host.ProjectRef{ProjectID: "proj"}, "")
	if err != nil {
		t.Fatal(err)
	}
	localData := githubDataFromHost(localRes, nil, "", githubRequestKey("/work/repoA", githubpkg.Remote{Owner: "o", Name: "repoA"}, "feat/parity"))
	remoteData := githubDataFromHost(remoteRes, nil, "box", "remote-github:c\x00/work/repoA")
	// The cache key, the host label and the read time are the target's, not
	// the data's.
	localKey, remoteKey := localData.key, remoteData.key
	localData.key, remoteData.key = "", ""
	localData.remoteHost, remoteData.remoteHost = "", ""
	localData.loadedAt, remoteData.loadedAt = time.Time{}, time.Time{}
	if !reflect.DeepEqual(localData, remoteData) {
		t.Fatalf("panel data differs:\nlocal  = %+v\nremote = %+v", localData, remoteData)
	}
	if localKey == "" || remoteKey == "" {
		t.Fatal("a snapshot lost its cache key")
	}
	if localData.login != "octocat" || localData.pr == nil || localData.pr.Number != 12 ||
		len(localData.checks) != 1 || len(localData.runs) != 1 || len(localData.issues) != 1 {
		t.Fatalf("fixture data = %+v", localData)
	}
	if localData.pr.UpdatedAt.UnixMilli() != time.Date(2026, 11, 13, 10, 0, 0, 0, time.UTC).UnixMilli() {
		t.Fatalf("pr time = %v, want Unix milliseconds", localData.pr.UpdatedAt)
	}
}

// TestHostPanelDomainGates pins the domain bits: a same-version host without
// Files or GitHub disables that panel as a whole with one reason, and an old
// host gets the one upgrade prompt.
func TestHostPanelDomainGates(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{{Name: "main.go", Path: "main.go"}}})
	f.online()
	f.waitGit("the host hello", func(a *App) bool {
		_, seen := a.remoteHostCaps()
		return seen
	})
	f.ui.do(t, func() {
		link := f.app.remoteChatLink()
		link.hostDomains.Store(host.DomainGit | host.DomainTerminal)
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
	})
	var filesMissing, githubMissing bool
	f.ui.do(t, func() {
		filesMissing = f.app.hostMissingDomain(host.DomainFiles)
		githubMissing = f.app.hostMissingDomain(host.DomainGitHub)
	})
	if !filesMissing || !githubMissing {
		t.Fatalf("domain gates files=%v github=%v, want both missing", filesMissing, githubMissing)
	}
	if f.app.hostMissingDomain(host.DomainGit) {
		t.Fatal("the Git domain reads as missing")
	}

	filesTester := ui.NewTester(func(c *ui.Context) { f.app.filesPanelView(c) }, 700, 900)
	filesTester.Frame()
	if !filesTester.HasText("该主机未提供文件") {
		t.Fatalf("files panel = %q, want the disabled domain state", filesTester.Texts())
	}

	// The upgrade prompt outranks a missing domain: one message, not two.
	f.ui.do(t, func() { f.app.remoteChatLink().hostAPI.Store(-1) })
	filesTester.Frame()
	if !filesTester.HasText("host 版本过旧") {
		t.Fatalf("files panel = %q, want the upgrade prompt", filesTester.Texts())
	}
}

// TestFilesPanelUpgradePromptWhole pins the low-version gate on the Files tab
// itself: an old host shows one upgrade prompt instead of reading files.
func TestFilesPanelUpgradePromptWhole(t *testing.T) {
	f := newRemoteGitFilesTestFixtureHostAPI(t, "127.0.0.1:0", -1)
	f.backend.setFilesList("", remote.FilesListResult{Entries: []remote.FileEntry{{Name: "main.go", Path: "main.go"}}})
	f.online()
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
	})
	tt := ui.NewTester(func(c *ui.Context) { f.app.filesPanelView(c) }, 700, 900)
	tt.Frame()
	if !tt.HasText("host 版本过旧") {
		t.Fatalf("files panel = %q, want the upgrade prompt", tt.Texts())
	}
}
