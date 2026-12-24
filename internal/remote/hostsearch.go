package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
	"strings"
)

func hostFilesSearch(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Query     string `json:"query"`
		Limit     int    `json:"limit"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	query := strings.TrimSpace(params.Query)
	if query == "" {
		c.respondError(req.ID, "bad_request", "query required")
		return
	}
	searcher, ok := h.(core.FileSearchPort)
	if !ok {
		c.respondError(req.ID, "unsupported", "files.search is unavailable")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.FilesSearchTimeout)
		defer cancel()
		result, err := searcher.SearchFiles(ctx, model.ProjectRef{ProjectID: params.ProjectID}, query, params.Limit)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result.Paths == nil {
			result.Paths = []string{}
		}
		c.respond(req.ID, FilesSearchResult{Paths: result.Paths, Truncated: result.Truncated})
	}()
}
