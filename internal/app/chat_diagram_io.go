package app

import (
	"context"
	"os"
	"path/filepath"

	"github.com/egoist/mygo"
)

// diagramPagePath locates the packaged page. Under go run and go test
// PathResources is the project's resources directory; in an app it is
// Contents/Resources.
func diagramPagePath() string {
	dir, err := mygo.App.Path(mygo.PathResources)
	if err != nil || dir == "" {
		return ""
	}
	path := filepath.Join(dir, "pele", "index.html")
	if _, err := os.Stat(path); err != nil {
		return ""
	}
	return path
}

// beginChatDiagramRender starts the page's render. Eval waits for the page's
// promise, so it runs off the UI thread; the result comes back through
// submit.
func (a *App) beginChatDiagramRender(e *diagramEntry, code string, width float32, dark bool, font string) {
	if a.stopping || e.started || e.pane == nil {
		return
	}
	if cur := a.diagrams.entries[e.key]; cur != e {
		return
	}
	e.started = true
	ctx, cancel := context.WithTimeout(context.Background(), diagramTimeout)
	js := diagramRenderJS(code, width, dark, font)
	go func() {
		defer cancel()
		res, err := e.pane.EvalContext(ctx, js)
		a.submit(func() { a.finishChatDiagram(e, res, err) })
	}()
}

// beginDiagramViewRender renders the source at the natural size of the
// diagram.
func (a *App) beginDiagramViewRender(request uint64, dark bool, font string) {
	v := &a.diagramModal
	if !v.open || v.request != request || v.pane == nil || v.renderStarted || v.err != "" {
		return
	}
	v.renderStarted = true
	ctx, cancel := context.WithTimeout(context.Background(), diagramTimeout)
	js := diagramViewRenderJS(v.code, dark, font)
	pane := v.pane
	go func() {
		defer cancel()
		res, err := pane.EvalContext(ctx, js)
		a.submit(func() { a.finishDiagramView(request, res, err) })
	}()
}
