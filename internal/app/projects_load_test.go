package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

type failingDocStore struct{}

func (failingDocStore) DocGet(context.Context, string) (json.RawMessage, uint64, error) {
	return nil, 0, errors.New("boom")
}

func (failingDocStore) DocSet(context.Context, string, any, uint64) (uint64, error) {
	return 0, errors.New("boom")
}

func TestProjectListFailureToastsOnceAndStaysRetryable(t *testing.T) {
	a := New("")
	posted := make(chan func(), 8)
	a.post = func(fn func()) { posted <- fn }
	a.docsOverride = failingDocStore{}

	wait := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(2 * time.Second):
			t.Fatal("loadProjects never returned")
		}
	}

	a.loadProjects()
	wait()
	if len(a.notices) != 1 || !a.notices[0].isErr ||
		!strings.Contains(a.notices[0].text, "Failed to read project list") {
		t.Fatalf("notices %+v", a.notices)
	}
	if a.projectsLoaded {
		t.Fatal("a failed load must stay retryable")
	}

	a.loadProjects()
	wait()
	if len(a.notices) != 1 {
		t.Fatalf("the failure toast repeated: %+v", a.notices)
	}
	if a.projectsLoaded {
		t.Fatal("a failed load must stay retryable")
	}
}
