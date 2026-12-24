package remote

import (
	"context"
	"jijm/internal/core"
	"jijm/internal/model"
)

// The Files domain's wire handlers. They are thin: every read runs through
// the host's own Files implementation, so a panel and the phone see one
// answer, and only a fixture backend without a host keeps the legacy code.

// hostFilesList serves files.list: one project-relative directory listing.
func hostFilesList(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Dir       string `json:"dir"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.FilesTimeout)
		defer cancel()
		result, err := h.Files().List(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Dir)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampFilesList(result))
	}()
}

// hostFilesRead serves files.read: one project-relative file's content.
func hostFilesRead(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Path      string `json:"path"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if params.Path == "" {
		c.respondError(req.ID, "bad_request", "path required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.FilesTimeout)
		defer cancel()
		result, err := h.Files().Read(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Path)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		if result.Image {
			result.Binary = true
			if result.Path == "" {
				result.Path = params.Path
			}
			if len(result.Data) > 0 && result.ImageErr == "" {
				if mt, _, _, data, normErr := model.NormalizeWireImage(result.Data, MaxChatImageBytes); normErr == nil && len(data) <= MaxChatImageBytes {
					result.ImageMediaType = mt
					result.ImageData = data
				}
			}
		}
		c.respond(req.ID, clampFilesRead(result))
	}()
}

// hostFilesSave serves files.save: one project-relative file's text, written
// only when the revision matches the bytes the panel read.
func hostFilesSave(c *conn, h core.HostPort, req request) {
	var params struct {
		ProjectID string `json:"project_id"`
		Path      string `json:"path"`
		Text      string `json:"text"`
		Revision  string `json:"revision"`
	}
	if err := decodeParams(req.Params, &params); err != nil || params.ProjectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return
	}
	if params.Path == "" {
		c.respondError(req.ID, "bad_request", "path required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.FilesTimeout)
		defer cancel()
		result, err := h.Files().Save(ctx, model.ProjectRef{ProjectID: params.ProjectID}, params.Path, params.Text, params.Revision)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, result)
	}()
}

// hostDirList serves dir.list: one directory of the host's own filesystem for
// a client choosing where a project will live.
func hostDirList(c *conn, h core.HostPort, req request) {
	var params struct {
		Path string `json:"path"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", err.Error())
		return
	}
	if !ValidDirListPath(params.Path) {
		c.respondError(req.ID, "bad_request", "absolute path required")
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), model.FilesTimeout)
		defer cancel()
		result, err := h.Files().DirList(ctx, params.Path)
		if err != nil {
			c.respondError(req.ID, errorCode(err), err.Error())
			return
		}
		c.respond(req.ID, clampDirList(result))
	}()
}
