package git

import (
	"jijm/internal/model"
	"jijm/internal/review"
)

type Status = model.Status
type Entry = model.Entry
type Diff = model.Diff
type FileDiff = model.FileDiff
type UntrackedEntry = model.UntrackedEntry
type Worktree = model.Worktree
type Branch = model.Branch
type Commit = model.Commit
type Log = model.Log

const DefaultLogLimit = model.DefaultLogLimit

type ReviewFreshness = review.ReviewFreshness

const (
	ReviewCurrent = review.ReviewCurrent
	ReviewStale   = review.ReviewStale
	ReviewUnknown = review.ReviewUnknown
)
