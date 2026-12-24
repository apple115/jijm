package host

import (
	"bytes"
	"context"
	"errors"
	"jijm/internal/fileutil"
	"jijm/internal/model"
	"os/exec"
	"strings"
	"time"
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
	SearchPullRequests(ctx context.Context, project ProjectRef, repo string, q PullRequestQuery) ([]GitHubPullRequest, error)
	PullRequestChecks(ctx context.Context, project ProjectRef, repo string, number int) ([]GitHubCheck, error)
	PullRequestForCommit(ctx context.Context, project ProjectRef, repo, hash string) (*GitHubPullRequest, error)
	PullRequestActivity(ctx context.Context, project ProjectRef, repo string, number int) (GitHubActivity, error)
}

// PullRequestQuery names one repo-level PR list. Scope is
// review_requested or authored; State is open (default) or all.
type PullRequestQuery struct {
	Scope string `json:"scope,omitempty"`
	State string `json:"state,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// GitHubReview is one submitted review on a PR. AtMS is Unix milliseconds.
type GitHubReview struct {
	Author string `json:"author"`
	State  string `json:"state"`
	Body   string `json:"body,omitempty"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

// GitHubComment is one conversation comment on a PR. AtMS is Unix
// milliseconds.
type GitHubComment struct {
	Author string `json:"author"`
	Body   string `json:"body"`
	AtMS   int64  `json:"at_ms,omitempty"`
}

// GitHubActivity is one PR with its checks, reviews and comments.
type GitHubActivity struct {
	PR       GitHubPullRequest `json:"pr"`
	Checks   []GitHubCheck     `json:"checks,omitempty"`
	Reviews  []GitHubReview    `json:"reviews,omitempty"`
	Comments []GitHubComment   `json:"comments,omitempty"`
}

// GitHubPullRequestsResult is one PR search page.
type GitHubPullRequestsResult struct {
	PRs []GitHubPullRequest `json:"prs,omitempty"`
}

// GitHubChecksResult is one PR's detailed checks.
type GitHubChecksResult struct {
	Checks []GitHubCheck `json:"checks,omitempty"`
}

// GitHubPRCommitResult is the PR one commit belongs to, if any.
type GitHubPRCommitResult struct {
	PR *GitHubPullRequest `json:"pr,omitempty"`
}

// GitHubError is a fatal GitHub read state with the wire code Snapshot
// already uses (gh_missing, not_logged_in, no_remote, project_missing,
// git_missing). Callers read ErrorCode without importing the wire package.
type GitHubError struct {
	Code    string
	Message string
}

func (e *GitHubError) Error() string {
	if e == nil {
		return "github: error"
	}
	if e.Message == "" {
		return "github: " + e.Code
	}
	return e.Message
}

// ErrorCode names the wire code.
func (e *GitHubError) ErrorCode() string {
	if e == nil {
		return ""
	}
	return e.Code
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
type GitHubCheck = model.Check

// GitHubPullRequest is one branch's pull request with the checks rollup gh
// returned in the same read. UpdatedAtMS is Unix milliseconds.
type GitHubPullRequest struct {
	Number          int           `json:"number"`
	Title           string        `json:"title"`
	State           string        `json:"state"`
	IsDraft         bool          `json:"is_draft,omitempty"`
	Author          string        `json:"author,omitempty"`
	URL             string        `json:"url,omitempty"`
	HeadRefName     string        `json:"head_ref_name,omitempty"`
	BaseRefName     string        `json:"base_ref_name,omitempty"`
	UpdatedAtMS     int64         `json:"updated_at_ms,omitempty"`
	ReviewDecision  string        `json:"review_decision,omitempty"`
	ReviewRequested bool          `json:"review_requested,omitempty"`
	Checks          []GitHubCheck `json:"checks,omitempty"`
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
// GitHubRunner runs one gh/git command. *github.Client's runner and the
// hc-backed runner both satisfy it.
type GitHubRunner interface {
	Run(ctx context.Context, dir string, argv []string) (model.GitHubCmdResult, error)
}

// GitHubClient is the gh/git read surface the GitHub domain needs. The
// concrete client lives in internal/github; composition roots supply it
// through GitHubDeps.NewClient.
type GitHubClient interface {
	InspectRepo(ctx context.Context, path string) model.Repo
	Snapshot(ctx context.Context, dir string, remote model.Remote, branch string) (model.GitHubSnapshot, error)
	SearchPullRequests(ctx context.Context, dir string, remote model.Remote, q model.PullRequestQuery) ([]model.PullRequest, error)
	PullRequestChecks(ctx context.Context, dir string, remote model.Remote, number int) ([]model.Check, error)
	PullRequestForCommit(ctx context.Context, dir string, remote model.Remote, hash string) (*model.PullRequest, error)
	PullRequestActivity(ctx context.Context, dir string, remote model.Remote, number int) (model.GitHubActivity, error)
	SetGHPath(path string)
}

type GitHubDeps struct {
	// Runner builds the command runner for one machine; an empty On is this
	// machine. A nil return means the direct-exec runner.
	Runner func(on string) GitHubRunner
	// NewClient builds the concrete gh/git client. Nil disables GitHub
	// reads with a gh_missing result; composition roots supply it.
	NewClient func(gitPath string, runner GitHubRunner, timeout time.Duration) GitHubClient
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
	runner := GitHubRunner(directGitHubRunner{})
	if deps.Runner != nil {
		if built := deps.Runner(target.On); built != nil {
			runner = built
		}
	}
	findGit := deps.FindGit
	if findGit == nil {
		findGit = defaultFindGit
	}
	findGH := deps.FindGH
	if findGH == nil {
		findGH = defaultFindGH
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

	if deps.NewClient == nil {
		return hostGitHubFatal(result, target.On, "gh_missing",
			"未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中")
	}
	client := deps.NewClient(gitPath, runner, timeout)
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
	client.SetGHPath(ghPath)

	snap, snapErr := client.Snapshot(ctx, cwd, inspected.Remote, inspected.Branch)
	if snapErr != nil {
		switch {
		case errors.Is(snapErr, model.ErrNotLoggedIn):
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

// githubRead resolves one checkout's client, path and remote for the
// repo-level reads. It mirrors Snapshot's resolution; a fatal state is a
// coded GitHubError so the caller gets the same code a snapshot carries.
func (g localGitHub) githubRead(ctx context.Context, project ProjectRef, repo string) (GitHubClient, string, model.Remote, error) {
	deps := g.host.github
	target, err := g.host.githubTarget(ctx, project)
	if err != nil {
		return nil, "", model.Remote{}, err
	}
	timeout := deps.Timeout
	if timeout <= 0 {
		timeout = GitHubCommandTimeout
	}
	runner := GitHubRunner(directGitHubRunner{})
	if deps.Runner != nil {
		if built := deps.Runner(target.On); built != nil {
			runner = built
		}
	}
	findGit := deps.FindGit
	if findGit == nil {
		findGit = defaultFindGit
	}
	findGH := deps.FindGH
	if findGH == nil {
		findGH = defaultFindGH
	}
	root := target.Cwd
	remoteTarget := strings.TrimSpace(target.On) != ""

	gitPath := "git"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "git", "--version") {
			return nil, "", model.Remote{}, &GitHubError{
				Code:    "git_missing",
				Message: hostGitHubText(target.On, "未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中"),
			}
		}
	} else {
		gitPath, err = findGit()
		if err != nil {
			return nil, "", model.Remote{}, &GitHubError{
				Code:    "git_missing",
				Message: hostGitHubText(target.On, "未找到 git；请在该主机安装 git，并让 git 出现在 PATH 中"),
			}
		}
	}

	cwd := root
	if strings.TrimSpace(repo) != "" {
		gitRunner := g.host.runner
		if gitRunner == nil {
			gitRunner = target.Runner
		}
		if gitRunner == nil {
			return nil, "", model.Remote{}, ErrNotReady
		}
		cwd, err = validateRepo(ctx, gitRunner, target.On, root, repo)
		if err != nil {
			if errors.Is(err, ErrGitRepoInvalid) {
				return nil, "", model.Remote{}, err
			}
			if !hostGitHubDirReadable(ctx, runner, gitPath, root) {
				return nil, "", model.Remote{}, &GitHubError{
					Code:    "project_missing",
					Message: hostGitHubText(target.On, "无法读取项目目录 "+root+"；请检查该路径是否存在且可读"),
				}
			}
			return nil, "", model.Remote{}, err
		}
	}

	if deps.NewClient == nil {
		return nil, "", model.Remote{}, &GitHubError{
			Code:    "gh_missing",
			Message: hostGitHubText(target.On, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中"),
		}
	}
	client := deps.NewClient(gitPath, runner, timeout)
	inspected := client.InspectRepo(ctx, cwd)
	if inspected.Remote.String() == "" {
		if !hostGitHubDirReadable(ctx, runner, gitPath, root) {
			return nil, "", model.Remote{}, &GitHubError{
				Code:    "project_missing",
				Message: hostGitHubText(target.On, "无法读取项目目录 "+root+"；请检查该路径是否存在且可读"),
			}
		}
		return nil, "", model.Remote{}, &GitHubError{
			Code:    "no_remote",
			Message: hostGitHubText(target.On, "的仓库没有 origin，或 origin 不是 github.com"),
		}
	}

	ghPath := "gh"
	if remoteTarget {
		if !hostGitHubRunOK(ctx, runner, "gh", "--version") {
			return nil, "", model.Remote{}, &GitHubError{
				Code:    "gh_missing",
				Message: hostGitHubText(target.On, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中"),
			}
		}
	} else {
		ghPath, err = findGH("")
		if err != nil || strings.TrimSpace(ghPath) == "" {
			return nil, "", model.Remote{}, &GitHubError{
				Code:    "gh_missing",
				Message: hostGitHubText(target.On, "未找到 gh；请在该主机安装 GitHub CLI，并让 gh 出现在 PATH 中"),
			}
		}
	}
	client.SetGHPath(ghPath)
	return client, cwd, inspected.Remote, nil
}

// SearchPullRequests lists one repository's PRs for a review queue.
func (g localGitHub) SearchPullRequests(ctx context.Context, project ProjectRef, repo string, q PullRequestQuery) ([]GitHubPullRequest, error) {
	client, cwd, remote, err := g.githubRead(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	prs, err := client.SearchPullRequests(ctx, cwd, remote, model.PullRequestQuery{
		Scope: q.Scope, State: q.State, Limit: q.Limit,
	})
	if err != nil {
		return nil, githubExtrasError(err)
	}
	out := make([]GitHubPullRequest, 0, len(prs))
	for _, pr := range prs {
		if mapped := hostGitHubPullRequest(&pr); mapped != nil {
			out = append(out, *mapped)
		}
	}
	return out, nil
}

// PullRequestChecks reads one PR's detailed checks.
func (g localGitHub) PullRequestChecks(ctx context.Context, project ProjectRef, repo string, number int) ([]GitHubCheck, error) {
	client, cwd, remote, err := g.githubRead(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	checks, err := client.PullRequestChecks(ctx, cwd, remote, number)
	if err != nil {
		return nil, githubExtrasError(err)
	}
	return hostGitHubChecks(checks), nil
}

// PullRequestForCommit finds the PR one commit belongs to.
func (g localGitHub) PullRequestForCommit(ctx context.Context, project ProjectRef, repo, hash string) (*GitHubPullRequest, error) {
	client, cwd, remote, err := g.githubRead(ctx, project, repo)
	if err != nil {
		return nil, err
	}
	pr, err := client.PullRequestForCommit(ctx, cwd, remote, hash)
	if err != nil {
		return nil, githubExtrasError(err)
	}
	return hostGitHubPullRequest(pr), nil
}

// PullRequestActivity reads one PR's checks, reviews and comments.
func (g localGitHub) PullRequestActivity(ctx context.Context, project ProjectRef, repo string, number int) (GitHubActivity, error) {
	client, cwd, remote, err := g.githubRead(ctx, project, repo)
	if err != nil {
		return GitHubActivity{}, err
	}
	activity, err := client.PullRequestActivity(ctx, cwd, remote, number)
	if err != nil {
		return GitHubActivity{}, githubExtrasError(err)
	}
	out := GitHubActivity{
		Checks: hostGitHubChecks(activity.Checks),
	}
	if pr := hostGitHubPullRequest(&activity.PR); pr != nil {
		out.PR = *pr
	}
	for _, review := range activity.Reviews {
		out.Reviews = append(out.Reviews, GitHubReview{
			Author: review.Author, State: review.State, Body: review.Body,
			AtMS: hostGitHubTimeMS(review.At),
		})
	}
	for _, comment := range activity.Comments {
		out.Comments = append(out.Comments, GitHubComment{
			Author: comment.Author, Body: comment.Body, AtMS: hostGitHubTimeMS(comment.At),
		})
	}
	return out, nil
}

// githubExtrasError maps the client's fatal states onto the same codes a
// snapshot carries.
func githubExtrasError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, model.ErrNotLoggedIn) {
		return &GitHubError{Code: "not_logged_in", Message: err.Error()}
	}
	if hostGitHubToolMissing(err) {
		return &GitHubError{Code: "gh_missing", Message: err.Error()}
	}
	return err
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
func hostGitHubRunOK(ctx context.Context, runner GitHubRunner, argv ...string) bool {
	res, err := runner.Run(ctx, "", argv)
	return err == nil && res.Code == 0
}

// hostGitHubDirReadable asks git to enter dir without requiring a repository:
// `git -C dir --version` changes directory first, so a path the target cannot
// enter fails while a plain non-repository directory passes.
func hostGitHubDirReadable(ctx context.Context, runner GitHubRunner, gitPath, dir string) bool {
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

func hostGitHubRepo(repo model.Repo) GitHubRepo {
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

func hostGitHubPullRequest(pr *model.PullRequest) *GitHubPullRequest {
	if pr == nil {
		return nil
	}
	return &GitHubPullRequest{
		Number: pr.Number, Title: pr.Title, State: pr.State, IsDraft: pr.IsDraft,
		Author: pr.Author, URL: pr.URL, HeadRefName: pr.HeadRefName,
		BaseRefName: pr.BaseRefName, UpdatedAtMS: hostGitHubTimeMS(pr.UpdatedAt),
		ReviewDecision:  pr.ReviewDecision,
		ReviewRequested: pr.ReviewRequested,
		Checks:          hostGitHubChecks(pr.Checks),
	}
}

func hostGitHubChecks(checks []model.Check) []GitHubCheck {
	if len(checks) == 0 {
		return nil
	}
	return append([]GitHubCheck(nil), checks...)
}

func hostGitHubRuns(runs []model.WorkflowRun) []GitHubRun {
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

func hostGitHubIssues(issues []model.Issue) []GitHubIssue {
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

// directGitHubRunner is the direct-exec GitHubRunner used when no runner
// was injected; it mirrors internal/github's ExecRunner.
type directGitHubRunner struct{}

func (directGitHubRunner) Run(ctx context.Context, dir string, argv []string) (model.GitHubCmdResult, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return model.GitHubCmdResult{Code: -1}, errors.New("空命令")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	res := model.GitHubCmdResult{Stdout: out.String(), Stderr: errOut.String()}
	if err == nil {
		return res, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.Code = exitErr.ExitCode()
		if ctxErr := ctx.Err(); ctxErr != nil {
			res.TimedOut = true
			return res, ctxErr
		}
		return res, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		res.Code = -1
		res.TimedOut = true
		return res, ctxErr
	}
	res.Code = -1
	return res, err
}

// defaultFindGH/defaultFindGit are the fallbacks when GitHubDeps carries
// no finder. Production wiring injects internal/github's seam-aware
// finders; these keep the same PATH + fixed-directory search via fileutil.
func defaultFindGH(configured string) (string, error) {
	return fileutil.FindExecutable(fileutil.ExecutableSpec{Name: "gh", Configured: configured, LookPath: exec.LookPath})
}

func defaultFindGit() (string, error) {
	return fileutil.FindExecutable(fileutil.ExecutableSpec{Name: "git", LookPath: exec.LookPath})
}
