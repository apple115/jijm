package app

import (
	"testing"

	"jijm/internal/hc"
)

// A refresh of the same Git target keeps the data already on screen.
func TestGitRefreshKeepsPreviousData(t *testing.T) {
	a := gitWideFixture()
	a.hc = &hc.Client{}
	a.post = func(func()) {}
	before := a.git.data.Status.Branch
	a.loadGit()
	if !a.git.loading {
		t.Fatal("refresh did not start")
	}
	if a.git.data.Status.Branch != before {
		t.Fatalf("data cleared at load start: %q", a.git.data.Status.Branch)
	}
	if entries := len(a.git.data.Status.Entries); entries == 0 {
		t.Fatal("entries cleared at load start")
	}
}
