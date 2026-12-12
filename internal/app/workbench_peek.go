package app

import (
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	workbenchPeekOpenDelay  = 120 * time.Millisecond
	workbenchPeekSlide      = 180 * time.Millisecond
	workbenchPeekCloseDelay = 220 * time.Millisecond
)

// workbenchPeekState is the collapsed rail's hover drawer. The pointer must
// rest on the toggle for 120 ms before the drawer slides out; moving into the
// drawer keeps it, leaving closes it after 220 ms. Collapsing through the
// toggle suppresses the hover that would otherwise pop it straight back.
type workbenchPeekState struct {
	open          bool
	drawerHovered bool
	toggleHovered bool
	suppress      bool
	closing       bool
	closeGen      int
	openCancel    func()
	closeCancel   func()
}

func (p *workbenchPeekState) stopTimers() {
	if p.openCancel != nil {
		p.openCancel()
		p.openCancel = nil
	}
	if p.closeCancel != nil {
		p.closeCancel()
		p.closeCancel = nil
	}
}

func (p *workbenchPeekState) reset() {
	p.stopTimers()
	*p = workbenchPeekState{}
}

// retractPeek slides the drawer away but keeps it mounted for the slide, so
// an open settings page can carry its nav while it leaves.
func (a *App) retractPeek() {
	p := &a.peek
	p.stopTimers()
	p.toggleHovered = false
	p.drawerHovered = false
	if !p.open {
		return
	}
	p.closing = true
	p.closeGen++
	gen := p.closeGen
	if a.uiCtx == nil {
		p.open, p.closing = false, false
		a.publishUI()
		return
	}
	p.closeCancel = a.uiCtx.After(workbenchPeekSlide, func() {
		if p.closeGen != gen {
			return
		}
		p.closeCancel = nil
		p.open = false
		p.closing = false
		a.publishUI()
	})
	a.publishUI()
}

// peekToggleHover is the sidebar toggle's hover: resting on it opens the
// drawer after the delay, leaving it closes the drawer unless the pointer
// went into it.
func (a *App) peekToggleHover(in bool) {
	c := ui.Current()
	p := &a.peek
	if !a.sidebarCollapsed {
		p.reset()
		return
	}
	if p.suppress {
		if !in {
			p.suppress = false
		}
		return
	}
	p.toggleHovered = in
	if in {
		if p.open || p.openCancel != nil {
			return
		}
		p.openCancel = c.After(workbenchPeekOpenDelay, func() {
			p.openCancel = nil
			if !a.peek.toggleHovered || !a.sidebarCollapsed || a.peek.open {
				return
			}
			a.peek.open = true
			a.publishUI()
		})
		return
	}
	if p.openCancel != nil {
		p.openCancel()
		p.openCancel = nil
	}
	if p.open && !p.drawerHovered {
		a.schedulePeekClose()
	}
}

// peekDrawerHover keeps the open drawer while the pointer is in it and
// closes it once the pointer leaves both it and the toggle.
func (a *App) peekDrawerHover(in bool) {
	p := &a.peek
	p.drawerHovered = in
	if in {
		if p.closeCancel != nil {
			p.closeCancel()
			p.closeCancel = nil
		}
		return
	}
	if p.open && !p.toggleHovered {
		a.schedulePeekClose()
	}
}

func (a *App) schedulePeekClose() {
	p := &a.peek
	if p.closeCancel != nil {
		return
	}
	c := ui.Current()
	p.closeCancel = c.After(workbenchPeekCloseDelay, func() {
		p.closeCancel = nil
		if !a.peek.open || a.peek.toggleHovered || a.peek.drawerHovered {
			return
		}
		a.retractPeek()
	})
}

// retractWorkbenchPeek retracts an open drawer; it reports whether one was
// open for Escape to consume.
func (a *App) retractWorkbenchPeek() bool {
	if !a.peek.open {
		return false
	}
	a.retractPeek()
	return true
}
