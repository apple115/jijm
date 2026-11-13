package app

import (
	"context"
	"errors"
	"strings"
	"time"

	githubpkg "jijm/internal/github"
	"jijm/internal/hc"
	"jijm/internal/remote"
)

// The host's GitHub read (spec: remote GitHub inspector). A jijm host answers
// github.snapshot with its own gh and git: the client sends only the project
// id and an optional repository path, and the host resolves both executables
// on its own machine. Nothing here reads the client's settings or paths.

// hostFindGH and hostFindGit resolve the host's executables. They are
// variables so a test can describe a host without gh. Production resolves
// through PATH and the fixed directories github.FindGH knows, never through
// the client's configured gh path.
var (
	hostFindGH  = githubpkg.FindGH
	hostFindGit = githubpkg.FindGit
)

var _ remote.GitHubBackend = (*App)(nil)

// hcGitHubRunner adapts machine.exec to github.Runner. Each command names its
// working directory; hc runs it on the project's machine.
type hcGitHubRunner struct {
	exec    execCaller
	on      string
	timeout time.Duration
}

func (r hcGitHubRunner) Run(ctx context.Context, dir string, argv []string) (githubpkg.Result, error) {
	res, err := r.exec.Exec(ctx, hc.ExecSpec{
		On:      r.on,
		Cwd:     dir,
		Argv:    argv,
		Timeout: r.timeout,
	})
	if err != nil {
		return githubpkg.Result{}, err
	}
	code := -1
	if res.Code != nil {
		code = int(*res.Code)
	}
	return githubpkg.Result{
		Stdout: res.Stdout, Stderr: res.Stderr, Code: code, TimedOut: res.TimedOut,
	}, nil
}

// hostGitHubLabel names the machine a read ran on for error text: the
// project's machine, or "本机" for this host's own projects.
func hostGitHubLabel(on string) string {
	if name := strings.TrimSpace(on); name != "" {
		return name
	}
	return "本机"
}

// hostGitHubText prefixes a host-specific sentence with its machine, so a
// client never mistakes a host failure for one on its own Mac.
func hostGitHubText(on, text string) string {
	if strings.TrimSpace(on) == "" {
		return "本机" + text
	}
	return strings.TrimSpace(on) + " 上" + text
}

// GitHubSnapshot is the host half of github.snapshot. The project path is
// resolved on this host; repo, when set, must be an absolute repository root
// under that project. A missing gh, an unauthenticated gh and a checkout
// without a GitHub remote are reported in ErrCode, not as errors, so the
// client can show an actionable state.
func (a *App) GitHubSnapshot(projectID, repo string) (remote.GitHubSnapshotResult, error) {
	exec, on, root, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitHubSnapshotResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
	defer cancel()

	cwd := root
	if strings.TrimSpace(repo) != "" {
		cwd, err = a.validateGitRepo(ctx, exec, on, root, repo)
		if err != nil {
			return remote.GitHubSnapshotResult{}, err
		}
	}

	// The host's own executables: the client's configured gh path names a
	// file that need not exist here.
	gitPath, _ := hostFindGit()
	ghPath, ghErr := hostFindGH("")
	client := &githubpkg.Client{
		GHPath:  ghPath,
		GitPath: gitPath,
		Runner:  hcGitHubRunner{exec: exec, on: on, timeout: githubCommandTimeout},
		Timeout: githubCommandTimeout,
	}

	inspected := client.InspectRepo(ctx, cwd)
	result := remote.GitHubSnapshotResult{
		ProjectID: projectID,
		Repo:      hostGitHubRepo(inspected),
	}
	if inspected.Remote.String() == "" {
		result.ErrCode = "no_remote"
		result.Error = hostGitHubText(on, "的仓库没有 origin，或 origin 不是 github.com")
		return result, nil
	}
	if ghErr != nil || strings.TrimSpace(ghPath) == "" {
		result.ErrCode = "gh_missing"
		result.Error = hostGitHubText(on, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		return result, nil
	}

	snap, snapErr := client.Snapshot(ctx, cwd, inspected.Remote, inspected.Branch)
	if snapErr != nil {
		if errors.Is(snapErr, githubpkg.ErrNotLoggedIn) {
			result.ErrCode = "not_logged_in"
			result.Error = hostGitHubText(on, "的 gh 未登录；请在该主机运行 gh auth login")
		} else {
			result.Error = hostGitHubText(on, "读取 GitHub 失败："+snapErr.Error())
		}
		return result, nil
	}

	result.Login = snap.Login
	result.PR = hostGitHubPullRequest(snap.PR)
	result.Checks = hostGitHubChecks(snap.Checks)
	result.Runs = hostGitHubRuns(snap.Runs)
	result.Issues = hostGitHubIssues(snap.Issues)
	result.BranchPushed = snap.BranchPushed
	result.PushChecked = snap.PushChecked
	result.PRErr = snap.PRErr
	result.ChecksErr = snap.ChecksErr
	result.RunsErr = snap.RunsErr
	result.IssuesErr = snap.IssuesErr
	result.PushErr = snap.PushErr
	return result, nil
}

func hostGitHubRepo(repo githubpkg.Repo) remote.GitHubRepo {
	return remote.GitHubRepo{
		Name: repo.Name, Path: repo.Path, Remote: repo.Remote.String(),
		HasRemote: repo.HasRemote, Branch: repo.Branch,
	}
}

func hostGitHubTimeMS(when time.Time) int64 {
	if when.IsZero() {
		return 0
	}
	return when.UnixMilli()
}

func hostGitHubPullRequest(pr *githubpkg.PullRequest) *remote.GitHubPullRequest {
	if pr == nil {
		return nil
	}
	return &remote.GitHubPullRequest{
		Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft,
		Author: pr.Author, URL: pr.URL, HeadRefName: pr.HeadRefName,
		BaseRefName: pr.BaseRefName, UpdatedAtMS: hostGitHubTimeMS(pr.UpdatedAt),
		Checks: hostGitHubChecks(pr.Checks),
	}
}

func hostGitHubChecks(checks []githubpkg.Check) []remote.GitHubCheck {
	if len(checks) == 0 {
		return nil
	}
	out := make([]remote.GitHubCheck, 0, len(checks))
	for _, check := range checks {
		out = append(out, remote.GitHubCheck{
			Name: check.Name, State: check.State, Bucket: check.Bucket,
			Event: check.Event, Workflow: check.Workflow, Branch: check.Branch,
			Link: check.Link,
		})
	}
	return out
}

func hostGitHubRuns(runs []githubpkg.WorkflowRun) []remote.GitHubRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]remote.GitHubRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, remote.GitHubRun{
			ID: run.ID, Name: run.Name, DisplayTitle: run.DisplayTitle,
			Branch: run.Branch, Status: run.Status, Conclusion: run.Conclusion,
			Event: run.Event, CreatedAtMS: hostGitHubTimeMS(run.CreatedAt), URL: run.URL,
		})
	}
	return out
}

func hostGitHubIssues(issues []githubpkg.Issue) []remote.GitHubIssue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]remote.GitHubIssue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, remote.GitHubIssue{
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Labels: issue.Labels, Comments: issue.Comments,
			UpdatedAtMS: hostGitHubTimeMS(issue.UpdatedAt),
		})
	}
	return out
}
