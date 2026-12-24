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

const projectExecTimeout = 10 * time.Second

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

func MatchRun(p Project, r Run) bool {
	if p.ID != "" && strings.TrimSpace(r.Project) == p.ID {
		return true
	}
	if r.Host != p.Machine {
		return false
	}
	return pathWithin(p.Path, r.Cwd)
}

func pathWithin(root, child string) bool {
	return host.PathWithin(root, child)
}
