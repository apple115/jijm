package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
)

// hostGitHubSnapshot serves github.snapshot: one checkout's GitHub state,
// read with the host's own gh and git. A missing gh, an unauthenticated gh
// and a checkout without a GitHub remote travel in the result, not as a
// transport error, exactly as the legacy handler carried them.
func hostGitHubSnapshot(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().Snapshot(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}

// hostGitHubPRs serves github.prs: one repository's review queue.
func hostGitHubPRs(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Scope     string `json:"scope"`
		State     string `json:"state"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().SearchPullRequests(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo,
			model.HostPullRequestQuery{Scope: params.Scope, State: params.State, Limit: params.Limit})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, model.GitHubPullRequestsResult{PRs: result})
	}()
}

// hostGitHubChecks serves github.checks: one PR's detailed checks.
func hostGitHubChecks(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Number    int    `json:"number"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.Number <= 0 {
		c.respondError(req.ID, "bad_request", "project_id and number required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().PullRequestChecks(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Number)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, model.GitHubChecksResult{Checks: result})
	}()
}

// hostGitHubPRCommit serves github.prCommit: the PR a commit belongs to.
func hostGitHubPRCommit(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Hash      string `json:"hash"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.Hash == "" {
		c.respondError(req.ID, "bad_request", "project_id and hash required")
		return
	}
	if !gitCommitHashOK(params.Hash) {
		c.respondError(req.ID, "bad_request", "hash must be a commit id")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().PullRequestForCommit(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Hash)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, model.GitHubPRCommitResult{PR: result})
	}()
}

// hostGitHubPRActivity serves github.prActivity: checks, reviews and
// comments for one PR.
func hostGitHubPRActivity(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Number    int    `json:"number"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" || params.Number <= 0 {
		c.respondError(req.ID, "bad_request", "project_id and number required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().PullRequestActivity(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Number)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}
