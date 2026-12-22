//go:build !darwin

package main

import (
	"fmt"
	"io"

	"github.com/egoist/mygo/plugins/permissionflow"
)

func runPermissionGuideCommand(p permissionflow.Permission, _ io.Writer, stderr io.Writer) int {
	fmt.Fprintf(stderr, "jijm-host: %s permissions are unsupported on this system\n", p.Title())
	return 1
}

func startPermissionGuide(permissionflow.Permission) error { return nil }

func runPermissionGuideForKind(kind screenPermission, stdout, stderr io.Writer) int {
	return runPermissionGuideCommand(permissionflow.Permission(kind), stdout, stderr)
}

func startPermissionGuideForKind(screenPermission) error { return nil }
