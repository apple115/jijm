// Package review defines frozen inputs shared by Git, native readers and analysis.
package review

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
)

type Mode string

const (
	Workspace Mode = "workspace"
	Staged    Mode = "staged"
	Commit    Mode = "commit"
	Range     Mode = "range"
)

type Owner struct {
	ProjectID string `json:"projectID"`
	ChatID    string `json:"chatID"`
	Machine   string `json:"machine"`
	Repo      string `json:"repo"`
	Worktree  string `json:"worktree"`
}

type Request struct {
	Owner     Owner    `json:"owner"`
	Mode      Mode     `json:"mode"`
	Commit    string   `json:"commit,omitempty"`
	Paths     []string `json:"paths,omitempty"` // literal repo-relative paths; empty means all
	Base      string   `json:"base,omitempty"`  // range: selected ref or commit
	Target    string   `json:"target,omitempty"`
	MergeBase bool     `json:"mergeBase,omitempty"` // range: common ancestor to target
}

// Version contains only captured bytes. Complete false forbids line evidence.
type Version struct {
	Path     string `json:"path"`
	Mode     string `json:"mode"`
	BlobID   string `json:"blobID,omitempty"`
	Content  string `json:"content"`
	Hash     string `json:"hash"`
	Size     int64  `json:"size"`
	Complete bool   `json:"complete"`
	Binary   bool   `json:"binary,omitempty"`
	Omission string `json:"omission,omitempty"`
}

type Hunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

type File struct {
	ID            string  `json:"id"`
	Status        string  `json:"status"`
	Old           Version `json:"old"`
	New           Version `json:"new"`
	IndexBlobID   string  `json:"indexBlobID,omitempty"`
	IndexStatus   string  `json:"indexStatus,omitempty"`
	WorkStatus    string  `json:"workStatus,omitempty"`
	Patch         string  `json:"patch"`
	Hunks         []Hunk  `json:"hunks,omitempty"`
	PatchComplete bool    `json:"patchComplete"`
	PatchOmission string  `json:"patchOmission,omitempty"` // display limit; complete source may still be cited
	Omission      string  `json:"omission,omitempty"`      // excluded file; forbids evidence
}

func (f File) Path() string {
	if f.New.Path != "" {
		return f.New.Path
	}
	return f.Old.Path
}

// Covered reports whether every captured byte of both versions is reviewable
// text. A display-truncated patch is not an omission: the frozen source is
// still complete and may be cited; Version.Complete gates line evidence.
func (f File) Covered() bool {
	return f.Omission == "" && f.Old.Omission == "" && f.New.Omission == "" && f.Old.Complete && f.New.Complete && !f.Old.Binary && !f.New.Binary
}

type Omission struct {
	FileID string `json:"fileID,omitempty"`
	Reason string `json:"reason"`
}

type Coverage struct {
	Complete bool       `json:"complete"`
	Omitted  []Omission `json:"omitted,omitempty"`
}

// ReviewSnapshot is immutable after publication. Refresh creates a new value.
// ID hashes scope and inputs; CapturedAt is not part of the identity.
type ReviewSnapshot struct {
	ID          string    `json:"id"`
	Request     Request   `json:"request"`
	BaseSHA     string    `json:"baseSHA"`
	TargetSHA   string    `json:"targetSHA"`
	FirstParent bool      `json:"firstParent,omitempty"`
	CapturedAt  time.Time `json:"capturedAt"`
	Files       []File    `json:"files"`
	Coverage    Coverage  `json:"coverage"`
	Fingerprint string    `json:"fingerprint"`
}

type Side string

const (
	Old Side = "old"
	New Side = "new"
)

// EvidenceRef always uses original, 1-based, inclusive source line numbers.
type EvidenceRef struct {
	ID             string `json:"id"`
	SnapshotID     string `json:"snapshotID"`
	FileID         string `json:"fileID"`
	ComparisonPart Mode   `json:"comparisonPart"`
	Side           Side   `json:"side"`
	StartLine      int    `json:"startLine"`
	EndLine        int    `json:"endLine"`
	ContentHash    string `json:"contentHash"`
	ExcerptHash    string `json:"excerptHash"`
}

// Task identifies one generation; callbacks must match every field.
type Task struct {
	ID         string `json:"id"`
	SnapshotID string `json:"snapshotID"`
	Owner      Owner  `json:"owner"`
	Generation int    `json:"generation"`
}

func Hash(text string) string {
	h := sha256.Sum256([]byte(text))
	return hex.EncodeToString(h[:])
}

func (s *ReviewSnapshot) File(id string) *File {
	if s != nil {
		for i := range s.Files {
			if s.Files[i].ID == id {
				return &s.Files[i]
			}
		}
	}
	return nil
}

func (s *ReviewSnapshot) Evidence(fileID string, side Side, start, end int) (EvidenceRef, error) {
	if s == nil {
		return EvidenceRef{}, fmt.Errorf("no review snapshot")
	}
	e := EvidenceRef{SnapshotID: s.ID, FileID: fileID, ComparisonPart: s.Request.Mode, Side: side, StartLine: start, EndLine: end}
	text, hash, err := s.evidenceText(e)
	if err != nil {
		return e, err
	}
	e.ContentHash, e.ExcerptHash = hash, Hash(text)
	e.ID = Hash(fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d", s.ID, fileID, side, start, end))
	return e, nil
}

func (s *ReviewSnapshot) ValidateEvidence(e EvidenceRef) error {
	text, hash, err := s.evidenceText(e)
	if err != nil {
		return err
	}
	if e.ContentHash != hash || e.ExcerptHash != Hash(text) {
		return fmt.Errorf("evidence content does not match the snapshot")
	}
	return nil
}

func (s *ReviewSnapshot) evidenceText(e EvidenceRef) (string, string, error) {
	if s == nil || e.SnapshotID != s.ID || e.ComparisonPart != s.Request.Mode {
		return "", "", fmt.Errorf("evidence belongs to another snapshot or comparison")
	}
	f := s.File(e.FileID)
	if f == nil {
		return "", "", fmt.Errorf("evidence file is not in the snapshot")
	}
	v := f.New
	switch e.Side {
	case Old:
		v = f.Old
	case New:
	default:
		return "", "", fmt.Errorf("invalid evidence side")
	}
	if f.Omission != "" || v.Omission != "" || !v.Complete || v.Binary || v.Path == "" || v.Hash == "" || v.Hash != Hash(v.Content) {
		return "", "", fmt.Errorf("evidence version was not captured as complete text")
	}
	lines := strings.Split(strings.TrimSuffix(v.Content, "\n"), "\n")
	if v.Content == "" || e.StartLine < 1 || e.EndLine < e.StartLine || e.EndLine > len(lines) {
		return "", "", fmt.Errorf("evidence line range is outside the captured version")
	}
	return strings.Join(lines[e.StartLine-1:e.EndLine], "\n"), v.Hash, nil
}
