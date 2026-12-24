package model

import (
	"errors"
	"sort"
	"strings"
	"time"
)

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

// SortRepos orders checkouts by directory name, then path.
func SortRepos(repos []Repo) {
	sortRepos(repos)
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

// PullRequest is one branch's pull request, with the checks rollup gh
// returned in the same read. Checks from the rollup are a fallback when
// the detailed checks read fails.
type PullRequest struct {
	Number          int
	Title           string
	State           string
	IsDraft         bool
	Author          string
	URL             string
	HeadRefName     string
	BaseRefName     string
	UpdatedAt       time.Time
	ReviewDecision  string
	ReviewRequested bool
	Checks          []Check
}

// Check is one CI check or status context.
type Check struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Bucket   string `json:"bucket"`
	Event    string `json:"event,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Link     string `json:"link,omitempty"`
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

// GitHubCmdResult is one gh/git command outcome from the GitHub client.
type GitHubCmdResult struct {
	Stdout   string
	Stderr   string
	Code     int
	TimedOut bool
}

// ErrNotLoggedIn says gh is installed but has no authenticated account.
var ErrNotLoggedIn = errors.New("gh 未登录")

// PullRequestQuery names one repo-level PR list. Scope is
// review_requested or authored; State is open (default) or all.
type PullRequestQuery struct {
	Scope string
	State string
	Limit int
}

const (
	PullRequestReviewRequested = "review_requested"
	PullRequestAuthored        = "authored"
	PullRequestStateOpen       = "open"
	PullRequestStateAll        = "all"
)

// GitHubReview is one submitted review on a PR.
type GitHubReview struct {
	Author string
	State  string
	Body   string
	At     time.Time
}

// GitHubComment is one conversation comment on a PR.
type GitHubComment struct {
	Author string
	Body   string
	At     time.Time
}

// GitHubActivity is one PR with its checks, reviews and comments.
type GitHubActivity struct {
	PR       PullRequest
	Checks   []Check
	Reviews  []GitHubReview
	Comments []GitHubComment
}

// Snapshot is one read of a repository's GitHub state. Login is the
// authenticated account. Section errors are independent: a failed Actions
// GitHubSnapshot is one read of a repository's GitHub state; the
// read still leaves the pull request and issues in place.
type GitHubSnapshot struct {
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
