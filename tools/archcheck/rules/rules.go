package rules

import (
	"go/ast"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/tools/go/analysis"
)

const ModulePath = "jijm"

type Layer string

const (
	LayerUnknown  Layer = "unknown"
	LayerDomain   Layer = "L0:domain"
	LayerUseCase  Layer = "L1:usecase"
	LayerInfra    Layer = "L2:infra"
	LayerDelivery Layer = "L3:delivery"
)

var PackageLayers = map[string]Layer{

	"jijm/internal/review":     LayerDomain,
	"jijm/internal/doc":        LayerDomain,
	"jijm/internal/transcript": LayerDomain,
	"jijm/internal/localsync":  LayerDomain,
	"jijm/internal/blobstore":  LayerDomain,
	"jijm/internal/bot":        LayerDomain,
	"jijm/internal/cron":       LayerDomain,
	"jijm/internal/memory":     LayerDomain,
	"jijm/internal/model":      LayerDomain,
	"jijm/internal/iui":        LayerDomain,
	"jijm/internal/board":      LayerDomain,

	"jijm/internal/fileutil": LayerDomain,

	"jijm/internal/core":          LayerUseCase,
	"jijm/internal/core/bottools": LayerUseCase,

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
	"jijm/internal/gitwatch":   LayerInfra,
	"jijm/internal/localstore": LayerInfra,
	"jijm/internal/hostcore":   LayerInfra,
	"jijm/internal/screencast": LayerInfra,
	"jijm/internal/schedule":   LayerInfra,
	"jijm/internal/bark":       LayerInfra,
	"jijm/internal/engine":     LayerInfra,
	"jijm/internal/wslbridge":  LayerInfra,

	"jijm":                              LayerDelivery,
	"jijm/internal/app":                 LayerDelivery,
	"jijm/internal/remotedesktop":       LayerDelivery,
	"jijm/internal/remotedesktop/vnc":   LayerDelivery,
	"jijm/internal/hostwire":            LayerDelivery,
	"jijm/internal/i18n":                LayerDelivery,
	"jijm/internal/ui":                  LayerDelivery,
	"jijm/internal/ui/pages/settings":   LayerDelivery,
	"jijm/internal/iosnative/ioscast":   LayerDelivery,
	"jijm/internal/iosnative/iosterm":   LayerDelivery,
	"jijm/internal/iosnative/iosspeech": LayerDelivery,
	"jijm/internal/iosnative/iossketch": LayerDelivery,
	"jijm/cmd/jijm-host":                LayerDelivery,
	"jijm/cmd/jijm-wsl-exec":            LayerDelivery,
	"jijm/cmd/jijm-remote-fixture":      LayerDelivery,
	"jijm/scripts/sim-perf/pair":        LayerDelivery,
}

var ListenAllowedPackages = map[string]bool{
	"jijm/internal/remote":         true,
	"jijm/internal/sshlogs":        true,
	"jijm/cmd/jijm-wsl-exec":       true,
	"jijm/cmd/jijm-remote-fixture": true,
}

var LegacyAllowlist = map[string]string{}

func AllowKey(rule, pkgPath, baseFile, target string) string {
	return rule + "|" + pkgPath + "|" + baseFile + "|" + target
}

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

func LayerOf(pkgPath string) Layer {
	if layer, ok := PackageLayers[pkgPath]; ok {
		return layer
	}

	if pkgPath == ModulePath+"/internal/core" ||
		strings.HasPrefix(pkgPath, ModulePath+"/internal/core/") ||
		pkgPath == ModulePath+"/internal/usecase" ||
		strings.HasPrefix(pkgPath, ModulePath+"/internal/usecase/") {
		return LayerUseCase
	}
	return LayerUnknown
}

func IsTestFile(pass *analysis.Pass, f *ast.File) bool {
	name := pass.Fset.File(f.Pos()).Name()
	return strings.HasSuffix(name, "_test.go")
}

func FileBase(pass *analysis.Pass, f *ast.File) string {
	return filepath.Base(pass.Fset.File(f.Pos()).Name())
}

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

func IsMyGoImport(imp string) bool {
	return imp == "github.com/egoist/mygo" || strings.HasPrefix(imp, "github.com/egoist/mygo/")
}

func IsMyGoUIImport(imp string) bool {
	return imp == "github.com/egoist/mygo/ui" ||
		strings.HasPrefix(imp, "github.com/egoist/mygo/ui/") ||
		strings.HasPrefix(imp, "github.com/egoist/mygo/plugins/terminal")
}
