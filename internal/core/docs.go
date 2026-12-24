package core

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

var (
	ErrNotFound        = errors.New("core: document not found")
	ErrVersionConflict = errors.New("core: document version conflict")
)

// DocStore is the part of *hc.Client project storage needs. It is an
// interface so the round trip and the version conflict can be tested
// without a connection.
type DocStore interface {
	DocGet(ctx context.Context, name string) (json.RawMessage, uint64, error)
	DocSet(ctx context.Context, name string, value any, version uint64) (uint64, error)
}

func IsNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, ErrNotFound) || strings.Contains(err.Error(), "not_found")
}

func IsVersionConflict(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrVersionConflict) {
		return true
	}
	msg := strings.ToLower(err.Error())
	for _, word := range []string{"conflict", "version", "stale", "mismatch", "precondition"} {
		if strings.Contains(msg, word) {
			return true
		}
	}
	return false
}

// DocSaveRetries bounds how many version conflicts a save merges and
// retries before it gives up and leaves the local list unsaved.
const DocSaveRetries = 3

// SaveResult is what a document save wrote. Items is the list that
// reached the document (the merged list when a conflict happened).
// Conflicts counts ids both sides changed, where the remote copy won.
type SaveResult[T any] struct {
	Version   uint64
	Items     []T
	Conflicts int
}

// mergeEntryFields merges one entry field by field against base:
// a field only one side changed takes that side's value, a field
// both sides changed to different values keeps remote and reports a
// conflict. Whole-entry remote-wins (MergeDocList's both-changed
// case) loses disjoint edits — a local unarchive racing a remote
// display-field fill — so list merges pre-combine through here and
// only fall back to whole-entry handling on a true field conflict.
// ID and Updated are never merged here: identity is the join key and
// activity timestamps are resolved by the caller's own rule.
func mergeEntryFields[T any](base, local, remote T) (T, bool) {
	var out T
	lv := reflect.ValueOf(local)
	rv := reflect.ValueOf(remote)
	bv := reflect.ValueOf(base)
	ov := reflect.ValueOf(&out).Elem()
	t := lv.Type()
	conflict := false
	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if field.PkgPath != "" { // unexported
			continue
		}
		l := lv.Field(i).Interface()
		r := rv.Field(i).Interface()
		b := bv.Field(i).Interface()
		pick := r
		switch {
		case field.Name == "ID" || field.Name == "Updated":
			pick = l
		case l == b:
			pick = r
		case r == b:
			pick = l
		case l == r:
			pick = l
		default:
			conflict = true
			pick = r
		}
		ov.Field(i).Set(reflect.ValueOf(pick))
	}
	return out, conflict
}

// MergeDocList merges local onto remote using base (the last list read
// from or written to the document) as the common ancestor. Entries added
// on either side survive. A same-id change on both sides resolves to the
// remote copy and counts as a conflict. Deletions apply only to entries
// the other side did not change, so a deletion never resurrects an entry
// the other instance removed.
//
// same decides whether two entries with the same id carry the same data. It is
// a parameter because a Project holds a bot list and is no longer comparable;
// a Chat passes a plain struct comparison.
func MergeDocList[T any, ID comparable](base, local, remote []T, idOf func(T) ID, same func(T, T) bool) ([]T, int) {
	baseByID := make(map[ID]T, len(base))
	for _, v := range base {
		baseByID[idOf(v)] = v
	}
	remoteByID := make(map[ID]T, len(remote))
	remoteOrder := make([]ID, 0, len(remote))
	for _, v := range remote {
		id := idOf(v)
		if _, ok := remoteByID[id]; !ok {
			remoteOrder = append(remoteOrder, id)
		}
		remoteByID[id] = v
	}

	out := make([]T, 0, len(local)+len(remote))
	seen := make(map[ID]bool, len(local)+len(remote))
	conflicts := 0

	for _, l := range local {
		id := idOf(l)
		if seen[id] {
			continue
		}
		seen[id] = true
		b, inBase := baseByID[id]
		r, inRemote := remoteByID[id]
		switch {
		case inRemote && same(l, r):
			out = append(out, l)
		case !inBase && !inRemote:
			out = append(out, l)
		case !inBase && inRemote:
			// Both instances created a different entry with this id.
			out = append(out, r)
			conflicts++
		case inBase && !inRemote:
			// The remote instance deleted it. A local edit cannot revive
			// the entry.
			if !same(l, b) {
				conflicts++
			}
		case inBase && inRemote:
			switch {
			case same(r, b):
				out = append(out, l)
			case same(l, b):
				out = append(out, r)
			default:
				// Both changed it: the remote copy wins.
				out = append(out, r)
				conflicts++
			}
		}
	}

	for _, id := range remoteOrder {
		if seen[id] {
			continue
		}
		seen[id] = true
		b, inBase := baseByID[id]
		if inBase && same(remoteByID[id], b) {
			// Local deleted an entry the remote did not change.
			continue
		}
		if inBase {
			// Local deleted it but the remote changed it: remote wins.
			conflicts++
		}
		out = append(out, remoteByID[id])
	}
	return out, conflicts
}

// SameDocList reports whether two lists hold the same entries, ignoring
// order. same is the per-entry equality, for the same reason MergeDocList
// takes one.
func SameDocList[T any, ID comparable](a, b []T, idOf func(T) ID, same func(T, T) bool) bool {
	if len(a) != len(b) {
		return false
	}
	byID := make(map[ID]T, len(a))
	for _, v := range a {
		byID[idOf(v)] = v
	}
	for _, v := range b {
		got, ok := byID[idOf(v)]
		if !ok || !same(got, v) {
			return false
		}
	}
	return true
}
