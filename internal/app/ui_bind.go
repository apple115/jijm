package app

import "github.com/egoist/mygo/ui"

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
		b.last = cur
		b.sig.Set(cur)
	}
}

type uiBindings struct {
	bools   map[*bool]*uiBinding[bool]
	strings map[*string]*uiBinding[string]
	syncs   []func()
}

func (a *App) bindBool(p *bool) *ui.Signal[bool] {
	if a.binds.bools == nil {
		a.binds.bools = make(map[*bool]*uiBinding[bool])
	}
	b, ok := a.binds.bools[p]
	if !ok {
		b = &uiBinding[bool]{ptr: p, sig: ui.NewSignal(*p), last: *p}
		a.binds.bools[p] = b
		a.binds.syncs = append(a.binds.syncs, b.sync)
	}
	if inWindow() {
		ui.Effect(func() {
			if b.sig.Get() != b.last {
				b.sync()
				a.wakeHousekeeping()
			}
		})
	}
	return b.sig
}

func (a *App) bindString(p *string) *ui.Signal[string] {
	if a.binds.strings == nil {
		a.binds.strings = make(map[*string]*uiBinding[string])
	}
	b, ok := a.binds.strings[p]
	if !ok {
		b = &uiBinding[string]{ptr: p, sig: ui.NewSignal(*p), last: *p}
		a.binds.strings[p] = b
		a.binds.syncs = append(a.binds.syncs, b.sync)
	}
	if inWindow() {
		ui.Effect(func() {
			if b.sig.Get() != b.last {
				b.sync()
				a.wakeHousekeeping()
			}
		})
	}
	return b.sig
}

func (a *App) syncBindings() {
	for _, sync := range a.binds.syncs {
		sync()
	}
	if a.draft != a.lastSyncedDraft {
		a.lastSyncedDraft = a.draft
		if chat := a.active(); chat != nil {
			a.refreshSlash(chat, a.draft)
		}
	}
}

type foldState struct {
	open *ui.Signal[bool]
	last bool
	kind toolFoldKind
}

func (a *App) foldSignal(key string, kind toolFoldKind) *ui.Signal[bool] {
	if a.folds == nil {
		a.folds = make(map[string]*foldState)
	}
	f, ok := a.folds[key]
	if !ok {
		f = &foldState{open: ui.NewSignal(a.toolGroups[key]), last: a.toolGroups[key], kind: kind}
		a.folds[key] = f
	}
	if inWindow() {
		ui.Effect(func() {
			if f.open.Get() != f.last {
				a.syncFolds()
				a.wakeHousekeeping()
			}
		})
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
			f.last = cur
			f.open.Set(cur)
		}
	}
}

func inWindow() (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	ui.Current()
	return true
}
