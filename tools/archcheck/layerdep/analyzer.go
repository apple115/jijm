// Package layerdep enforces Clean Architecture package dependency directions
// across the jijm module.
package layerdep

import (
	"strings"

	"golang.org/x/tools/go/analysis"

	"jijm/tools/archcheck/rules"
)

var Analyzer = &analysis.Analyzer{
	Name: "layerdep",
	Doc:  "enforces Clean Architecture layer dependency direction (L3 -> L2/L1 -> L0)",
	Run:  run,
}

func run(pass *analysis.Pass) (any, error) {
	pkgPath := pass.Pkg.Path()
	if rules.IsExcludedPackage(pkgPath) {
		return nil, nil
	}

	srcLayer := rules.LayerOf(pkgPath)
	if srcLayer == rules.LayerUnknown {
		for _, f := range pass.Files {
			if rules.IsTestFile(pass, f) {
				continue
			}
			pass.Reportf(f.Package, "layerdep: package %q is not registered in tools/archcheck/rules.PackageLayers; assign it a Clean Architecture layer", pkgPath)
			break
		}
		return nil, nil
	}

	for _, f := range pass.Files {
		if rules.IsTestFile(pass, f) {
			continue
		}
		base := rules.FileBase(pass, f)
		seen := make(map[string]bool, len(f.Imports))

		for _, spec := range f.Imports {
			imp := rules.ImportPath(spec)
			seen[imp] = true

			// Non-delivery layers must never depend on the mygo GUI framework.
			if srcLayer != rules.LayerDelivery && rules.IsMyGoImport(imp) {
				pass.Reportf(spec.Path.Pos(), "layerdep: %s package %q must not import GUI framework %q", srcLayer, pkgPath, imp)
				continue
			}

			// Only check internal jijm module imports for layer direction.
			if imp != rules.ModulePath && !strings.HasPrefix(imp, rules.ModulePath+"/") {
				continue
			}

			// Headless host must not depend on the desktop GUI shell internal/app.
			if pkgPath == "jijm/cmd/jijm-host" && imp == "jijm/internal/app" {
				key := rules.AllowKey("layerdep", pkgPath, base, imp)
				if _, ok := rules.LegacyAllowlist[key]; ok {
					continue
				}
				pass.Reportf(spec.Path.Pos(), "layerdep: headless entrypoint %q must not import GUI shell %q", pkgPath, imp)
				continue
			}

			dstLayer := rules.LayerOf(imp)
			if dstLayer == rules.LayerUnknown {
				pass.Reportf(spec.Path.Pos(), "layerdep: package %q imports unregistered internal package %q", pkgPath, imp)
				continue
			}

			if !allowedDependency(srcLayer, dstLayer, imp) {
				pass.Reportf(spec.Path.Pos(), "layerdep: %s package %q must not depend on %s package %q", srcLayer, pkgPath, dstLayer, imp)
			}
		}

		// Ratchet check: flag stale allowlist entries for this file.
		prefix := "layerdep|" + pkgPath + "|" + base + "|"
		for key := range rules.LegacyAllowlist {
			if !strings.HasPrefix(key, prefix) {
				continue
			}
			target := strings.TrimPrefix(key, prefix)
			if !seen[target] {
				pass.Reportf(f.Package, "layerdep: stale LegacyAllowlist entry %q (import %q is no longer present; remove it from tools/archcheck/rules/rules.go)", key, target)
			}
		}
	}

	return nil, nil
}

func allowedDependency(src, dst rules.Layer, dstPkg string) bool {
	switch src {
	case rules.LayerDomain:
		return dst == rules.LayerDomain
	case rules.LayerUseCase:
		return dst == rules.LayerDomain || dst == rules.LayerUseCase
	case rules.LayerInfra:
		// Infra packages reach each other only through L1 ports wired at a
		// composition root; same-layer edges are forbidden.
		return dst == rules.LayerDomain || dst == rules.LayerUseCase
	case rules.LayerDelivery:
		return true
	default:
		return false
	}
}
