package platform

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestFetchUpdateFileRequiresHTTPS(t *testing.T) {
	if _, err := fetchUpdateFile(context.Background(), "http://example.com/update.json"); err == nil {
		t.Fatal("fetchUpdateFile accepted a plain HTTP URL")
	}
}

func TestFetchUpdateFileFollowsHTTPS(t *testing.T) {
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"version":"1.0.0"}`)
	}))
	defer target.Close()

	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/update.json", http.StatusFound)
	}))
	defer front.Close()

	old := updateClient
	updateClient = &http.Client{Transport: target.Client().Transport, CheckRedirect: updateRedirect}
	defer func() { updateClient = old }()

	body, err := fetchUpdateFile(context.Background(), front.URL+"/update.json")
	if err != nil {
		t.Fatalf("fetchUpdateFile: %v", err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil || string(data) != `{"version":"1.0.0"}` {
		t.Fatalf("body = %q (%v)", data, err)
	}
}

func TestFetchUpdateFileRejectsPlainHTTPRedirect(t *testing.T) {
	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://example.com/update.json", http.StatusFound)
	}))
	defer front.Close()

	old := updateClient
	updateClient = &http.Client{Transport: front.Client().Transport, CheckRedirect: updateRedirect}
	defer func() { updateClient = old }()

	_, err := fetchUpdateFile(context.Background(), front.URL+"/update.json")
	if err == nil || !strings.Contains(err.Error(), "not HTTPS") {
		t.Fatalf("redirect error = %v, want an HTTPS rejection", err)
	}
}
