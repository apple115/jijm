package core

import "strings"

func NormalizePermissionMode(mode string) string {
	if strings.TrimSpace(mode) == "bypassPermissions" {
		return "bypassPermissions"
	}
	return "auto"
}
