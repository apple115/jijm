package model

import "time"

// GitChange is one coalesced filesystem batch. Refs is true when Git metadata
// changed (a commit, checkout, rebase, index write...); Path is the single
// worktree-relative path when the batch touched exactly one ordinary file.
type GitChange struct {
	// Tree is the absolute checkout tree the batch changed in, when every
	// changed path belonged to one watched tree. Empty for Git-metadata
	// (refs) batches and batches spanning trees; consumers reload the
	// checkout they currently show in those cases.
	Tree   string
	Refs   bool
	Rescan bool
	Path   string
	Err    error
	At     time.Time
}

type GitRoots struct {
	Tree   string
	Dir    string
	Common string
}
