package core

import "strings"

// NormalizePermissionMode clamps stored or supplied chat permission modes to
// the two modes supported by ClaudeModel: "auto" (default) and "bypassPermissions".
func NormalizePermissionMode(mode string) string {
	if strings.TrimSpace(mode) == "bypassPermissions" {
		return "bypassPermissions"
	}
	return "auto"
}
