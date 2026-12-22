// Package forbidimp enforces layer- and role-specific forbidden imports
// (for example, keeping os/exec, net/http, unsafe, and purego/objc out of
// domain packages and UI-coupled files).
package forbidimp

import (
	"strings"

	"golang.org/x/tools/go/analysis"

	"jijm/tools/archcheck/rules"
)

var Analyzer = &analysis.Analyzer{
	Name: "forbidimp",
	Doc:  "forbids OS/network/FFI/GUI imports in layers and files where they violate Clean Architecture",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	pkgPath := pass.Pkg.Path()
	if rules.IsExcludedPackage(pkgPath) {
		return nil, nil
	}

	layer := rules.LayerOf(pkgPath)
	for _, f := range pass.Files {
		if rules.IsTestFile(pass, f) {
			continue
		}
		base := rules.FileBase(pass, f)
		seen := make(map[string]bool, len(f.Imports))
		hasMyGoUI := false
		for _, spec := range f.Imports {
			imp := rules.ImportPath(spec)
			seen[imp] = true
			if rules.IsMyGoUIImport(imp) {
				hasMyGoUI = true
			}
		}

		for _, spec := range f.Imports {
			imp := rules.ImportPath(spec)
			reason := forbiddenReason(pkgPath, layer, base, hasMyGoUI, imp)
			if reason == "" {
				continue
			}
			key := rules.AllowKey("forbidimp", pkgPath, base, imp)
			if _, ok := rules.LegacyAllowlist[key]; ok {
				continue
			}
			pass.Reportf(spec.Path.Pos(), "forbidimp: %s (import %q in %s)", reason, imp, pkgPath)
		}

		// Ratchet check: flag stale allowlist entries for this file.
		prefix := "forbidimp|" + pkgPath + "|" + base + "|"
		for key := range rules.LegacyAllowlist {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			target := strings.TrimPrefix(key, prefix)
			if !seen[target] {
				pass.Reportf(f.Package, "forbidimp: stale LegacyAllowlist entry %q (import %q is no longer present; remove it from tools/archcheck/rules/rules.go)", key, target)
			}
		}
	}

	return nil, nil
}

// uiStorageForbidden is the Stage 1 split gate: a file that draws with mygo/ui
// may not reach storage, sync, transport, sidecar, or OS I/O directly. Those
// reads move behind an L2 worker so the first frame never waits on disk.
var uiStorageForbidden = map[string]string{
	"jijm/internal/localstore": "UI file importing mygo/ui must not reach the local store; ask Core for data",
	"jijm/internal/doc":        "UI file importing mygo/ui must not use the document layer; ask Core for data",
	"jijm/internal/fsutil":     "UI file importing mygo/ui must not write files; move I/O to an L2 worker",
	"jijm/internal/blobstore":  "UI file importing mygo/ui must not read blobs directly; move I/O to an L2 worker",
	"jijm/internal/localsync":  "UI file importing mygo/ui must not speak the sync wire; route through Core",
	"jijm/internal/hc":         "UI file importing mygo/ui must not call hc directly; route through an L2 adapter",
	"jijm/internal/claude":     "UI file importing mygo/ui must not call the sidecar directly; route through an L2 adapter",
	"jijm/internal/remote":     "UI file importing mygo/ui must not use remote transports directly; route through an L2 adapter",
	"jijm/internal/host":       "UI file importing mygo/ui must not call host RPC/domains directly; route through an L2 controller",
	"jijm/internal/sshlogs":    "UI file importing mygo/ui must not touch sshlogs directly; route through an L2 worker",
	"os":                       "UI file importing mygo/ui must not perform OS I/O; read it in the background and cache it",
	"io/fs":                    "UI file importing mygo/ui must not walk the filesystem; read it in the background and cache it",
}

// The permission guide panel deliberately ships inside the same jijm-host
// executable so macOS TCC keeps the grant on the existing signed app
// identity (the host bundle is nested in jijm.app). Only those guide helper
// files may import mygo/permissionflow; the rest of the headless entrypoint
// stays free of the GUI framework.
var headlessMyGoAllowedFiles = map[string]bool{
	"permissions_guide_darwin.go": true,
	"permissions_guide_other.go":  true,
}

func forbiddenReason(pkgPath string, layer rules.Layer, base string, hasMyGoUI bool, imp string) string {
	// L0 Domain & L1 UseCase: zero subprocess, network, FFI, or unsafe imports.
	if layer == rules.LayerDomain || layer == rules.LayerUseCase {
		switch {
		case imp == "os/exec":
			return string(layer) + " must not execute subprocesses directly; inject an adapter port"
		case imp == "net" || imp == "net/http" || strings.HasPrefix(imp, "net/http/"):
			return string(layer) + " must not perform network I/O directly; inject an adapter port"
		case imp == "unsafe" || strings.HasPrefix(imp, "github.com/ebitengine/purego"):
			return string(layer) + " must not use unsafe or native FFI"
		}
	}

	// Delivery GUI shell (internal/app): delegate OS exec, HTTP, and native FFI to L2 adapters.
	if pkgPath == "jijm/internal/app" {
		switch {
		case imp == "os/exec":
			return "internal/app must not import os/exec directly; route subprocesses through an L2 adapter (e.g. internal/platform)"
		case imp == "net/http" || strings.HasPrefix(imp, "net/http/"):
			return "internal/app must not import net/http directly; route HTTP/network through an L2 adapter"
		case imp == "unsafe" || strings.HasPrefix(imp, "github.com/ebitengine/purego"):
			return "internal/app must not use unsafe or purego FFI directly; route through internal/platform"
		}
	}

	// File-level guard for any UI file importing mygo/ui*.
	if hasMyGoUI {
		switch {
		case imp == "os/exec":
			return "UI file importing mygo/ui must not also import os/exec"
		case imp == "net/http" || strings.HasPrefix(imp, "net/http/"):
			return "UI file importing mygo/ui must not also import net/http"
		case imp == "unsafe" || strings.HasPrefix(imp, "github.com/ebitengine/purego"):
			return "UI file importing mygo/ui must not also use unsafe or purego FFI"
		case uiStorageForbidden[imp] != "":
			return uiStorageForbidden[imp]
		case rules.LayerOf(imp) == rules.LayerInfra:
			return "UI file importing mygo/ui must not import L2 infrastructure (" + imp + "); route I/O through a non-UI file"
		}
	}

	// Headless host entrypoint must not depend on mygo, except the permission
	// guide subcommand that must keep the same TCC identity as the host.
	if pkgPath == "jijm/cmd/jijm-host" && rules.IsMyGoImport(imp) && !headlessMyGoAllowedFiles[base] {
		return "headless entrypoint cmd/jijm-host must not import mygo"
	}

	return ""
}
