package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// UpdateSource fetches signed update manifests and archives over HTTPS. It
// implements mygo's UpdateSource without importing the GUI framework, so the
// wiring stays in the delivery shell.
type UpdateSource struct {
	// ManifestURL is the rolling manifest that update checks read instead of
	// resolving releases through the rate-limited GitHub API.
	ManifestURL string
}

func (s UpdateSource) Manifest(ctx context.Context, _ bool) (io.ReadCloser, error) {
	return fetchUpdateFile(ctx, s.ManifestURL)
}

func (s UpdateSource) Open(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	return fetchUpdateFile(ctx, rawURL)
}

// updateClient follows GitHub's redirect to its release-assets host but
// refuses to leave HTTPS. The updater's archive signature still protects the
// download itself.
var updateClient = &http.Client{CheckRedirect: updateRedirect}

func updateRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("too many redirects")
	}
	if req.URL.Scheme != "https" {
		return fmt.Errorf("update redirect to %s is not HTTPS", req.URL.Scheme)
	}
	return nil
}

func fetchUpdateFile(ctx context.Context, rawURL string) (io.ReadCloser, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return nil, fmt.Errorf("update URL %q is not HTTPS", rawURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	return resp.Body, nil
}
