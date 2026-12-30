package wslbridge

import (
	"bytes"
	"strings"
	"unicode/utf16"
)

// DistroInfo describes one installed WSL distribution on a Windows machine.
type DistroInfo struct {
	Name    string
	Default bool
}

// ResolveDefaultEnv picks the host's default execution environment:
// explicit settings override > default WSL distro > first WSL distro > "windows".
func ResolveDefaultEnv(configured string, distros []DistroInfo) string {
	if configured = strings.TrimSpace(configured); configured != "" {
		return configured
	}
	for _, d := range distros {
		if d.Default && strings.TrimSpace(d.Name) != "" {
			return "wsl:" + strings.TrimSpace(d.Name)
		}
	}
	for _, d := range distros {
		if strings.TrimSpace(d.Name) != "" {
			return "wsl:" + strings.TrimSpace(d.Name)
		}
	}
	return "windows"
}

// ParseWSLListOutput parses stdout of `wsl.exe --list --quiet` (UTF-16LE or UTF-8).
func ParseWSLListOutput(raw []byte) []DistroInfo {
	text := decodeWSLText(raw)
	lines := strings.Split(text, "\n")
	var out []DistroInfo
	for _, line := range lines {
		name := strings.TrimSpace(strings.TrimPrefix(line, "\ufeff"))
		name = strings.TrimRight(name, "\r")
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		out = append(out, DistroInfo{Name: name, Default: len(out) == 0})
	}
	return out
}

func decodeWSLText(raw []byte) string {
	if len(raw) >= 2 && (bytes.IndexByte(raw, 0) >= 0 || (raw[0] == 0xff && raw[1] == 0xfe)) {
		b := raw
		if len(b) >= 2 && b[0] == 0xff && b[1] == 0xfe {
			b = b[2:]
		}
		u16 := make([]uint16, 0, len(b)/2)
		for i := 0; i+1 < len(b); i += 2 {
			u16 = append(u16, uint16(b[i])|uint16(b[i+1])<<8)
		}
		return string(utf16.Decode(u16))
	}
	return string(raw)
}
