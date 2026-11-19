package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"os/exec"
	"runtime"
	"sort"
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
	// computerStaleAfter is how long a mirror may show its last frame
	// before the panel says the picture stopped.
	computerStaleAfter = 3 * time.Second

	// computerMaxZoom is how far the mirror's picture enlarges; 1 is the
	// fitted view it starts at.
	computerMaxZoom = 8
	// computerPanSlop is how far the pointer moves with the primary button
	// held before the press becomes a pan instead of a click.
	computerPanSlop float32 = 3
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
	// mobileMirror says a phone is watching the shared mirror. Leaving the
	// computer tab then only clears this panel's drawing; the capture (and
	// the phone's picture) continues. The last phone to leave releases the
	// capture when this panel is not showing it.
	mobileMirror bool
	// wantID is the window the panel asked to mirror last, or zero. A
	// late Mirror answer clears its capture only when it is no longer the
	// wanted one, so an older answer cannot stop a newer mirror.
	wantID uint32
	// ownerChatID is the chat whose agent or person chose the shared
	// mirror. An empty owner belongs to the phone or an old path and the
	// next chat that opens the tab may claim it.
	ownerChatID string

	frameSeq uint64
	// lastFrame is when a new picture last arrived, so the panel can tell
	// a quiet window from a stopped capture.
	lastFrame time.Time
	bitmap    *ui.Bitmap
	computerViewport

	// goAsync and post are test seams. Production leaves them nil and uses
	// a goroutine and App.submit.
	goAsync func(func())
	post    func(func())

	// remote is the Computer tab of a remote chat (spec 11.2): the windows,
	// permissions and picture come from the chat's host over the live link.
	// It shares this panel's slot but none of the local capture's state.
	remote remoteComputerState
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
	// Computer is a live view of the chat's host; a remote chat has no
	// local capture to refresh.
	if a.chatIsRemote(a.active()) {
		return
	}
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

// computerSelectWindow mirrors windowID for the active chat. The previous
// picture is dropped immediately so the old window is never shown under the
// new title.
func (a *App) computerSelectWindow(windowID uint32) {
	a.computerSelectWindowFor(a.activeChatID, windowID)
}

// computerSelectWindowFor mirrors windowID for chatID and gives that chat
// ownership of the shared capture. A background chat's agent uses its own
// id; every desktop picker click uses the active chat.
func (a *App) computerSelectWindowFor(chatID string, windowID uint32) {
	a.computer.ownerChatID = chatID
	a.selectComputerWindow(windowID)
}

func (a *App) selectComputerWindow(windowID uint32) {
	p := &a.computer
	p.mirrorReq++
	request := p.mirrorReq
	p.wantID = windowID
	p.mirroring = false
	p.mirrorErr = ""
	p.inputErr = ""
	p.frameSeq = 0
	p.frameW, p.frameH = 0, 0
	p.lastFrame = time.Time{}
	p.bitmap = nil
	p.view = ui.Rect{}
	p.viewBox = ui.Rect{}
	a.computerResetView()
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

// clearComputerPicture drops this panel's copy of the picture. It never
// touches the manager, so a phone's stream is unaffected.
func (a *App) clearComputerPicture() {
	p := &a.computer
	p.frameSeq = 0
	p.lastFrame = time.Time{}
	p.bitmap = nil
	p.reset()
}

// computerResetView returns the mirror to the fitted view: 1x, centered,
// with no press in flight.
func (a *App) computerResetView() {
	a.computer.resetView()
}

// computerPanelOwnedByActive reports whether the active chat may show and
// drive the shared mirror. An empty owner belongs to a phone or an old path;
// the panel claims it on adoption.
func (a *App) computerPanelOwnedByActive() bool {
	owner := a.computer.ownerChatID
	return owner == "" || owner == a.activeChatID
}

// computerPanelShowingMirror reports whether the inspector is open on the
// Computer tab and displaying the shared mirror for the active chat. While
// it is true, a phone leaving must not release the capture.
func (a *App) computerPanelShowingMirror() bool {
	return a.git.open && a.inspector.tab == inspectorComputer &&
		a.computer.mirroring && a.computerPanelOwnedByActive()
}

// leaveComputerPanel is called when the tab or column stops showing the
// Computer tab. The owner's capture keeps running; a panel that is not the
// owner only drops its own drawing.
func (a *App) leaveComputerPanel() {
	if a.chatIsRemote(a.active()) {
		// A remote host must never keep watching a window for a tab that is
		// no longer drawn; reopening resumes with a fresh list and watch.
		// The local mirror below still stops: a chat can switch to a remote
		// host with a capture from its local phase still running.
		a.pauseRemoteComputer()
	}
	if !a.computerPanelOwnedByActive() {
		a.computer.mirroring = false
		a.clearComputerPicture()
		return
	}
	a.hideComputerPanel()
}

// closeComputerPanel is the explicit column close. Another chat's mirror
// keeps capturing and keeps its window list; only the owner's panel is
// reset along with the column.
func (a *App) closeComputerPanel() {
	if a.chatIsRemote(a.active()) {
		a.pauseRemoteComputer()
	}
	if !a.computerPanelOwnedByActive() {
		a.computer.mirroring = false
		a.clearComputerPicture()
		return
	}
	a.resetComputer()
}

// hideComputerPanel is called when the inspector closes or leaves the
// Computer tab. A phone's watch keeps the capture alive; without one the
// panel releases it exactly as before.
func (a *App) hideComputerPanel() {
	if a.computer.mobileMirror {
		a.computer.mirroring = false
		a.computer.ownerChatID = ""
		a.clearComputerPicture()
		return
	}
	a.stopComputerMirror()
}

// stopComputerMirror stops capture and clears the picture. Leaving the tab
// or pressing Stop uses it.
func (a *App) stopComputerMirror() {
	p := &a.computer
	p.mirrorReq++
	p.wantID = 0
	p.mirroring = false
	p.ownerChatID = ""
	p.mirrorErr = ""
	p.inputErr = ""
	a.clearComputerPicture()
	if manager := a.computerManagerIfAny(); manager != nil {
		manager.ClearMirror()
	}
}

// resetComputer drops everything the tab holds when the inspector closes.
func (a *App) resetComputer() {
	a.hideComputerPanel()
	p := &a.computer
	p.listReq++
	p.windows = nil
	p.loading = false
	p.err = ""
	p.unavailable = false
}

// stopComputer ends the manager's lifetime when the app exits.
func (a *App) stopComputer() {
	a.stopRemoteComputer()
	a.mobileComputer.stopStream()
	a.resetComputer()
	if manager := a.computerManagerIfAny(); manager != nil {
		manager.Stop()
	}
}

func (a *App) computerPanelView(c *ui.Context) {
	if a.chatIsRemote(a.active()) {
		// A remote chat's Computer tab is a view of the host's window, not
		// this Mac's; it must not touch the local capture at all.
		a.remoteComputerPanelView(c)
		return
	}
	a.stopRemoteComputer()
	a.computerAdoptSharedMirror()
	a.computerSyncFrame()
	perms, _ := a.computerManager().Status()
	a.computerPanelHeader(c)
	a.computerPanelBody(c, perms)
	switch {
	case a.computer.mirroring:
		c.After(computerFramePoll)
	case !a.computer.unavailable && (!perms.ScreenCapture || !perms.Accessibility):
		// Permissions can be granted in System Settings while this tab
		// stays open, so the warning icons clear on their own.
		c.After(computerPermissionPoll)
	}
}

// computerAdoptSharedMirror shows the manager's mirror when the tab opens on
// one a phone or the MCP tool started, or one that kept running while the
// tab was elsewhere. The manager is the one owner of the capture; the panel
// only displays it.
func (a *App) computerAdoptSharedMirror() {
	p := &a.computer
	if p.mirroring || !a.computerPanelOwnedByActive() {
		return
	}
	manager := a.computerManagerIfAny()
	if manager == nil {
		return
	}
	if window, ok := manager.Window(); ok {
		p.mirroring = true
		p.wantID = window.ID
		if p.ownerChatID == "" {
			p.ownerChatID = a.activeChatID
		}
	}
}

// computerSyncFrame hands the newest captured picture to the GPU. A new
// Bitmap is made once and updated in place, so frames reuse one texture, and
// the NV12 planes upload as they are.
func (a *App) computerSyncFrame() {
	p := &a.computer
	if !a.computerPanelOwnedByActive() {
		return
	}
	manager := a.computerManagerIfAny()
	if !p.mirroring || manager == nil {
		return
	}
	if _, ok := manager.Window(); !ok {
		// The window closed (or the manager released it): the last picture
		// would otherwise stay under a dead mirror.
		p.mirroring = false
		p.wantID = 0
		p.ownerChatID = ""
		p.mirrorErr = "窗口已关闭，镜像已停止"
		a.clearComputerPicture()
		return
	}
	frame, ok := manager.LatestFrame()
	if !ok || frame.Seq == p.frameSeq {
		return
	}
	picture := &ui.YUVImage{
		Format:  ui.NV12,
		Width:   frame.W,
		Height:  frame.H,
		Planes:  [3][]byte{frame.Y, frame.UV},
		Strides: [3]int{frame.YStride, frame.UVStride},
		Matrix:  ui.BT709,
	}
	if p.bitmap == nil {
		// UpdateYUV needs a bitmap to update, and NewBitmap takes a picture;
		// this placeholder is replaced by the first frame.
		p.bitmap = ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1)))
	}
	p.bitmap.UpdateYUV(picture)
	p.frameSeq, p.frameW, p.frameH = frame.Seq, frame.W, frame.H
	p.lastFrame = time.Now()
}

// computerMirrorStale reports that the mirror has a picture but no new
// frame arrived for computerStaleAfter.
func (a *App) computerMirrorStale() bool {
	p := &a.computer
	return p.mirroring && p.bitmap != nil && !p.lastFrame.IsZero() &&
		time.Since(p.lastFrame) > computerStaleAfter
}

// restartComputerMirror asks for the same window again, or lists windows
// when the capture no longer holds one.
func (a *App) restartComputerMirror() {
	p := &a.computer
	id := p.wantID
	if id == 0 {
		if manager := a.computerManagerIfAny(); manager != nil {
			if window, ok := manager.Window(); ok {
				id = window.ID
			}
		}
	}
	if id == 0 {
		a.computerRefresh()
		return
	}
	a.computerSelectWindow(id)
}

// computerPanelHeader is the tab's calm toolbar: the window picker reads as
// an address field, then the three quiet 26px controls.
func (a *App) computerPanelHeader(c *ui.Context) {
	t := c.Theme()
	p := &a.computer
	ui.Row(c).Label("computer panel header").Gap(4).Height(inspectorHeaderHeight).Padding(0, 10).
		AlignItems(ui.Center).Shrink(0).
		BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		a.computerWindowPicker(c)
		computerToolbarButton(c, iconRefresh, "refresh computer windows", "刷新窗口列表", p.loading, a.computerRefresh)
		if (p.mirroring || p.wantID != 0) && a.computerPanelOwnedByActive() {
			computerToolbarButton(c, iconStop, "stop computer mirror", "停止镜像", false, a.stopComputerMirror)
		}
		computerToolbarButton(c, iconEsc, "close computer", "收起检查器", false, a.toggleGitPanel)
	})
}

// computerToolbarButton is one 26px icon control of the head, quiet until
// the pointer is over it.
func computerToolbarButton(c *ui.Context, ic *ui.SVG, label, tip string, disabled bool, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(26).Height(26).Radius(6).Label(label).Tooltip(tip).
		Disabled(disabled).Children(func() {
		ui.Icon(c, ic).FontSize(13).TextColor(t.TextMuted)
	})
	if disabled {
		b.Opacity(0.35)
	} else if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

func (a *App) computerWindowPicker(c *ui.Context) {
	t := c.Theme()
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
	label := "选择窗口"
	color := t.TextMuted
	if mirrored {
		label = computerWindowLabel(current)
		color = t.Text
	}
	sel := ui.SelectBase(c, &choice)
	sel.Trigger.Label("computer window picker").Tooltip("选择要镜像的窗口").
		Height(28).Gap(7).Padding(0, 8).Radius(7).MinWidth(0).Grow(1).
		Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border).
		Children(func() {
			ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted)
			ui.Text(c, label).FontSize(textSize(textInterface, 0)).TextColor(color).SingleLine().MinWidth(0).Grow(1)
			ui.Icon(c, iconDown).FontSize(11).TextColor(t.TextMuted)
		})
	if sel.Open() {
		sel.Trigger.BorderColor(t.Accent)
	}
	sel.Popup(func(panel ui.Element) {
		panel.Padding(4).Background(raisedSurface(t)).Radius(7).
			Border(0.5, t.Border).MaxHeight(320)
		windows := computerVisibleWindows(p.windows)
		if len(windows) == 0 {
			ui.Text(c, "没有可镜像的窗口").FontSize(textSize(textInterface, 0)).Padding(6, 8)
			return
		}
		ui.Scroll(c).MaxHeight(300).Children(func() {
			for _, w := range windows {
				id := strconv.FormatUint(uint64(w.ID), 10)
				sel.Item(id).Padding(4, 6).Gap(4).Label("computer window " + id).
					Tooltip(fmt.Sprintf("%s · %d×%d", computerWindowLabel(w), int(w.W), int(w.H))).
					Children(func() {
						ui.Text(c, computerWindowLabel(w)).FontSize(textSize(textInterface, 0)).SingleLine()
						if !w.OnScreen {
							ui.Text(c, "· 不可见").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).SingleLine()
						}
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

func (a *App) computerPanelBody(c *ui.Context, perms computer.Permissions) {
	p := &a.computer
	if p.unavailable {
		a.computerEmptyState(c, "电脑控制不可用", "此构建不包含原生窗口捕获。", p.err)
		return
	}
	ui.Column(c).Label("computer panel body").Grow(1).MinHeight(0).Children(func() {
		a.computerPermissionRow(c, perms)
		if p.err != "" {
			a.computerNotice(c, p.err, a.computerRefresh)
		}
		if owner := a.computerOtherOwnerLabel(); owner != "" {
			a.computerOwnerNotice(c, owner)
			a.computerEmptyState(c, "当前会话没有镜像", "从上方选择窗口会把镜像切换到当前会话", "")
			return
		}
		if p.mirrorErr != "" {
			a.computerNotice(c, p.mirrorErr, nil)
		}
		if !p.mirroring {
			a.computerEmptyState(c, "选择一个窗口开始镜像", "在此选择窗口，或让 agent 选择", "")
			return
		}
		if p.inputErr != "" {
			a.computerNotice(c, p.inputErr, nil)
		}
		a.computerMirror(c)
	})
}

// computerPermissionRow is the body's one quiet warning: it names the grants
// that are missing and opens each one in System Settings. It sits in the body
// so the head stays a toolbar, and it disappears on its own once the grants
// arrive.
func (a *App) computerPermissionRow(c *ui.Context, perms computer.Permissions) {
	if perms.ScreenCapture && perms.Accessibility {
		return
	}
	t := c.Theme()
	missing := "缺少屏幕录制与辅助功能权限"
	switch {
	case perms.Accessibility:
		missing = "缺少屏幕录制权限"
	case perms.ScreenCapture:
		missing = "缺少辅助功能权限"
	}
	ui.Row(c).Label("computer permissions").Gap(8).Padding(8, 12).Shrink(0).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Warning).Shrink(0).
			Tooltip("镜像与键鼠转发需要这些权限；授权后会自动消失")
		ui.Text(c, missing).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1).Tooltip(missing)
		if !perms.ScreenCapture {
			computerPermissionLink(c, "screen recording permission", "屏幕录制",
				"打开系统设置的屏幕录制权限", func() {
					a.openComputerSettings("Privacy_ScreenCapture")
				})
		}
		if !perms.Accessibility {
			computerPermissionLink(c, "accessibility permission", "辅助功能",
				"打开系统设置的辅助功能权限", func() {
					a.openComputerSettings("Privacy_Accessibility")
				})
		}
	})
}

// computerPermissionLink is the row's quiet action: the visible Chinese name
// of the pane, while label keeps the permission's stable identity.
func computerPermissionLink(c *ui.Context, label, text, tip string, open func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Padding(2, 4).Radius(5).Label(label).Tooltip(tip).Children(func() {
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Accent).SingleLine()
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		open()
	}
}

// computerMirror frames the captured picture on black: the picture keeps its
// aspect ratio and the black around it is the letterbox that swallows input.
// The zoom capsule sits over the picture's lower right corner.
func (a *App) computerMirror(c *ui.Context) {
	p := &a.computer
	t := c.Theme()
	ui.Column(c).Grow(1).MinHeight(0).Padding(8).Children(func() {
		area := ui.Box(c).Fill()
		area.Children(func() {
			view := ui.Box(c).Fill().Clip().Radius(6).Background(ui.RGBA(0, 0, 0, 1)).
				BorderWidth(0.5).BorderColor(t.Border).Focusable().Label("computer mirror")
			view.HandleInput(func(ev ui.InputEvent) bool { return a.computerInput(ev) })
			if p.zoom > 1 {
				if p.drag {
					view.Cursor(ui.CursorGrabbing)
				} else {
					view.Cursor(ui.CursorGrab)
				}
			}
			if p.bitmap == nil {
				view.Children(func() {
					ui.Column(c).Fill().Center().Gap(8).Children(func() {
						ink := ui.RGBA(235, 235, 238, 0.7)
						a.spinner(c, "computer mirror", ink)
						ui.Text(c, "等待画面…").FontSize(textSize(textInterface, 0)).TextColor(ink)
					})
				})
				return
			}
			if p.zoom <= 0 {
				p.zoom = 1
			}
			view.Draw(func(painter *ui.Painter, r ui.Rect) {
				p.viewBox = ui.Rect{W: r.W, H: r.H}
				p.computerConstrain(r.W, r.H)
				picture := p.computerPictureRect(r.W, r.H)
				p.view = picture
				painter.Clip(r, 6, func() {
					painter.Image(p.bitmap, ui.Rect{X: r.X + picture.X, Y: r.Y + picture.Y,
						W: picture.W, H: picture.H}, ui.Contain)
				})
			})
			if a.computerMirrorStale() {
				a.computerStoppedOverlay(c)
			} else {
				a.computerLiveBadge(c)
				a.computerZoomControl(c)
			}
		})
	})
}

// computerLiveBadge is the small "实时" mark over the picture, so a still
// window is never mistaken for a frozen capture.
func (a *App) computerLiveBadge(c *ui.Context) {
	t := c.Theme()
	ui.Row(c).Absolute().Top(9).Left(9).Height(20).Padding(0, 7).Gap(5).Radius(10).
		AlignItems(ui.Center).Background(ui.RGBA(0, 0, 0, 0.55)).
		BorderWidth(0.5).BorderColor(ui.RGBA(255, 255, 255, 0.18)).IgnoreInput(true).
		Children(func() {
			ui.Box(c).Width(6).Height(6).Radius(3).Background(t.Success)
			ui.Text(c, "实时").FontSize(textSize(textInterface, -1)).TextColor(ui.RGBA(235, 235, 238, 0.9))
		})
}

// computerStoppedOverlay covers a mirror whose frames stopped and offers a
// restart, instead of leaving the last frame looking live.
func (a *App) computerStoppedOverlay(c *ui.Context) {
	t := c.Theme()
	ui.Column(c).Absolute().Top(0).Left(0).Right(0).Bottom(0).Center().Gap(8).
		Background(ui.RGBA(0, 0, 0, 0.55)).Children(func() {
		ui.Icon(c, iconAlert).FontSize(22).TextColor(t.Warning)
		ui.Text(c, "画面已停止").FontSize(textSize(textInterface, 1)).TextColor(ui.RGBA(235, 235, 238, 0.95))
		b := ui.ButtonBase(c).Padding(4, 12).Radius(6).Label("restart computer mirror").
			Tooltip("重新连接这个窗口").Children(func() {
			ui.Text(c, "重新开始").FontSize(textSize(textInterface, 0)).TextColor(t.Text)
		})
		b.Background(raisedSurface(t)).BorderWidth(0.5).BorderColor(t.Border)
		if b.Hovered() {
			b.Background(t.SurfaceHover)
		}
		if b.Clicked() {
			a.restartComputerMirror()
		}
	})
}

// computerZoomControl is the quiet capsule over the picture's lower right
// corner: zoom out, the percentage, which resets to the fitted view, and
// zoom in. It is not built inside the mirror view, so its clicks never
// reach the mirrored window.
func (a *App) computerZoomControl(c *ui.Context) {
	p := &a.computer
	t := c.Theme()
	ui.Row(c).Absolute().Bottom(9).Right(9).Gap(1).Padding(2).Radius(11).
		AlignItems(ui.Center).Height(22).Background(raisedSurface(t)).
		BorderWidth(0.5).BorderColor(t.Border).Children(func() {
		computerZoomButton(c, iconMinus, "computer zoom out", "缩小", func() {
			a.computerZoomBy(1 / 1.25)
		})
		percent := ui.ButtonBase(c).Height(18).MinWidth(38).Padding(0, 2).Radius(6).
			Label("computer zoom reset").Tooltip("适应窗口").Children(func() {
			ui.Text(c, fmt.Sprintf("%d%%", int(math.Round(float64(p.zoom)*100)))).
				FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted)
		})
		if percent.Hovered() {
			percent.Background(t.SurfaceHover)
		}
		if percent.Clicked() {
			a.computerResetView()
		}
		computerZoomButton(c, iconPlus, "computer zoom in", "放大", func() {
			a.computerZoomBy(1.25)
		})
	})
}

// computerZoomButton is one quiet glyph of the zoom capsule.
func computerZoomButton(c *ui.Context, ic *ui.SVG, label, tip string, fn func()) {
	t := c.Theme()
	b := ui.ButtonBase(c).Width(18).Height(18).Radius(5).Label(label).Tooltip(tip).Children(func() {
		ui.Icon(c, ic).FontSize(10).TextColor(t.TextMuted)
	})
	if b.Hovered() {
		b.Background(t.SurfaceHover)
	}
	if b.Clicked() {
		fn()
	}
}

// computerZoomBy zooms about the picture's center, as the capsule's + and −
// do, clamps the pan to the edges, and leaves the fitted view exactly when
// the factor takes it back to 1.
func (a *App) computerZoomBy(factor float32) {
	p := &a.computer
	if p.viewBox.W <= 0 || p.viewBox.H <= 0 {
		return
	}
	w, h := p.viewBox.W, p.viewBox.H
	p.computerZoomAt(w, h, w/2, h/2, factor)
	if p.zoom <= 1 {
		p.zoom, p.panX, p.panY = 1, 0, 0
	}
}

// computerInput maps pointer events through the zoomed, panned picture and
// keys to their macOS key codes. Pinches and Command scrolls zoom here,
// without reaching the mirrored window; a plain scroll and a click inside
// the picture go through.
func (a *App) computerInput(ev ui.InputEvent) bool {
	p := &a.computer
	if !a.computerPanelShowingMirror() {
		return false
	}
	manager := a.computerManagerIfAny()
	if !p.mirroring || manager == nil {
		return false
	}
	// A stopped picture would send input to a window the panel can no
	// longer see; the overlay's restart is the only action then.
	if a.computerMirrorStale() {
		return true
	}
	ctx := a.computerContext()
	switch ev.Kind {
	case ui.InputZoom:
		if p.viewBox.W <= 0 || p.viewBox.H <= 0 {
			return false
		}
		p.computerZoomAt(p.viewBox.W, p.viewBox.H, ev.X, ev.Y, ev.Scale)
		return true
	case ui.InputScroll:
		if ev.Mods&ui.Super != 0 {
			if p.viewBox.W <= 0 || p.viewBox.H <= 0 {
				return false
			}
			factor := float32(1)
			if ev.Precise {
				factor = float32(math.Exp(float64(min(120, max(-120, -ev.DY))) * 0.01))
			} else if ev.DY < 0 {
				factor = 1.25
			} else if ev.DY > 0 {
				factor = 0.8
			}
			p.computerZoomAt(p.viewBox.W, p.viewBox.H, ev.X, ev.Y, factor)
			return true
		}
		if !computerPointInBox(p.viewBox, ev.X, ev.Y) {
			return false
		}
		picture := p.computerInputPicture()
		if _, _, ok := computerNormalizedPoint(picture, ev.X, ev.Y); !ok {
			return false
		}
		dx := float64(ev.DX) / float64(picture.W)
		dy := float64(ev.DY) / float64(picture.H)
		return a.computerInputDone(manager.Scroll(ctx, dx, dy))
	case ui.InputPointerDown:
		if ev.Button == 0 && p.zoom > 1 && p.viewBox.W > 0 && p.viewBox.H > 0 {
			p.drag, p.dragMoved = true, false
			p.dragButton, p.dragClicks = ev.Button, max(1, ev.Clicks)
			p.downX, p.downY = ev.X, ev.Y
			p.lastX, p.lastY = ev.X, ev.Y
			return true
		}
		x, y, ok := computerNormalizedPoint(p.computerInputPicture(), ev.X, ev.Y)
		if !ok {
			return false
		}
		return a.computerInputDone(manager.Click(ctx, x, y, computerButtonName(ev.Button), max(1, ev.Clicks)))
	case ui.InputPointerMove:
		if !p.drag {
			return false
		}
		if !p.dragMoved {
			if max(ev.X-p.downX, p.downX-ev.X) <= computerPanSlop &&
				max(ev.Y-p.downY, p.downY-ev.Y) <= computerPanSlop {
				return true
			}
			p.dragMoved = true
			p.lastX, p.lastY = p.downX, p.downY
		}
		p.panX += ev.X - p.lastX
		p.panY += ev.Y - p.lastY
		p.lastX, p.lastY = ev.X, ev.Y
		p.computerConstrain(p.viewBox.W, p.viewBox.H)
		return true
	case ui.InputPointerUp:
		if !p.drag || ev.Button != p.dragButton {
			return false
		}
		moved := p.dragMoved
		button, clicks := p.dragButton, p.dragClicks
		p.drag, p.dragMoved = false, false
		p.dragButton, p.dragClicks = 0, 0
		if ev.Canceled || moved {
			return true
		}
		x, y, ok := computerNormalizedPoint(p.computerInputPicture(), p.downX, p.downY)
		if !ok {
			return true
		}
		return a.computerInputDone(manager.Click(ctx, x, y, computerButtonName(button), clicks))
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

func computerButtonName(button int) string {
	switch button {
	case 1:
		return "right"
	case 2:
		return "middle"
	}
	return "left"
}

func (a *App) computerInputDone(err error) bool {
	if err != nil {
		a.computer.inputErr = err.Error()
	} else {
		a.computer.inputErr = ""
	}
	return true
}

func (a *App) computerEmptyState(c *ui.Context, title, hint, tip string) {
	t := c.Theme()
	ui.Column(c).Label("computer empty state").Grow(1).Center().Gap(6).Padding(0, 24).
		Children(func() {
			ui.Icon(c, iconMonitor).FontSize(28).TextColor(t.TextMuted).
				Label("no computer window").Tooltip(tip)
			ui.Text(c, title).FontSize(textSize(textInterface, 1)).TextColor(t.Text).Tooltip(tip)
			if hint != "" {
				ui.Text(c, hint).FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).Tooltip(tip)
			}
		})
}

// computerOtherOwnerLabel names the chat that owns the running mirror when
// the active chat is not it. An empty string means the active chat may show
// the mirror.
func (a *App) computerOtherOwnerLabel() string {
	owner := a.computer.ownerChatID
	if owner == "" || owner == a.activeChatID {
		return ""
	}
	// An owner without a running capture is not "mirroring": a failed or
	// unfinished Mirror must fall through to the normal empty state.
	manager := a.computerManagerIfAny()
	if manager == nil {
		return ""
	}
	if _, ok := manager.Window(); !ok {
		return ""
	}
	if c := a.chatByID(owner); c != nil {
		return sidebarChatTitle(c.meta.Title)
	}
	return "其他会话"
}

// computerOwnerNotice is the quiet line that keeps another chat's capture
// from looking like this chat's own mirror.
func (a *App) computerOwnerNotice(c *ui.Context, title string) {
	t := c.Theme()
	ui.Row(c).Label("computer owner notice").Gap(8).Padding(7, 12).Shrink(0).
		AlignItems(ui.Center).BorderWidth(0, 0, 0.5, 0).BorderColor(t.Border).Children(func() {
		ui.Icon(c, iconMonitor).FontSize(12).TextColor(t.TextMuted).Shrink(0)
		ui.Text(c, "「"+title+"」正在镜像").FontSize(textSize(textInterface, 0)).TextColor(t.TextMuted).
			SingleLine().MinWidth(0).Grow(1).Tooltip("「" + title + "」正在镜像")
	})
}

func (a *App) computerNotice(c *ui.Context, text string, retry func()) {
	t := c.Theme()
	ui.Row(c).Gap(8).Padding(7, 12).AlignItems(ui.Center).Shrink(0).Children(func() {
		ui.Icon(c, iconAlert).FontSize(12).TextColor(t.Danger).Shrink(0)
		ui.Text(c, text).FontSize(textSize(textInterface, 0)).TextColor(t.Danger).
			SingleLine().MinWidth(0).Grow(1).Tooltip(text)
		if retry != nil {
			b := ui.ButtonBase(c).Padding(3, 8).Radius(6).Label("retry computer windows").
				Tooltip("重新列出可镜像的窗口").Children(func() {
				ui.Text(c, "重试").FontSize(textSize(textInterface, 0)).TextColor(t.Danger)
			})
			b.BorderWidth(0.5).BorderColor(t.Border)
			if b.Hovered() {
				b.Background(t.SurfaceHover)
			}
			if b.Clicked() {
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
// window through the picture rect, or reports that the point is outside
// the picture: the letterbox at fit, or beyond the edge when zoomed.
func computerNormalizedPoint(picture ui.Rect, x, y float32) (float64, float64, bool) {
	if picture.W <= 0 || picture.H <= 0 {
		return 0, 0, false
	}
	if x < picture.X || y < picture.Y || x >= picture.X+picture.W || y >= picture.Y+picture.H {
		return 0, 0, false
	}
	return float64((x - picture.X) / picture.W), float64((y - picture.Y) / picture.H), true
}

// computerPointInBox reports whether a point in the mirror's own
// coordinates is inside the mirror box.
func computerPointInBox(box ui.Rect, x, y float32) bool {
	return box.W > 0 && box.H > 0 && x >= 0 && y >= 0 && x < box.W && y < box.H
}

// computerViewport holds the picture's zoom, pan, and drag state for a
// mirrored window. Both the local and remote Computer panels use it so input
// maps through identical geometry while keeping their states separate.
type computerViewport struct {
	frameW, frameH int
	// view is the picture in the mirror box's own coordinates, recorded
	// by the last draw and used to map input: the letterboxed fit at zoom
	// 1, and the zoomed, panned picture after.
	view ui.Rect
	// viewBox is the mirror box's own size, recorded by the last draw so
	// input can zoom and clamp before the next draw.
	viewBox ui.Rect

	// zoom is 1 for the fitted view, up to computerMaxZoom; panX and panY
	// shift the zoomed picture from centered, in the box's DIPs.
	zoom       float32
	panX, panY float32
	// A primary press at zoom > 1 becomes a pan once the pointer passes
	// computerPanSlop; before that it is still a click, forwarded on
	// release from where it pressed.
	drag         bool
	dragMoved    bool
	dragButton   int
	dragClicks   int
	downX, downY float32
	lastX, lastY float32
}

func (v *computerViewport) reset() {
	v.frameW, v.frameH = 0, 0
	v.view, v.viewBox = ui.Rect{}, ui.Rect{}
	v.resetView()
}

func (v *computerViewport) resetView() {
	v.zoom = 1
	v.panX, v.panY = 0, 0
	v.drag, v.dragMoved = false, false
	v.dragButton, v.dragClicks = 0, 0
	v.downX, v.downY = 0, 0
	v.lastX, v.lastY = 0, 0
}

// constrain clamps the pan so no edge of the picture is dragged
// inside the viewport; an axis with no overflow stays centered.
func (v *computerViewport) constrain(w, h float32) {
	if v.zoom <= 0 {
		v.zoom = 1
	}
	fit := computerFitRect(w, h, v.frameW, v.frameH)
	bx, by := max(0, (fit.W*v.zoom-w)/2), max(0, (fit.H*v.zoom-h)/2)
	v.panX = min(bx, max(-bx, v.panX))
	v.panY = min(by, max(-by, v.panY))
}

func (v *computerViewport) computerConstrain(w, h float32) {
	v.constrain(w, h)
}

// zoomAt zooms the picture about the pointer, as image_preview's
// zoomAt does, keeping the pixel beneath it fixed until an edge is reached.
func (v *computerViewport) zoomAt(w, h, x, y, factor float32) {
	if factor <= 0 || math.IsNaN(float64(factor)) || math.IsInf(float64(factor), 0) {
		return
	}
	before := v.zoom
	if before < 1 {
		before = 1
	}
	v.zoom = min(computerMaxZoom, max(1, before*factor))
	ratio := v.zoom / before
	v.panX = (v.panX-(x-w/2))*ratio + x - w/2
	v.panY = (v.panY-(y-h/2))*ratio + y - h/2
	v.constrain(w, h)
}

func (v *computerViewport) computerZoomAt(w, h, x, y, factor float32) {
	v.zoomAt(w, h, x, y, factor)
}

// inputPicture is the picture input maps through now, computed
// from the box's last drawn size so a pan made between frames never maps
// through the previous view.
func (v *computerViewport) inputPicture() ui.Rect {
	if v.viewBox.W > 0 && v.viewBox.H > 0 {
		return v.pictureRect(v.viewBox.W, v.viewBox.H)
	}
	return v.view
}

func (v *computerViewport) computerInputPicture() ui.Rect {
	return v.inputPicture()
}

// pictureRect is the captured picture in the mirror box's own
// coordinates, zoomed about its center and panned.
func (v *computerViewport) pictureRect(w, h float32) ui.Rect {
	fit := computerFitRect(w, h, v.frameW, v.frameH)
	zoom := v.zoom
	if zoom < 1 {
		zoom = 1
	}
	iw, ih := fit.W*zoom, fit.H*zoom
	return ui.Rect{X: (w-iw)/2 + v.panX, Y: (h-ih)/2 + v.panY, W: iw, H: ih}
}

func (v *computerViewport) computerPictureRect(w, h float32) ui.Rect {
	return v.pictureRect(w, h)
}

// computerViewState is the mirror view as an MCP tool sees it: the zoom and
// pan the panel draws, plus the box and frame they apply to. It is captured
// on the UI thread so a tool goroutine never reads panel state.
type computerViewState struct {
	zoom       float32
	panX, panY float32
	boxW, boxH float32
	frameW     int
	frameH     int
}

// computerViewState snapshots the current view. frameW and frameH are the
// newest captured frame, or zero to fall back to the panel's last frame. The
// pan is constrained on a scratch state, so a frame-size change is reflected
// before the next paint without mutating the panel here.
func (p *computerPanelState) computerViewState(frameW, frameH int) computerViewState {
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = p.frameW, p.frameH
	}
	if frameW <= 0 || frameH <= 0 {
		frameW, frameH = 1, 1
	}
	boxW, boxH := p.viewBox.W, p.viewBox.H
	if boxW <= 0 || boxH <= 0 {
		// No draw yet: use the frame's own shape, which is the same
		// fitted view a square box would show.
		boxW, boxH = float32(frameW), float32(frameH)
	}
	view := computerViewState{
		zoom: p.zoom, panX: p.panX, panY: p.panY,
		boxW: boxW, boxH: boxH, frameW: frameW, frameH: frameH,
	}
	if view.zoom < 1 {
		view.zoom = 1
	}
	clamped := computerViewport{frameW: frameW, frameH: frameH, zoom: view.zoom, panX: view.panX, panY: view.panY}
	clamped.constrain(boxW, boxH)
	view.panX, view.panY = clamped.panX, clamped.panY
	return view
}

// computerPictureRect maps this view's picture into its mirror box.
func (v computerViewState) computerPictureRect() ui.Rect {
	vp := computerViewport{frameW: v.frameW, frameH: v.frameH, zoom: v.zoom, panX: v.panX, panY: v.panY}
	return vp.pictureRect(v.boxW, v.boxH)
}

// computerVisibleRect is the part of the full frame visible inside the
// mirror box, normalized 0..1. Inverting computerPictureRect makes the fit
// view the whole frame and a zoomed, panned view its visible crop.
func (v computerViewState) computerVisibleRect() (x, y, w, h float64) {
	picture := v.computerPictureRect()
	if picture.W <= 0 || picture.H <= 0 {
		return 0, 0, 1, 1
	}
	left := min(1, max(0, float64((0-picture.X)/picture.W)))
	right := min(1, max(0, float64((v.boxW-picture.X)/picture.W)))
	top := min(1, max(0, float64((0-picture.Y)/picture.H)))
	bottom := min(1, max(0, float64((v.boxH-picture.Y)/picture.H)))
	if right <= left || bottom <= top {
		return 0, 0, 1, 1
	}
	return left, top, right - left, bottom - top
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

// computerVisibleWindows keeps the windows worth offering in the picker. The
// window server lists every layer-0 window, including menu-bar and tab strips,
// tiny helper panels and hidden untitled helpers, and sometimes the same
// record twice; those are dropped so the picker and the agent see real
// windows. On-screen windows come first, then owner, name and newest id.
func computerVisibleWindows(windows []computer.Window) []computer.Window {
	type record struct {
		pid        int32
		owner      string
		name       string
		x, y, w, h float64
	}
	visible := make([]computer.Window, 0, len(windows))
	seen := make(map[record]bool, len(windows))
	for _, window := range windows {
		if window.W < 40 || window.H < 40 {
			continue
		}
		if !window.OnScreen && strings.TrimSpace(window.Name) == "" {
			continue
		}
		key := record{window.PID, window.Owner, window.Name, window.X, window.Y, window.W, window.H}
		if seen[key] {
			continue
		}
		seen[key] = true
		visible = append(visible, window)
	}
	sort.SliceStable(visible, func(i, j int) bool {
		a, b := visible[i], visible[j]
		if a.OnScreen != b.OnScreen {
			return a.OnScreen
		}
		if ownerA, ownerB := strings.ToLower(a.Owner), strings.ToLower(b.Owner); ownerA != ownerB {
			return ownerA < ownerB
		}
		if nameA, nameB := strings.ToLower(a.Name), strings.ToLower(b.Name); nameA != nameB {
			return nameA < nameB
		}
		return a.ID > b.ID
	})
	return visible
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
