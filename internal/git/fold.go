package git

import (
	"context"
	"strings"
)

// The fold marks a status row can carry. They mirror the .gitattributes
// families a diff panel treats as not worth reading by default: vendored and
// generated code, and files git itself refuses to text-diff.
const (
	FoldVendored  = "vendored"
	FoldGenerated = "generated"
	FoldBinary    = "binary"
)

// foldPathChunk bounds one check-attr argv. Status pages are far smaller, but
// a project-wide read must stay under the platform's argument limit.
const foldPathChunk = 200

// FoldMarks reads the attributes that keep a changed path's patch folded.
// The values are the Fold constants; a path with no mark is absent. It is
// best effort: on a failed command the marks read so far are returned with
// the error. Paths are repo-relative, as git status prints them.
func (r *Repo) FoldMarks(ctx context.Context, paths []string) (map[string]string, error) {
	if r == nil || r.Runner == nil {
		return nil, ErrNoRunner
	}
	seen := make(map[string]bool, len(paths))
	unique := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		unique = append(unique, path)
	}
	var marks map[string]string
	for start := 0; start < len(unique); start += foldPathChunk {
		end := start + foldPathChunk
		if end > len(unique) {
			end = len(unique)
		}
		res, err := r.run(ctx, argv(append([]string{
			"check-attr", "-z",
			"diff", "binary", "linguist-generated", "linguist-vendored",
			"--",
		}, unique[start:end]...)...)...)
		if err != nil {
			return marks, err
		}
		marks = applyFoldAttrs(marks, res.Stdout)
	}
	return marks, nil
}

// foldAttrs is the four attributes one path names, before precedence picks
// the one mark the row carries.
type foldAttrs struct {
	noDiff    bool
	binary    bool
	generated bool
	vendored  bool
}

// applyFoldAttrs folds one check-attr -z reply into marks. The reply is a
// path, attribute, value triple per attribute per path; check-attr accepts
// the path whether or not it still exists in the worktree.
func applyFoldAttrs(marks map[string]string, stdout string) map[string]string {
	fields := strings.Split(stdout, "\x00")
	attrs := make(map[string]*foldAttrs, len(fields)/12)
	for i := 0; i+2 < len(fields); i += 3 {
		path, attr, value := fields[i], fields[i+1], fields[i+2]
		if path == "" {
			continue
		}
		a := attrs[path]
		if a == nil {
			a = &foldAttrs{}
			attrs[path] = a
		}
		on := value == "set" || value == "true"
		switch attr {
		case "diff":
			a.noDiff = value == "unset"
		case "binary":
			a.binary = on
		case "linguist-generated":
			a.generated = on
		case "linguist-vendored":
			a.vendored = on
		}
	}
	for path, a := range attrs {
		switch {
		case a.noDiff || a.binary:
			marks = setFold(marks, path, FoldBinary)
		case a.generated:
			marks = setFold(marks, path, FoldGenerated)
		case a.vendored:
			marks = setFold(marks, path, FoldVendored)
		}
	}
	return marks
}

func setFold(marks map[string]string, path, mark string) map[string]string {
	if marks == nil {
		marks = make(map[string]string)
	}
	marks[path] = mark
	return marks
}
