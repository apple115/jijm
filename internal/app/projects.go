package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
)

// projectExecTimeout bounds the directory check.
const projectExecTimeout = 10 * time.Second

// ValidateProject checks that Path is an absolute directory on the
// project's machine. hc's machine.exec runs test -d there, so the answer
// comes from the machine that will run the workers, not from this one.
func ValidateProject(ctx context.Context, exec execCaller, p Project) error {
	path := strings.TrimSpace(p.Path)
	if path == "" {
		return fmt.Errorf("path is empty")
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("path %q is not absolute", path)
	}
	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:      p.Machine,
		Argv:    []string{"test", "-d", path},
		Timeout: projectExecTimeout,
	})
	if err != nil {
		return fmt.Errorf("check path: %w", err)
	}
	if result.TimedOut {
		return fmt.Errorf("check path: timed out")
	}
	if result.Code == nil {
		return fmt.Errorf("check path: ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return fmt.Errorf("path %q is not a directory: %s", path, msg)
		}
		return fmt.Errorf("path %q is not a directory", path)
	}
	return nil
}

// MatchRun reports whether a run belongs to a project. A matching
// jijm.project label is enough. Otherwise the run must be on the same
// machine and its cwd must be inside the project path; the path is
// compared on a separator boundary, so /a/b does not claim /a/bc.
func MatchRun(p Project, r Run) bool {
	if p.ID != "" && strings.TrimSpace(r.Project) == p.ID {
		return true
	}
	if r.Host != p.Machine {
		return false
	}
	return pathWithin(p.Path, r.Cwd)
}

// pathWithin reports whether child is root or below it. Both paths are
// absolute paths on the target machine.
func pathWithin(root, child string) bool {
	return host.PathWithin(root, child)
}
