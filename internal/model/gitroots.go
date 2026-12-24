package model

import "time"

type GitChange struct {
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
