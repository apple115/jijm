package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
	"time"
)

const hostGitReadTimeout = 45 * time.Second

type HostBackend = core.HostBackend

type hostMethod func(c *conn, h core.HostPort, req request)

var hostMethods = map[string]hostMethod{
	"git.repos":               hostGitRepos,
	"git.status":              hostGitStatus,
	"git.diff":                hostGitDiff,
	"git.commit":              hostGitCommit,
	"git.worktree":            hostGitWorktree,
	"git.fulltext":            hostGitFullText,
	"git.worktrees":           hostGitWorktrees,
	"git.branches":            hostGitBranches,
	"git.stashes":             hostGitStashes,
	"git.log":                 hostGitLog,
	"git.write":               hostGitWrite,
	"files.list":              hostFilesList,
	"files.read":              hostFilesRead,
	"files.save":              hostFilesSave,
	"files.search":            hostFilesSearch,
	"dir.list":                hostDirList,
	"host.environments":       hostEnvironments,
	"github.snapshot":         hostGitHubSnapshot,
	"github.prs":              hostGitHubPRs,
	"github.checks":           hostGitHubChecks,
	"github.prCommit":         hostGitHubPRCommit,
	"github.prActivity":       hostGitHubPRActivity,
	"chat.terminal.list":      hostChatTerminalList,
	"chat.terminal.create":    hostChatTerminalCreate,
	"chat.terminal.close":     hostChatTerminalClose,
	"chat.terminal.close_all": hostChatTerminalCloseAll,
	"schedule.list":           hostSchedule,
	"schedule.parse":          hostSchedule,
	"schedule.preview":        hostSchedule,
	"schedule.save":           hostSchedule,
	"schedule.delete":         hostSchedule,
	"schedule.run":            hostSchedule,
}

func (c *conn) handleHostMethod(req request, backend Backend) bool {
	method := hostMethods[req.Method]
	if method == nil {
		return false
	}
	if hb, ok := backend.(HostBackend); ok {
		if h := hb.Host(); h != nil {
			method(c, h, req)
			return true
		}
	}
	c.respondError(req.ID, "unsupported", req.Method+" is unavailable")
	return true
}

type gitProjectParams struct {
	ProjectID string `json:"project_id"`
}

type gitRepoParams struct {
	ProjectID string `json:"project_id"`
	Repo      string `json:"repo"`
}

func readProject(c *conn, req request, params *gitProjectParams) bool {
	if err := decodeParams(req.Params, params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return false
	}
	return true
}

func hostGitRepos(c *conn, h core.HostPort, req request) {
	var params gitProjectParams
	if !readProject(c, req, &params) {
		return
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Repos(ctx, model.ProjectRef{ProjectID: params.ProjectID})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitRepos(result))
	}()
}

func hostGitStatus(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Status(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Limit)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, nonNilGitStatus(result))
	}()
}

func hostGitDiff(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string   `json:"project_id"`
		Repo      string   `json:"repo"`
		Entry     GitEntry `json:"entry"`
		Context   int      `json:"context"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().FileDiff(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Entry, params.Context)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitDiffResult(result))
	}()
}

func hostGitCommit(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Hash      string `json:"hash"`
		Context   int    `json:"context"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if !gitCommitHashOK(params.Hash) {
		c.respondError(req.ID, "bad_request", "hash must be a commit id")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().CommitDiff(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Hash, params.Context)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitCommitResult(GitCommitResult{
			ProjectID: params.ProjectID,
			Hash:      params.Hash,
			Patch:     GitText{Text: result.Text, Truncated: result.Truncated, Note: result.Note},
			Error:     result.Error,
		}))
	}()
}

func hostGitWorktree(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Context   int    `json:"context"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().WorktreeDiff(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Context)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitDiffResult(result))
	}()
}

func hostGitFullText(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string               `json:"project_id"`
		Repo      string               `json:"repo"`
		Commit    string               `json:"commit"`
		Sections  []GitFullTextSection `json:"sections"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if params.Commit != "" && !gitCommitHashOK(params.Commit) {
		c.respondError(req.ID, "bad_request", "commit must be a commit id")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().FullTexts(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, GitFullTextRequest{
			Commit: params.Commit, Sections: params.Sections,
		})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitFullTextResult(result))
	}()
}

func hostGitWorktrees(c *conn, h core.HostPort, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Worktrees(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result.Worktrees == nil {
			result.Worktrees = []GitWorktree{}
		}
		c.respond(req.ID, result)
	}()
}

func hostGitWrite(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string        `json:"project_id"`
		Repo      string        `json:"repo"`
		Op        model.WriteOp `json:"op"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Write(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Op)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}

func hostGitStashes(c *conn, h core.HostPort, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Stashes(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result == nil {
			result = []model.HostStash{}
		}
		c.respond(req.ID, model.StashesResult{Stashes: result})
	}()
}

func hostGitLog(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
		Text      string `json:"text"`
		Author    string `json:"author"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().LogSearch(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo,
			model.HostLogQuery{Text: params.Text, Author: params.Author, Limit: params.Limit})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result == nil {
			result = []model.GitCommitSummary{}
		}
		c.respond(req.ID, model.LogSearchResult{Commits: result})
	}()
}

func hostGitBranches(c *conn, h core.HostPort, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Branches(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result.Branches == nil {
			result.Branches = []GitBranch{}
		}
		c.respond(req.ID, result)
	}()
}
