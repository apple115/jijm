package app

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
	"jijm/internal/host"
	"jijm/internal/remote"
)

// parityGitRun answers the commands both hosts issue from one fixture, so a
// local read and a remote read are fed identical repository state.
func parityGitRun(argv []string) git.Result {
	line := strings.Join(argv, " ")
	switch {
	case strings.Contains(line, " status "):
		return git.Result{Stdout: "## feat/parity...origin/feat/parity [ahead 2]\x00 M src/app.go\x00?? notes.md\x00"}
	case strings.Contains(line, " diff --stat "):
		return git.Result{Stdout: " src/app.go | 2 +-\n 1 file changed, 1 insertion(+), 1 deletion(-)\n"}
	case strings.Contains(line, " log "):
		return git.Result{Stdout: "aaaabbbbccccdddd\x1faaaabbb\x1fAda\x1f1762764001\x1fada@example.com\x1f\x1fHEAD -> feat/parity\x1fremote commit\n"}
	case strings.Contains(line, "worktree list"):
		return git.Result{Stdout: "worktree /work\nHEAD aaaabbbbccccdddd\nbranch refs/heads/feat/parity\n\nworktree /work-topic\nHEAD bbbbccccdddd0000\nbranch refs/heads/topic\n\n"}
	case strings.Contains(line, " branch "):
		return git.Result{Stdout: "*\x00feat/parity\x00origin/feat/parity\x00\n \x00topic\x00\x00\n"}
	case strings.Contains(line, " show "):
		return git.Result{Stdout: parityPatch}
	case strings.Contains(line, " diff "):
		return git.Result{Stdout: parityPatch}
	case strings.Contains(line, "rev-parse --show-toplevel"):
		return git.Result{Stdout: "/work\n"}
	case strings.HasPrefix(line, "ls "):
		return git.Result{Stdout: ".git\nsrc/\n"}
	default:
		return git.Result{Stderr: "unexpected " + line, Code: 1}
	}
}

const parityPatch = "diff --git a/src/app.go b/src/app.go\n" +
	"--- a/src/app.go\n" +
	"+++ b/src/app.go\n" +
	"@@ -1 +1 @@\n" +
	"-old\n" +
	"+new\n"

// parityGitLink speaks the wire shapes a real server speaks by forwarding to
// the same LocalHost and round-tripping every result through JSON.
type parityGitLink struct {
	t     *testing.T
	local *host.LocalHost
}

func (l *parityGitLink) Call(ctx context.Context, method string, params, result any) error {
	l.t.Helper()
	p, _ := params.(map[string]any)
	projectID, _ := p["project_id"].(string)
	repo, _ := p["repo"].(string)
	contextLines, _ := p["context"].(int)
	ref := host.ProjectRef{ProjectID: projectID, Cwd: "/work"}
	var out any
	var err error
	switch method {
	case "git.repos":
		out, err = l.local.Git().Repos(ctx, ref)
	case "git.status":
		limit, _ := p["limit"].(int)
		out, err = l.local.Git().Status(ctx, ref, repo, limit)
	case "git.worktrees":
		out, err = l.local.Git().Worktrees(ctx, ref, repo)
	case "git.branches":
		out, err = l.local.Git().Branches(ctx, ref, repo)
	case "git.diff", "git.worktree":
		raw, _ := json.Marshal(p["entry"])
		var entry host.Entry
		_ = json.Unmarshal(raw, &entry)
		if method == "git.diff" {
			out, err = l.local.Git().FileDiff(ctx, ref, repo, entry, contextLines)
		} else {
			out, err = l.local.Git().WorktreeDiff(ctx, ref, repo, contextLines)
		}
	case "git.commit":
		hash, _ := p["hash"].(string)
		diff, diffErr := l.local.Git().CommitDiff(ctx, ref, repo, hash, contextLines)
		if diffErr != nil {
			return diffErr
		}
		out = host.CommitResult{
			ProjectID: projectID, Hash: hash,
			Patch: host.Text{Text: diff.Text, Truncated: diff.Truncated, Note: diff.Note},
			Error: diff.Error,
		}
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

// TestGitLocalAndRemotePanelStateMatch is the parity contract: the same
// fixture data produces the same panel state through both hosts. Only the
// transport differs; the loader, mapping and staleness rules are shared.
func TestGitLocalAndRemotePanelStateMatch(t *testing.T) {
	runner := fakeGitRunner{fn: parityGitRun}
	local := host.NewLocalHost("local", runner, nil, host.Caps{})
	remoteHost := host.NewRemoteHost("box", &parityGitLink{t: t, local: local}, host.Caps{
		Version: host.HostAPIVersion, Domains: host.DomainsAll,
	})
	localRef := host.ProjectRef{Machine: "box", Cwd: "/work"}
	remoteRef := host.ProjectRef{ProjectID: "proj", Machine: "box", Cwd: "/work"}
	ctx := context.Background()

	localData := fetchGitHost(ctx, local.Git(), localRef, "", gitLogLimit)
	remoteData := fetchGitHost(ctx, remoteHost.Git(), remoteRef, "", gitLogLimit)
	if !reflect.DeepEqual(localData, remoteData) {
		t.Fatalf("panel data differs:\nlocal  = %+v\nremote = %+v", localData, remoteData)
	}
	if localData.Status.Branch != "feat/parity" || len(localData.Status.Entries) != 2 ||
		len(localData.Log.Commits) != 1 || len(localData.Worktrees) != 2 ||
		len(localData.Branches) != 2 {
		t.Fatalf("fixture panel data = %+v", localData)
	}

	entry := git.Entry{X: "M", Y: " ", Path: "src/app.go"}
	localDiff, localErr := local.Git().FileDiff(ctx, localRef, "", host.Entry(entry), 10)
	remoteDiff, remoteErr := remoteHost.Git().FileDiff(ctx, remoteRef, "", host.Entry(entry), 10)
	localState, localText := gitFileDiffFromHost(localDiff, entry, localErr)
	remoteState, remoteText := gitFileDiffFromHost(remoteDiff, entry, remoteErr)
	if !reflect.DeepEqual(localState, remoteState) || localText != remoteText {
		t.Fatalf("file patch differs:\nlocal  = %+v %q\nremote = %+v %q",
			localState, localText, remoteState, remoteText)
	}
	if localState.Staged.Text != parityPatch && localState.Work.Text != parityPatch {
		t.Fatalf("file patch = %+v, want the fixture patch", localState)
	}

	localCommit, localErr := local.Git().CommitDiff(ctx, localRef, "", "aaaabbbbccccdddd", 3)
	remoteCommit, remoteErr := remoteHost.Git().CommitDiff(ctx, remoteRef, "", "aaaabbbbccccdddd", 3)
	localCommitState, localCommitText := gitCommitDiffFromHost(localCommit, localErr)
	remoteCommitState, remoteCommitText := gitCommitDiffFromHost(remoteCommit, remoteErr)
	if !reflect.DeepEqual(localCommitState, remoteCommitState) || localCommitText != remoteCommitText {
		t.Fatalf("commit patch differs:\nlocal  = %+v %q\nremote = %+v %q",
			localCommitState, localCommitText, remoteCommitState, remoteCommitText)
	}

	localTree, localErr := local.Git().WorktreeDiff(ctx, localRef, "", 100)
	remoteTree, remoteErr := remoteHost.Git().WorktreeDiff(ctx, remoteRef, "", 100)
	localTreeState, localTreeText := gitFileDiffFromHost(localTree, git.Entry{}, localErr)
	remoteTreeState, remoteTreeText := gitFileDiffFromHost(remoteTree, git.Entry{}, remoteErr)
	if !reflect.DeepEqual(localTreeState, remoteTreeState) || localTreeText != remoteTreeText {
		t.Fatalf("worktree patch differs:\nlocal  = %+v %q\nremote = %+v %q",
			localTreeState, localTreeText, remoteTreeState, remoteTreeText)
	}
}

// TestRemoteGitLowHostVersionShowsOneUpgradePrompt pins the version gate: a
// host that predates host_api gets one upgrade prompt, not a per-feature
// guard, and every write stays refused by the capability gate.
func TestRemoteGitLowHostVersionShowsOneUpgradePrompt(t *testing.T) {
	f := newRemoteGitFilesTestFixtureHostAPI(t, "127.0.0.1:0", -1)
	f.backend.setGitStatus(remote.GitStatusResult{
		Branch:  "host-main",
		Entries: []remote.GitEntry{{X: "M", Y: " ", Path: "src/app.go"}},
	})
	f.online()
	f.waitGit("the host's hello contract", func(a *App) bool {
		caps, seen := a.remoteGitCaps()
		return seen && caps.Outdated()
	})
	f.ui.do(t, func() {
		f.app.git.open = true
		f.app.loadGit()
	})
	f.waitGit("the host's status despite the old contract", func(a *App) bool {
		return a.git.data.Status.Branch == "host-main"
	})

	var canWrite bool
	var needsUpgrade bool
	f.ui.do(t, func() {
		canWrite = f.app.gitCanWrite()
		needsUpgrade = f.app.gitHostNeedsUpgrade()
	})
	if canWrite {
		t.Fatal("an old remote host reports CanWrite true")
	}
	if !needsUpgrade {
		t.Fatal("an old remote host is not marked for upgrade")
	}

	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().FillHeight().Children(func() {
			f.app.gitPanelHeader(c)
			f.app.gitPanelBody(c)
		})
	}, 700, 900)
	tt.Frame()
	if !tt.HasText("host 版本过旧") {
		t.Fatalf("the old host shows no upgrade prompt: %q", tt.Texts())
	}
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "不支持提交详情") {
		t.Fatalf("the old host shows a per-feature guard as well: %q", tt.Texts())
	}
}
