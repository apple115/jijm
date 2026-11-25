package app

import (
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDesktopStartWaitsForDocumentsWithoutBlockingTheMainLoop(t *testing.T) {
	a, posts, release, _ := blockedDesktopStartup(t)
	var attached bool
	startDesktopForTest(t, a, func() { attached = true })
	if attached {
		t.Fatal("the window was attached while documents were still opening")
	}
	release()
	select {
	case fn := <-posts:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("opening documents did not post the startup result")
	}
	if !attached || a.localDocs == nil {
		t.Fatal("desktop startup did not attach the window and install the documents")
	}
}

func TestDesktopStopReleasesDocumentsEvenIfStartupCallbackNeverRuns(t *testing.T) {
	a, posts, release, open := blockedDesktopStartup(t)
	startDesktopForTest(t, a, func() { t.Error("startup attached a window after Stop") })
	release()
	var startup func()
	select {
	case startup = <-posts:
	case <-time.After(3 * time.Second):
		t.Fatal("opening documents did not post the startup result")
	}
	a.Stop()
	dir := localDocsDir()
	waitFor(t, "the abandoned document lock to be released", 3*time.Second, func() bool {
		service, err := open(dir)
		if errors.Is(err, errLocalDocsLocked) {
			return false
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := service.Close(); err != nil {
			t.Fatal(err)
		}
		return true
	})
	startup()
	if a.localDocs != nil {
		t.Fatal("shutdown installed an abandoned document service")
	}
}

func blockedDesktopStartup(t *testing.T) (*App, <-chan func(), func(), func(string) (*localDocsService, error)) {
	t.Helper()
	settings := settingsFile(t)
	t.Setenv("JIJM_DOCS", filepath.Join(filepath.Dir(settings), "docs"))
	t.Setenv("JIJM_HC", filepath.Join(filepath.Dir(settings), "missing-hc"))
	open := openLocalDocs
	gate := make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	openLocalDocs = func(dir string) (*localDocsService, error) {
		<-gate
		return open(dir)
	}
	t.Cleanup(func() { openLocalDocs = open })
	posts := make(chan func(), 64)
	a := New("")
	a.post = func(fn func()) { posts <- fn }
	t.Cleanup(func() {
		release()
		if !a.stopping {
			a.Stop()
		}
	})
	return a, posts, release, open
}

func startDesktopForTest(t *testing.T, a *App, attach func()) {
	t.Helper()
	a.StartDesktop(t.Context(), attach)
}
