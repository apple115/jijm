package remote

import (
	"context"

	"jijm/internal/host"
)

// hostGitHubSnapshot serves github.snapshot: one checkout's GitHub state,
// read with the host's own gh and git. A missing gh, an unauthenticated gh
// and a checkout without a GitHub remote travel in the result, not as a
// transport error, exactly as the legacy handler carried them.
func hostGitHubSnapshot(c *conn, h *host.LocalHost, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Repo      string `json:"repo"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), host.GitHubLoadTimeout)
		defer cancel()
		result, err := h.GitHub().Snapshot(ctx, host.ProjectRef{ProjectID: params.ProjectID}, params.Repo)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}
