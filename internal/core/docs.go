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

const DocSaveRetries = 3

type SaveResult[T any] struct {
	Version   uint64
	Items     []T
	Conflicts int
}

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
		if field.PkgPath != "" {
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

			out = append(out, r)
			conflicts++
		case inBase && !inRemote:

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

			continue
		}
		if inBase {

			conflicts++
		}
		out = append(out, remoteByID[id])
	}
	return out, conflicts
}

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
