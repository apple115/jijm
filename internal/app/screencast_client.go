package app

import (
	"context"
	"io"
	"sort"
	"strings"
	"time"

	"jijm/internal/iosnative/ioscast"
	"jijm/internal/remote"
	"jijm/internal/screencast"
)

type castPhase string

const (
	castIdle        castPhase = "idle"
	castConnecting  castPhase = "connecting"
	castPlaying     castPhase = "playing"
	castUnavailable castPhase = "unavailable"
	castError       castPhase = "error"
)

type mobileCastState struct {
	phase           castPhase
	hostID          string
	errMsg          string
	canControl      bool
	canType         bool
	locked          bool
	keyboardOpen    bool
	selectedAppName string
	sourceAspect    float64
	pointerX        float64
	pointerY        float64
	camera          castCamera
	pipActive       bool
	pipSupported    bool
	appsOpen        bool
	appsLoading     bool
	appsErr         string
	appsQuery       string
	windows         []screencast.Window
	installedApps   []screencast.App
	keyInput        string

	client *remote.ScreenCastClient
	view   ioscast.CastView
	subs   []io.Closer
	cancel context.CancelFunc
	gen    int
	frames uint64
}

func (a *App) openScreenCast(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		hostID = a.mobilePrimaryHostID()
	}
	if hostID == "" {
		a.notify("尚未连接 Mac 主机", true)
		return
	}
	a.mobileUI.castOpen = true
	a.mobileUI.castHostID = hostID
	a.startScreenCastSession(hostID)
	a.publishUI()
}

func (a *App) closeScreenCast() {
	a.stopScreenCastSession()
	a.mobileUI.castOpen = false
	a.publishUI()
}

func (a *App) ensureCastView() ioscast.CastView {
	st := &a.castClient
	if st.view != nil {
		return st.view
	}
	v, err := ioscast.NewCastView()
	if err != nil {
		return nil
	}
	st.view = v
	st.pipSupported = v.PiPSupported()
	st.subs = append(st.subs, v.OnNeedsKeyFrame(func() {
		a.submit(func() {
			if st.client != nil {
				go func(c *remote.ScreenCastClient) { _ = c.RequestKeyFrame() }(st.client)
			}
		})
	}))
	st.subs = append(st.subs, v.OnPiPChanged(func(active bool, errMsg string) {
		a.submit(func() {
			st.pipActive = active
			if errMsg != "" {
				a.notify("画中画："+errMsg, true)
			}
			a.publishUI()
		})
	}))
	return v
}

func (a *App) stopScreenCastSession() {
	st := &a.castClient
	st.gen++
	if st.cancel != nil {
		st.cancel()
		st.cancel = nil
	}
	if st.client != nil {
		c := st.client
		st.client = nil
		go func() { _ = c.Close() }()
	}
	for _, sub := range st.subs {
		if sub != nil {
			_ = sub.Close()
		}
	}
	st.subs = nil
	if st.view != nil {
		_ = st.view.Close()
		st.view = nil
	}
	st.phase = castIdle
	st.pipActive = false
	st.appsOpen = false
	st.keyboardOpen = false
}

func (a *App) startScreenCastSession(hostID string) {
	a.stopScreenCastSession()
	st := &a.castClient
	st.hostID = hostID
	st.phase = castConnecting
	st.errMsg = ""
	st.frames = 0
	st.locked = false
	st.keyboardOpen = false
	st.selectedAppName = ""
	st.sourceAspect = 1.6
	st.pointerX = 0.5
	st.pointerY = 0.5
	st.camera = newCastCamera()
	gen := st.gen

	if a.remoteHosts == nil {
		st.phase = castUnavailable
		st.errMsg = "远端主机未就绪"
		return
	}
	rec, ok := a.remoteHosts.registry.get(hostID)
	if !ok {
		st.phase = castUnavailable
		st.errMsg = "找不到已配对的主机"
		return
	}
	cfg, err := remoteDialConfig(rec, 8*time.Second)
	if err != nil {
		st.phase = castError
		st.errMsg = err.Error()
		return
	}
	view := a.ensureCastView()
	ctx, cancel := context.WithCancel(context.Background())
	st.cancel = cancel

	totalW, totalH := 390.0, 844.0
	if a.win != nil {
		w, h := a.win.Size()
		if w > 0 && h > 0 {
			totalW, totalH = float64(w), float64(h)
		}
	}
	isPad := totalW >= float64(mobileWideBreakpoint)
	stageW, stageH := totalW, totalH
	if !isPad && totalH > totalW {
		stageW = max(1, totalW-12)
		stageH = max(180, totalH-castPortraitBottomReserve(totalH)-56)
	}
	spec := castAdaptiveVirtualSpec(stageW, stageH, isPad)
	if spec.Width > 0 && spec.Height > 0 {
		st.sourceAspect = float64(spec.Width) / float64(spec.Height)
	}
	req := remote.ScreenCastHello{
		Virtual: &spec,
		Codec:   "h264",
	}

	go func() {
		client, err := remote.DialScreenCast(ctx, cfg, req)
		if err != nil {
			a.submit(func() {
				if st.gen != gen {
					return
				}
				st.phase = castError
				st.errMsg = err.Error()
				a.publishUI()
			})
			return
		}
		a.submit(func() {
			if st.gen != gen {
				go func() { _ = client.Close() }()
				return
			}
			st.client = client
		})
		for {
			select {
			case <-ctx.Done():
				_ = client.Close()
				return
			case msg, ok := <-client.Errors():
				if !ok {
					return
				}
				a.submit(func() {
					if st.gen != gen {
						return
					}
					st.phase = castUnavailable
					st.errMsg = msg
					a.publishUI()
				})
			case frame, ok := <-client.Frames():
				if !ok {
					a.submit(func() {
						if st.gen != gen {
							return
						}
						if st.phase != castUnavailable {
							st.phase = castError
							if err := client.Err(); err != nil {
								st.errMsg = err.Error()
							} else {
								st.errMsg = "投屏连接已断开"
							}
						}
						a.publishUI()
					})
					return
				}
				a.submit(func() {
					if st.gen != gen {
						return
					}
					st.frames++
					wasPlaying := st.phase == castPlaying
					aspectChanged := false
					if !wasPlaying {
						st.phase = castPlaying
					}
					if frame.Header.Width > 0 && frame.Header.Height > 0 {
						nextAspect := float64(frame.Header.Width) / float64(frame.Header.Height)
						if st.sourceAspect <= 0 || nextAspect > st.sourceAspect+0.01 || nextAspect < st.sourceAspect-0.01 {
							st.sourceAspect = nextAspect
							aspectChanged = true
						}
					}
					if frame.Header.CanControl != nil {
						st.canControl = *frame.Header.CanControl
					}
					if frame.Header.CanType != nil {
						st.canType = *frame.Header.CanType
					}
					if view != nil {
						view.EnqueueFrame(
							frame.Header.Seq,
							frame.Header.Width,
							frame.Header.Height,
							frame.Header.AtMS,
							frame.Header.MediaType,
							frame.Header.Keyframe,
							frame.Data,
						)
					}
					if !wasPlaying || aspectChanged {
						a.publishUI()
					}
				})
			}
		}
	}()
}

func (a *App) sendScreenCastInput(input screencast.Input) {
	c := a.castClient.client
	if c == nil {
		return
	}
	go func() { _ = c.SendInput(input) }()
}

func (a *App) loadScreenCastApps() {
	st := &a.castClient
	hostID := st.hostID
	if hostID == "" {
		hostID = a.mobilePrimaryHostID()
	}
	link := a.remoteChatLinkForHost(hostID)
	st.appsOpen = true
	if link == nil {
		st.appsLoading = false
		st.appsErr = "主机未连接"
		a.publishUI()
		return
	}
	st.appsLoading = true
	st.appsErr = ""
	a.publishUI()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		var windows []screencast.Window
		winErr := link.Call(ctx, "screen_cast.windows", nil, &windows)
		var installed []screencast.App
		if winErr == nil {
			// Sequential call so the host's castSourceQuery CAS does not collide.
			_ = link.Call(ctx, "screen_cast.apps", nil, &installed)
		}
		sort.Slice(windows, func(i, j int) bool {
			lo, ro := strings.ToLower(windows[i].Owner), strings.ToLower(windows[j].Owner)
			if lo != ro {
				return lo < ro
			}
			return strings.ToLower(windows[i].Title) < strings.ToLower(windows[j].Title)
		})
		sort.Slice(installed, func(i, j int) bool {
			if installed[i].Running != installed[j].Running {
				return installed[i].Running
			}
			return strings.ToLower(installed[i].Name) < strings.ToLower(installed[j].Name)
		})

		a.submit(func() {
			st.appsLoading = false
			if winErr != nil {
				st.appsErr = winErr.Error()
				st.windows = nil
				st.installedApps = nil
				a.publishUI()
				return
			}
			st.windows = windows
			st.installedApps = installed
			a.publishUI()
		})
	}()
}

func (a *App) showWindowOnCast(win screencast.Window) {
	a.castClient.selectedAppName = win.Owner
	a.castClient.appsOpen = false
	a.sendScreenCastInput(screencast.Input{
		Action:   "show_window",
		WindowID: win.ID,
	})
	a.publishUI()
}

func (a *App) openAppOnCast(app screencast.App) {
	a.castClient.selectedAppName = app.Name
	a.castClient.appsOpen = false
	a.sendScreenCastInput(screencast.Input{
		Action:   "open_app",
		BundleID: app.BundleID,
	})
	a.publishUI()
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func (a *App) castClick(x, y float64, double bool) {
	action := "click"
	if double {
		action = "click2"
	}
	a.sendScreenCastInput(screencast.Input{
		Action: action,
		X:      clamp01(x),
		Y:      clamp01(y),
	})
}

func (a *App) castMove(x, y float64) {
	a.sendScreenCastInput(screencast.Input{
		Action: "move",
		X:      clamp01(x),
		Y:      clamp01(y),
	})
}

func (a *App) castRelease() {
	a.sendScreenCastInput(screencast.Input{Action: "release"})
}

func (a *App) castTap(x, y float64, double bool) {
	a.castClick(x, y, double)
}

func (a *App) castRightClick(x, y float64) {
	a.sendScreenCastInput(screencast.Input{
		Action: "right",
		X:      clamp01(x),
		Y:      clamp01(y),
	})
}

func (a *App) castPointer(action string, x, y float64) {
	a.sendScreenCastInput(screencast.Input{
		Action: action,
		X:      clamp01(x),
		Y:      clamp01(y),
	})
}

func (a *App) castScroll(x, y, dx, dy float64) {
	if dx > 500 {
		dx = 500
	} else if dx < -500 {
		dx = -500
	}
	if dy > 500 {
		dy = 500
	} else if dy < -500 {
		dy = -500
	}
	a.sendScreenCastInput(screencast.Input{
		Action: "scroll",
		X:      clamp01(x),
		Y:      clamp01(y),
		DX:     dx,
		DY:     dy,
	})
}

func (a *App) castSendKey(key string) {
	a.castSendKeyMods(key, 0)
}

func (a *App) castSendKeyMods(key string, mods uint8) {
	if key == "" {
		return
	}
	a.sendScreenCastInput(screencast.Input{
		Action:    "key",
		Key:       key,
		Modifiers: mods,
	})
}

func (a *App) castSendViewport(vp screencast.Viewport) {
	a.sendScreenCastInput(screencast.Input{
		Action:   "viewport",
		Viewport: &vp,
	})
}

func (a *App) castSendText(text string) {
	if text == "" {
		return
	}
	a.sendScreenCastInput(screencast.Input{
		Action: "text",
		Text:   text,
	})
}
