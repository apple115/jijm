package model

import "errors"

// GitResult is one finished git invocation, kept whole for display.
type GitResult struct {
	Stdout    string
	Stderr    string
	Code      int
	TimedOut  bool
	Truncated bool
}

// GitLogQuery narrows a full-history search. Text matches the commit
// message, author or an exact hexadecimal SHA prefix; Author matches
// the author name.
type GitLogQuery struct {
	Text   string
	Author string
	Limit  int
}

// GitStash is one stash entry, newest first in a listing.
type GitStash struct {
	Ref     string
	Message string
	Time    int64
}

// ErrGitNoRunner is returned when a Repo has no Runner.
var ErrGitNoRunner = errors.New("git: no runner")
