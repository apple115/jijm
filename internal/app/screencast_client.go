package app

import (
	"context"
	"io"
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

type mobileCastApp struct {
	WindowID uint32
	AppName  string
	Title    string
	BundleID string
}

type mobileCastState struct {
	phase        castPhase
	hostID       string
	errMsg       string
	canControl   bool
	canType      bool
	pipActive    bool
	pipSupported bool
	appsOpen     bool
	appsLoading  bool
	appsErr      string
	apps         []mobileCastApp
	keyInput     string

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
}

func (a *App) startScreenCastSession(hostID string) {
	a.stopScreenCastSession()
	st := &a.castClient
	st.hostID = hostID
	st.phase = castConnecting
	st.errMsg = ""
	st.frames = 0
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

	width, height := 390, 844
	if a.win != nil {
		w, h := a.win.Size()
		if w > 0 && h > 0 {
			width, height = w, h
		}
	}
	if width < 320 {
		width = 320
	} else if width > 2048 {
		width = 2048
	}
	if height < 320 {
		height = 320
	} else if height > 2048 {
		height = 2048
	}
	req := remote.ScreenCastHello{
		Virtual: &screencast.VirtualDisplaySpec{
			Width:  width,
			Height: height,
			Scale:  2,
		},
		Codec: "h264",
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
					if st.phase != castPlaying {
						st.phase = castPlaying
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
	if link == nil {
		st.appsErr = "主机未连接"
		a.publishUI()
		return
	}
	st.appsOpen = true
	st.appsLoading = true
	st.appsErr = ""
	a.publishUI()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		var list []struct {
			WindowID uint32 `json:"window_id"`
			AppName  string `json:"app_name"`
			Title    string `json:"title"`
			BundleID string `json:"bundle_id"`
		}
		err := link.Call(ctx, "screen_cast.windows", nil, &list)
		a.submit(func() {
			st.appsLoading = false
			if err != nil {
				st.appsErr = err.Error()
				a.publishUI()
				return
			}
			apps := make([]mobileCastApp, 0, len(list))
			for _, w := range list {
				apps = append(apps, mobileCastApp{
					WindowID: w.WindowID,
					AppName:  w.AppName,
					Title:    w.Title,
					BundleID: w.BundleID,
				})
			}
			st.apps = apps
			a.publishUI()
		})
	}()
}

func (a *App) showWindowOnCast(windowID uint32) {
	a.sendScreenCastInput(screencast.Input{
		Action:   "show_window",
		WindowID: windowID,
	})
	a.castClient.appsOpen = false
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

func (a *App) castTap(x, y float64, double bool) {
	action := "click"
	if double {
		action = "double"
	}
	a.sendScreenCastInput(screencast.Input{
		Action: action,
		X:      clamp01(x),
		Y:      clamp01(y),
	})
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
	if key == "" {
		return
	}
	a.sendScreenCastInput(screencast.Input{
		Action: "key",
		Key:    key,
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
