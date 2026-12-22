package core

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
)

var appDataDir atomic.Value

// SetAppDataDir overrides the default platform configuration root (used on
// mobile sandboxes where os.UserConfigDir does not point at the writable
// Application Support directory).
func SetAppDataDir(dir string) {
	appDataDir.Store(strings.TrimSpace(dir))
}

func SettingsPath() string {
	if p := os.Getenv("JIJM_SETTINGS"); p != "" {
		return p
	}
	if v, ok := appDataDir.Load().(string); ok && v != "" {
		return filepath.Join(v, "settings.json")
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, "jijm", "settings.json")
}

func MobilePath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_MOBILE")); p != "" {
		return p
	}
	settings := SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "mobile.json")
}

func LocalDocsDir() string {
	if dir := strings.TrimSpace(os.Getenv("JIJM_DOCS")); dir != "" {
		return dir
	}
	if path := SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "docs")
	}
	return ""
}

// LocalSocketPath is the same-user Unix socket a host serves its GUI on.
// JIJM_LOCAL_SOCKET overrides it for tests and side-by-side instances.
func LocalSocketPath() string {
	if path := strings.TrimSpace(os.Getenv("JIJM_LOCAL_SOCKET")); path != "" {
		return path
	}
	if path := SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "host.sock")
	}
	return ""
}

// LocalEndpointPath is the discovery file naming the local socket and the
// document identity its GUI must adopt. JIJM_LOCAL_ENDPOINT overrides it.
func LocalEndpointPath() string {
	if path := strings.TrimSpace(os.Getenv("JIJM_LOCAL_ENDPOINT")); path != "" {
		return path
	}
	if path := SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "host.local.json")
	}
	return ""
}

func WorkflowDir() (string, error) {
	return workflowDirForDocs(LocalDocsDir())
}

func WorkflowDirForDocs(dir string) (string, error) {
	return workflowDirForDocs(dir)
}

func workflowDirForDocs(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("local document directory unavailable")
	}
	return filepath.Abs(filepath.Join(dir, "workflows"))
}

func LocalDocsHostKind() string {
	switch runtime.GOOS {
	case "darwin":
		return "macos"
	case "ios":
		return "ios"
	default:
		return "linux"
	}
}

func LocalHostname() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "local"
	}
	return name
}
