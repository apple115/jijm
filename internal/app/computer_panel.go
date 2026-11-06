package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/computer"
)

// The Computer tab mirrors one window of this Mac and forwards the
// person's clicks, scrolls and keys to it. The native backend is swapped
// in here, in one line, by the integration that builds it.
var computerBackendFactory = func() computer.Backend { return computer.Unavailable{} }

// computerOpenSettings opens one pane of System Settings. It is a variable
// so a test can see which pane a warning icon asked for.
var computerOpenSettings = func(pane string) error {
	if runtime.GOOS != "darwin" {
		return errors.New("系统设置仅在 macOS 上可用")
	}
	return exec.Command("open", "x-apple.systempreferences:com.apple.preference.security?"+pane).Start()
}

const (
	computerFramePoll      = 100 * time.Millisecond // the mirror's 10 fps
	computerPermissionPoll = time.Second
)

// computerPanelState is the Computer tab's data and the destination of its
// background work. It lives on the UI thread; a test may run goAsync and
// post in place so the flow is deterministic.
type computerPanelState struct {
	// managerOnce builds the manager once: the UI thread and the MCP
	// goroutine may ask for it at the same time. manager is loaded
	// atomically so the UI can check whether one exists without creating
	// it. Neither field may be copied.
	managerOnce sync.Once
	manager     atomic.Pointer[computer.Manager]

	windows     []computer.Window
	loading     bool
	err         string
	unavailable bool
	listReq     int

	mirroring bool
	mirrorErr string
	inputErr  string
	mirrorReq int
	// wantID is the window the panel asked to mirror last, or zero. A
	// late Mirror answer clears its capture only when it is no longer the
	// wanted one, so an older answer cannot stop a newer mirror.
	wantID uint32

	frameSeq       uint64
	frameW, frameH int
	bitmap         *ui.Bitmap
	// view is the letterboxed picture in the mirror box's own
	// coordinates, recorded by the last draw and used to map input.
	view ui.Rect

	// goAsync and post are test seams. Production leaves them nil and uses
	// a goroutine and App.submit.
	goAsync func(func())
	post    func(func())
}

// computerManager makes the manager on first use and starts its lifetime.
func (a *App) computerManager() *computer.Manager {
	a.computer.managerOnce.Do(func() {
		manager := computer.NewManager(computerBackendFactory())
		manager.Start()
		a.computer.manager.Store(manager)
	})
	return a.computer.manager.Load()
}

// computerManagerIfAny returns the manager once it exists without creating
// one, so draw and stop paths never start a backend by accident.
func (a *App) computerManagerIfAny() *computer.Manager {
	return a.computer.manager.Load()
}

func (a *App) computerContext() context.Context {
	if a.runCtx != nil {
		return a.runCtx
	}
	return context.Background()
}

func (a *App) computerRun(fn func()) {
	if a.computer.goAsync != nil {
		a.computer.goAsync(fn)
		return
	}
	go fn()
}

func (a *App) computerPostUI(fn func()) {
	if a.computer.post != nil {
		a.computer.post(fn)
		return
	}
	a.submit(fn)
}

// computerRefresh lists the windows again. A refresh already in flight is
// left to finish, and its answer is dropped if another one started later.
func (a *App) computerRefresh() {
	p := &a.computer
	if p.loading {
		return
	}
	p.loading = true
	p.listReq++
	request := p.listReq
	manager := a.computerManager()
	ctx := a.computerContext()
	a.computerRun(func() {
		windows, err := manager.List(ctx)
		a.computerPostUI(func() {
			if request != p.listReq {
				return
			}
			p.loading = false
			if err != nil {
				p.err = err.Error()
				p.unavailable = errors.Is(err, computer.ErrUnavailable)
				return
			}
			p.err = ""
			p.unavailable = false
			p.windows = windows
		})
	})
}

// computerSelectWindow mirrors windowID. The previous picture is dropped
// immediately so the old window is never shown under the new title.
func (a *App) computerSelectWindow(windowID uint32) {
	p := &a.computer
	p.mirrorReq++
	request := p.mirrorReq
	p.wantID = windowID
	p.mirroring = false
	p.mirrorErr = ""
	p.inputErr = ""
	p.frameSeq = 0
	p.frameW, p.frameH = 0, 0
	p.bitmap = nil
	manager := a.computerManager()
	ctx := a.computerContext()
	a.computerRun(func() {
		err := manager.Mirror(ctx, windowID)
		a.computerPostUI(func() {
			if request != p.mirrorReq {
				// The tab stopped or chose another window meanwhile. A
				// capture that did start must not outlive that choice, but
				// a newer Mirror may already own the manager.
				if p.wantID != windowID {
					if current, ok := manager.Window(); ok && current.ID == windowID {
						manager.ClearMirror()
					}
				}
				return
			}
			if err != nil {
				p.wantID = 0
				p.mirroring = false
				p.mirrorErr = err.Error()
				return
			}
			p.mirroring = true
			p.mirrorErr = ""
		})
	})
}

// stopComputerMirror stops capture and clears the picture. Leaving the tab
// or pressing Stop uses it.
func (a *App) stopComputerMirror() {
	p := &a.computer
	p.mirrorReq++
	p.wantID = 0
	p.mirroring = false
	p.mirrorErr = ""
	p.inputErr = ""
	p.frameSeq = 0
	p.frameW, p.frameH = 0, 0
	p.bitmap = nil
	p.view = ui.Rect{}
	if manager := a.computerManagerIfAny(); manager != nil {
		manager.ClearMirror()
	}
}

// resetComputer drops everything the tab holds when the inspector closes.
func (a *App) resetComputer() {
	a.stopComputerMirror()
	p := &a.computer
	p.listReq++
	p.windows = nil
	p.loading = false
	p.err = ""
	p.unavailable = false
}

// stopComputer ends the manager's lifetime when the app exits.
func (a *App) stopComputer() {
	a.resetComputer()
	if manager := a.computerManagerIfAny(); manager != nil {
		manager.Stop()
	}
}

func (a *App) computerPanelView(c *ui.Context) {
	a.computerSyncFrame()
	perms, _ := a.computerManager().Status()
	a.computerPanelHeader(c, perms)
	a.computerPanelBody(c)
	switch {
	case a.computer.mirroring:
		c.After(computerFramePoll)
	case !a.computer.unavailable && (!perms.ScreenCapture || !perms.Accessibility):
		// Permissions can be granted in System Settings while this tab
		// stays open, so the warning icons clear on their own.
		c.After(computerPermissionPoll)
	}
}

// computerSyncFrame hands the newest captured picture to the GPU. A new
// Bitmap is made once and updated in place, so frames reuse one texture.
func (a *App) computerSyncFrame() {
	p := &a.computer
	manager := a.computerManagerIfAny()
	if !p.mirroring || manager == nil {
		return
	}
	pix, w, h, seq, ok := manager.LatestFrame()
	if !ok || seq == p.frameSeq {
		return
	}
	picture := &image.RGBA{Pix: pix, Stride: 4 * w, Rect: image.Rect(0, 0, w, h)}
	if p.bitmap == nil {
		p.bitmap = ui.NewBitmap(picture)
	} else {
		p.bitmap.Update(picture)
	}
	p.frameSeq, p.frameW, p.frameH = seq, w, h
}

func (a *App) computerPanelHeader(c *ui.Context, perms computer.Permissions) {
	t := c.Theme()
	p := &a.computer
	ui.Row(c).Gap(4).Padding(8, 12).AlignItems(ui.Center).Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		a.computerWindowPicker(c)
		iconButton(c, iconRefresh, "refresh computer windows", "刷新窗口列表", p.loading, a.computerRefresh)
		if !p.unavailable {
			if !perms.ScreenCapture {
				iconButtonTinted(c, iconAlert, "screen recording permission",
					"缺少屏幕录制权限；点击打开系统设置", t.Danger, false, func() {
						a.openComputerSettings("Privacy_ScreenCapture")
					})
			}
			if !perms.Accessibility {
				iconButtonTinted(c, iconAlert, "accessibility permission",
					"缺少辅助功能权限，无法转发键盘和鼠标；点击打开系统设置", t.Danger, false, func() {
						a.openComputerSettings("Privacy_Accessibility")
					})
			}
		}
		if p.mirroring || p.wantID != 0 {
			iconButton(c, iconStop, "stop computer mirror", "停止镜像", false, a.stopComputerMirror)
		}
		iconButton(c, iconEsc, "close computer", "收起检查器", false, a.toggleGitPanel)
	})
}

func (a *App) computerWindowPicker(c *ui.Context) {
	p := &a.computer
	var current computer.Window
	mirrored := false
	if manager := a.computerManagerIfAny(); manager != nil {
		current, mirrored = manager.Window()
	}
	choice := ""
	if mirrored {
		choice = strconv.FormatUint(uint64(current.ID), 10)
	}
	sel := ui.SelectBase(c, &choice)
	label := "选择窗口"
	if mirrored {
		label = computerWindowLabel(current)
	}
	sel.Trigger.Label("computer window picker").Tooltip("选择要镜像的窗口").
		Padding(4, 6).MinWidth(0).Grow(1).Children(func() {
		ui.Text(c, label).FontSize(12).SingleLine().MinWidth(0).Grow(1)
	})
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Background(c.Theme().Surface).Border(0.5, c.Theme().Border).MaxHeight(320)
		if len(p.windows) == 0 {
			ui.Text(c, "没有可镜像的窗口").FontSize(12).Padding(6, 8)
			return
		}
		ui.Scroll(c).MaxHeight(300).Children(func() {
			for _, w := range p.windows {
				id := strconv.FormatUint(uint64(w.ID), 10)
				sel.Item(id).Padding(4, 6).Label("computer window " + id).
					Tooltip(fmt.Sprintf("%s · %d×%d", computerWindowLabel(w), int(w.W), int(w.H))).
					Children(func() {
						ui.Text(c, computerWindowLabel(w)).FontSize(12).SingleLine()
					})
			}
		})
	})
	if sel.Trigger.Changed() {
		id, err := strconv.ParseUint(choice, 10, 32)
		if err == nil {
			a.computerSelectWindow(uint32(id))
		}
	}
}

func (a *App) computerPanelBody(c *ui.Context) {
	p := &a.computer
	if p.unavailable {
		a.computerEmptyState(c, "电脑控制不可用", p.err)
		return
	}
	ui.Column(c).Grow(1).MinHeight(0).Children(func() {
		if p.err != "" {
			a.computerNotice(c, p.err, a.computerRefresh)
		}
		if p.mirrorErr != "" {
			a.computerNotice(c, p.mirrorErr, nil)
		}
		if !p.mirroring {
			a.computerEmptyState(c, "选择一个窗口开始镜像", "")
			return
		}
		if p.inputErr != "" {
			a.computerNotice(c, p.inputErr, nil)
		}
		if p.bitmap == nil {
			t := c.Theme()
			ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
				a.spinner(c, "computer mirror", t.TextMuted)
				ui.Text(c, "等待画面…").FontSize(12).TextColor(t.TextMuted)
			})
			return
		}
		view := ui.Box(c).Fill().Clip().Background(ui.RGBA(0, 0, 0, 1)).
			Focusable().Label("computer mirror")
		view.HandleInput(func(ev ui.InputEvent) bool { return a.computerInput(ev) })
		view.Draw(func(painter *ui.Painter, r ui.Rect) {
			fit := computerFitRect(r.W, r.H, p.frameW, p.frameH)
			p.view = fit
			painter.Image(p.bitmap, ui.Rect{X: r.X + fit.X, Y: r.Y + fit.Y, W: fit.W, H: fit.H}, ui.Contain)
		})
	})
}

// computerInput maps pointer events through the letterboxed picture and
// keys to their macOS key codes.
func (a *App) computerInput(ev ui.InputEvent) bool {
	p := &a.computer
	manager := a.computerManagerIfAny()
	if !p.mirroring || manager == nil {
		return false
	}
	ctx := a.computerContext()
	switch ev.Kind {
	case ui.InputPointerDown:
		x, y, ok := computerNormalizedPoint(p.view, ev.X, ev.Y)
		if !ok {
			return false
		}
		button := "left"
		switch ev.Button {
		case 1:
			button = "right"
		case 2:
			button = "middle"
		}
		return a.computerInputDone(manager.Click(ctx, x, y, button, max(1, ev.Clicks)))
	case ui.InputScroll:
		if _, _, ok := computerNormalizedPoint(p.view, ev.X, ev.Y); !ok {
			return false
		}
		dx := float64(ev.DX) / float64(p.view.W)
		dy := float64(ev.DY) / float64(p.view.H)
		return a.computerInputDone(manager.Scroll(ctx, dx, dy))
	case ui.InputKeyDown:
		code, ok := computerKeyCode(ev.Key)
		if !ok {
			return false
		}
		return a.computerInputDone(manager.Keys(ctx, code, computerModNames(ev.Mods), ""))
	case ui.InputText:
		if strings.TrimFunc(ev.Text, func(r rune) bool { return r < 0x20 || r == 0x7f }) == "" {
			return false
		}
		return a.computerInputDone(manager.Type(ctx, ev.Text, false))
	}
	return false
}

func (a *App) computerInputDone(err error) bool {
	if err != nil {
		a.computer.inputErr = err.Error()
	} else {
		a.computer.inputErr = ""
	}
	return true
}

func (a *App) computerEmptyState(c *ui.Context, text, tip string) {
	t := c.Theme()
	ui.Column(c).Grow(1).Center().Gap(8).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(26).TextColor(t.TextMuted).
			Label("no computer window").Tooltip(tip)
		ui.Text(c, text).FontSize(12).TextColor(t.TextMuted).Tooltip(tip)
	})
}

func (a *App) computerNotice(c *ui.Context, text string, retry func()) {
	t := c.Theme()
	ui.Row(c).Gap(6).Padding(6, 12).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger)
		ui.Text(c, text).FontSize(12).TextColor(t.Danger).
			SingleLine().MinWidth(0).Grow(1).Tooltip(text)
		if retry != nil {
			if ui.Button(c, "重试").FontSize(11).Padding(3, 8).Label("retry computer windows").Clicked() {
				retry()
			}
		}
	})
}

func (a *App) openComputerSettings(pane string) {
	if err := computerOpenSettings(pane); err != nil {
		a.computer.mirrorErr = "无法打开系统设置：" + err.Error()
	}
}

// computerFitRect is the letterboxed picture inside a box of width×height.
func computerFitRect(width, height float32, frameW, frameH int) ui.Rect {
	if width <= 0 || height <= 0 || frameW <= 0 || frameH <= 0 {
		return ui.Rect{W: max(0, width), H: max(0, height)}
	}
	scale := min(width/float32(frameW), height/float32(frameH))
	w, h := float32(frameW)*scale, float32(frameH)*scale
	return ui.Rect{X: (width - w) / 2, Y: (height - h) / 2, W: w, H: h}
}

// computerNormalizedPoint maps a point in the mirror box to the captured
// window, or reports that the point is on the letterbox.
func computerNormalizedPoint(view ui.Rect, x, y float32) (float64, float64, bool) {
	if view.W <= 0 || view.H <= 0 {
		return 0, 0, false
	}
	if x < view.X || y < view.Y || x >= view.X+view.W || y >= view.Y+view.H {
		return 0, 0, false
	}
	return float64((x - view.X) / view.W), float64((y - view.Y) / view.H), true
}

// computerKeyCode translates the keys the mirror forwards to macOS virtual
// key codes.
func computerKeyCode(key ui.Key) (int, bool) {
	switch key {
	case ui.KeyEnter:
		return 36, true
	case ui.KeyEscape:
		return 53, true
	case ui.KeyTab:
		return 48, true
	case ui.KeyBackspace:
		return 51, true
	case ui.KeyDelete:
		return 117, true
	case ui.KeyLeft:
		return 123, true
	case ui.KeyRight:
		return 124, true
	case ui.KeyDown:
		return 125, true
	case ui.KeyUp:
		return 126, true
	}
	return 0, false
}

// computerModNames names the modifiers as macOS does.
func computerModNames(mods ui.Modifiers) []string {
	var names []string
	if mods&ui.Ctrl != 0 {
		names = append(names, "control")
	}
	if mods&ui.Alt != 0 {
		names = append(names, "option")
	}
	if mods&ui.Shift != 0 {
		names = append(names, "shift")
	}
	if mods&ui.Super != 0 {
		names = append(names, "command")
	}
	return names
}

func computerWindowLabel(w computer.Window) string {
	owner, name := strings.TrimSpace(w.Owner), strings.TrimSpace(w.Name)
	switch {
	case owner != "" && name != "":
		return owner + " · " + name
	case name != "":
		return name
	case owner != "":
		return owner
	default:
		return fmt.Sprintf("窗口 %d", w.ID)
	}
}
