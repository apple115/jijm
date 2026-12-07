package app

import "github.com/egoist/mygo/ui"

// uiBinding keeps a widget's signal and the app's field in step: the widget
// writes the signal, the app writes the field, and the window's frame loop
// hands either change to the other side.
type uiBinding[T comparable] struct {
	ptr  *T
	sig  *ui.Signal[T]
	last T
}

func (b *uiBinding[T]) sync() {
	cur := *b.ptr
	sig := b.sig.Peek()
	switch {
	case sig != b.last:
		*b.ptr = sig
		b.last = sig
	case cur != b.last:
		b.sig.Set(cur)
		b.last = cur
	}
}

type uiBindings struct {
	bools   map[*bool]*uiBinding[bool]
	strings map[*string]*uiBinding[string]
	syncs   []func()
	ticking bool
}

// startBindingTick keeps bridged widget values in step with the app's
// fields for as long as the window making the first binding lives.
func (a *App) startBindingTick() {
	if a.binds.ticking {
		return
	}
	a.binds.ticking = true
	ui.OnFrame(func(ui.Frame) bool {
		a.syncBindings()
		return true
	})
}

func (a *App) bindBool(p *bool) *ui.Signal[bool] {
	if inWindow() {
		a.startBindingTick()
	}
	if a.binds.bools == nil {
		a.binds.bools = make(map[*bool]*uiBinding[bool])
	}
	if b, ok := a.binds.bools[p]; ok {
		return b.sig
	}
	b := &uiBinding[bool]{ptr: p, sig: ui.NewSignal(*p), last: *p}
	a.binds.bools[p] = b
	a.binds.syncs = append(a.binds.syncs, b.sync)
	return b.sig
}

func (a *App) bindString(p *string) *ui.Signal[string] {
	if inWindow() {
		a.startBindingTick()
	}
	if a.binds.strings == nil {
		a.binds.strings = make(map[*string]*uiBinding[string])
	}
	if b, ok := a.binds.strings[p]; ok {
		return b.sig
	}
	b := &uiBinding[string]{ptr: p, sig: ui.NewSignal(*p), last: *p}
	a.binds.strings[p] = b
	a.binds.syncs = append(a.binds.syncs, b.sync)
	return b.sig
}

func (a *App) syncBindings() {
	for _, sync := range a.binds.syncs {
		sync()
	}
}

type foldState struct {
	open *ui.Signal[bool]
	last bool
	kind toolFoldKind
}

// foldSignal is the open state of the transcript fold key owns, kept in
// the app's map.
func (a *App) foldSignal(key string, kind toolFoldKind) *ui.Signal[bool] {
	if a.folds == nil {
		a.folds = make(map[string]*foldState)
	}
	f, ok := a.folds[key]
	if !ok {
		f = &foldState{open: ui.NewSignal(a.toolGroups[key]), last: a.toolGroups[key], kind: kind}
		a.folds[key] = f
	}
	return f.open
}

func (a *App) syncFolds() {
	for key, f := range a.folds {
		cur := a.toolGroups[key]
		sig := f.open.Peek()
		switch {
		case sig != f.last:
			a.toolGroups[key] = sig
			a.toolFoldChanged(key, f.kind, sig)
			f.last = sig
		case cur != f.last:
			f.open.Set(cur)
			f.last = cur
		}
	}
}

// inWindow reports whether a window's view, handler or effect is running, so
// that a binding made there may register a frame loop.
func inWindow() (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	ui.Current()
	return true
}
