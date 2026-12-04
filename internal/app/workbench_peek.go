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
	hoverAt       time.Time
	leaveAt       time.Time
	animStart     time.Time
	open          bool
	closing       bool
	drawerHovered bool
	suppress      bool
}

func (p *workbenchPeekState) reset() {
	*p = workbenchPeekState{}
}

func (p *workbenchPeekState) retract() {
	if !p.open {
		return
	}
	p.open, p.closing = false, true
	p.animStart = time.Time{} // the next drawer build stamps the slide
	p.leaveAt, p.hoverAt = time.Time{}, time.Time{}
}

// updateWorkbenchPeek advances the drawer's clock once per frame. drawerHovered
// is last frame's answer: the drawer is built after this call.
func (a *App) updateWorkbenchPeek(c *ui.Context, toggleHovered bool) {
	p := &a.peek
	now := c.Now()
	p.drawerHovered = false
	if !a.sidebarCollapsed {
		p.reset()
		return
	}
	if p.suppress {
		if !toggleHovered {
			p.suppress = false
		}
		p.hoverAt, p.leaveAt = time.Time{}, time.Time{}
		p.open, p.closing = false, false
		return
	}
	if p.closing {
		if p.animStart.IsZero() {
			c.AnimationFrame()
			return
		}
		if now.Sub(p.animStart) >= workbenchPeekSlide {
			p.closing = false
			return
		}
		c.AnimationFrame()
		return
	}
	if p.open {
		if toggleHovered || p.drawerHovered {
			p.leaveAt = time.Time{}
			return
		}
		if p.leaveAt.IsZero() {
			p.leaveAt = now
			c.After(workbenchPeekCloseDelay)
			return
		}
		if now.Sub(p.leaveAt) >= workbenchPeekCloseDelay {
			p.retract()
			c.AnimationFrame()
			return
		}
		c.After(workbenchPeekCloseDelay - now.Sub(p.leaveAt))
		return
	}
	if !toggleHovered {
		p.hoverAt = time.Time{}
		return
	}
	if p.hoverAt.IsZero() {
		p.hoverAt = now
		c.After(workbenchPeekOpenDelay)
		return
	}
	if now.Sub(p.hoverAt) < workbenchPeekOpenDelay {
		c.After(workbenchPeekOpenDelay - now.Sub(p.hoverAt))
		return
	}
	p.open, p.closing = true, false
	p.animStart = now
	p.hoverAt = time.Time{}
	c.AnimationFrame()
}

// retractWorkbenchPeek retracts an open drawer; it reports whether one was
// open for Escape to consume.
func (a *App) retractWorkbenchPeek() bool {
	if !a.peek.open {
		return false
	}
	a.peek.retract()
	return true
}

// workbenchPeekDrawer slides the 224-wide rail over the page, below the band.
// It is built only while opening, open, or closing so a closed drawer is not
// in the accessibility tree.
func (a *App) workbenchPeekDrawer(c *ui.Context, base *ui.Theme) {
	p := &a.peek
	now := c.Now()
	visible := p.open || p.closing
	if !visible {
		return
	}
	progress := float32(1)
	if p.closing && p.animStart.IsZero() {
		p.animStart = now
	}
	if !p.animStart.IsZero() {
		progress = min(1, float32(now.Sub(p.animStart))/float32(workbenchPeekSlide))
	}
	ease := ui.CubicBezier(0.2, 0.7, 0.2, 1)
	offset := -workbenchRailWidth * (1 - ease(progress))
	if p.closing {
		offset = -workbenchRailWidth * ease(progress)
	}
	if p.closing && progress >= 1 {
		p.closing = false
		return
	}
	if progress < 1 {
		c.AnimationFrame()
	}
	ui.Themed(c, workbenchRailAppearance(base)).Label("sidebar peek").Absolute().
		Left(0).Top(0).Bottom(0).Width(workbenchRailWidth).ZIndex(20).
		Children(func() {
			drawer := ui.Column(c.Key("workbench peek drawer")).FillWidth().FillHeight().Padding(10).
				Translate(offset, 0).Background(ui.Hex(workbenchCanvas)).
				BorderWidth(0, 0.5, 0, 0).BorderColor(ui.RGBA(31, 30, 28, 0.16)).
				Radius(0, 10, 10, 0).Shadow(14, 0, 34, 0, ui.RGBA(31, 30, 28, 0.13))
			drawer.Children(func() {
				if a.settingsOpen {
					a.settingsRailBody(c)
				} else {
					a.workbenchRailBody(c)
				}
			})
			if drawer.Hovered() {
				p.drawerHovered = true
			}
		})
}
