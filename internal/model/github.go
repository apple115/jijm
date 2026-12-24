package model

import (
	"errors"
	"sort"
	"strings"
	"time"
)

type Remote struct {
	Owner string
	Name  string
}

func (r Remote) String() string {
	if r.Owner == "" || r.Name == "" {
		return ""
	}
	return r.Owner + "/" + r.Name
}

type Repo struct {
	Name      string
	Path      string
	Remote    Remote
	HasRemote bool
	Branch    string
}

func (r Repo) FullName() string {
	if name := r.Remote.String(); name != "" {
		return name
	}
	return r.Name
}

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

type Check struct {
	Name     string `json:"name"`
	State    string `json:"state"`
	Bucket   string `json:"bucket"`
	Event    string `json:"event,omitempty"`
	Workflow string `json:"workflow,omitempty"`
	Branch   string `json:"branch,omitempty"`
	Link     string `json:"link,omitempty"`
}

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

type Issue struct {
	Number    int
	Title     string
	URL       string
	Labels    []string
	Comments  int
	UpdatedAt time.Time
}

type GitHubCmdResult struct {
	Stdout   string
	Stderr   string
	Code     int
	TimedOut bool
}

var ErrNotLoggedIn = errors.New("gh 未登录")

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

type GitHubReview struct {
	Author string
	State  string
	Body   string
	At     time.Time
}

type GitHubComment struct {
	Author string
	Body   string
	At     time.Time
}

type GitHubActivity struct {
	PR       PullRequest
	Checks   []Check
	Reviews  []GitHubReview
	Comments []GitHubComment
}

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
