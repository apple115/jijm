package transcript

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"
)

func ClaudeConfigDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR")); dir != "" {
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func EncodeProjectDir(path string) string {
	path = filepath.Clean(path)
	if path == "." {
		return ""
	}
	units := utf16.Encode([]rune(path))
	name := make([]byte, len(units))
	var hash int32
	for i, unit := range units {
		hash = 31*hash + int32(unit)
		switch {
		case unit >= 'a' && unit <= 'z', unit >= 'A' && unit <= 'Z', unit >= '0' && unit <= '9':
			name[i] = byte(unit)
		default:
			name[i] = '-'
		}
	}
	const maxName = 200
	if len(name) <= maxName {
		return string(name)
	}
	value := int64(hash)
	if value < 0 {
		value = -value
	}
	return string(name[:maxName]) + "-" + strconv.FormatInt(value, 36)
}

func ClaudeProjectDir(config, cwd string) string {
	if resolved, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = resolved
	}
	return filepath.Join(config, "projects", EncodeProjectDir(cwd))
}
