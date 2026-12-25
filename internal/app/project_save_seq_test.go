package app

import "testing"

func TestSupersededProjectWriteClearsProjectSaving(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsLoaded = true

	gate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: gate}
	a.upsertProjectAsync(a.projects[0], nil)
	if !a.projectSaving {
		t.Fatal("the write did not mark the project list busy")
	}

	a.projectsEpoch++

	close(gate)
	waitPost(t, posted)

	if a.projectSaving {
		t.Fatal("a superseded project write left projectSaving set; every project action stays disabled")
	}
}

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

	a.projectsEpoch++

	close(exec.release)
	waitPost(t, posted)

	if a.projectSaving {
		t.Fatal("a superseded project check left projectSaving set; every project action stays disabled")
	}
}

func TestSupersededProjectWriteKeepsTheNewerRoundsSaving(t *testing.T) {
	store := newMemDocStore()
	a, posted := appWithDocs(store)
	a.projects = []Project{{ID: "aaaaaaaa", Name: "one", Path: "/srv/one"}}
	a.projectsLoaded = true

	firstGate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: firstGate}
	a.upsertProjectAsync(a.projects[0], nil)

	a.resetProjectDocuments()
	a.projectsLoaded = true
	secondGate := make(chan struct{})
	a.docsOverride = &gatedDocStore{DocStore: store, setGate: secondGate}
	a.upsertProjectAsync(a.projects[0], nil)

	close(firstGate)
	waitPost(t, posted)
	if !a.projectSaving {
		t.Fatal("the superseded write released the newer round's busy flag")
	}

	close(secondGate)
	waitPosted(t, posted, func() bool { return !a.projectSaving })
	if !a.projectsLoaded {
		t.Fatal("the newer write did not install its result")
	}
}
