// Package rules defines the Clean Architecture layer boundaries, forbidden
// imports, architectural axioms, and ratchet allowlists for jijm.
package rules

import (
	"go/ast"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const ModulePath = "jijm"

// Layer identifies a Clean Architecture ring.
type Layer string

const (
	LayerUnknown  Layer = "unknown"
	LayerDomain   Layer = "L0:domain"
	LayerUseCase  Layer = "L1:usecase"
	LayerInfra    Layer = "L2:infra"
	LayerDelivery Layer = "L3:delivery"
)

// PackageLayers maps every non-spike package in the jijm module to its
// Clean Architecture layer. Any new package under jijm/internal/... or
// jijm/cmd/... must be registered here so architecture boundaries cannot be
// bypassed silently.
var PackageLayers = map[string]Layer{
	// L0: Domain / Core (pure models, rules, document schemas, storage formats)
	"jijm/internal/review":     LayerDomain,
	"jijm/internal/doc":        LayerDomain,
	"jijm/internal/transcript": LayerDomain,
	"jijm/internal/localsync":  LayerDomain,
	"jijm/internal/migrate":    LayerDomain,
	"jijm/internal/blobstore":  LayerDomain,
	"jijm/internal/bot":        LayerDomain,
	"jijm/internal/cron":       LayerDomain,
	"jijm/internal/memory":     LayerDomain,
	"jijm/internal/model":      LayerDomain,

	// L1: UseCase / business core (mygo-free; UI shell asks it for data)
	"jijm/internal/core":          LayerUseCase,
	"jijm/internal/core/bottools": LayerUseCase,

	// L2: Infrastructure / Adapters (OS, subprocesses, transports, external CLIs)
	"jijm/internal/fsutil":     LayerInfra,
	"jijm/internal/diag":       LayerInfra,
	"jijm/internal/hc":         LayerInfra,
	"jijm/internal/chatengine": LayerInfra,
	"jijm/internal/claude":     LayerInfra,
	"jijm/internal/git":        LayerInfra,
	"jijm/internal/github":     LayerInfra,
	"jijm/internal/host":       LayerInfra,
	"jijm/internal/remote":     LayerInfra,
	"jijm/internal/sshlogs":    LayerInfra,
	"jijm/internal/workflow":   LayerInfra,
	"jijm/internal/platform":   LayerInfra,
	"jijm/internal/localstore": LayerInfra,
	"jijm/internal/hostcore":   LayerInfra,
	"jijm/internal/screencast": LayerInfra,
	"jijm/internal/schedule":   LayerInfra,
	"jijm/internal/layerfs":    LayerInfra,
	"jijm/internal/bark":       LayerInfra,
	"jijm/internal/engine":     LayerInfra,

	// L3: Delivery / Wiring (entrypoints and GUI shell)
	"jijm":                            LayerDelivery,
	"jijm/internal/app":               LayerDelivery,
	"jijm/internal/i18n":              LayerDelivery,
	"jijm/internal/ui":                LayerDelivery,
	"jijm/internal/ui/pages/settings": LayerDelivery,
	"jijm/cmd/jijm-host":              LayerDelivery,
	"jijm/cmd/jijm-remote-fixture":    LayerDelivery,
}

// DomainAllowedInfra lists the narrow set of shared utility packages that L0
// domain packages may still import until atomic-file helpers are split from
// exec.LookPath.
var DomainAllowedInfra = map[string]bool{
	"jijm/internal/fsutil": true,
}

// ListenAllowedPackages lists the ONLY packages permitted to open network
// listeners (docs/architecture.md §0: "无新网络入口").
var ListenAllowedPackages = map[string]bool{
	"jijm/internal/remote":         true,
	"jijm/internal/sshlogs":        true,
	"jijm/cmd/jijm-remote-fixture": true,
}

// LegacyAllowlist tracks known temporary violations that are scheduled for
// Phase 2 removal. Key format: "<rule>|<pkgPath>|<baseFile>|<targetImport>".
// When a registered violation is removed from code, the corresponding analyzer
// reports a stale-entry diagnostic so the ratchet only tightens.
var LegacyAllowlist = map[string]string{
	"forbidimp|jijm/internal/app|app.go|os":                                              "app shell still reads its process paths",
	"forbidimp|jijm/internal/app|app.go|jijm/internal/chatengine":                        "migration debt: move engine calls behind a non-UI file",
	"forbidimp|jijm/internal/app|app.go|jijm/internal/hc":                                "migration debt: move hc calls behind a non-UI file",
	"forbidimp|jijm/internal/app|app.go|jijm/internal/remote":                            "migration debt: move remote calls behind a non-UI file",
	"forbidimp|jijm/internal/app|app.go|jijm/internal/workflow":                          "migration debt: move workflow calls behind a non-UI file",
	"forbidimp|jijm/internal/app|chat_agent_status_view.go|jijm/internal/remote":         "migration debt: the activity chip draws remote.ChatActivity; move the status words behind a non-UI file",
	"forbidimp|jijm/internal/app|composer_capabilities_view.go|jijm/internal/chatengine": "migration debt: move engine calls behind a non-UI file",
	"forbidimp|jijm/internal/app|composer_capabilities_view.go|jijm/internal/claude":     "migration debt: move sidecar calls behind a non-UI file",
	"forbidimp|jijm/internal/app|path_picker.go|os":                                      "migration debt: move path I/O behind an L2 worker",
	"forbidimp|jijm/internal/app|path_picker.go|jijm/internal/host":                      "migration debt: move host RPC behind an L2 worker",
	"forbidimp|jijm/internal/app|path_picker.go|jijm/internal/remote":                    "migration debt: move remote calls behind an L2 worker",
	"forbidimp|jijm/internal/app|schedule_ui.go|os":                                      "migration debt: move host timezone reads behind an L2 worker",
	"forbidimp|jijm/internal/app|schedule_ui.go|jijm/internal/host":                      "migration debt: move host RPC behind an L2 worker",
	"forbidimp|jijm/internal/app|schedule_ui.go|jijm/internal/schedule":                  "migration debt: move schedule calls behind an L2 worker",
	"forbidimp|jijm/internal/app|workbench_view.go|jijm/internal/hostcore":               "migration debt: move mobile state behind a non-UI file",
}

// AllowKey builds the canonical key for LegacyAllowlist.
func AllowKey(rule, pkgPath, baseFile, target string) string {
	return rule + "|" + pkgPath + "|" + baseFile + "|" + target
}

// IsExcludedPackage reports whether a package should be skipped by archcheck
// (external packages, test variants, or experimental spike worktrees).
func IsExcludedPackage(pkgPath string) bool {
	if pkgPath != ModulePath && !strings.HasPrefix(pkgPath, ModulePath+"/") {
		return true
	}
	if strings.HasPrefix(pkgPath, ModulePath+"/wt/") ||
		strings.HasPrefix(pkgPath, ModulePath+"/tmp-diag/") {
		return true
	}
	if strings.HasPrefix(pkgPath, ModulePath+"/tools/") {
		return true
	}
	if strings.HasSuffix(pkgPath, "_test") || strings.HasSuffix(pkgPath, ".test") {
		return true
	}
	return false
}

// LayerOf returns the Clean Architecture layer of a jijm package.
func LayerOf(pkgPath string) Layer {
	if layer, ok := PackageLayers[pkgPath]; ok {
		return layer
	}
	// Support future L1 subpackages under internal/core or internal/usecase.
	if pkgPath == ModulePath+"/internal/core" ||
		strings.HasPrefix(pkgPath, ModulePath+"/internal/core/") ||
		pkgPath == ModulePath+"/internal/usecase" ||
		strings.HasPrefix(pkgPath, ModulePath+"/internal/usecase/") {
		return LayerUseCase
	}
	return LayerUnknown
}

// IsTestFile reports whether f is a Go test file.
func IsTestFile(pass *analysis.Pass, f *ast.File) bool {
	name := pass.Fset.File(f.Pos()).Name()
	return strings.HasSuffix(name, "_test.go")
}

// FileBase returns the base filename of f.
func FileBase(pass *analysis.Pass, f *ast.File) string {
	return filepath.Base(pass.Fset.File(f.Pos()).Name())
}

// ImportPath unquotes an *ast.ImportSpec path.
func ImportPath(spec *ast.ImportSpec) string {
	if spec == nil || spec.Path == nil {
		return ""
	}
	p, err := strconv.Unquote(spec.Path.Value)
	if err != nil {
		return strings.Trim(spec.Path.Value, `"`)
	}
	return p
}

// IsMyGoImport reports whether imp is github.com/egoist/mygo or a subpackage.
func IsMyGoImport(imp string) bool {
	return imp == "github.com/egoist/mygo" || strings.HasPrefix(imp, "github.com/egoist/mygo/")
}

// IsMyGoUIImport reports whether imp is a mygo UI/rendering subpackage.
func IsMyGoUIImport(imp string) bool {
	return imp == "github.com/egoist/mygo/ui" ||
		strings.HasPrefix(imp, "github.com/egoist/mygo/ui/") ||
		strings.HasPrefix(imp, "github.com/egoist/mygo/plugins/terminal")
}
