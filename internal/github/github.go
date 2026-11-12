// Package github reads the GitHub state jijm's inspector shows. It resolves
// the gh and git executables the way a Finder-launched app must, runs them
// with argv slices (never a shell), and turns gh's JSON into small Go
// models. It is read-only: nothing here creates, merges or comments.
package github

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultTimeout bounds every gh and git command.
const DefaultTimeout = 15 * time.Second

// ErrNotLoggedIn says gh is installed but has no authenticated account.
// Callers show the exact `gh auth login` command.
var ErrNotLoggedIn = errors.New("gh 未登录")

// Result is one command's answer. Code is the process exit code, or -1
// when a signal or timeout ended it. TimedOut says the command was cut at
// its deadline.
type Result struct {
	Stdout   string
	Stderr   string
	Code     int
	TimedOut bool
}

// Runner runs argv[0] with argv[1:] in dir. No shell is involved.
type Runner interface {
	Run(ctx context.Context, dir string, argv []string) (Result, error)
}

// ExecRunner is the production Runner.
type ExecRunner struct{}

// Run starts one process directly. A non-zero exit is a Result, not an
// error, so callers can distinguish "no origin" from "git is missing".
func (ExecRunner) Run(ctx context.Context, dir string, argv []string) (Result, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return Result{Code: -1}, errors.New("空命令")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	var out, errOut bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errOut
	err := cmd.Run()
	res := Result{Stdout: out.String(), Stderr: errOut.String()}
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

// Lookup seams; tests describe a machine without touching the filesystem.
var (
	ghFileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	ghLookPath    = exec.LookPath
	ghUserHomeDir = os.UserHomeDir

	gitFileExists = func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	gitLookPath    = exec.LookPath
	gitUserHomeDir = os.UserHomeDir
)

// FindGH resolves gh: the configured path, then PATH, then the fixed
// directories a Finder- or launchd-started app does not inherit. An
// explicit path that does not exist is an error instead of a silent
// fallback.
func FindGH(configured string) (string, error) {
	if p := strings.TrimSpace(configured); p != "" {
		if ghFileExists(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("设置的 gh 路径 %s 不存在；已搜索：设置中的 gh 路径、PATH、%s",
			p, strings.Join(ghCandidates(), "、"))
	}
	if p, err := ghLookPath("gh"); err == nil && p != "" {
		return p, nil
	}
	for _, p := range ghCandidates() {
		if ghFileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("未找到 gh；已搜索：设置中的 gh 路径、PATH、%s", strings.Join(ghCandidates(), "、"))
}

// FindGit resolves git the same way, without a settings field.
func FindGit() (string, error) {
	if p, err := gitLookPath("git"); err == nil && p != "" {
		return p, nil
	}
	for _, p := range gitCandidates() {
		if gitFileExists(p) {
			return filepath.Clean(p), nil
		}
	}
	return "", fmt.Errorf("未找到 git；已搜索：PATH、%s", strings.Join(gitCandidates(), "、"))
}

func ghCandidates() []string {
	return executableCandidates("gh", ghUserHomeDir)
}

func gitCandidates() []string {
	return executableCandidates("git", gitUserHomeDir)
}

func executableCandidates(name string, homeDir func() (string, error)) []string {
	out := []string{
		filepath.Join("/opt/homebrew/bin", name),
		filepath.Join("/usr/local/bin", name),
	}
	if home, err := homeDir(); err == nil && home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", name),
			filepath.Join(home, "bin", name),
		)
	}
	return append(out, filepath.Join("/usr/bin", name))
}

// Remote is the owner/name pair a GitHub remote names.
type Remote struct {
	Owner string
	Name  string
}

// String is the owner/name GitHub shows.
func (r Remote) String() string {
	if r.Owner == "" || r.Name == "" {
		return ""
	}
	return r.Owner + "/" + r.Name
}

// ParseRemote reads the three remote spellings jijm supports:
// https://github.com/owner/repo.git, git@github.com:owner/repo.git and
// ssh://git@ssh.github.com:443/owner/repo.git. Anything else, including a
// GitHub URL with more path segments, is not a repository remote.
func ParseRemote(raw string) (Remote, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Remote{}, false
	}
	raw = strings.TrimSuffix(raw, "/")
	owner, name := "", ""
	switch {
	case strings.HasPrefix(raw, "https://github.com/"):
		rest := strings.TrimPrefix(raw, "https://github.com/")
		if i := strings.IndexAny(rest, "?#"); i >= 0 {
			rest = rest[:i]
		}
		owner, name = splitRemotePath(rest)
	case strings.HasPrefix(raw, "git@github.com:"):
		owner, name = splitRemotePath(strings.TrimPrefix(raw, "git@github.com:"))
	case strings.HasPrefix(raw, "ssh://git@ssh.github.com:"):
		rest := strings.TrimPrefix(raw, "ssh://git@ssh.github.com:")
		slash := strings.IndexByte(rest, '/')
		if slash < 0 {
			return Remote{}, false
		}
		port := rest[:slash]
		if _, err := strconv.Atoi(port); err != nil {
			return Remote{}, false
		}
		owner, name = splitRemotePath(rest[slash+1:])
	default:
		return Remote{}, false
	}
	owner = strings.TrimSpace(owner)
	name = strings.TrimSpace(name)
	name = strings.TrimSuffix(name, ".git")
	if owner == "" || name == "" || owner == "." || owner == ".." ||
		strings.Contains(owner, "/") || strings.Contains(name, "/") {
		return Remote{}, false
	}
	return Remote{Owner: owner, Name: name}, true
}

func splitRemotePath(rest string) (string, string) {
	parts := strings.Split(rest, "/")
	if len(parts) != 2 {
		return "", ""
	}
	return parts[0], parts[1]
}

// Repo is one local checkout jijm found. HasRemote is true when origin
// exists; Remote is only set when that origin is a GitHub repository.
type Repo struct {
	Name      string
	Path      string
	Remote    Remote
	HasRemote bool
	Branch    string
}

// FullName is owner/name when the remote is GitHub, else the directory
// name.
func (r Repo) FullName() string {
	if name := r.Remote.String(); name != "" {
		return name
	}
	return r.Name
}

// InspectRepo reads one checkout's origin URL and current branch. Missing
// git or a failed command leaves the field empty instead of hiding the
// repository; its directory name is still useful.
func (c *Client) InspectRepo(ctx context.Context, path string) Repo {
	name := filepath.Base(filepath.Clean(path))
	repo := Repo{Name: name, Path: filepath.Clean(path)}
	if c == nil || strings.TrimSpace(c.GitPath) == "" {
		return repo
	}
	if res, err := c.run(ctx, path, []string{c.GitPath, "-C", path, "remote", "get-url", "origin"}); err == nil && res.Code == 0 {
		url := firstLine(res.Stdout)
		if url != "" {
			repo.HasRemote = true
			if remote, ok := ParseRemote(url); ok {
				repo.Remote = remote
			}
		}
	}
	if res, err := c.run(ctx, path, []string{c.GitPath, "-C", path, "branch", "--show-current"}); err == nil && res.Code == 0 {
		repo.Branch = firstLine(res.Stdout)
	}
	return repo
}

// DiscoverRepos scans the immediate subdirectories of root for a .git
// entry, then inspects each one. Files and directories without .git are
// skipped. Root itself is not a candidate, matching the repos-folder
// contract.
func (c *Client) DiscoverRepos(ctx context.Context, root string) ([]Repo, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, errors.New("仓库文件夹为空")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var repos []Repo
	for _, entry := range entries {
		dir := entry.IsDir()
		if !dir && entry.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(filepath.Join(root, entry.Name())); statErr == nil && info.IsDir() {
				dir = true
			}
		}
		if !dir {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
			continue
		}
		repos = append(repos, c.InspectRepo(ctx, path))
	}
	sortRepos(repos)
	return repos, nil
}

// DiscoverRepos scans root through c. It is the package form of the
// method, kept for callers that think in terms of the function.
func DiscoverRepos(ctx context.Context, c *Client, root string) ([]Repo, error) {
	if c == nil {
		return nil, errors.New("未找到 git")
	}
	return c.DiscoverRepos(ctx, root)
}

// GroupRepos splits checkouts into GitHub remotes and everything else,
// each sorted by directory name.
func GroupRepos(repos []Repo) (remote, local []Repo) {
	for _, repo := range repos {
		if repo.HasRemote && repo.Remote.String() != "" {
			remote = append(remote, repo)
		} else {
			local = append(local, repo)
		}
	}
	sortRepos(remote)
	sortRepos(local)
	return remote, local
}

func sortRepos(repos []Repo) {
	sort.Slice(repos, func(i, j int) bool {
		a, b := strings.ToLower(repos[i].Name), strings.ToLower(repos[j].Name)
		if a == b {
			return repos[i].Path < repos[j].Path
		}
		return a < b
	})
}

// Client runs gh and git through one Runner with one command timeout.
// GHPath and GitPath are absolute executables; a missing GitPath only
// disables the branch-pushed check.
type Client struct {
	GHPath  string
	GitPath string
	Runner  Runner
	Timeout time.Duration
}

func (c *Client) runner() Runner {
	if c != nil && c.Runner != nil {
		return c.Runner
	}
	return ExecRunner{}
}

func (c *Client) run(ctx context.Context, dir string, argv []string) (Result, error) {
	if c == nil || len(argv) == 0 {
		return Result{Code: -1}, errors.New("空命令")
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.runner().Run(ctx, dir, argv)
}

// Snapshot is one read of a repository's GitHub state. Login is the
// authenticated account. Section errors are independent: a failed Actions
// read still leaves the pull request and issues in place.
type Snapshot struct {
	Login        string
	PR           *PullRequest
	Checks       []Check
	Runs         []WorkflowRun
	Issues       []Issue
	BranchPushed bool
	PushChecked  bool

	PRErr     string
	ChecksErr string
	RunsErr   string
	IssuesErr string
	PushErr   string
}

// PullRequest is one branch's pull request, with the checks rollup gh
// returned in the same read. Checks from the rollup are a fallback when
// the detailed checks read fails.
type PullRequest struct {
	Number      int
	Title       string
	State       string
	IsDraft     bool
	Author      string
	URL         string
	HeadRefName string
	BaseRefName string
	UpdatedAt   time.Time
	Checks      []Check
}

// Check is one CI check or status context.
type Check struct {
	Name     string
	State    string
	Bucket   string
	Event    string
	Workflow string
	Branch   string
	Link     string
}

// WorkflowRun is one recent Actions run.
type WorkflowRun struct {
	ID           int64
	Name         string
	DisplayTitle string
	Branch       string
	Status       string
	Conclusion   string
	Event        string
	CreatedAt    time.Time
	URL          string
}

// Issue is one open issue row.
type Issue struct {
	Number    int
	Title     string
	URL       string
	Labels    []string
	Comments  int
	UpdatedAt time.Time
}

// Login returns the account gh authenticated as. A failed command is
// classified: authentication text becomes ErrNotLoggedIn, anything else
// keeps gh's stderr.
func (c *Client) Login(ctx context.Context) (string, error) {
	res, err := c.run(ctx, "", []string{c.GHPath, "api", "user"})
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", ghCommandError(res)
	}
	return ParseLogin([]byte(res.Stdout))
}

// Snapshot reads login first, then the pull request and its checks, or
// the branch's pushed state when there is no PR, then Actions and Issues.
// Only a login failure aborts the snapshot; section failures stay in their
// fields.
func (c *Client) Snapshot(ctx context.Context, dir string, remote Remote, branch string) (Snapshot, error) {
	var snap Snapshot
	if c == nil || strings.TrimSpace(c.GHPath) == "" {
		return snap, errors.New("未找到 gh")
	}
	login, err := c.Login(ctx)
	if err != nil {
		return snap, err
	}
	snap.Login = login

	raw, err := c.gh(ctx, dir, "pr", "list", "--repo", remote.String(),
		"--head", branch, "--state", "all", "--limit", "1", "--json",
		"number,title,state,isDraft,author,url,updatedAt,headRefName,baseRefName,statusCheckRollup")
	if err != nil {
		snap.PRErr = err.Error()
	} else if prs, perr := ParsePullRequests([]byte(raw)); perr != nil {
		snap.PRErr = perr.Error()
	} else if len(prs) > 0 {
		pr := prs[0]
		snap.PR = &pr
		snap.BranchPushed, snap.PushChecked = true, true
		snap.Checks = pr.Checks
		checks, cerr := c.prChecks(ctx, dir, remote, pr.Number)
		switch {
		case cerr != nil:
			if len(snap.Checks) == 0 {
				snap.ChecksErr = cerr.Error()
			}
		case checks != nil:
			snap.Checks = checks
		}
		for i := range snap.Checks {
			if snap.Checks[i].Branch == "" {
				snap.Checks[i].Branch = pr.HeadRefName
			}
		}
	} else if strings.TrimSpace(branch) != "" {
		snap.PushChecked = true
		pushed, perr := c.branchPushed(ctx, dir, branch)
		if perr != nil {
			snap.PushErr = perr.Error()
		} else {
			snap.BranchPushed = pushed
		}
	}

	rawRuns, err := c.gh(ctx, dir, "run", "list", "--repo", remote.String(), "--limit", "8", "--json",
		"databaseId,displayTitle,name,workflowName,headBranch,status,conclusion,createdAt,url")
	if err != nil {
		snap.RunsErr = err.Error()
	} else if runs, perr := ParseRuns([]byte(rawRuns)); perr != nil {
		snap.RunsErr = perr.Error()
	} else {
		snap.Runs = runs
	}

	rawIssues, err := c.gh(ctx, dir, "issue", "list", "--repo", remote.String(), "--state", "open", "--limit", "10", "--json",
		"number,title,labels,comments,updatedAt,url")
	if err != nil {
		snap.IssuesErr = err.Error()
	} else if issues, perr := ParseIssues([]byte(rawIssues)); perr != nil {
		snap.IssuesErr = perr.Error()
	} else {
		snap.Issues = issues
	}
	return snap, nil
}

// prChecks reads the detailed check rows. gh exits 8 while checks are
// pending, and exits 1 with "no checks reported" when there are none; both
// still describe a usable state rather than a failed read.
func (c *Client) prChecks(ctx context.Context, dir string, remote Remote, number int) ([]Check, error) {
	res, err := c.run(ctx, dir, []string{c.GHPath, "pr", "checks", strconv.Itoa(number),
		"--repo", remote.String(), "--json", "name,state,bucket,event,workflow,link"})
	if err != nil {
		return nil, err
	}
	if res.Code != 0 && res.Code != 8 {
		if isNoChecksText(res.Stderr) {
			return nil, nil
		}
		return nil, ghCommandError(res)
	}
	checks, err := ParseChecks([]byte(res.Stdout))
	if err != nil {
		return nil, err
	}
	return checks, nil
}

func isNoChecksText(text string) bool {
	return strings.Contains(strings.ToLower(text), "no checks reported")
}

func (c *Client) gh(ctx context.Context, dir string, args ...string) (string, error) {
	argv := append([]string{c.GHPath}, args...)
	res, err := c.run(ctx, dir, argv)
	if err != nil {
		return "", err
	}
	if res.Code != 0 {
		return "", ghCommandError(res)
	}
	return res.Stdout, nil
}

func (c *Client) branchPushed(ctx context.Context, dir, branch string) (bool, error) {
	if strings.TrimSpace(c.GitPath) == "" {
		return false, errors.New("未找到 git，无法检查分支是否已推送")
	}
	res, err := c.run(ctx, dir, []string{c.GitPath, "ls-remote", "--exit-code", "--heads", "origin", "refs/heads/" + branch})
	if err != nil {
		return false, err
	}
	switch res.Code {
	case 0:
		return strings.TrimSpace(res.Stdout) != "", nil
	case 2:
		return false, nil
	default:
		msg := strings.TrimSpace(res.Stderr)
		if msg == "" {
			msg = fmt.Sprintf("git ls-remote 退出 %d", res.Code)
		}
		return false, errors.New(msg)
	}
}

func ghCommandError(res Result) error {
	msg := strings.TrimSpace(res.Stderr)
	if msg == "" {
		msg = fmt.Sprintf("gh 退出 %d", res.Code)
	}
	if isAuthText(msg) {
		return fmt.Errorf("%w：%s；请运行 gh auth login", ErrNotLoggedIn, msg)
	}
	return errors.New(msg)
}

func isAuthText(text string) bool {
	lower := strings.ToLower(text)
	for _, needle := range []string{"gh auth login", "not logged", "authentication", "http 401", "http 403"} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func firstLine(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		text = text[:i]
	}
	return strings.TrimSpace(strings.TrimSuffix(text, "\r"))
}

type pullRequestJSON struct {
	Number      int         `json:"number"`
	Title       string      `json:"title"`
	State       string      `json:"state"`
	IsDraft     bool        `json:"isDraft"`
	Author      authorJSON  `json:"author"`
	URL         string      `json:"url"`
	UpdatedAt   string      `json:"updatedAt"`
	HeadRefName string      `json:"headRefName"`
	BaseRefName string      `json:"baseRefName"`
	Rollup      []checkJSON `json:"statusCheckRollup"`
}

type authorJSON struct {
	Login string `json:"login"`
}

type checkJSON struct {
	Type         string `json:"__typename"`
	Name         string `json:"name"`
	Context      string `json:"context"`
	State        string `json:"state"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	Bucket       string `json:"bucket"`
	Event        string `json:"event"`
	Workflow     string `json:"workflow"`
	WorkflowName string `json:"workflowName"`
	Link         string `json:"link"`
	DetailsURL   string `json:"detailsUrl"`
	TargetURL    string `json:"targetUrl"`
}

func (c checkJSON) model() Check {
	name := c.Name
	if name == "" {
		name = c.Context
	}
	state := c.Conclusion
	if state == "" {
		state = c.State
	}
	if state == "" {
		state = c.Status
	}
	workflow := c.Workflow
	if workflow == "" {
		workflow = c.WorkflowName
	}
	link := c.Link
	if link == "" {
		link = c.DetailsURL
	}
	if link == "" {
		link = c.TargetURL
	}
	bucket := c.Bucket
	if bucket == "" {
		bucket = bucketForState(state)
	}
	return Check{
		Name: name, State: state, Bucket: bucket, Event: c.Event,
		Workflow: workflow, Link: link,
	}
}

func bucketForState(state string) string {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "SUCCESS", "NEUTRAL", "PASS", "PASSED":
		return "pass"
	case "FAILURE", "ERROR", "TIMED_OUT", "ACTION_REQUIRED", "STARTUP_FAILURE", "FAIL":
		return "fail"
	case "SKIPPED", "SKIPPING":
		return "skipping"
	case "CANCELLED", "CANCELED":
		return "cancel"
	default:
		return "pending"
	}
}

// ParsePullRequests reads gh pr list --json. The checks rollup is kept as
// a fallback so a failed detailed checks read still shows a summary.
func ParsePullRequests(raw []byte) ([]PullRequest, error) {
	var rows []pullRequestJSON
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]PullRequest, 0, len(rows))
	for _, row := range rows {
		pr := PullRequest{
			Number: row.Number, Title: row.Title, State: row.State, IsDraft: row.IsDraft,
			Author: row.Author.Login, URL: row.URL, HeadRefName: row.HeadRefName,
			BaseRefName: row.BaseRefName, UpdatedAt: parseTime(row.UpdatedAt),
		}
		for _, check := range row.Rollup {
			pr.Checks = append(pr.Checks, check.model())
		}
		out = append(out, pr)
	}
	return out, nil
}

// ParseChecks reads gh pr checks --json.
func ParseChecks(raw []byte) ([]Check, error) {
	var rows []checkJSON
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]Check, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.model())
	}
	return out, nil
}

type runJSON struct {
	ID           int64  `json:"databaseId"`
	Name         string `json:"name"`
	WorkflowName string `json:"workflowName"`
	DisplayTitle string `json:"displayTitle"`
	HeadBranch   string `json:"headBranch"`
	Status       string `json:"status"`
	Conclusion   string `json:"conclusion"`
	Event        string `json:"event"`
	CreatedAt    string `json:"createdAt"`
	URL          string `json:"url"`
}

// ParseRuns reads gh run list --json.
func ParseRuns(raw []byte) ([]WorkflowRun, error) {
	var rows []runJSON
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]WorkflowRun, 0, len(rows))
	for _, row := range rows {
		name := row.WorkflowName
		if name == "" {
			name = row.Name
		}
		out = append(out, WorkflowRun{
			ID: row.ID, Name: name, DisplayTitle: row.DisplayTitle, Branch: row.HeadBranch,
			Status: row.Status, Conclusion: row.Conclusion, Event: row.Event,
			CreatedAt: parseTime(row.CreatedAt), URL: row.URL,
		})
	}
	return out, nil
}

type issueJSON struct {
	Number    int          `json:"number"`
	Title     string       `json:"title"`
	URL       string       `json:"url"`
	Labels    []issueLabel `json:"labels"`
	Comments  commentCount `json:"comments"`
	UpdatedAt string       `json:"updatedAt"`
}

type issueLabel struct {
	Name string `json:"name"`
}

// commentCount accepts gh's array of comments, a plain count, or GitHub's
// totalCount object.
type commentCount int

func (c *commentCount) UnmarshalJSON(raw []byte) error {
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err == nil {
		*c = commentCount(len(list))
		return nil
	}
	var n int
	if err := json.Unmarshal(raw, &n); err == nil {
		*c = commentCount(n)
		return nil
	}
	var total struct {
		TotalCount int `json:"totalCount"`
	}
	if err := json.Unmarshal(raw, &total); err == nil {
		*c = commentCount(total.TotalCount)
		return nil
	}
	*c = 0
	return nil
}

// ParseIssues reads gh issue list --json.
func ParseIssues(raw []byte) ([]Issue, error) {
	var rows []issueJSON
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, err
	}
	out := make([]Issue, 0, len(rows))
	for _, row := range rows {
		issue := Issue{
			Number: row.Number, Title: row.Title, URL: row.URL,
			Comments: int(row.Comments), UpdatedAt: parseTime(row.UpdatedAt),
		}
		for _, label := range row.Labels {
			issue.Labels = append(issue.Labels, label.Name)
		}
		out = append(out, issue)
	}
	return out, nil
}

// ParseLogin reads gh api user's login.
func ParseLogin(raw []byte) (string, error) {
	var user struct {
		Login string `json:"login"`
	}
	if err := json.Unmarshal(raw, &user); err != nil {
		return "", err
	}
	if strings.TrimSpace(user.Login) == "" {
		return "", errors.New("gh api user 没有返回 login")
	}
	return strings.TrimSpace(user.Login), nil
}

func parseTime(raw string) time.Time {
	t, _ := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	return t
}
