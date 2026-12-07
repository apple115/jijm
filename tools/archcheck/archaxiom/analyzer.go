// Package archaxiom enforces the project-wide architectural axioms from
// docs/architecture.md §0 (no local embedded databases, no unauthorized
// network listeners).
package archaxiom

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"jijm/tools/archcheck/rules"
)

var Analyzer = &analysis.Analyzer{
	Name:     "archaxiom",
	Doc:      "enforces jijm architectural axioms: no local database drivers and no unauthorized network listeners",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

// localDBAllowedFiles are the local-first stores: the desktop keeps a bounded
// projection and the bot keeps its own local notebook; hc remains the shared
// source of truth for chats, terminals and sync.
var localDBAllowedFiles = map[string]bool{
	"jijm/internal/bot/sqlite.go":            true,
	"jijm/internal/localstore/chat_index.go": true,
	"jijm/internal/app/projection_store.go":  true,
}

var forbiddenDBPrefixes = []string{
	"database/sql",
	"modernc.org/sqlite",
	"github.com/mattn/go-sqlite3",
	"github.com/ncruces/go-sqlite3",
	"go.etcd.io/bbolt",
	"github.com/boltdb/bolt",
	"github.com/dgraph-io/badger",
	"github.com/cockroachdb/pebble",
}

func run(pass *analysis.Pass) (any, error) {
	pkgPath := pass.Pkg.Path()
	if rules.IsExcludedPackage(pkgPath) {
		return nil, nil
	}

	// 1. Axiom: no local database engines (docs/architecture.md §0).
	for _, f := range pass.Files {
		if rules.IsTestFile(pass, f) {
			continue
		}
		allowedDB := localDBAllowedFiles[pkgPath+"/"+rules.FileBase(pass, f)]
		for _, spec := range f.Imports {
			imp := rules.ImportPath(spec)
			if allowedDB {
				continue
			}
			for _, prefix := range forbiddenDBPrefixes {
				if imp == prefix || strings.HasPrefix(imp, prefix+"/") {
					pass.Reportf(spec.Path.Pos(), "archaxiom: local database import %q violates docs/architecture.md §0 (hc is the source of truth; no local DB)", imp)
				}
			}
		}
	}

	// 2. Axiom: no unauthorized network listeners outside explicit transport packages.
	if rules.ListenAllowedPackages[pkgPath] {
		return nil, nil
	}

	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	nodeFilter := []ast.Node{(*ast.CallExpr)(nil)}
	insp.Preorder(nodeFilter, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		if isInTestFile(pass, call) {
			return
		}
		fn := calledFunc(pass, call)
		if fn == nil || fn.Pkg() == nil {
			return
		}
		p := fn.Pkg().Path()
		name := fn.Name()
		if isListenCall(p, name) {
			pass.Reportf(call.Pos(), "archaxiom: %s.%s in %q violates docs/architecture.md §0 (only allowlisted transport packages may listen on network ports)", p, name, pkgPath)
		}
	})

	return nil, nil
}

func isListenCall(pkgPath, name string) bool {
	switch pkgPath {
	case "net":
		return name == "Listen" || name == "ListenPacket" || name == "ListenTCP" || name == "ListenUDP" || name == "ListenIP" || name == "ListenUnix"
	case "net/http":
		return name == "ListenAndServe" || name == "ListenAndServeTLS" || name == "Serve" || name == "ServeTLS"
	case "crypto/tls":
		return name == "Listen"
	}
	return false
}

func calledFunc(pass *analysis.Pass, call *ast.CallExpr) *types.Func {
	switch fun := call.Fun.(type) {
	case *ast.SelectorExpr:
		if obj, ok := pass.TypesInfo.Uses[fun.Sel].(*types.Func); ok {
			return obj
		}
	case *ast.Ident:
		if obj, ok := pass.TypesInfo.Uses[fun].(*types.Func); ok {
			return obj
		}
	}
	return nil
}

func isInTestFile(pass *analysis.Pass, n ast.Node) bool {
	f := pass.Fset.File(n.Pos())
	return f != nil && strings.HasSuffix(f.Name(), "_test.go")
}
