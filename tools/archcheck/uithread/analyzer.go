// Package uithread enforces docs/architecture.md §4.1: background goroutines
// must not hold or mutate mygo UI elements/handles or call non-thread-safe
// Window methods (only Window.Update is safe from background goroutines).
package uithread

import (
	"go/ast"
	"go/token"
	"go/types"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"

	"jijm/tools/archcheck/rules"
)

var Analyzer = &analysis.Analyzer{
	Name:     "uithread",
	Doc:      "forbids touching mygo/ui elements, handles, or non-Update Window methods inside go func(...) goroutines",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      run,
}

func run(pass *analysis.Pass) (any, error) {
	pkgPath := pass.Pkg.Path()
	if rules.IsExcludedPackage(pkgPath) {
		return nil, nil
	}

	bodies := collectBodies(pass)
	drawing := drawingFiles(pass)

	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	nodeFilter := []ast.Node{(*ast.GoStmt)(nil)}

	insp.Preorder(nodeFilter, func(n ast.Node) {
		gs := n.(*ast.GoStmt)
		f := pass.Fset.File(gs.Pos())
		if f == nil || strings.HasSuffix(f.Name(), "_test.go") {
			return
		}
		if drawing[f.Name()] {
			pass.Reportf(gs.Pos(), "uithread: drawing file must not start goroutines; move the work into a non-UI file and marshal results back via Window.Update")
		}
		checkGoStmt(pass, gs, bodies)
	})

	checkUIThreadIO(pass)

	return nil, nil
}

func collectBodies(pass *analysis.Pass) map[*types.Func]*ast.FuncDecl {
	bodies := make(map[*types.Func]*ast.FuncDecl)
	for _, f := range pass.Files {
		if isTestFile(pass, f) {
			continue
		}
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name == nil {
				continue
			}
			if fn, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func); ok {
				bodies[fn] = fd
			}
		}
	}
	return bodies
}

func drawingFiles(pass *analysis.Pass) map[string]bool {
	files := make(map[string]bool)
	for _, f := range pass.Files {
		if isTestFile(pass, f) {
			continue
		}
		if fileDrawsUI(pass, f) {
			files[pass.Fset.File(f.Pos()).Name()] = true
		}
	}
	return files
}

func fileDrawsUI(pass *analysis.Pass, f *ast.File) bool {
	draws := false
	ast.Inspect(f, func(n ast.Node) bool {
		if draws {
			return false
		}
		id, ok := n.(*ast.Ident)
		if !ok {
			return true
		}
		if tn, ok := pass.TypesInfo.Uses[id].(*types.TypeName); ok && isUIDrawType(tn) {
			draws = true
			return false
		}
		return true
	})
	return draws
}

func isUIDrawType(tn *types.TypeName) bool {
	if tn.Pkg() == nil || tn.Pkg().Path() != "github.com/egoist/mygo/ui" {
		return false
	}
	return tn.Name() == "Context" || tn.Name() == "Element"
}

func checkGoStmt(pass *analysis.Pass, gs *ast.GoStmt, bodies map[*types.Func]*ast.FuncDecl) {
	visited := make(map[*types.Func]bool)
	if fn := calleeFunc(pass, gs.Call.Fun); fn != nil {
		visited[fn] = true
	}
	if lit, ok := gs.Call.Fun.(*ast.FuncLit); ok {
		checkGoroutineBody(pass, lit.Body, bodies, visited)
		return
	}
	fn := calleeFunc(pass, gs.Call.Fun)
	if fn == nil || fn.Pkg() != pass.Pkg {
		return
	}
	if fd := bodies[fn]; fd != nil {
		checkGoroutineBody(pass, fd.Body, bodies, visited)
	}
}

func checkGoroutineBody(pass *analysis.Pass, body *ast.BlockStmt, bodies map[*types.Func]*ast.FuncDecl, visited map[*types.Func]bool) {
	if body == nil {
		return
	}
	ast.Inspect(body, func(n ast.Node) bool {
		if n == nil {
			return false
		}
		// Calls to Window.Update(func() { ... }) marshal back onto the UI
		// thread, so do not descend into their callback argument.
		if call, ok := n.(*ast.CallExpr); ok {
			if isWindowUpdateCall(pass, call) {
				return false
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if reason := checkWindowMethodCall(pass, sel); reason != "" {
					pass.Reportf(call.Pos(), "uithread: %s", reason)
					return false
				}
			}
			if reason := checkUITypeExpr(pass, call); reason != "" {
				pass.Reportf(call.Pos(), "uithread: %s", reason)
				return false
			}
			if fn := calleeFunc(pass, call.Fun); fn != nil && fn.Pkg() == pass.Pkg && !visited[fn] {
				if fd := bodies[fn]; fd != nil {
					visited[fn] = true
					checkGoroutineBody(pass, fd.Body, bodies, visited)
				}
			}
		}

		// Check identifier references to ui.Element / ui.Handle values captured
		// or used inside the goroutine.
		if id, ok := n.(*ast.Ident); ok {
			if obj := pass.TypesInfo.Uses[id]; obj != nil {
				if _, isVar := obj.(*types.Var); isVar {
					if reason := forbiddenUIType(obj.Type()); reason != "" {
						pass.Reportf(id.Pos(), "uithread: goroutine must not reference %s %q; pass plain data and marshal back via Window.Update", reason, id.Name)
					}
				}
			}
		}
		return true
	})
}

func isWindowUpdateCall(pass *analysis.Pass, call *ast.CallExpr) bool {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		if sel.Sel.Name == "Update" && isMyGoWindowType(pass.TypesInfo.TypeOf(sel.X)) {
			return true
		}
		// Also treat a.submit(func() { ... }) / a.post(func() { ... }) /
		// a.runOnUI(func() { ... }) as marshaling back to the UI thread.
		if sel.Sel.Name == "submit" || sel.Sel.Name == "post" || sel.Sel.Name == "runOnUI" {
			return true
		}
	}
	if id, ok := call.Fun.(*ast.Ident); ok {
		if v, ok := pass.TypesInfo.Uses[id].(*types.Var); ok && isMarshalFuncVar(pass, v) {
			return true
		}
	}
	return false
}

func isMarshalFuncVar(pass *analysis.Pass, v *types.Var) bool {
	seen := false
	all := true
	for _, f := range pass.Files {
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.ValueSpec:
				for i, name := range n.Names {
					if i >= len(n.Values) || pass.TypesInfo.Defs[name] != v {
						continue
					}
					seen = true
					if !isMarshalExpr(pass, n.Values[i]) {
						all = false
					}
				}
			case *ast.AssignStmt:
				if len(n.Lhs) != len(n.Rhs) {
					return true
				}
				for i, l := range n.Lhs {
					id, ok := l.(*ast.Ident)
					if !ok || (pass.TypesInfo.Defs[id] != v && pass.TypesInfo.Uses[id] != v) {
						continue
					}
					seen = true
					if !isMarshalExpr(pass, n.Rhs[i]) {
						all = false
					}
				}
			}
			return true
		})
	}
	return seen && all
}

func isMarshalExpr(pass *analysis.Pass, e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.Ident:
		fn, _ := pass.TypesInfo.Uses[e].(*types.Func)
		return isRunOnMain(fn)
	case *ast.SelectorExpr:
		if fn, ok := pass.TypesInfo.Uses[e.Sel].(*types.Func); ok && isRunOnMain(fn) {
			return true
		}
		return e.Sel.Name == "submit" || e.Sel.Name == "post" || e.Sel.Name == "runOnUI"
	}
	return false
}

func isRunOnMain(fn *types.Func) bool {
	if fn == nil || fn.Pkg() == nil {
		return false
	}
	return fn.Pkg().Path() == "github.com/egoist/mygo" && fn.Name() == "RunOnMain"
}

func checkWindowMethodCall(pass *analysis.Pass, sel *ast.SelectorExpr) string {
	if !isMyGoWindowType(pass.TypesInfo.TypeOf(sel.X)) {
		return ""
	}
	if sel.Sel.Name == "Update" {
		return ""
	}
	return "goroutine must not call mygo.Window." + sel.Sel.Name + " directly; marshal back via Window.Update"
}

func checkUITypeExpr(pass *analysis.Pass, call *ast.CallExpr) string {
	t := pass.TypesInfo.TypeOf(call)
	if t == nil {
		return ""
	}
	if reason := forbiddenUIType(t); reason != "" {
		return "goroutine must not construct or use " + reason + "; build UI elements on the UI thread"
	}
	return ""
}

func isMyGoWindowType(t types.Type) bool {
	if t == nil {
		return false
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == "github.com/egoist/mygo" && named.Obj().Name() == "Window"
}

func forbiddenUIType(t types.Type) string {
	if t == nil {
		return ""
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return ""
	}
	pkg := named.Obj().Pkg().Path()
	name := named.Obj().Name()
	if pkg == "github.com/egoist/mygo/ui" && (name == "Element" || name == "Handle") {
		return "ui." + name
	}
	return ""
}

var blockingOSCalls = map[string]bool{
	"Stat":      true,
	"Open":      true,
	"ReadFile":  true,
	"WriteFile": true,
	"ReadDir":   true,
}

type uiThreadChecker struct {
	pass       *analysis.Pass
	bodies     map[*types.Func]*ast.FuncDecl
	blocking   map[*types.Func]bool
	entered    map[*types.Func]bool
	enteredLit map[*ast.FuncLit]bool
	reported   map[string]bool
	files      map[string]bool
}

func checkUIThreadIO(pass *analysis.Pass) {
	c := &uiThreadChecker{
		pass:       pass,
		bodies:     make(map[*types.Func]*ast.FuncDecl),
		blocking:   make(map[*types.Func]bool),
		entered:    make(map[*types.Func]bool),
		enteredLit: make(map[*ast.FuncLit]bool),
		reported:   make(map[string]bool),
		files:      make(map[string]bool),
	}
	for _, f := range pass.Files {
		if isTestFile(pass, f) {
			continue
		}
		c.files[filepath.Base(pass.Fset.File(f.Pos()).Name())] = true
		for _, decl := range f.Decls {
			fd, ok := decl.(*ast.FuncDecl)
			if !ok || fd.Body == nil || fd.Name == nil {
				continue
			}
			fn, ok := pass.TypesInfo.Defs[fd.Name].(*types.Func)
			if !ok {
				continue
			}
			c.bodies[fn] = fd
			if hasBlockingMarker(fd.Doc) {
				c.blocking[fn] = true
			}
		}
	}
	for fn, fd := range c.bodies {
		if isViewFunc(fn, fd) {
			c.walkFunc(fn)
		}
	}
	for _, f := range pass.Files {
		if isTestFile(pass, f) {
			continue
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || !isWindowUpdateCall(pass, call) {
				return true
			}
			for _, arg := range call.Args {
				if lit, ok := arg.(*ast.FuncLit); ok {
					c.walkLit(lit)
				}
			}
			return true
		})
	}
	c.reportStale()
}

func hasBlockingMarker(doc *ast.CommentGroup) bool {
	if doc == nil {
		return false
	}
	for _, comment := range doc.List {
		if strings.Contains(comment.Text, "archcheck:blocking") {
			return true
		}
	}
	return false
}

func isTestFile(pass *analysis.Pass, f *ast.File) bool {
	return strings.HasSuffix(pass.Fset.File(f.Pos()).Name(), "_test.go")
}

func isViewFunc(fn *types.Func, fd *ast.FuncDecl) bool {
	if fn.Name() != "View" || fd.Type.Params == nil {
		return false
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok {
		return false
	}
	for i := 0; i < sig.Params().Len(); i++ {
		if isUIContextType(sig.Params().At(i).Type()) {
			return true
		}
	}
	return false
}

func isUIContextType(t types.Type) bool {
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == "github.com/egoist/mygo/ui" && named.Obj().Name() == "Context"
}

func (c *uiThreadChecker) walkFunc(fn *types.Func) {
	if c.entered[fn] {
		return
	}
	fd := c.bodies[fn]
	if fd == nil || fd.Body == nil {
		return
	}
	c.entered[fn] = true
	ast.Inspect(fd.Body, c.visit)
}

func (c *uiThreadChecker) walkLit(lit *ast.FuncLit) {
	if lit == nil || lit.Body == nil || c.enteredLit[lit] {
		return
	}
	c.enteredLit[lit] = true
	ast.Inspect(lit.Body, c.visit)
}

func (c *uiThreadChecker) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.GoStmt:
		if n.Call != nil {
			for _, arg := range n.Call.Args {
				ast.Inspect(arg, c.visit)
			}
		}
		return false
	case *ast.FuncLit:
		return false
	case *ast.CallExpr:
		c.checkCall(n)
		if lit, ok := n.Fun.(*ast.FuncLit); ok {
			c.walkLit(lit)
		}
		return true
	}
	return true
}

func (c *uiThreadChecker) checkCall(call *ast.CallExpr) {
	fn := calleeFunc(c.pass, call.Fun)
	if fn == nil {
		return
	}
	if target, ok := c.blockingTarget(fn); ok {
		c.report(call.Pos(), target, "UI thread must not call "+target+" directly; move it to a background worker and cache the result")
	}
	if fn.Pkg() == c.pass.Pkg {
		c.walkFunc(fn)
	}
}

func calleeFunc(pass *analysis.Pass, fun ast.Expr) *types.Func {
	switch fun := fun.(type) {
	case *ast.Ident:
		fn, _ := pass.TypesInfo.Uses[fun].(*types.Func)
		return fn
	case *ast.SelectorExpr:
		fn, _ := pass.TypesInfo.Uses[fun.Sel].(*types.Func)
		return fn
	}
	return nil
}

func (c *uiThreadChecker) blockingTarget(fn *types.Func) (string, bool) {
	if fn.Pkg() != nil && fn.Pkg().Path() == "os" {
		if blockingOSCalls[fn.Name()] {
			return "os." + fn.Name(), true
		}
		if fn.Name() == "Sync" && isOSFileReceiver(fn) {
			return "os.File.Sync", true
		}
	}
	if c.blocking[fn] {
		return "blocking:" + fn.Name(), true
	}
	return "", false
}

func isOSFileReceiver(fn *types.Func) bool {
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig.Recv() == nil {
		return false
	}
	t := sig.Recv().Type()
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return named.Obj().Pkg().Path() == "os" && named.Obj().Name() == "File"
}

func (c *uiThreadChecker) report(pos token.Pos, target, msg string) {
	file := c.pass.Fset.File(pos)
	if file == nil {
		return
	}
	key := rules.AllowKey("uithread", c.pass.Pkg.Path(), filepath.Base(file.Name()), target)
	c.reported[key] = true
	if _, ok := rules.LegacyAllowlist[key]; ok {
		return
	}
	c.pass.Reportf(pos, "uithread: %s", msg)
}

func (c *uiThreadChecker) reportStale() {
	prefix := "uithread|" + c.pass.Pkg.Path() + "|"
	for key := range rules.LegacyAllowlist {
		if !strings.HasPrefix(key, prefix) || c.reported[key] {
			continue
		}
		base := strings.SplitN(strings.TrimPrefix(key, prefix), "|", 2)[0]
		if !c.files[base] {
			continue
		}
		c.pass.Reportf(c.pass.Files[0].Pos(), "uithread: stale LegacyAllowlist entry %q (no UI-thread blocking call matches it any more; remove it from tools/archcheck/rules/rules.go)", key)
	}
}
