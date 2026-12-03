package remote

import (
	"context"
	"time"

	"jijm/internal/host"
)

// hostGitReadTimeout bounds one Git read over the host interface. The desktop
// panel uses the same budget: discovery walks the disk and a status read runs
// several git commands.
const hostGitReadTimeout = 45 * time.Second

// HostBackend is implemented by a Backend that serves the host interface: the
// desktop app, the jijm-host process and test fixtures register a host.Host.
// When a backend implements it, the Git, Files and GitHub methods below run
// through one table and there is no per-feature server logic.
type HostBackend interface {
	Host() host.Host
}

// hostMethod is one RPC served by the host's own implementation.
type hostMethod func(c *conn, h host.Host, req request)

// hostMethods is the one method table for every domain the host serves.
// Adding a read to host.Git, host.Files or host.GitHub means adding its entry
// here; a missing entry fails the host table test instead of silently
// degrading a remote panel.
var hostMethods = map[string]hostMethod{
	"git.repos":               hostGitRepos,
	"git.status":              hostGitStatus,
	"git.diff":                hostGitDiff,
	"git.commit":              hostGitCommit,
	"git.worktree":            hostGitWorktree,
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
	"github.snapshot":         hostGitHubSnapshot,
	"github.prs":              hostGitHubPRs,
	"github.checks":           hostGitHubChecks,
	"github.prCommit":         hostGitHubPRCommit,
	"github.prActivity":       hostGitHubPRActivity,
	"terminal.project.list":   hostProjectTerminalList,
	"terminal.project.create": hostProjectTerminalCreate,
	"terminal.project.read":   hostProjectTerminalRead,
	"terminal.project.send":   hostProjectTerminalSend,
	"terminal.project.rename": hostProjectTerminalRename,
	"terminal.project.close":  hostProjectTerminalClose,
	"schedule.list":           hostSchedule,
	"schedule.parse":          hostSchedule,
	"schedule.preview":        hostSchedule,
	"schedule.save":           hostSchedule,
	"schedule.delete":         hostSchedule,
	"schedule.run":            hostSchedule,
}

// handleHostMethod dispatches one request through the host method table. When
// the method is in hostMethods, it either runs on h or answers unsupported if
// the backend does not provide a host.Host.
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

// gitProjectParams is the project every Git read names.
type gitProjectParams struct {
	ProjectID string `json:"project_id"`
}

// gitRepoParams names a project and one repository of it; repo is empty for
// the project root.
type gitRepoParams struct {
	ProjectID string `json:"project_id"`
	Repo      string `json:"repo"`
}

// readProject decodes the project id, answering bad_request itself.
func readProject(c *conn, req request, params *gitProjectParams) bool {
	if err := decodeParams(req.Params, params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return false
	}
	return true
}

// hostGitRepos serves git.repos: repository discovery for one project.
func hostGitRepos(c *conn, h host.Host, req request) {
	var params gitProjectParams
	if !readProject(c, req, &params) {
		return
	}
	// Discovery walks the host's disk; the goroutine keeps the read loop free
	// to answer chat requests on this connection.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Repos(ctx, host.ProjectRef{ProjectID: params.ProjectID})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitRepos(result))
	}()
}

// hostGitStatus serves git.status, including the repository and history page
// parameters the panel already sends.
func hostGitStatus(c *conn, h host.Host, req request) {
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
		result, err := h.Git().Status(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Limit)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, nonNilGitStatus(result))
	}()
}

// hostGitDiff serves git.diff: one status entry's patch.
func hostGitDiff(c *conn, h host.Host, req request) {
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
		result, err := h.Git().FileDiff(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Entry, params.Context)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitDiffResult(result))
	}()
}

// hostGitCommit serves git.commit: one commit's patch, in the response shape
// the phone already decodes.
func hostGitCommit(c *conn, h host.Host, req request) {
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
		result, err := h.Git().CommitDiff(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Hash, params.Context)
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

// hostGitWorktree serves git.worktree: the whole working tree's patch.
func hostGitWorktree(c *conn, h host.Host, req request) {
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
		result, err := h.Git().WorktreeDiff(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Context)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampGitDiffResult(result))
	}()
}

// hostGitWorktrees serves git.worktrees: the repository's worktrees.
func hostGitWorktrees(c *conn, h host.Host, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Worktrees(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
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

// hostGitWrite serves git.write: one repository mutation. The host's own
// implementation confines the repository and every path to the project before
// any command runs, exactly as its reads do; a refused path answers
// bad_request through the shared error codes.
func hostGitWrite(c *conn, h host.Host, req request) {
	var params struct {
		ProjectID string       `json:"project_id"`
		Repo      string       `json:"repo"`
		Op        host.WriteOp `json:"op"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Write(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo, params.Op)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}

// hostGitStashes serves git.stashes: the repository's stash entries.
func hostGitStashes(c *conn, h host.Host, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Stashes(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result == nil {
			result = []host.Stash{}
		}
		c.respond(req.ID, host.StashesResult{Stashes: result})
	}()
}

// hostGitLog serves git.log: a whole-history search.
func hostGitLog(c *conn, h host.Host, req request) {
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
		result, err := h.Git().LogSearch(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo,
			host.LogQuery{Text: params.Text, Author: params.Author, Limit: params.Limit})
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result == nil {
			result = []host.CommitSummary{}
		}
		c.respond(req.ID, host.LogSearchResult{Commits: result})
	}()
}

// hostGitBranches serves git.branches: the repository's local branches.
func hostGitBranches(c *conn, h host.Host, req request) {
	var params gitRepoParams
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), hostGitReadTimeout)
		defer cancel()
		result, err := h.Git().Branches(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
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
