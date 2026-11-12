package app

import "testing"

// A project write owns projectSaving only while it is the newest round.
// Every project action in the sidebar is disabled while the flag is true,
// so a completion that returns early because a reconnect or a migration
// moved projectsEpoch must still release the flag. The chat document code
// carries the same rule through chatsSaveSeq.
func TestSupersededProjectWriteClearsProjectSaving(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsLoaded = true

	gate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: gate}
	a.saveProjectsList(a.projects, nil) // held inside the store's DocSet
	if !a.projectSaving {
		t.Fatal("the write did not mark the project list busy")
	}

	// The document server generation moves on while the write is still in
	// flight; the result about to arrive belongs to the old generation.
	a.projectsEpoch++

	close(gate)
	waitPost(t, posted) // the old write's result arrives late

	if a.projectSaving {
		t.Fatal("a superseded project write left projectSaving set; every project action stays disabled")
	}
}

// The new-project path holds the same flag across its directory check. A
// check superseded while it runs must release the flag when it returns.
func TestSupersededProjectCreateCheckClearsProjectSaving(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	exec := &gatedExec{started: make(chan struct{}), release: make(chan struct{})}
	a.execOverride = exec
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsLoaded = true
	a.projectForm = projectForm{Machine: "local", Name: "new", Path: "/srv/new"}

	a.createProject()
	<-exec.started
	if !a.projectSaving {
		t.Fatal("the check did not mark the project list busy")
	}

	// A reconnect supersedes the check while it is still running.
	a.projectsEpoch++

	close(exec.release)
	waitPost(t, posted) // the old check's result arrives late

	if a.projectSaving {
		t.Fatal("a superseded project check left projectSaving set; every project action stays disabled")
	}
}

// The flip side: a superseded round's late completion must not release the
// busy flag of a newer round that already owns it.
func TestSupersededProjectWriteKeepsTheNewerRoundsSaving(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsLoaded = true

	firstGate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: firstGate}
	a.saveProjectsList(a.projects, nil) // old generation, held in DocSet

	// A reconnect drops the old generation and the reload's merge starts a
	// new write.
	a.resetProjectDocuments()
	a.projectsLoaded = true
	secondGate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: secondGate}
	a.saveProjectsList(a.projects, nil) // new generation, held in DocSet

	close(firstGate)
	waitPost(t, posted) // the old write's result arrives late
	if !a.projectSaving {
		t.Fatal("the superseded write released the newer round's busy flag")
	}

	close(secondGate)
	waitPosted(t, posted, func() bool { return !a.projectSaving })
	if !a.projectsLoaded {
		t.Fatal("the newer write did not install its result")
	}
}
