package app

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"jijm/internal/hc"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type desktopPublishState struct {
	version  uint64
	projects []Project
	runs     []Run
	chatList []mobilehost.ChatListState
	chats    map[string]publishedChat
	reads    map[string]*publishedTerminalRead
	shell    remote.ShellStatusResult
	screen   terminalScreen
	shellVT  map[string]publishedTerminalFrame
	runVT    map[string]publishedTerminalFrame
}

type publishedChat struct {
	snapshot remote.ChatSnapshot
	images   func([]remote.ChatItem)
	settings remote.ChatSettings
	commands remote.ChatCommandsResult
	btw      remote.ChatBtwState
}

type publishedTerminalRead struct {
	mu      sync.Mutex
	ctx     context.Context
	client  *hc.Client
	text    remote.TerminalText
	reading bool
}

type publishedTerminalFrame struct {
	screen      terminalScreen
	mirrorFrame func() ([]byte, bool)
	endSent     *atomic.Bool
	exitCode    *int
	errText     string
}

func (a *App) captureMobilePublish() {
	if a.mobileHost == nil {
		return
	}
	srv, ok := a.mobileHost.Server.(interface{ PublishChatIDs() []string })
	if !ok || a.win == nil || a.stopping || a.mobileHost.ConnectedCount() == 0 {
		a.desktopPublish.Store(nil)
		return
	}
	a.desktopPublish.Store(a.mobilePublishState(srv.PublishChatIDs(), a.desktopPublish.Load()))
}

func (a *App) mobilePublishState(chatIDs []string, previous *desktopPublishState) *desktopPublishState {
	view := &desktopPublishState{
		version:  a.state.Seq,
		projects: slices.Clone(a.projects),
		runs:     slices.Clone(a.runs),
		chatList: a.mobileChatListState(),
		chats:    make(map[string]publishedChat, len(chatIDs)),
		reads:    make(map[string]*publishedTerminalRead, len(a.runs)),
		shell:    a.ShellState(),
		shellVT:  make(map[string]publishedTerminalFrame, len(a.shell.mirrors)),
		runVT:    make(map[string]publishedTerminalFrame, len(a.runTerminals)),
	}
	for _, id := range chatIDs {
		c := a.chatByID(id)
		if c == nil {
			continue
		}
		var chat publishedChat
		var reused bool
		if previous != nil {
			chat, reused = previous.chats[id]
		}
		if !reused || chat.snapshot.Version != uint64(c.itemsRev) {
			chat.snapshot, chat.images, _ = a.CaptureChat(id)
		}
		chat.settings, _ = a.ChatSettings(id)
		chat.commands, _ = a.ChatCommandsSnapshot(id)
		chat.btw, _ = a.ChatBtwSnapshot(id)
		view.chats[id] = chat
	}
	if a.hc != nil || a.hcWorker != nil {
		for _, run := range a.runs {
			if run.Terminal == "" {
				continue
			}
			if previous != nil {
				if read := previous.reads[run.ID]; read != nil && read.client == a.hc {
					text, _ := read.result()
					if text.Address == run.Terminal {
						view.reads[run.ID] = read
						continue
					}
				}
			}
			text, _ := a.Terminal(run.ID)
			view.reads[run.ID] = &publishedTerminalRead{ctx: a.runCtx, client: a.hc, text: text}
		}
	}
	if selected := a.terminals.selected; selected != nil {
		view.screen = selected.screen
		for id, mirror := range a.shell.mirrors {
			view.shellVT[id] = publishedTerminalFrame{screen: view.screen, mirrorFrame: mirror.Frame}
		}
	}
	for key, run := range a.runTerminals {
		view.runVT[key] = run.publishFrame()
	}
	return view
}

func (v *desktopPublishState) Snapshot() remote.Snapshot {
	return mobilehost.WorkspaceSnapshot(v.version, v.projects, v.runs, v.chatList)
}

func (v *desktopPublishState) chat(id string) (publishedChat, error) {
	chat, ok := v.chats[id]
	if !ok {
		return publishedChat{}, remote.ErrUnknownChat
	}
	return chat, nil
}

func (v *desktopPublishState) Chat(id string) (remote.ChatSnapshot, error) {
	chat, err := v.chat(id)
	return chat.snapshot, err
}

func (v *desktopPublishState) CaptureChat(id string) (remote.ChatSnapshot, func([]remote.ChatItem), error) {
	chat, err := v.chat(id)
	return chat.snapshot, chat.images, err
}

func (v *desktopPublishState) ChatVersion(id string) uint64 { return v.chats[id].snapshot.Version }

func (v *desktopPublishState) ChatSettings(id string) (remote.ChatSettings, error) {
	chat, err := v.chat(id)
	return chat.settings, err
}

func (v *desktopPublishState) ChatCommandsSnapshot(id string) (remote.ChatCommandsResult, error) {
	chat, err := v.chat(id)
	return chat.commands, err
}

func (v *desktopPublishState) ChatBtwSnapshot(id string) (remote.ChatBtwState, error) {
	chat, err := v.chat(id)
	return chat.btw, err
}

func (v *desktopPublishState) RequestTerminal(id string) {
	if read := v.reads[id]; read != nil {
		read.request()
	}
}

func (v *desktopPublishState) Terminal(id string) (remote.TerminalText, bool) {
	if read := v.reads[id]; read != nil {
		return read.result()
	}
	return remote.TerminalText{}, false
}

func (r *publishedTerminalRead) request() {
	if r.client == nil || r.ctx == nil || r.ctx.Err() != nil {
		return
	}
	r.mu.Lock()
	if r.reading {
		r.mu.Unlock()
		return
	}
	r.reading = true
	address := r.text.Address
	r.mu.Unlock()
	go func() {
		ctx, cancel := context.WithTimeout(r.ctx, readTimeout)
		defer cancel()
		result, err := readTerminal(r.client, ctx, address, historyLines)
		r.mu.Lock()
		defer r.mu.Unlock()
		r.reading = false
		r.text.AtMS = time.Now().UnixMilli()
		if err == nil {
			r.text.Text = truncateUTF8(stripANSI(result.Text), remoteTerminalLimit)
			r.text.Complete = result.Complete
		}
	}()
}

func (r *publishedTerminalRead) result() (remote.TerminalText, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.text, r.reading
}

func (v *desktopPublishState) ShellState() remote.ShellStatusResult { return v.shell }

func (v *desktopPublishState) ShellText() remote.ShellTextResult {
	result := remote.ShellTextResult{ShellStatusResult: v.shell, AtMS: time.Now().UnixMilli()}
	if v.screen != nil {
		result.Text = truncateUTF8Tail(v.screen.Text(), remote.MaxShellTextBytes)
	}
	return result
}

func (v *desktopPublishState) Frame(id, runID string) (remote.ShellFrame, bool) {
	if runID == "" {
		return v.shellVT[id].frame("")
	}
	return v.runVT[runTerminalKey(id, runID)].frame(runID)
}

func (h *runTerminalHost) publishFrame() publishedTerminalFrame {
	frame := publishedTerminalFrame{screen: h.term}
	if h.mirror != nil {
		frame.mirrorFrame = h.mirror.Frame
	}
	if h.closed {
		frame.endSent, frame.exitCode, frame.errText = &h.endSent, h.exitCode, h.errText
	}
	return frame
}

func (t publishedTerminalFrame) frame(runID string) (remote.ShellFrame, bool) {
	var frame remote.ShellFrame
	if t.mirrorFrame != nil {
		frame.Data, _ = t.mirrorFrame()
	}
	if len(frame.Data) == 0 {
		if t.endSent == nil || t.endSent.Swap(true) {
			return frame, false
		}
		frame.Closed, frame.ExitCode, frame.Error = true, t.exitCode, t.errText
	}
	if t.screen != nil {
		frame.Cols, frame.Rows = t.screen.Size()
	}
	frame.RunID, frame.AtMS = runID, time.Now().UnixMilli()
	return frame, true
}
