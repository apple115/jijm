package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

// wireLink speaks the wire shapes a real server speaks by forwarding to the
// same LocalHost and round-tripping every result through JSON. It is the
// test's stand-in for the host process, so a local read and a remote read are
// fed identical fixture data.
type wireLink struct {
	local *LocalHost
	// root is the project path the link's host resolves. Empty is /work.
	root  string
	calls []string
}

func (l *wireLink) Call(ctx context.Context, method string, params, result any) error {
	l.calls = append(l.calls, method)
	p, _ := params.(map[string]any)
	projectID, _ := p["project_id"].(string)
	root := l.root
	if root == "" {
		root = "/work"
	}
	ref := ProjectRef{ProjectID: projectID, Cwd: root}
	var out any
	var err error
	switch method {
	case "files.list":
		dir, _ := p["dir"].(string)
		out, err = l.local.Files().List(ctx, ref, dir)
	case "files.read":
		file, _ := p["path"].(string)
		out, err = l.local.Files().Read(ctx, ref, file)
	case "files.save":
		file, _ := p["path"].(string)
		text, _ := p["text"].(string)
		revision, _ := p["revision"].(string)
		out, err = l.local.Files().Save(ctx, ref, file, text, revision)
	case "dir.list":
		dir, _ := p["path"].(string)
		out, err = l.local.Files().DirList(ctx, dir)
	case "github.snapshot":
		repo, _ := p["repo"].(string)
		out, err = l.local.GitHub().Snapshot(ctx, ref, repo)
	case "github.prs":
		repo, _ := p["repo"].(string)
		scope, _ := p["scope"].(string)
		state, _ := p["state"].(string)
		limit, _ := p["limit"].(int)
		var prs []GitHubPullRequest
		prs, err = l.local.GitHub().SearchPullRequests(ctx, ref, repo, PullRequestQuery{Scope: scope, State: state, Limit: limit})
		out = GitHubPullRequestsResult{PRs: prs}
	case "github.checks":
		repo, _ := p["repo"].(string)
		number, _ := p["number"].(int)
		var checks []GitHubCheck
		checks, err = l.local.GitHub().PullRequestChecks(ctx, ref, repo, number)
		out = GitHubChecksResult{Checks: checks}
	case "github.prCommit":
		repo, _ := p["repo"].(string)
		hash, _ := p["hash"].(string)
		var pr *GitHubPullRequest
		pr, err = l.local.GitHub().PullRequestForCommit(ctx, ref, repo, hash)
		out = GitHubPRCommitResult{PR: pr}
	case "github.prActivity":
		repo, _ := p["repo"].(string)
		number, _ := p["number"].(int)
		out, err = l.local.GitHub().PullRequestActivity(ctx, ref, repo, number)
	default:
		return ErrNotReady
	}
	if err != nil {
		return err
	}
	raw, marshalErr := json.Marshal(out)
	if marshalErr != nil {
		return marshalErr
	}
	return json.Unmarshal(raw, result)
}

// fixtureFiles answers the Files helper's commands, so a panel read needs no
// real checkout.
type fixtureFiles struct {
	calls []string
}

func (f *fixtureFiles) Exec(_ context.Context, on, _ string, argv []string, input []byte, _ time.Duration) (FilesCommand, error) {
	f.calls = append(f.calls, on+" "+joinArgv(argv))
	code := func(n int) *int { return &n }
	switch {
	case len(argv) >= 2 && argv[0] == "test" && argv[1] == "-d":
		return FilesCommand{Code: code(0)}, nil
	case len(argv) >= 3 && argv[0] == "ls":
		return FilesCommand{Code: code(0), Stdout: "src/\nREADME.md\n"}, nil
	case len(argv) >= 3 && argv[0] == "python3":
		var op FilesOperation
		_ = json.Unmarshal(input, &op)
		switch op.Op {
		case "read":
			return FilesCommand{Code: code(0), Stdout: `{"text":"# hello\n","size":8,"revision":"rev-1"}`}, nil
		case "save":
			return FilesCommand{Code: code(0), Stdout: `{"revision":"rev-2"}`}, nil
		}
		return FilesCommand{Code: code(1), Stderr: "unexpected op " + op.Op}, nil
	}
	return FilesCommand{Code: code(1), Stderr: "unexpected " + joinArgv(argv)}, nil
}

func joinArgv(argv []string) string {
	out := ""
	for i, arg := range argv {
		if i > 0 {
			out += " "
		}
		out += arg
	}
	return out
}

// TestLocalAndRemoteFilesAgree feeds one fixture to both Files
// implementations and requires the same answer. The revision and image bytes
// are the only documented difference: the wire carries no write, so a remote
// read is read-only.
func TestLocalAndRemoteFilesAgree(t *testing.T) {
	ctx := context.Background()
	runner := &fixtureFiles{}
	local := NewLocalHost("local", nil, nil, Caps{}).WithFiles(runner)
	link := &wireLink{local: local}
	remote := NewRemoteHost("box", link, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Machine: "", Cwd: "/work"}

	localList, err := local.Files().List(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteList, err := remote.Files().List(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localList, remoteList) || len(localList.Entries) != 2 {
		t.Fatalf("list local=%+v remote=%+v", localList, remoteList)
	}

	localRead, err := local.Files().Read(ctx, ref, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	remoteRead, err := remote.Files().Read(ctx, ref, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if localRead.Text != remoteRead.Text || localRead.Size != remoteRead.Size ||
		localRead.Binary != remoteRead.Binary || localRead.Truncated != remoteRead.Truncated {
		t.Fatalf("read local=%+v remote=%+v", localRead, remoteRead)
	}
	if localRead.Revision == "" {
		t.Fatal("the local read has no revision, so a save would be refused")
	}
	if remoteRead.Revision != localRead.Revision {
		t.Fatalf("remote revision = %q, want the local read's %q", remoteRead.Revision, localRead.Revision)
	}
	if got := link.calls; len(got) != 2 || got[0] != "files.list" || got[1] != "files.read" {
		t.Fatalf("wire calls = %q", got)
	}
}

// TestFilesHostReadsItsOwnDisk checks the server-side host: without a
// machine.exec runner the Files domain reads this process's filesystem, and a
// remote client sees the same listing and text.
func TestFilesHostReadsItsOwnDisk(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("# hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	local := NewLocalHost("local", nil, nil, Caps{})
	remote := NewRemoteHost("box", &wireLink{local: local, root: root}, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{ProjectID: "proj", Cwd: root}

	localList, err := local.Files().List(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	remoteList, err := remote.Files().List(ctx, ref, "")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localList, remoteList) {
		t.Fatalf("list local=%+v remote=%+v", localList, remoteList)
	}
	if len(localList.Entries) != 2 || localList.Entries[0].Name != "src" || !localList.Entries[0].Dir {
		t.Fatalf("listing = %+v, want the directory first", localList.Entries)
	}

	localRead, err := local.Files().Read(ctx, ref, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	remoteRead, err := remote.Files().Read(ctx, ref, "README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localRead, remoteRead) || localRead.Text != "# hello\n" {
		t.Fatalf("read local=%+v remote=%+v", localRead, remoteRead)
	}
}

// TestFilesPathsStayInsideTheProject pins the boundary: a path that escapes
// the project is refused identically by both implementations, before any
// command runs.
func TestFilesPathsStayInsideTheProject(t *testing.T) {
	ctx := context.Background()
	runner := &fixtureFiles{}
	local := NewLocalHost("local", nil, nil, Caps{}).WithFiles(runner)
	remote := NewRemoteHost("box", &wireLink{local: local}, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	ref := ProjectRef{Cwd: "/work"}
	for _, bad := range []string{"../etc/passwd", "/etc/passwd", "a/../../b"} {
		if _, err := local.Files().List(ctx, ref, bad); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("local list(%q) err = %v, want ErrFileInvalid", bad, err)
		}
		if _, err := remote.Files().List(ctx, ref, bad); !errors.Is(err, ErrFileInvalid) {
			t.Errorf("remote list(%q) err = %v, want ErrFileInvalid", bad, err)
		}
	}
	if len(runner.calls) != 0 {
		t.Fatalf("a refused path ran commands: %q", runner.calls)
	}
}

// TestRemoteHostFilesCannotWrite pins the Files write gate for a host that
// predates the write RPCs: its Files domain stays read-only, while the local
// one writes.
func TestRemoteHostFilesCannotWrite(t *testing.T) {
	local := NewLocalHost("local", nil, nil, Caps{}).WithFiles(&fixtureFiles{})
	old := NewRemoteHost("box", &wireLink{local: local}, Caps{Version: HostWriteAPIVersion - 1, Domains: DomainsAll})
	if old.Files().CanWrite() {
		t.Fatal("a host below the write version reports Files CanWrite true")
	}
	if !local.Files().CanWrite() {
		t.Fatal("local Files domain reports CanWrite false")
	}
}

// TestDirListServesTheHostFilesystem covers dir.list's host half.
func TestDirListServesTheHostFilesystem(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	local := NewLocalHost("local", nil, nil, Caps{})
	remote := NewRemoteHost("box", &wireLink{local: local}, Caps{Version: HostAPIVersion, Domains: DomainsAll})
	localResult, err := local.Files().DirList(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	remoteResult, err := remote.Files().DirList(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(localResult, remoteResult) || len(localResult.Entries) != 2 ||
		!localResult.Entries[0].Dir || localResult.Entries[1].Name != "a.txt" {
		t.Fatalf("dir list local=%+v remote=%+v", localResult, remoteResult)
	}
	if _, err := local.Files().DirList(ctx, "relative/dir"); !errors.Is(err, ErrFileInvalid) {
		t.Fatalf("relative dir err = %v, want ErrFileInvalid", err)
	}
}
