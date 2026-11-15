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
// project's machine, or the host itself. This process is the host a client
// reads, so its own projects still speak as "主机", never as "本机": that is
// the client's word for its own Mac.
func hostGitHubLabel(on string) string {
	if name := strings.TrimSpace(on); name != "" {
		return name
	}
	return "主机"
}

// hostGitHubText prefixes a host-specific sentence with its machine, so a
// client never mistakes a host failure for one on its own Mac.
func hostGitHubText(on, text string) string {
	if strings.TrimSpace(on) == "" {
		return hostGitHubLabel(on) + "上" + text
	}
	return hostGitHubLabel(on) + " 上" + text
}

// hostGitHubRunOK runs one command on the target and reports a clean exit.
// The command names its own directory, so a missing path never hides a
// missing tool.
func hostGitHubRunOK(ctx context.Context, runner githubpkg.Runner, argv ...string) bool {
	res, err := runner.Run(ctx, "", argv)
	return err == nil && res.Code == 0
}

// hostGitHubDirReadable asks git to enter dir without requiring a repository:
// `git -C dir --version` changes directory first, so a path the target cannot
// enter fails while a plain non-repository directory passes.
func hostGitHubDirReadable(ctx context.Context, exec execCaller, on, gitPath, dir string) bool {
	runner := hcGitHubRunner{exec: exec, on: on, timeout: githubCommandTimeout}
	return hostGitHubRunOK(ctx, runner, gitPath, "-C", dir, "--version")
}

// hostGitHubToolMissing reports whether a failed gh command means the target
// has no gh at all. hc reports a spawn failure as an error; some machines
// answer with the shell's not-found text instead.
func hostGitHubToolMissing(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "executable file not found") ||
		strings.Contains(text, "command not found")
}

// hostGitHubFatal puts one actionable host state in the result: the client
// renders it instead of pretending the checkout has no GitHub remote.
func hostGitHubFatal(result remote.GitHubSnapshotResult, on, code, text string) (remote.GitHubSnapshotResult, error) {
	result.ErrCode = code
	result.Error = hostGitHubText(on, text)
	return result, nil
}

// GitHubSnapshot is the host half of github.snapshot. The project path is
// resolved on this host; repo, when set, must be an absolute repository root
// under that project. A missing gh or git, a project path this host cannot
// read, an unauthenticated gh and a checkout without a GitHub remote are
// reported in ErrCode, not as errors, so the client can show an actionable
// state.
func (a *App) GitHubSnapshot(projectID, repo string) (remote.GitHubSnapshotResult, error) {
	exec, on, root, err := a.remoteGitTarget(projectID)
	if err != nil {
		return remote.GitHubSnapshotResult{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), githubLoadTimeout)
	defer cancel()

	result := remote.GitHubSnapshotResult{ProjectID: projectID}
	runner := hcGitHubRunner{exec: exec, on: on, timeout: githubCommandTimeout}
	remoteTarget := strings.TrimSpace(on) != ""

	// The host's own executables. This process's paths need not exist on
	// another machine, so a project on one runs bare names and that machine
	// resolves them; only this host's own projects use FindGit/FindGH.
	gitPath := "git"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "git", "--version") {
			return hostGitHubFatal(result, on, "git_missing",
				"未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中")
		}
	} else {
		gitPath, err = hostFindGit()
		if err != nil {
			return hostGitHubFatal(result, on, "git_missing",
				"未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中")
		}
	}

	cwd := root
	if strings.TrimSpace(repo) != "" {
		cwd, err = a.validateGitRepo(ctx, exec, on, root, repo)
		if err != nil {
			if errors.Is(err, remote.ErrGitRepoInvalid) {
				return remote.GitHubSnapshotResult{}, err
			}
			// Git itself ran; the project path is what it could not enter.
			if !hostGitHubDirReadable(ctx, exec, on, gitPath, root) {
				return hostGitHubFatal(result, on, "project_missing",
					"无法读取项目目录 "+root+"；请检查该路径是否存在且可读")
			}
			return remote.GitHubSnapshotResult{}, err
		}
	}

	client := &githubpkg.Client{
		GitPath: gitPath,
		Runner:  runner,
		Timeout: githubCommandTimeout,
	}
	inspected := client.InspectRepo(ctx, cwd)
	result.Repo = hostGitHubRepo(inspected)
	if inspected.Remote.String() == "" {
		// A directory git cannot enter is not a checkout without an origin.
		if !hostGitHubDirReadable(ctx, exec, on, gitPath, root) {
			return hostGitHubFatal(result, on, "project_missing",
				"无法读取项目目录 "+root+"；请检查该路径是否存在且可读")
		}
		result.ErrCode = "no_remote"
		result.Error = hostGitHubText(on, "的仓库没有 origin，或 origin 不是 github.com")
		return result, nil
	}

	ghPath := "gh"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "gh", "--version") {
			return hostGitHubFatal(result, on, "gh_missing",
				"未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		}
	} else {
		ghPath, err = hostFindGH("")
		if err != nil || strings.TrimSpace(ghPath) == "" {
			return hostGitHubFatal(result, on, "gh_missing",
				"未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		}
	}
	client.GHPath = ghPath

	snap, snapErr := client.Snapshot(ctx, cwd, inspected.Remote, inspected.Branch)
	if snapErr != nil {
		switch {
		case errors.Is(snapErr, githubpkg.ErrNotLoggedIn):
			result.ErrCode = "not_logged_in"
			result.Error = hostGitHubText(on, "的 gh 未登录；请在该主机运行 gh auth login")
		case remoteTarget && hostGitHubToolMissing(snapErr):
			result.ErrCode = "gh_missing"
			result.Error = hostGitHubText(on, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		default:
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
