package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/i18n"
)

const (
	chatTerminalDefaultHeight float32 = 240
	chatTerminalMinHeight     float32 = 120
	chatTerminalMaxHeight     float32 = 560
	chatTerminalRPCTimeout            = 15 * time.Second
	maxChatTerminals                  = host.MaxChatTerminals
)

type chatTerminalInfo = host.ChatTerminalInfo

// chatTerminalBucket holds the lightweight UI state for one chat's terminals.
// The processes themselves live on the chat's owning host (local or remote).
type chatTerminalBucket struct {
	open     bool
	loading  bool
	creating bool
	err      string
	items    []host.ChatTerminalInfo
	active   string
}

// chatTerminalDockState owns the single bottom terminal dock shared across
// chats. Only the active chat's selected terminal holds a live attach stream
// and emulator; switching chats or collapsing the dock detaches the stream
// while keeping the PTY running on the host until closed or the chat is
// archived/deleted.
type chatTerminalDockState struct {
	byChat map[string]*chatTerminalBucket
	height float32

	attachedChatID  string
	attachedAddress string
	attachedHostID  string
	conn            host.Conn
	screen          terminalScreen
	cancel          context.CancelFunc
	gen             int

	attaching       bool
	attachErr       string
	exited          bool
	exitText        string
	wantFocus       bool
	restoreComposer bool
	font            terminalFontState
}

func (a *App) chatTerminalDock() *chatTerminalDockState {
	if a.chatTerm.byChat == nil {
		a.chatTerm.byChat = make(map[string]*chatTerminalBucket)
	}
	if a.chatTerm.height <= 0 {
		a.chatTerm.height = chatTerminalDefaultHeight
	}
	return &a.chatTerm
}

func (a *App) chatTerminalBucketFor(chatID string) *chatTerminalBucket {
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	dock := a.chatTerminalDock()
	b := dock.byChat[chatID]
	if b == nil {
		b = &chatTerminalBucket{}
		dock.byChat[chatID] = b
	}
	return b
}

func (a *App) activeChatTerminalBucket() (*chatState, *chatTerminalBucket) {
	chat := a.active()
	if chat == nil || ChatRoleOf(chat.meta) == ChatRoleBot {
		return nil, nil
	}
	return chat, a.chatTerminalBucketFor(chat.meta.ID)
}

func (a *App) chatTerminalDockVisible() bool {
	if !a.chatDeskVisible() {
		return false
	}
	_, b := a.activeChatTerminalBucket()
	return b != nil && b.open
}

// isLocalHostID reports whether hostID refers to this machine: its bundled
// local host, or a row written before chats carried a host binding.
func (a *App) isLocalHostID(hostID string) bool {
	if a.mobileMode {
		return false
	}
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == strings.TrimSpace(a.localDeviceID()) {
		return true
	}
	if execID := strings.TrimSpace(a.localExecutionHostID()); execID != "" && hostID == execID {
		return true
	}
	return false
}

// projectOnRemoteHost reports whether a project is bound to another jijm
// host, whose paths mean nothing on this machine.
func (a *App) projectOnRemoteHost(p Project) bool {
	return !a.isLocalHostID(p.HostID)
}

// remoteChatHostLabel names one chat's host for panel headers.
func (a *App) remoteChatHostLabel(c *chatState) string {
	if c == nil {
		return ""
	}
	if name := strings.TrimSpace(c.meta.Host); name != "" {
		return name
	}
	if name := a.hostDisplayName(c.meta.HostID); name != "" {
		return name
	}
	return strings.TrimSpace(c.meta.HostID)
}

type hostTerminalConnector struct {
	app *App
}

func (c hostTerminalConnector) TerminalAddress(_ context.Context, target host.ProjectRef) (string, error) {
	if c.app == nil {
		return "", host.ErrNotReady
	}
	addr := strings.TrimSpace(target.TerminalAddress)
	if strings.HasPrefix(addr, host.ChatTerminalAddressPrefix) {
		addr = strings.TrimSpace(strings.TrimPrefix(addr, host.ChatTerminalAddressPrefix))
	}
	if addr != "" {
		return addr, nil
	}
	if strings.HasPrefix(target.RunID, host.ChatTerminalAddressPrefix) {
		if a := strings.TrimSpace(strings.TrimPrefix(target.RunID, host.ChatTerminalAddressPrefix)); a != "" {
			return a, nil
		}
	}
	return "", host.ErrTerminalUnavailable
}

func (c hostTerminalConnector) AttachTerminal(ctx context.Context, _ string, address string, cols, rows int) (host.Conn, error) {
	if c.app == nil || c.app.hc == nil {
		return nil, host.ErrNotReady
	}
	if address == "" {
		return nil, host.ErrTerminalUnavailable
	}
	return c.app.hc.Attach(ctx, address, hc.AttachOptions{Cols: uint16(cols), Rows: uint16(rows)})
}

// chatTerminalHost returns the Host that owns chat's terminals (local
// jijm-host over Unix socket, paired remote jijm-host, or embedded LocalHost).
func (a *App) chatTerminalHost(chat *chatState) (host.Host, string, error) {
	if chat == nil || strings.TrimSpace(chat.meta.ID) == "" {
		return nil, "", errors.New("no active chat")
	}
	hostID := strings.TrimSpace(a.chatHostID(chat))
	if hostID == "" {
		hostID = strings.TrimSpace(a.localExecutionHostID())
	}
	if link := a.remoteChatLinkForHost(hostID); link != nil {
		if link.State() != remoteChatOnline {
			return nil, hostID, errors.New(i18n.T("Host is offline", "主机离线"))
		}
		h := host.NewRemoteHost(a.hostDisplayName(hostID), link, link.Caps())
		if !h.ChatTerminals().Supported() {
			return nil, hostID, errors.New(i18n.T("Host does not support chat terminals yet (upgrade jijm-host)", "主机版本过旧，不支持对话终端（请升级 jijm-host）"))
		}
		return h, hostID, nil
	}
	if a.isLocalHostID(hostID) {
		if h := a.Host(); h != nil && h.ChatTerminals().Supported() {
			return h, hostID, nil
		}
	}
	return nil, hostID, errors.New(i18n.T("Host is unavailable", "主机不可用"))
}

// hostChatTerminals supplies the embedded desktop host's chat terminal backend
// when running without a separate jijm-host process (e.g. JIJM_ROLE=embedded
// or unit tests).
func (a *App) hostChatTerminals() host.ChatTerminalsBackend {
	return host.NewHCChatTerminals(host.HCChatTerminalsConfig{
		HC: func() host.ChatTerminalsHC {
			if a.hc == nil {
				return nil
			}
			return a.hc
		},
		Stopping: func() bool { return a.stopping },
		Resolve: func(chatID, hintProjectID string) (host.ChatTerminalTarget, error) {
			projectID := strings.TrimSpace(hintProjectID)
			c := a.chatByID(chatID)
			if c != nil && strings.TrimSpace(c.meta.ProjectID) != "" {
				projectID = strings.TrimSpace(c.meta.ProjectID)
			}
			if projectID != "" {
				if p, ok := a.projectByID(projectID); ok {
					cwd := p.Path
					if c != nil {
						if ws := chatWorkspaceCwdFor(p, c.meta); ws != "" {
							cwd = ws
						}
					}
					return host.ChatTerminalTarget{On: p.Machine, Cwd: cwd}, nil
				}
			}
			return host.ChatTerminalTarget{Cwd: a.cwd}, nil
		},
		LoginArgv: func(on string) []string {
			if strings.TrimSpace(on) != "" {
				return hc.RemoteShellArgv()
			}
			return hc.LocalShellArgv("")
		},
	})
}

// toggleChatTerminalDock opens or collapses the active chat's bottom terminal
// dock. Opening when the chat has no terminals automatically starts Terminal 1.
func (a *App) toggleChatTerminalDock() {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		return
	}
	if b.open {
		b.open = false
		a.detachChatTerminal()
		a.chatTerminalDock().restoreComposer = true
		a.publishUI()
		return
	}
	b.open = true
	b.err = ""
	a.chatTerminalDock().wantFocus = true
	a.refreshChatTerminals(chat, true)
	a.publishUI()
}

// openChatTerminalDock ensures the dock is open for the active chat and starts
// a terminal if none exists yet.
func (a *App) openChatTerminalDock() {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		return
	}
	b.open = true
	b.err = ""
	a.chatTerminalDock().wantFocus = true
	a.refreshChatTerminals(chat, true)
	a.publishUI()
}

// newChatTerminal opens the dock (if closed) and creates a new terminal tab
// inside the active chat.
func (a *App) newChatTerminal() {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil || b.creating {
		return
	}
	b.open = true
	b.err = ""
	a.chatTerminalDock().wantFocus = true
	a.createChatTerminal(chat)
	a.publishUI()
}

// selectChatTerminal switches the active chat's dock to address.
func (a *App) selectChatTerminal(address string) {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		return
	}
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	b.active = address
	b.err = ""
	a.chatTerminalDock().wantFocus = true
	a.ensureChatTerminalAttached(chat, b)
	a.publishUI()
}

// closeChatTerminal kills and removes one terminal from the active chat.
func (a *App) closeChatTerminal(address string) {
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		return
	}
	address = strings.TrimSpace(address)
	if address == "" {
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	dock := a.chatTerminalDock()
	if dock.attachedChatID == chatID && dock.attachedAddress == address {
		a.detachChatTerminal()
	}

	next := make([]host.ChatTerminalInfo, 0, len(b.items))
	for _, item := range b.items {
		if item.Address != address {
			next = append(next, item)
		}
	}
	b.items = next
	if b.active == address {
		if len(b.items) > 0 {
			b.active = b.items[len(b.items)-1].Address
		} else {
			b.active = ""
			b.open = false
			dock.restoreComposer = true
		}
	}
	if b.open && b.active != "" {
		a.ensureChatTerminalAttached(chat, b)
	}
	a.publishUI()

	h, _, err := a.chatTerminalHost(chat)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatTerminalRPCTimeout)
		defer cancel()
		_ = h.ChatTerminals().Close(ctx, chatID, address)
	}()
}

// closeAllChatTerminals tears down all terminals belonging to chatID when the
// chat is archived or deleted.
func (a *App) closeAllChatTerminals(chat *chatState) {
	if chat == nil {
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	if chatID == "" {
		return
	}
	dock := a.chatTerminalDock()
	if dock.attachedChatID == chatID {
		a.detachChatTerminal()
	}
	delete(dock.byChat, chatID)

	h, _, err := a.chatTerminalHost(chat)
	if err != nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatTerminalRPCTimeout)
		defer cancel()
		_ = h.ChatTerminals().CloseAll(ctx, chatID)
	}()
}

// syncChatTerminalOnChatSwitch detaches the previous chat's terminal stream
// and refreshes/attaches the newly selected chat's dock if open.
func (a *App) syncChatTerminalOnChatSwitch() {
	dock := a.chatTerminalDock()
	chat, b := a.activeChatTerminalBucket()
	if chat == nil || b == nil {
		a.detachChatTerminal()
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	if dock.attachedChatID != "" && dock.attachedChatID != chatID {
		a.detachChatTerminal()
	}
	if b.open {
		a.refreshChatTerminals(chat, false)
	}
}

func (a *App) refreshChatTerminals(chat *chatState, autoCreate bool) {
	if chat == nil {
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	b := a.chatTerminalBucketFor(chatID)
	if b == nil {
		return
	}
	h, _, err := a.chatTerminalHost(chat)
	if err != nil {
		b.loading = false
		if b.open {
			b.err = err.Error()
		}
		a.publishUI()
		return
	}
	b.loading = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatTerminalRPCTimeout)
		defer cancel()
		items, err := h.ChatTerminals().List(ctx, chatID)
		a.submit(func() {
			if a.stopping {
				return
			}
			cur := a.chatTerminalDock().byChat[chatID]
			if cur == nil {
				return
			}
			cur.loading = false
			if err != nil {
				if cur.open {
					cur.err = err.Error()
				}
				a.publishUI()
				return
			}
			cur.err = ""
			cur.items = items
			if len(items) == 0 {
				cur.active = ""
				if a.chatTerminalDock().attachedChatID == chatID {
					a.detachChatTerminal()
				}
				if autoCreate && cur.open && a.activeChatID == chatID {
					if activeChat := a.chatByID(chatID); activeChat != nil {
						a.createChatTerminal(activeChat)
					}
				}
				a.publishUI()
				return
			}
			found := false
			for _, it := range items {
				if it.Address == cur.active {
					found = true
					break
				}
			}
			if !found {
				cur.active = items[0].Address
			}
			if cur.open && a.activeChatID == chatID {
				if activeChat := a.chatByID(chatID); activeChat != nil {
					a.ensureChatTerminalAttached(activeChat, cur)
				}
			}
			a.publishUI()
		})
	}()
}

func (a *App) createChatTerminal(chat *chatState) {
	if chat == nil {
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	projectID := strings.TrimSpace(chat.meta.ProjectID)
	b := a.chatTerminalBucketFor(chatID)
	if b == nil || b.creating {
		return
	}
	h, _, err := a.chatTerminalHost(chat)
	if err != nil {
		b.err = err.Error()
		a.publishUI()
		return
	}
	b.creating = true
	b.err = ""
	cwd := ""
	if p, ok := a.projectByID(projectID); ok {
		cwd = chatWorkspaceDir(chat, p)
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), chatTerminalRPCTimeout)
		defer cancel()
		info, err := h.ChatTerminals().Create(ctx, chatID, host.CreateChatTerminalReq{ProjectID: projectID, Cwd: cwd})
		a.submit(func() {
			if a.stopping {
				return
			}
			cur := a.chatTerminalDock().byChat[chatID]
			if cur == nil {
				return
			}
			cur.creating = false
			if err != nil {
				cur.err = err.Error()
				a.publishUI()
				return
			}
			cur.err = ""
			exists := false
			for i, it := range cur.items {
				if it.Address == info.Address {
					cur.items[i] = info
					exists = true
					break
				}
			}
			if !exists {
				cur.items = append(cur.items, info)
			}
			cur.active = info.Address
			if cur.open && a.activeChatID == chatID {
				if activeChat := a.chatByID(chatID); activeChat != nil {
					a.ensureChatTerminalAttached(activeChat, cur)
				}
			}
			a.publishUI()
		})
	}()
}

func (a *App) ensureChatTerminalAttached(chat *chatState, b *chatTerminalBucket) {
	if chat == nil || b == nil || !b.open || b.active == "" {
		return
	}
	chatID := strings.TrimSpace(chat.meta.ID)
	address := strings.TrimSpace(b.active)
	dock := a.chatTerminalDock()
	if dock.attachedChatID == chatID && dock.attachedAddress == address && (dock.screen != nil || dock.attaching) && !dock.exited && dock.attachErr == "" {
		return
	}
	a.attachChatTerminal(chat, address)
}

func (a *App) attachChatTerminal(chat *chatState, address string) {
	a.detachChatTerminal()
	dock := a.chatTerminalDock()
	chatID := strings.TrimSpace(chat.meta.ID)
	h, hostID, err := a.chatTerminalHost(chat)
	if err != nil {
		dock.attachErr = err.Error()
		a.publishUI()
		return
	}
	dock.gen++
	gen := dock.gen
	ctx, cancel := context.WithCancel(context.Background())
	dock.cancel = cancel
	dock.attachedChatID = chatID
	dock.attachedAddress = address
	dock.attachedHostID = hostID
	dock.attaching = true
	dock.attachErr = ""
	dock.exited = false
	dock.exitText = ""

	go func() {
		attachCtx, attachCancel := context.WithTimeout(ctx, chatTerminalRPCTimeout)
		conn, err := h.Terminal().Attach(attachCtx, host.ProjectRef{
			TerminalAddress: address,
			RunID:           host.ChatTerminalAddressPrefix + address,
		}, host.DefaultTerminalCols, host.DefaultTerminalRows)
		attachCancel()
		if err != nil {
			a.submit(func() {
				if a.stopping || dock.gen != gen {
					return
				}
				dock.attaching = false
				dock.attachErr = err.Error()
				a.publishUI()
			})
			return
		}
		screen, err := appTerminalScreen(conn, false)
		if err != nil {
			_ = conn.Close()
			a.submit(func() {
				if a.stopping || dock.gen != gen {
					return
				}
				dock.attaching = false
				dock.attachErr = err.Error()
				a.publishUI()
			})
			return
		}
		if sized, ok := conn.(host.FrameResizer); ok {
			sized.BindFrameSize(func(c, r int) {
				screen.Resize(c, r)
			})
		}
		if ctx.Err() != nil {
			_ = screen.Close()
			_ = conn.Close()
			return
		}
		a.submit(func() {
			if a.stopping || dock.gen != gen {
				_ = screen.Close()
				_ = conn.Close()
				return
			}
			dock.attaching = false
			dock.attachErr = ""
			dock.conn = conn
			dock.screen = screen
			dock.font = terminalFontState{}
			a.publishUI()
			go a.watchChatTerminalConn(gen, chatID, address, conn)
		})
	}()
}

func (a *App) watchChatTerminalConn(gen int, chatID, address string, conn host.Conn) {
	<-conn.Done()
	text := i18n.T("Terminal exited", "终端已退出")
	if info, ok := conn.(host.ExitInfo); ok {
		code, hasCode, msg := info.Exit()
		switch {
		case hasCode && code == 0:
			text = i18n.T("Process exited (0)", "进程已正常退出 (0)")
		case hasCode:
			text = fmt.Sprintf(i18n.T("Process exited (%d)", "进程已退出 (%d)"), code)
		case strings.TrimSpace(msg) != "":
			text = strings.TrimSpace(msg)
		}
	}
	a.submit(func() {
		dock := a.chatTerminalDock()
		if a.stopping || dock.gen != gen {
			return
		}
		dock.exited = true
		dock.exitText = text
		if b := dock.byChat[chatID]; b != nil {
			for i := range b.items {
				if b.items[i].Address == address {
					b.items[i].Status = "exited"
					break
				}
			}
		}
		a.publishUI()
	})
}

func (a *App) detachChatTerminal() {
	dock := a.chatTerminalDock()
	dock.gen++
	if dock.cancel != nil {
		dock.cancel()
		dock.cancel = nil
	}
	if dock.screen != nil {
		_ = dock.screen.Close()
		dock.screen = nil
	}
	if dock.conn != nil {
		_ = dock.conn.Close()
		dock.conn = nil
	}
	dock.attachedChatID = ""
	dock.attachedAddress = ""
	dock.attachedHostID = ""
	dock.attaching = false
	dock.attachErr = ""
	dock.exited = false
	dock.exitText = ""
}
