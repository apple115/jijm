package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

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

const (
	pullRequestSearchLimit    = 30
	pullRequestSearchMaxLimit = 50
)

// Review is one submitted review on a PR.
type Review struct {
	Author string
	State  string
	Body   string
	At     time.Time
}

// Comment is one conversation comment on a PR.
type Comment struct {
	Author string
	Body   string
	At     time.Time
}

// Activity is one PR with its checks, reviews and comments.
type Activity struct {
	PR       PullRequest
	Checks   []Check
	Reviews  []Review
	Comments []Comment
}

// SearchPullRequests lists one repository's PRs for a review queue,
// independent of the checked-out branch.
func (c *Client) SearchPullRequests(ctx context.Context, dir string, remote Remote, q PullRequestQuery) ([]PullRequest, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = pullRequestSearchLimit
	}
	if limit > pullRequestSearchMaxLimit {
		limit = pullRequestSearchMaxLimit
	}
	state := strings.TrimSpace(q.State)
	if state == "" {
		state = PullRequestStateOpen
	}
	args := []string{
		"pr", "list", "--repo", remote.String(), "--state", state,
		"--limit", strconv.Itoa(limit), "--json",
		"number,title,state,isDraft,author,url,updatedAt,headRefName,baseRefName,reviewDecision",
	}
	switch q.Scope {
	case PullRequestReviewRequested:
		args = append(args, "--search", "review-requested:@me")
	case PullRequestAuthored:
		args = append(args, "--author", "@me")
	default:
		return nil, fmt.Errorf("github: unsupported pull request scope %q", q.Scope)
	}
	raw, err := c.gh(ctx, dir, args...)
	if err != nil {
		return nil, err
	}
	prs, err := ParsePullRequests([]byte(raw))
	if err != nil {
		return nil, err
	}
	requested := q.Scope == PullRequestReviewRequested
	for i := range prs {
		prs[i].ReviewRequested = requested
	}
	return prs, nil
}

// PullRequestChecks reads one PR's detailed check rows.
func (c *Client) PullRequestChecks(ctx context.Context, dir string, remote Remote, number int) ([]Check, error) {
	if number <= 0 {
		return nil, errors.New("github: invalid pull request number")
	}
	return c.prChecks(ctx, dir, remote, number)
}

// PullRequestForCommit finds the PR a commit belongs to through the
// commits/{sha}/pulls API. No PR is nil, not an error.
func (c *Client) PullRequestForCommit(ctx context.Context, dir string, remote Remote, hash string) (*PullRequest, error) {
	hash = strings.TrimSpace(hash)
	if !isHexHash(hash) {
		return nil, errors.New("github: invalid commit")
	}
	raw, err := c.gh(ctx, dir, "api", "repos/"+remote.String()+"/commits/"+hash+"/pulls")
	if err != nil {
		return nil, err
	}
	var rows []apiPullRequestJSON
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return nil, err
	}
	for _, row := range rows {
		pr := row.model()
		if pr.State == "OPEN" || pr.State == "MERGED" {
			return &pr, nil
		}
	}
	return nil, nil
}

// PullRequestActivity reads one PR's checks, reviews and comments.
func (c *Client) PullRequestActivity(ctx context.Context, dir string, remote Remote, number int) (Activity, error) {
	if number <= 0 {
		return Activity{}, errors.New("github: invalid pull request number")
	}
	raw, err := c.gh(ctx, dir, "pr", "view", strconv.Itoa(number), "--repo", remote.String(),
		"--json", "number,title,state,isDraft,author,url,updatedAt,headRefName,baseRefName,reviewDecision,statusCheckRollup,reviews,comments")
	if err != nil {
		return Activity{}, err
	}
	var row activityJSON
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return Activity{}, err
	}
	activity := Activity{PR: row.pullRequestJSON.model()}
	activity.Checks = activity.PR.Checks
	for _, review := range row.Reviews {
		activity.Reviews = append(activity.Reviews, Review{
			Author: review.Author.Login, State: review.State, Body: review.Body,
			At: parseTime(review.SubmittedAt),
		})
	}
	for _, comment := range row.Comments {
		activity.Comments = append(activity.Comments, Comment{
			Author: comment.Author.Login, Body: comment.Body, At: parseTime(comment.CreatedAt),
		})
	}
	return activity, nil
}

// apiPullRequestJSON is the REST shape returned by
// repos/{owner}/{repo}/commits/{sha}/pulls.
type apiPullRequestJSON struct {
	Number    int        `json:"number"`
	Title     string     `json:"title"`
	State     string     `json:"state"`
	Draft     bool       `json:"draft"`
	User      authorJSON `json:"user"`
	HTMLURL   string     `json:"html_url"`
	UpdatedAt string     `json:"updated_at"`
	Head      struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
	MergedAt *string `json:"merged_at"`
}

func (row apiPullRequestJSON) model() PullRequest {
	state := strings.ToUpper(strings.TrimSpace(row.State))
	if row.MergedAt != nil && strings.TrimSpace(*row.MergedAt) != "" {
		state = "MERGED"
	}
	return PullRequest{
		Number: row.Number, Title: row.Title, State: state, IsDraft: row.Draft,
		Author: row.User.Login, URL: row.HTMLURL, HeadRefName: row.Head.Ref,
		BaseRefName: row.Base.Ref, UpdatedAt: parseTime(row.UpdatedAt),
	}
}

type activityJSON struct {
	pullRequestJSON
	Reviews  []reviewJSON  `json:"reviews"`
	Comments []commentJSON `json:"comments"`
}

type reviewJSON struct {
	Author      authorJSON `json:"author"`
	State       string     `json:"state"`
	Body        string     `json:"body"`
	SubmittedAt string     `json:"submittedAt"`
}

type commentJSON struct {
	Author    authorJSON `json:"author"`
	Body      string     `json:"body"`
	CreatedAt string     `json:"createdAt"`
}

func isHexHash(hash string) bool {
	if len(hash) < 4 || len(hash) > 64 {
		return false
	}
	for _, r := range hash {
		switch {
		case r >= '0' && r <= '9':
		case r >= 'a' && r <= 'f':
		case r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}
