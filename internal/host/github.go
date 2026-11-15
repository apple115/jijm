package host

import (
	"context"
	"errors"
	"strings"
	"time"

	githubpkg "jijm/internal/github"
)

// The GitHub domain's own budgets. One gh or git command is bounded first;
// one snapshot runs five reads, so its budget is the larger figure.
const (
	GitHubCommandTimeout = 15 * time.Second
	GitHubLoadTimeout    = 90 * time.Second
)

// GitHub is the GitHub domain: one repository's GitHub state as the
// inspector shows it. Repo is an absolute path on the host; empty means the
// project root. A missing gh, an unauthenticated gh and a checkout without a
// GitHub remote are not errors: they travel in the result's ErrCode and
// Error, which a panel turns into an actionable state.
type GitHub interface {
	Snapshot(ctx context.Context, project ProjectRef, repo string) (GitHubSnapshotResult, error)
}

// GitHubRepo is the checkout the host inspected: its name and path on the
// host, its GitHub remote as owner/name when it has one, and its branch.
type GitHubRepo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Remote    string `json:"remote,omitempty"`
	HasRemote bool   `json:"has_remote,omitempty"`
	Branch    string `json:"branch,omitempty"`
}

// GitHubCheck is one CI check or status context.
type GitHubCheck struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Bucket   string `json:"bucket"`
	Event    string `json:"event,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Link     string `json:"link,omitempty"`
}

// GitHubPullRequest is one branch's pull request with the checks rollup gh
// returned in the same read. UpdatedAtMS is Unix milliseconds.
type GitHubPullRequest struct {
	Number      int           `json:"number"`
	Title       string        `json:"title"`
	State       string        `json:"state"`
	IsDraft     bool          `json:"is_draft,omitempty"`
	Author      string        `json:"author,omitempty"`
	URL         string        `json:"url,omitempty"`
	HeadRefName string        `json:"head_ref_name,omitempty"`
	BaseRefName string        `json:"base_ref_name,omitempty"`
	UpdatedAtMS int64         `json:"updated_at_ms,omitempty"`
	Checks      []GitHubCheck `json:"checks,omitempty"`
}

// GitHubRun is one recent Actions run. CreatedAtMS is Unix milliseconds.
type GitHubRun struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	DisplayTitle string `json:"display_title,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Status       string `json:"status,omitempty"`
	Conclusion   string `json:"conclusion,omitempty"`
	Event        string `json:"event,omitempty"`
	CreatedAtMS  int64  `json:"created_at_ms,omitempty"`
	URL          string `json:"url,omitempty"`
}

// GitHubIssue is one open issue row. UpdatedAtMS is Unix milliseconds.
type GitHubIssue struct {
	Number      int      `json:"number"`
	Title       string   `json:"title"`
	URL         string   `json:"url,omitempty"`
	Labels      []string `json:"labels,omitempty"`
	Comments    int      `json:"comments"`
	UpdatedAtMS int64    `json:"updated_at_ms,omitempty"`
}

// GitHubSnapshotResult is one host-side read of a repository's GitHub state.
// Repo always describes the checkout the host inspected, even when a fatal
// state stopped the gh reads. ErrCode carries the fatal states a client
// renders specially ("gh_missing", "not_logged_in", "no_remote", and the
// project checks "project_missing" and "git_missing"); Error is the
// host-specific text for them. Section errors stay in their own fields, like
// github.Snapshot.
type GitHubSnapshotResult struct {
	ProjectID    string             `json:"project_id"`
	Repo         GitHubRepo         `json:"repo"`
	Login        string             `json:"login,omitempty"`
	PR           *GitHubPullRequest `json:"pr,omitempty"`
	Checks       []GitHubCheck      `json:"checks,omitempty"`
	Runs         []GitHubRun        `json:"runs,omitempty"`
	Issues       []GitHubIssue      `json:"issues,omitempty"`
	BranchPushed bool               `json:"branch_pushed,omitempty"`
	PushChecked  bool               `json:"push_checked,omitempty"`
	PRErr        string             `json:"pr_error,omitempty"`
	ChecksErr    string             `json:"checks_error,omitempty"`
	RunsErr      string             `json:"runs_error,omitempty"`
	IssuesErr    string             `json:"issues_error,omitempty"`
	PushErr      string             `json:"push_error,omitempty"`
	ErrCode      string             `json:"error_code,omitempty"`
	Error        string             `json:"error,omitempty"`
}

// GitHubDeps is the machine the local GitHub read runs on. A nil Runner
// factory uses the direct-exec runner; FindGH and FindGit default to the
// github package's own resolution, which is what a desktop panel wants.
type GitHubDeps struct {
	// Runner builds the command runner for one machine; an empty On is this
	// machine. A nil return means the direct-exec runner.
	Runner func(on string) githubpkg.Runner
	// FindGH and FindGit resolve this host's executables. They are consulted
	// only for this machine; another machine resolves bare names.
	FindGH  func(configured string) (string, error)
	FindGit func() (string, error)
	// Timeout bounds one gh or git command. Zero keeps the default.
	Timeout time.Duration
}

// localGitHub implements GitHub with the host's own gh and git, from the same
// logic the desktop GitHub tab and the server have always used.
type localGitHub struct {
	host *LocalHost
}

// Snapshot reads one checkout's GitHub state. The project path is resolved on
// this host; repo, when set, must be an absolute repository root under it.
// A missing gh or git, a project path this host cannot read, an
// unauthenticated gh and a checkout without a GitHub remote are reported in
// ErrCode, not as errors.
func (g localGitHub) Snapshot(ctx context.Context, project ProjectRef, repo string) (GitHubSnapshotResult, error) {
	deps := g.host.github
	target, err := g.host.githubTarget(ctx, project)
	if err != nil {
		return GitHubSnapshotResult{}, err
	}
	timeout := deps.Timeout
	if timeout <= 0 {
		timeout = GitHubCommandTimeout
	}
	runner := githubpkg.Runner(githubpkg.ExecRunner{})
	if deps.Runner != nil {
		if built := deps.Runner(target.On); built != nil {
			runner = built
		}
	}
	findGit := deps.FindGit
	if findGit == nil {
		findGit = githubpkg.FindGit
	}
	findGH := deps.FindGH
	if findGH == nil {
		findGH = githubpkg.FindGH
	}

	result := GitHubSnapshotResult{ProjectID: project.ProjectID}
	root := target.Cwd
	remoteTarget := strings.TrimSpace(target.On) != ""

	// The host's own executables. This process's paths need not exist on
	// another machine, so a project on one runs bare names and that machine
	// resolves them; only this host's own projects use FindGit/FindGH.
	gitPath := "git"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "git", "--version") {
			return hostGitHubFatal(result, target.On, "git_missing",
				"未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中")
		}
	} else {
		gitPath, err = findGit()
		if err != nil {
			return hostGitHubFatal(result, target.On, "git_missing",
				"未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中")
		}
	}

	// The checkout is the project root, or the named repository under it.
	cwd := root
	if strings.TrimSpace(repo) != "" {
		gitRunner := g.host.runner
		if gitRunner == nil {
			gitRunner = target.Runner
		}
		if gitRunner == nil {
			return GitHubSnapshotResult{}, ErrNotReady
		}
		cwd, err = validateRepo(ctx, gitRunner, target.On, root, repo)
		if err != nil {
			if errors.Is(err, ErrGitRepoInvalid) {
				return GitHubSnapshotResult{}, err
			}
			// Git itself ran; the project path is what it could not enter.
			if !hostGitHubDirReadable(ctx, runner, gitPath, root) {
				return hostGitHubFatal(result, target.On, "project_missing",
					"无法读取项目目录 "+root+"；请检查该路径是否存在且可读")
			}
			return GitHubSnapshotResult{}, err
		}
	}

	client := &githubpkg.Client{
		GitPath: gitPath,
		Runner:  runner,
		Timeout: timeout,
	}
	inspected := client.InspectRepo(ctx, cwd)
	result.Repo = hostGitHubRepo(inspected)
	if inspected.Remote.String() == "" {
		// A directory git cannot enter is not a checkout without an origin.
		if !hostGitHubDirReadable(ctx, runner, gitPath, root) {
			return hostGitHubFatal(result, target.On, "project_missing",
				"无法读取项目目录 "+root+"；请检查该路径是否存在且可读")
		}
		result.ErrCode = "no_remote"
		result.Error = hostGitHubText(target.On, "的仓库没有 origin，或 origin 不是 github.com")
		return result, nil
	}

	ghPath := "gh"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "gh", "--version") {
			return hostGitHubFatal(result, target.On, "gh_missing",
				"未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		}
	} else {
		ghPath, err = findGH("")
		if err != nil || strings.TrimSpace(ghPath) == "" {
			return hostGitHubFatal(result, target.On, "gh_missing",
				"未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		}
	}
	client.GHPath = ghPath

	snap, snapErr := client.Snapshot(ctx, cwd, inspected.Remote, inspected.Branch)
	if snapErr != nil {
		switch {
		case errors.Is(snapErr, githubpkg.ErrNotLoggedIn):
			result.ErrCode = "not_logged_in"
			result.Error = hostGitHubText(target.On, "的 gh 未登录；请在该主机运行 gh auth login")
		case remoteTarget && hostGitHubToolMissing(snapErr):
			result.ErrCode = "gh_missing"
			result.Error = hostGitHubText(target.On, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
		default:
			result.Error = hostGitHubText(target.On, "读取 GitHub 失败："+snapErr.Error())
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
func hostGitHubRunOK(ctx context.Context, runner githubpkg.Runner, argv ...string) bool {
	res, err := runner.Run(ctx, "", argv)
	return err == nil && res.Code == 0
}

// hostGitHubDirReadable asks git to enter dir without requiring a repository:
// `git -C dir --version` changes directory first, so a path the target cannot
// enter fails while a plain non-repository directory passes.
func hostGitHubDirReadable(ctx context.Context, runner githubpkg.Runner, gitPath, dir string) bool {
	return hostGitHubRunOK(ctx, runner, gitPath, "-C", dir, "--version")
}

// hostGitHubToolMissing reports whether a failed gh command means the target
// has no gh at all.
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
func hostGitHubFatal(result GitHubSnapshotResult, on, code, text string) (GitHubSnapshotResult, error) {
	result.ErrCode = code
	result.Error = hostGitHubText(on, text)
	return result, nil
}

func hostGitHubRepo(repo githubpkg.Repo) GitHubRepo {
	return GitHubRepo{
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

func hostGitHubPullRequest(pr *githubpkg.PullRequest) *GitHubPullRequest {
	if pr == nil {
		return nil
	}
	return &GitHubPullRequest{
		Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft,
		Author: pr.Author, URL: pr.URL, HeadRefName: pr.HeadRefName,
		BaseRefName: pr.BaseRefName, UpdatedAtMS: hostGitHubTimeMS(pr.UpdatedAt),
		Checks: hostGitHubChecks(pr.Checks),
	}
}

func hostGitHubChecks(checks []githubpkg.Check) []GitHubCheck {
	if len(checks) == 0 {
		return nil
	}
	out := make([]GitHubCheck, 0, len(checks))
	for _, check := range checks {
		out = append(out, GitHubCheck{
			Name: check.Name, State: check.State, Bucket: check.Bucket,
			Event: check.Event, Workflow: check.Workflow, Branch: check.Branch,
			Link: check.Link,
		})
	}
	return out
}

func hostGitHubRuns(runs []githubpkg.WorkflowRun) []GitHubRun {
	if len(runs) == 0 {
		return nil
	}
	out := make([]GitHubRun, 0, len(runs))
	for _, run := range runs {
		out = append(out, GitHubRun{
			ID: run.ID, Name: run.Name, DisplayTitle: run.DisplayTitle,
			Branch: run.Branch, Status: run.Status, Conclusion: run.Conclusion,
			Event: run.Event, CreatedAtMS: hostGitHubTimeMS(run.CreatedAt), URL: run.URL,
		})
	}
	return out
}

func hostGitHubIssues(issues []githubpkg.Issue) []GitHubIssue {
	if len(issues) == 0 {
		return nil
	}
	out := make([]GitHubIssue, 0, len(issues))
	for _, issue := range issues {
		out = append(out, GitHubIssue{
			Number: issue.Number, Title: issue.Title, URL: issue.URL,
			Labels: issue.Labels, Comments: issue.Comments,
			UpdatedAtMS: hostGitHubTimeMS(issue.UpdatedAt),
		})
	}
	return out
}
