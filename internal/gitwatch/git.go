package gitwatch

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// ReadGit runs a local read without letting status write the watched index.
// It lives here rather than in internal/platform: resolving and watching Git
// directories is gitwatch's whole job, and the watcher implementation
// (WatchPaths, per-OS files alongside) belongs with its only consumer chain.
func ReadGit(ctx context.Context, cwd string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-optional-locks"}, args...)...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, err := cmd.Output()
	if exit, ok := err.(*exec.ExitError); ok && len(exit.Stderr) > 0 {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(exit.Stderr)))
	}
	return string(out), err
}
