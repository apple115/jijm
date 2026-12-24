package model

import "errors"

type GitResult struct {
	Stdout    string
	Stderr    string
	Code      int
	TimedOut  bool
	Truncated bool
}

type GitLogQuery struct {
	Text   string
	Author string
	Limit  int
}

type GitStash struct {
	Ref     string
	Message string
	Time    int64
}

var ErrGitNoRunner = errors.New("git: no runner")
