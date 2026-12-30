package model

import (
	"path"
	"path/filepath"
	"strings"
)

// HostEnvironment describes one execution environment available on a host
// (for example, "wsl:Ubuntu" or "windows" on a Windows host).
type HostEnvironment struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Kind    string `json:"kind"` // "wsl", "windows", "macos", "linux"
	Default bool   `json:"default,omitempty"`
	Home    string `json:"home,omitempty"`
	HCReady bool   `json:"hc_ready,omitempty"`
}

// ParseEnvID splits a Project.Env identifier such as "wsl:Ubuntu" or "windows".
func ParseEnvID(env string) (kind, distro string) {
	env = strings.TrimSpace(env)
	if env == "" {
		return "", ""
	}
	if strings.HasPrefix(strings.ToLower(env), "wsl:") {
		return "wsl", strings.TrimSpace(env[4:])
	}
	return strings.ToLower(env), ""
}

// IsWSLEnv reports whether env targets a WSL distribution.
func IsWSLEnv(env string) bool {
	kind, distro := ParseEnvID(env)
	return kind == "wsl" && distro != ""
}

// IsWindowsEnv reports whether env explicitly targets native Windows.
func IsWindowsEnv(env string) bool {
	kind, _ := ParseEnvID(env)
	return kind == "windows"
}

// IsPOSIXAbs reports whether raw is a POSIX absolute path (starts with "/").
func IsPOSIXAbs(raw string) bool {
	return strings.HasPrefix(raw, "/")
}

// IsWindowsAbs reports whether raw is a Windows drive or UNC absolute path.
func IsWindowsAbs(raw string) bool {
	if len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/') {
		return true
	}
	if strings.HasPrefix(raw, `\\`) && len(raw) > 2 {
		return true
	}
	return false
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

// IsEnvAbs reports whether raw is absolute in the given environment (or either
// POSIX/Windows absolute when env is empty).
func IsEnvAbs(env, raw string) bool {
	if raw == "" || strings.IndexByte(raw, 0) >= 0 {
		return false
	}
	switch kind, _ := ParseEnvID(env); kind {
	case "wsl", "linux", "macos":
		return IsPOSIXAbs(raw)
	case "windows":
		return IsWindowsAbs(raw)
	default:
		return IsPOSIXAbs(raw) || IsWindowsAbs(raw) || filepath.IsAbs(raw)
	}
}

// CleanEnvPath normalizes p according to the target environment's path rules.
func CleanEnvPath(env, p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if isWindowsStyle(env, p) {
		return cleanWindowsPath(p)
	}
	return path.Clean(p)
}

// BaseEnvPath returns the trailing directory/file name of p for the given env.
func BaseEnvPath(env, p string) string {
	clean := CleanEnvPath(env, p)
	if clean == "" {
		return ""
	}
	if isWindowsStyle(env, clean) {
		trimmed := strings.TrimRight(clean, `\`)
		if len(trimmed) == 2 && trimmed[1] == ':' {
			return trimmed
		}
		if idx := strings.LastIndexByte(trimmed, '\\'); idx >= 0 {
			return trimmed[idx+1:]
		}
		return trimmed
	}
	return path.Base(clean)
}

// EnvPathWithin reports whether child is equal to or nested under base using
// environment-appropriate separator and case rules.
func EnvPathWithin(env, base, child string) bool {
	b := CleanEnvPath(env, base)
	c := CleanEnvPath(env, child)
	if b == "" || c == "" {
		return false
	}
	if isWindowsStyle(env, b) || isWindowsStyle(env, c) {
		bLow := strings.ToLower(strings.TrimRight(b, `\`))
		cLow := strings.ToLower(strings.TrimRight(c, `\`))
		if bLow == cLow {
			return true
		}
		return strings.HasPrefix(cLow, bLow+`\`)
	}
	if b == c {
		return true
	}
	if b == "/" {
		return strings.HasPrefix(c, "/")
	}
	return strings.HasPrefix(c, b+"/")
}

func isWindowsStyle(env, p string) bool {
	if IsWindowsEnv(env) {
		return true
	}
	if IsWSLEnv(env) {
		return false
	}
	return IsWindowsAbs(p)
}

func cleanWindowsPath(p string) string {
	unc := strings.HasPrefix(p, `\\`)
	slash := strings.ReplaceAll(p, `\`, `/`)
	if unc {
		rest := strings.TrimLeft(slash, `/`)
		cleaned := path.Clean("/" + rest)
		return `\\` + strings.ReplaceAll(strings.TrimPrefix(cleaned, "/"), `/`, `\`)
	}
	if len(slash) >= 2 && isASCIIAlpha(slash[0]) && slash[1] == ':' {
		drive := strings.ToUpper(slash[:2])
		rest := slash[2:]
		if rest == "" {
			return drive + `\`
		}
		cleaned := path.Clean("/" + strings.TrimLeft(rest, "/"))
		if cleaned == "/" {
			return drive + `\`
		}
		return drive + strings.ReplaceAll(cleaned, `/`, `\`)
	}
	return strings.ReplaceAll(path.Clean(slash), `/`, `\`)
}
