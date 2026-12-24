package fileutil

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ExecutableSpec describes how FindExecutable locates a binary across
// environment variables, user settings, PATH, and standard macOS/Unix install
// directories.
type ExecutableSpec struct {
	Name       string
	EnvVar     string
	Configured string

	// ExtraCandidates returns additional candidate paths (e.g. nvm/fnm for node)
	// given the user's home directory.
	ExtraCandidates func(home string) []string

	// Optional error customizers; if nil, sensible defaults are used.
	MissingEnvError        func(envVal, searched string) error
	MissingConfiguredError func(configured, searched string) error
	NotFoundError          func(searched string) error

	// Seams; FileExists and UserHomeDir default to os.Stat/os.UserHomeDir.
	// LookPath has no default: L0 must not execute, so callers inject
	// exec.LookPath.
	FileExists  func(string) bool
	LookPath    func(string) (string, error)
	UserHomeDir func() (string, error)
}

// StandardExecutableCandidates returns the standard fallback paths for a
// graphical launch (/opt/homebrew/bin, /usr/local/bin, ~/.local/bin, ~/bin, /usr/bin)
// plus any ExtraCandidates.
func StandardExecutableCandidates(name string, homeDir func() (string, error), extra func(home string) []string) []string {
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	out := []string{
		filepath.Join("/opt/homebrew/bin", name),
		filepath.Join("/usr/local/bin", name),
	}
	home, err := homeDir()
	if err == nil && home != "" {
		out = append(out,
			filepath.Join(home, ".local", "bin", name),
			filepath.Join(home, "bin", name),
		)
	}
	out = append(out, filepath.Join("/usr/bin", name))
	if extra != nil && err == nil && home != "" {
		out = append(out, extra(home)...)
	}
	return out
}

// FindExecutable resolves a binary according to spec:
//  1. EnvVar (if set; missing file is an immediate error)
//  2. Configured path (if non-empty; missing file is an immediate error)
//  3. LookPath(Name)
//  4. StandardExecutableCandidates
func FindExecutable(spec ExecutableSpec) (string, error) {
	exists := spec.FileExists
	if exists == nil {
		exists = func(p string) bool {
			info, err := os.Stat(p)
			return err == nil && !info.IsDir()
		}
	}
	lookPath := spec.LookPath
	if lookPath == nil {
		return "", fmt.Errorf("fileutil: no LookPath configured for %q", spec.Name)
	}
	homeDir := spec.UserHomeDir
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}

	candidates := func() []string {
		return StandardExecutableCandidates(spec.Name, homeDir, spec.ExtraCandidates)
	}

	if spec.EnvVar != "" {
		if p := strings.TrimSpace(os.Getenv(spec.EnvVar)); p != "" {
			if exists(p) {
				return filepath.Clean(p), nil
			}
			cands := strings.Join(candidates(), "、")
			if spec.MissingEnvError != nil {
				return "", spec.MissingEnvError(p, cands)
			}
			return "", fmt.Errorf("%s=%s 不存在（已搜索：%s）", spec.EnvVar, p, cands)
		}
	}

	if p := strings.TrimSpace(spec.Configured); p != "" {
		if exists(p) {
			return filepath.Clean(p), nil
		}
		cands := strings.Join(candidates(), "、")
		if spec.MissingConfiguredError != nil {
			return "", spec.MissingConfiguredError(p, cands)
		}
		return "", fmt.Errorf("设置的 %s 路径 %s 不存在（已搜索：%s）", spec.Name, p, cands)
	}

	if p, err := lookPath(spec.Name); err == nil && p != "" {
		return p, nil
	}

	cands := candidates()
	for _, p := range cands {
		if exists(p) {
			return filepath.Clean(p), nil
		}
	}

	joined := strings.Join(cands, "、")
	if spec.NotFoundError != nil {
		return "", spec.NotFoundError(joined)
	}
	return "", fmt.Errorf("未找到 %s；已搜索：PATH、%s", spec.Name, joined)
}
