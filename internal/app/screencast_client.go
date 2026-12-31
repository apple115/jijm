package app

import (
	"context"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/i18n"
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

const (
	castMoveThrottle     = time.Second / 60
	castAckTimeoutDirect = 1800 * time.Millisecond
	castAckTimeoutRelay  = 3500 * time.Millisecond
	castWatchdogInterval = 300 * time.Millisecond
)

type castPendingAck struct {
	seq    uint64
	sentAt time.Time
}

type castInputSender struct {
	mu           sync.Mutex
	wake         chan struct{}
	closed       bool
	movePending  bool
	moveFlushNow bool
	moveX        float64
	moveY        float64
	lastMoveSent time.Time
	reliable     []screencast.Input
	unacked      []castPendingAck

	sendMove     func(x, y float64) (uint64, error)
	sendReliable func(input screencast.Input) (uint64, error)
	ackTimeout   time.Duration
	onStale      func()
	staleFired   bool
	now          func() time.Time
}

func newCastInputSender(
	sendMove func(x, y float64) (uint64, error),
	sendReliable func(input screencast.Input) (uint64, error),
	ackTimeout time.Duration,
	onStale func(),
) *castInputSender {
	if ackTimeout <= 0 {
		ackTimeout = castAckTimeoutDirect
	}
	return &castInputSender{
		wake:         make(chan struct{}, 1),
		sendMove:     sendMove,
		sendReliable: sendReliable,
		ackTimeout:   ackTimeout,
		onStale:      onStale,
		now:          time.Now,
	}
}

func (s *castInputSender) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *castInputSender) QueueMove(x, y float64) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.moveX = x
	s.moveY = y
	s.movePending = true
	s.mu.Unlock()
	s.signal()
}

func (s *castInputSender) FlushMove() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed || !s.movePending {
		s.mu.Unlock()
		return
	}
	s.moveFlushNow = true
	s.mu.Unlock()
	s.signal()
}

func (s *castInputSender) QueueReliable(input screencast.Input) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	switch input.Action {
	case "click", "click2", "double", "right", "down":
		// Click/press carries coordinates; drop any unsent move beforehand.
		s.movePending = false
		s.moveFlushNow = false
	case "up":
		if s.movePending {
			s.appendReliableLocked(screencast.Input{Action: "drag", X: s.moveX, Y: s.moveY})
			s.movePending = false
			s.moveFlushNow = false
		}
	case "drag":
		s.movePending = false
		s.moveFlushNow = false
	}
	s.appendReliableLocked(input)
	s.mu.Unlock()
	s.signal()
}

func (s *castInputSender) appendReliableLocked(input screencast.Input) {
	if n := len(s.reliable); n > 0 {
		tail := &s.reliable[n-1]
		if input.Action == "scroll" && tail.Action == "scroll" {
			tail.DX = clampCastScroll(tail.DX + input.DX)
			tail.DY = clampCastScroll(tail.DY + input.DY)
			tail.X = input.X
			tail.Y = input.Y
			return
		}
		if input.Action == "drag" && tail.Action == "drag" {
			*tail = input
			return
		}
	}
	s.reliable = append(s.reliable, input)
}

func clampCastScroll(v float64) float64 {
	if v > 500 {
		return 500
	}
	if v < -500 {
		return -500
	}
	return v
}

func (s *castInputSender) Ack(seq uint64) {
	if s == nil || seq == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	keep := s.unacked[:0]
	for _, entry := range s.unacked {
		if entry.seq > seq {
			keep = append(keep, entry)
		}
	}
	s.unacked = keep
}

func (s *castInputSender) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.signal()
}

func (s *castInputSender) Run(ctx context.Context) {
	var moveTimer *time.Timer
	var moveTimerC <-chan time.Time
	watchdog := time.NewTicker(castWatchdogInterval)
	defer watchdog.Stop()
	defer func() {
		if moveTimer != nil {
			moveTimer.Stop()
		}
	}()

	for {
		var (
			hasReliable bool
			reliable    screencast.Input
			hasMove     bool
			moveX       float64
			moveY       float64
			waitMove    time.Duration
			done        bool
		)
		now := s.now()
		s.mu.Lock()
		if s.closed {
			done = true
		} else if len(s.reliable) > 0 {
			reliable = s.reliable[0]
			copy(s.reliable, s.reliable[1:])
			s.reliable = s.reliable[:len(s.reliable)-1]
			hasReliable = true
		} else if s.movePending {
			elapsed := now.Sub(s.lastMoveSent)
			if s.moveFlushNow || s.lastMoveSent.IsZero() || elapsed >= castMoveThrottle {
				moveX, moveY = s.moveX, s.moveY
				s.movePending = false
				s.moveFlushNow = false
				s.lastMoveSent = now
				hasMove = true
			} else {
				waitMove = castMoveThrottle - elapsed
			}
		}
		s.mu.Unlock()

		if done {
			return
		}
		if hasReliable {
			if s.sendReliable != nil {
				seq, err := s.sendReliable(reliable)
				if err == nil && seq > 0 && tracksCastAck(reliable.Action) {
					s.mu.Lock()
					s.unacked = append(s.unacked, castPendingAck{seq: seq, sentAt: s.now()})
					s.mu.Unlock()
				}
			}
			continue
		}
		if hasMove {
			if s.sendMove != nil {
				_, _ = s.sendMove(moveX, moveY)
			}
			continue
		}

		if waitMove > 0 {
			if moveTimer == nil {
				moveTimer = time.NewTimer(waitMove)
			} else {
				if !moveTimer.Stop() {
					select {
					case <-moveTimer.C:
					default:
					}
				}
				moveTimer.Reset(waitMove)
			}
			moveTimerC = moveTimer.C
		} else {
			moveTimerC = nil
		}

		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-moveTimerC:
		case <-watchdog.C:
			s.checkWatchdog()
		}
	}
}

func tracksCastAck(action string) bool {
	switch action {
	case "release", "keyframe", "cast_stats":
		return false
	default:
		return true
	}
}

func (s *castInputSender) checkWatchdog() {
	s.mu.Lock()
	if s.closed || s.staleFired || len(s.unacked) == 0 {
		s.mu.Unlock()
		return
	}
	oldest := s.unacked[0].sentAt
	if s.now().Sub(oldest) < s.ackTimeout {
		s.mu.Unlock()
		return
	}
	s.staleFired = true
	onStale := s.onStale
	s.mu.Unlock()
	if onStale != nil {
		onStale()
	}
}

type mobileCastState struct {
	phase        castPhase
	hostID       string
	errMsg       string
	canControl   bool
	canType      bool
	locked       bool
	keyboardOpen bool
	// closedSafeBottom is the window's bottom inset while the keyboard is
	// away (home indicator); cast layout uses it even with the keyboard up
	// so the stage keeps its size and the keyboard covers the rest.
	closedSafeBottom float64
	selectedAppName  string
	sourceAspect     float64
	sourceLogicalW   float64
	sourceLogicalH   float64
	pointerX         float64
	pointerY         float64
	camera           castCamera
	pipActive        bool
	pipSupported     bool
	appsOpen         bool
	appsLoading      bool
	appsErr          string
	appsQuery        string
	windows          []screencast.Window
	installedApps    []screencast.App
	keyInput         string

	client   *remote.ScreenCastClient
	sender   *castInputSender
	view     ioscast.CastView
	subs     []io.Closer
	cancel   context.CancelFunc
	gen      int
	frames   uint64
	focusGen int
}

func preferredScreenCastCodec(hostKind string, advertised []string) string {
	for _, c := range advertised {
		if strings.EqualFold(strings.TrimSpace(c), "hevc") {
			return "hevc"
		}
	}
	if strings.EqualFold(strings.TrimSpace(hostKind), "windows") {
		return "hevc"
	}
	return "h264"
}

func mobileCastHostName(state RemoteHostState) string {
	if name := strings.TrimSpace(state.Name); name != "" {
		return name
	}
	return state.HostID
}

// mobileCastHosts returns the paired hosts that can serve a screen cast,
// online first, then by display name. Phones can pair several machines,
// only Mac and Windows hosts support casting.
func (a *App) mobileCastHosts() []RemoteHostState {
	states := a.castRemoteHostStates()
	hosts := make([]RemoteHostState, 0, len(states))
	for _, state := range states {
		if state.HostID == "" || !hostSupportsScreenCast(state.Kind) {
			continue
		}
		hosts = append(hosts, state)
	}
	sort.SliceStable(hosts, func(i, j int) bool {
		if hosts[i].Connected != hosts[j].Connected {
			return hosts[i].Connected
		}
		ni, nj := strings.ToLower(mobileCastHostName(hosts[i])), strings.ToLower(mobileCastHostName(hosts[j]))
		if ni != nj {
			return ni < nj
		}
		return hosts[i].HostID < hosts[j].HostID
	})
	return hosts
}

func (a *App) mobileCastHostLabel(hostID string) string {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		return i18n.T("Host", "主机")
	}
	for _, state := range a.castRemoteHostStates() {
		if state.HostID == hostID {
			return mobileCastHostName(state)
		}
	}
	if name := strings.TrimSpace(a.hostDisplayName(hostID)); name != "" {
		return name
	}
	return hostID
}

func (a *App) defaultMobileCastHostID() string {
	if hosts := a.mobileCastHosts(); len(hosts) > 0 {
		return hosts[0].HostID
	}
	return a.mobilePrimaryHostID()
}

// mobileCastChoice picks the host to open directly, or reports that the
// user needs the host picker (several castable hosts and no explicit one).
func mobileCastChoice(hosts []RemoteHostState, preferredHostID string) (string, bool) {
	preferredHostID = strings.TrimSpace(preferredHostID)
	for _, host := range hosts {
		if host.HostID == preferredHostID {
			return preferredHostID, false
		}
	}
	if len(hosts) == 1 {
		return hosts[0].HostID, false
	}
	if len(hosts) > 1 {
		return "", true
	}
	return "", false
}

func (a *App) mobileActiveChatCastHostID() string {
	if chat := a.active(); chat != nil {
		return a.chatHostID(chat)
	}
	return ""
}

func (a *App) mobileOpenScreenCast(preferredHostID string) {
	hosts := a.mobileCastHosts()
	if len(hosts) == 0 {
		if a.mobileHasPairedHosts() {
			a.notify(i18n.T("No host supports screen cast", "没有支持投屏的主机"), true)
			return
		}
		a.openScreenCast("")
		return
	}
	hostID, picker := mobileCastChoice(hosts, preferredHostID)
	if picker {
		a.mobileUI.castHostSheet = true
		a.publishUI()
		return
	}
	a.openScreenCast(hostID)
}

func (a *App) openScreenCast(hostID string) {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" {
		hostID = a.defaultMobileCastHostID()
	}
	if hostID == "" {
		a.notify("尚未连接 Mac 主机", true)
		return
	}
	a.mobileUI.castHostSheet = false
	a.mobileUI.castOpen = true
	a.mobileUI.castHostID = hostID
	a.startScreenCastSession(hostID)
	a.publishUI()
}

func (a *App) closeScreenCast() {
	a.stopScreenCastSession()
	a.mobileUI.castOpen = false
	a.mobileUI.castHostSheet = false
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
	if st.sender != nil {
		st.sender.Close()
		st.sender = nil
	}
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

func (a *App) castUpdateLocalCursor() {
	st := &a.castClient
	if st.view == nil {
		return
	}
	visible := !st.locked && st.phase == castPlaying
	st.view.SetCursorPosition(st.pointerX, st.pointerY, st.sourceLogicalW, st.sourceLogicalH, visible)
}

func (a *App) startScreenCastSession(hostID string) {
	a.stopScreenCastSession()
	st := &a.castClient
	st.hostID = hostID
	st.phase = castConnecting
	st.errMsg = ""
	st.frames = 0
	st.locked = false
	st.keyboardOpen = !a.mobileMode
	st.focusGen++
	st.selectedAppName = ""
	st.sourceAspect = 1.6
	st.sourceLogicalW = 1000
	st.sourceLogicalH = 1000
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
	parent := a.runCtx
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	st.cancel = cancel

	totalW, totalH := 390.0, 844.0
	var safeTop, safeRight, safeBottom, safeLeft float64
	if a.uiCtx != nil {
		sz := a.uiCtx.Size().Get()
		if sz.Width > 0 && sz.Height > 0 {
			totalW, totalH = float64(sz.Width), float64(sz.Height)
		}
		insets := a.uiCtx.SafeArea().Get()
		safeTop, safeRight = float64(insets.Top), float64(insets.Right)
		safeBottom, safeLeft = float64(insets.Bottom), float64(insets.Left)
	} else if a.win != nil {
		w, h := a.win.Size()
		if w > 0 && h > 0 {
			totalW, totalH = float64(w), float64(h)
		}
	}
	isPad := totalW >= float64(mobileWideBreakpoint)
	stageW := max(1, totalW-safeLeft-safeRight)
	stageH := max(1, totalH-safeTop-safeBottom)
	if !isPad && totalH > totalW {
		stageW, stageH, _ = castPortraitLayoutMetrics(totalW, totalH, safeTop, safeRight, safeBottom, safeLeft)
	}
	spec := castAdaptiveVirtualSpec(stageW, stageH, isPad)
	if spec.Width > 0 && spec.Height > 0 {
		st.sourceLogicalW = float64(spec.Width)
		st.sourceLogicalH = float64(spec.Height)
		st.sourceAspect = st.sourceLogicalW / st.sourceLogicalH
	}
	req := remote.ScreenCastHello{
		Virtual:    &spec,
		HideCursor: view != nil,
		Codec:      preferredScreenCastCodec(rec.Kind, nil),
	}

	initialAspect := st.sourceAspect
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
		ackTimeout := castAckTimeoutDirect
		if client.Relayed() {
			ackTimeout = castAckTimeoutRelay
		}
		sender := newCastInputSender(
			client.SendMove,
			client.SendInputSeq,
			ackTimeout,
			func() {
				a.submit(func() {
					if st.gen != gen || !a.mobileUI.castOpen {
						return
					}
					a.startScreenCastSession(hostID)
					a.publishUI()
				})
			},
		)
		go sender.Run(ctx)
		defer func() {
			sender.Close()
			_ = client.Close()
		}()
		a.submit(func() {
			if st.gen != gen {
				sender.Close()
				go func() { _ = client.Close() }()
				return
			}
			st.client = client
			st.sender = sender
		})

		playing := false
		lastAspect := initialAspect
		cursors := client.Cursors()
		acks := client.Acks()
		errorsCh := client.Errors()

		for {
			select {
			case <-ctx.Done():
				return
			case seq, ok := <-acks:
				if !ok {
					acks = nil
					continue
				}
				sender.Ack(seq)
			case shape, ok := <-cursors:
				if !ok {
					cursors = nil
					continue
				}
				if view != nil {
					view.SetCursorImage(shape.PNG, shape.Width, shape.Height, shape.HotX, shape.HotY, shape.Scale, shape.Hidden)
				}
			case msg, ok := <-errorsCh:
				if !ok {
					errorsCh = nil
					continue
				}
				a.submit(func() {
					if st.gen != gen {
						return
					}
					st.phase = castUnavailable
					st.errMsg = msg
					a.castUpdateLocalCursor()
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
						a.castUpdateLocalCursor()
						a.publishUI()
					})
					return
				}
				// Bypass frameLoop (16ms batch) so decoded frames hit the display immediately.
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
				aspectChanged := false
				nextAspect := lastAspect
				if frame.Header.Width > 0 && frame.Header.Height > 0 {
					nextAspect = float64(frame.Header.Width) / float64(frame.Header.Height)
					if lastAspect <= 0 || nextAspect > lastAspect+0.01 || nextAspect < lastAspect-0.01 {
						lastAspect = nextAspect
						aspectChanged = true
					}
				}
				if !playing || aspectChanged {
					playing = true
					hdr := frame.Header
					a.submit(func() {
						if st.gen != gen {
							return
						}
						st.frames++
						st.phase = castPlaying
						if aspectChanged {
							st.sourceAspect = nextAspect
						}
						if hdr.CanControl != nil {
							st.canControl = *hdr.CanControl
						}
						if hdr.CanType != nil {
							st.canType = *hdr.CanType
						}
						a.castUpdateLocalCursor()
						a.publishUI()
					})
				}
			}
		}
	}()
}

func (a *App) sendScreenCastInput(input screencast.Input) {
	if s := a.castClient.sender; s != nil {
		s.QueueReliable(input)
		return
	}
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
		hostID = a.defaultMobileCastHostID()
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
	a.refocusCastInput()
	a.sendScreenCastInput(screencast.Input{
		Action:   "show_window",
		WindowID: win.ID,
	})
	a.publishUI()
}

func (a *App) openAppOnCast(app screencast.App) {
	a.castClient.selectedAppName = app.Name
	a.castClient.appsOpen = false
	a.refocusCastInput()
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
	nx, ny := clamp01(x), clamp01(y)
	if s := a.castClient.sender; s != nil {
		s.QueueMove(nx, ny)
		return
	}
	a.sendScreenCastInput(screencast.Input{
		Action: "move",
		X:      nx,
		Y:      ny,
	})
}

func (a *App) castFlushMove() {
	if s := a.castClient.sender; s != nil {
		s.FlushMove()
	}
}

func (a *App) castRelease() {
	a.sendScreenCastInput(screencast.Input{Action: "release"})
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
	a.sendScreenCastInput(screencast.Input{
		Action: "scroll",
		X:      clamp01(x),
		Y:      clamp01(y),
		DX:     clampCastScroll(dx),
		DY:     clampCastScroll(dy),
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
