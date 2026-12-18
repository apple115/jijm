//go:build e2e

package chate2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
)

var (
	buildOnce sync.Once
	builtHost string
	buildRoot string
	buildErr  error
)

// TestMain doubles as the fake Claude CLI process. The host starts its
// configured claude binary as a child; the test binary re-enters here before
// the testing flag parser runs and speaks the stream-json protocol instead.
func TestMain(m *testing.M) {
	if os.Getenv("JIJM_E2E_FAKE_CLAUDE") == "1" {
		os.Exit(runFakeClaude(os.Args[1:], os.Stdin, os.Stdout))
	}
	code := m.Run()
	if buildRoot != "" {
		_ = os.RemoveAll(buildRoot)
	}
	os.Exit(code)
}

// hostBinary compiles the real jijm-host binary once per test run, exactly as
// a user would run it. The E2E test never calls host functions in-process.
func hostBinary(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		root, err := repositoryRoot()
		if err != nil {
			buildErr = err
			return
		}
		buildRoot, err = os.MkdirTemp("", "jijm-e2e-host-")
		if err != nil {
			buildErr = err
			return
		}
		bin := filepath.Join(buildRoot, "jijm-host")
		cmd := exec.Command("go", "build", "-o", bin, "./cmd/jijm-host")
		cmd.Dir = root
		out, err := cmd.CombinedOutput()
		if err != nil {
			buildErr = fmt.Errorf("go build ./cmd/jijm-host: %w\n%s", err, out)
			return
		}
		builtHost = bin
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	return builtHost
}

func repositoryRoot() (string, error) {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		return "", fmt.Errorf("cannot locate repository root")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..")), nil
}
