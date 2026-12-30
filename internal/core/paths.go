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

func LocalSocketPath() string {
	if path := strings.TrimSpace(os.Getenv("JIJM_LOCAL_SOCKET")); path != "" {
		return path
	}
	if path := SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "host.sock")
	}
	return ""
}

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
	return HostKindForOS(runtime.GOOS)
}

func HostKindForOS(goos string) string {
	switch goos {
	case "darwin":
		return "macos"
	case "ios":
		return "ios"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

func HostLogDir() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_LOG_DIR")); p != "" {
		return p
	}
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "jijm", "logs")
		}
		if settings := SettingsPath(); settings != "" {
			return filepath.Join(filepath.Dir(settings), "logs")
		}
		return ""
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if runtime.GOOS == "darwin" {
			return filepath.Join(home, "Library", "Logs", "jijm")
		}
		if state := strings.TrimSpace(os.Getenv("XDG_STATE_HOME")); state != "" {
			return filepath.Join(state, "jijm", "logs")
		}
		return filepath.Join(home, ".local", "state", "jijm", "logs")
	}
	return ""
}

func HostInstallDir() string {
	if runtime.GOOS == "windows" {
		if local := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); local != "" {
			return filepath.Join(local, "jijm", "bin")
		}
	}
	return "/usr/local/bin"
}

func LocalHostname() string {
	name, err := os.Hostname()
	if err != nil || strings.TrimSpace(name) == "" {
		return "local"
	}
	return name
}
