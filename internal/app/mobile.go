package app

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"

	"jijm/internal/chatengine"
	"jijm/internal/core"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

const (
	remoteChatItems     = mobilehost.ChatItemLimit
	remoteTerminalLimit = 64 << 10
)

var truncateUTF8 = mobilehost.TruncateUTF8

func (a *App) Snapshot() remote.Snapshot {
	return mobilehost.WorkspaceSnapshot(a.state.Seq, a.projects, a.runs, a.mobileChatListState())
}

func (a *App) mobileChatListState() []mobilehost.ChatListState {
	chats := make([]mobilehost.ChatListState, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil || chatArchived(c) {
			continue
		}
		facts := c.itemFacts()
		chats = append(chats, mobilehost.ChatListState{
			Meta: c.meta, Items: c.items, Preview: mobilehost.ChatPreview(c.items), Working: c.sending || c.orchWorking,
			PendingApproval: facts.hasPending, PendingQuestion: facts.hasPendingQuestion,
			Unread:         a.unread[c.meta.ID],
			ReplyAttention: c.replyAttention,
		})
	}
	return chats
}

func (a *App) Chat(chatID string) (remote.ChatSnapshot, error) {
	snapshot, resolveImages, err := a.CaptureChat(chatID)
	if resolveImages != nil {
		resolveImages(snapshot.Items)
	}
	return snapshot, err
}

func (a *App) CaptureChat(chatID string) (remote.ChatSnapshot, func([]remote.ChatItem), error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSnapshot{}, nil, remote.ErrUnknownChat
	}
	fallback := func() chatFileOrigin { return a.chatFileOriginFor(c) }
	snapshot, resolveImages := mobilehost.CaptureChat(uint64(c.itemsRev), c.items, fallback)
	return snapshot, resolveImages, nil
}

func (a *App) ChatVersion(chatID string) uint64 {
	c := a.chatByID(chatID)
	if c == nil {
		return 0
	}
	return uint64(c.itemsRev)
}

// ChatSettings projects one chat's model, reasoning effort and permission
// mode for the phone's settings chips. It is called on the UI thread and
// only reads in-memory state, so Publish can afford one call every tick.
func (a *App) ChatSettings(chatID string) (remote.ChatSettings, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSettings{}, remote.ErrUnknownChat
	}
	engineID := chatEngineID(c.meta)
	mode := permissionModeForChat(c.meta)
	efforts := a.chatEffortChoices(c)
	settings := remote.ChatSettings{
		Engine:        string(engineID),
		EngineName:    engineID.Name(),
		Model:         c.meta.Model,
		ModelName:     a.composerModelName(c),
		ModelsLoaded:  c.modelsLoaded,
		Models:        make([]remote.ChatSettingsChoice, 0, len(c.models)+1),
		Effort:        c.meta.Effort,
		EffortName:    effortName(c.meta.Effort),
		Efforts:       make([]remote.ChatSettingsChoice, 0, len(efforts)),
		Mode:          mode,
		ModeName:      permissionModeName(mode),
		Modes:         make([]remote.ChatSettingsMode, 0, len(permissionModeChoices)),
		ModelPending:  c.modelPending,
		ModelError:    c.modelError,
		EffortPending: c.effortPending,
		EffortError:   c.effortError,
		ModePending:   c.modePending,
		ModeError:     c.modeError,
	}
	if ChatRoleOf(c.meta) == ChatRoleUser && !a.chatIsRemote(c) {
		settings.Engines = make([]remote.ChatSettingsChoice, 0, len(chatEngineChoices))
		for _, choice := range chatEngineChoices {
			settings.Engines = append(settings.Engines, remote.ChatSettingsChoice{
				Value: string(choice),
				Name:  choice.Name(),
			})
		}
	}
	// The default choice is always present, so the chips can always return
	// to the global preference with an empty value.
	settings.Models = append(settings.Models, remote.ChatSettingsChoice{Name: "默认"})
	for _, model := range c.models {
		name := model.DisplayName
		if name == "" {
			name = model.Value
		}
		settings.Models = append(settings.Models, remote.ChatSettingsChoice{Value: model.Value, Name: name})
	}
	for _, choice := range efforts {
		settings.Efforts = append(settings.Efforts, remote.ChatSettingsChoice{Value: choice, Name: effortName(choice)})
	}
	for _, choice := range permissionModeChoices {
		settings.Modes = append(settings.Modes, remote.ChatSettingsMode{
			Value:       choice,
			Name:        permissionModeName(choice),
			Description: permissionModeDescription(choice),
		})
	}
	return settings, nil
}

func (a *App) ChatCommandsSnapshot(chatID string) (remote.ChatCommandsResult, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatCommandsResult{}, remote.ErrUnknownChat
	}
	st := a.chatCommands(c)
	commands := c.commands
	if !c.commandsLoaded {
		commands = st.cache
	}
	result := remote.ChatCommandsResult{
		Commands: make([]remote.ChatCommand, 0, len(commands)),
		Loaded:   c.commandsLoaded,
		Error:    st.err,
		Revision: uint64(st.requestID),
	}
	for _, command := range commands {
		result.Commands = append(result.Commands, remote.ChatCommand{
			Name:         command.Name,
			Description:  command.Description,
			ArgumentHint: command.ArgumentHint,
			Aliases:      append([]string(nil), command.Aliases...),
			Builtin:      command.Builtin,
		})
	}
	if c.orchErr != "" && !c.commandsLoaded {
		result.Error = c.orchErr
	}
	return result, nil
}

func (a *App) RefreshChatCommands(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	return a.refreshChatCommands(c)
}

// SetChatModel applies a model choice from the phone. The acknowledgement
// arrives later, exactly like a desktop click.
func (a *App) SetChatModel(chatID, value string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.setChatModel(c, value)
	return nil
}

// SetChatEffort applies a reasoning-effort choice from the phone.
func (a *App) SetChatEffort(chatID, value string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !slices.Contains(a.chatEffortChoices(c), value) {
		return remote.ErrUnsupported
	}
	a.setChatEffort(c, value)
	return nil
}

// SetChatPermission applies a permission-mode choice from the phone.
func (a *App) SetChatPermission(chatID, value string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.setChatPermissionMode(c, value)
	return nil
}

// SetChatEngine switches the chat's active engine from the phone.
func (a *App) SetChatEngine(chatID, value string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	return a.switchChatEngine(c, chatengine.ID(value), a.chatEngineCarry(c))
}

// SubscribeChat replays a chat's transcript if this process has not tried
// yet. The replay reads the transcript in the background.
func (a *App) SubscribeChat(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	if !a.historyTried[chatID] {
		a.replayChatHistory(c)
	}
	return nil
}

func (a *App) MarkChatRead(chatID string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	a.clearChatUnread(chatID)
	return nil
}

// Send delivers a message from the phone. Uploads become in-memory
// attachments; their bytes stay in RAM and user-row chat.image serves them
// back. It never writes the desktop draft. itemID, when set, is the phone's
// document item id: the host writes the row under that id so the phone can
// merge it with the copy it queued offline instead of showing it twice. A
// repeated send of an item the host already accepted is acknowledged without
// executing it again.
func (a *App) Send(chatID, text, itemID string, uploads []remote.ChatImageUpload) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrUnknownChat
	}
	var images []ChatImage
	if len(uploads) > 0 {
		images = make([]ChatImage, 0, len(uploads))
		for _, upload := range uploads {
			// Source stays nil: decoding belongs off the UI thread, and a
			// user-row chat.image decodes these bytes on the server goroutine.
			images = append(images, ChatImage{
				Name:      upload.Name,
				MediaType: upload.MediaType,
				Data:      upload.Data,
			})
		}
	}
	return a.sendToChat(c, text, images, itemID)
}

// sendToChat queues one turn for a specific chat without touching the
// composer draft. Text may be empty when the turn carries images.
//
// itemID, when set and a document layer is open, names a row the phone has
// already written into its own chat document. The host never creates that
// row: until the item.add has synced the call fails with the retryable
// remote.ErrNotReady, and afterwards it runs the stored row in place. Only a
// row with no exec state runs; a queued, waiting_blob, running, done, error
// or interrupted row is left to the executor, where item.retry is the only
// way to re-queue a failed or interrupted turn. Without a document layer,
// and for the legacy itemID == "" inline path, the turn still writes its own
// row.
func (a *App) sendToChat(c *chatState, text string, images []ChatImage, itemID string) error {
	text = strings.TrimSpace(text)
	if c == nil || a.chatByID(c.meta.ID) != c {
		return remote.ErrUnknownChat
	}
	if text == "" && len(images) == 0 {
		return nil
	}
	if itemID != "" && a.localDocs != nil {
		// The phone re-sends its queued item after a reconnect. Never append
		// a copy of a row only the phone's document holds: that row would be
		// authored by this device while the phone's item.add stays
		// phone-authored, and first-writer-wins per replica would leave the
		// two copies disagreeing on author, HLC and created_ms forever.
		// Without a document layer (another jijm process owns the directory)
		// there is no stored state to consult; the mark* helpers are
		// nil-safe, so the turn still runs normally.
		state, exists, err := a.localDocs.ChatItemExec(c.meta.ID, itemID)
		if err != nil {
			return err
		}
		if !exists {
			// The phone's own document already holds the row; let it retry
			// after the document sync lands instead of fabricating one here.
			return remote.ErrNotReady
		}
		if len(images) > 0 {
			// The document carries only content addresses. A re-send is the
			// existing way bytes reach the host, so store them before the
			// state check: an item in waiting_blob can then run, and an item
			// the executor has not claimed yet has its bytes on hand.
			if err := a.localDocs.PutChatBlobs(c.meta.ID, images); err != nil {
				return err
			}
		}
		if state != "" {
			// The executor owns every row that has an exec state. queued,
			// waiting_blob and running are in flight, done is settled, and
			// error or interrupted wait for item.retry; a chat.send must not
			// restart any of them behind the person's back.
			return nil
		}
		// A row restored from a document carries msg:<doc id> as its
		// projection id. The phone sent it under the document id, so adopt
		// that id before the turn: the queued/running/done writes must land
		// on this same row.
		adoptPhoneRowID(c, itemID)
		// The row exists but never ran (for example the host restarted
		// between syncing it and starting the turn): execute in place.
		if !c.sending && (c.orch != nil || a.runCtx != nil) {
			a.clearChatUnread(c.meta.ID)
			c.pending = append(c.pending, pendingTurn{
				text: text, images: images, id: itemID, phone: true,
			})
			a.beginPhoneTurn(c)
			return nil
		}
		if c.sending {
			return remote.ErrBusy
		}
		return remote.ErrNotReady
	}
	a.adoptLegacyOrch(c)
	if c.sending {
		return remote.ErrBusy
	}
	if c.orch == nil && a.runCtx == nil {
		return remote.ErrNotReady
	}
	c.busyNotified = false
	a.sendTurnFor(c, text, images, itemID)
	return nil
}

// NewChat creates a chat in the project (or the current one when empty) and
// returns its id. The desktop switches to it, which is acceptable because
// the same person is operating both.
func (a *App) NewChat(projectID string) (string, error) {
	if a.stopping || a.runCtx == nil {
		return "", remote.ErrNotReady
	}
	a.newChatForProject(strings.TrimSpace(projectID))
	c := a.active()
	if c == nil {
		return "", remote.ErrNotReady
	}
	return c.meta.ID, nil
}

// ResolveApproval answers a pending permission card. A question card never
// takes this path: allowing or denying it would drop the answers the tool
// waits for, so it is answered through AnswerQuestion instead.
func (a *App) ResolveApproval(chatID string, permissionID int, allow bool) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for _, item := range c.items {
		if item.Kind != ChatPermission || item.PermissionID != permissionID ||
			item.PermissionState != permissionPending {
			continue
		}
		if len(item.Questions) > 0 {
			return remote.ErrUnsupported
		}
		if _, ok := c.orch.(interface{ DecidePermission(int, bool) error }); !ok {
			return remote.ErrUnsupported
		}
		a.decidePermission(c, item, allow)
		return nil
	}
	return remote.ErrStale
}

// AnswerQuestion answers a pending AskUserQuestion card from the phone. The
// answers are keyed by question text, exactly like the sidecar expects. Every
// question must have an answer and no unknown key may appear; an incomplete
// map is rejected whole so the card never settles with a partial answer.
func (a *App) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ErrStale
	}
	for _, item := range c.items {
		if item.Kind != ChatPermission || item.PermissionID != permissionID {
			continue
		}
		if len(item.Questions) == 0 {
			return remote.ErrUnsupported
		}
		if item.PermissionState != permissionPending {
			return remote.ErrStale
		}
		session, ok := c.orch.(interface {
			AnswerQuestion(int, map[string]string) error
		})
		if !ok {
			return remote.ErrUnsupported
		}
		valid, ok := questionAnswersFor(item.Questions, answers)
		if !ok {
			return remote.ErrStale
		}
		a.answerQuestionCard(c, item, session, valid)
		return nil
	}
	return remote.ErrStale
}

// Interrupt validates a run on the UI thread and starts the hc interrupt in
// the background, exactly like the run card's button.
func (a *App) Interrupt(runID string) error {
	r, ok := a.runByID(strings.TrimSpace(runID))
	if !ok || r.State != "live" {
		return remote.ErrUnknownRun
	}
	if a.workerRPC() == nil {
		return remote.ErrNotReady
	}
	if a.workerBusy(r.ID) {
		a.mobileNotice("上一个操作仍在进行，请稍后再试", true)
		return nil
	}
	a.interruptRun(r)
	return nil
}

// InterruptChat stops one chat's current turn on this host, exactly like the
// desktop's stop control: the chat's sidecar is interrupted, and every
// worker it started stays alive. It runs on the UI thread and only starts
// the interrupt, so the server can call it synchronously.
func (a *App) InterruptChat(chatID string) error {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil {
		return remote.ErrUnknownChat
	}
	if a.chatIsRemote(c) {
		return remote.ErrUnsupported
	}
	if !c.orchWorking && !c.sending && c.orch == nil {
		return remote.ErrNotReady
	}
	a.interruptChatTurn(c)
	return nil
}

func (a *App) RestartChat(chatID string) error {
	c := a.chatByID(strings.TrimSpace(chatID))
	if c == nil || a.chatIsRemote(c) {
		return remote.ErrUnknownChat
	}
	if a.runCtx == nil || a.stopping {
		return remote.ErrNotReady
	}
	a.forceRestartChatOrchestrator(c)
	return nil
}

// Terminal returns the latest cached terminal projection and whether a read
// is in flight. The returned Address is empty when hc is unavailable, which
// the server maps to not_ready.
func (a *App) Terminal(runID string) (remote.TerminalText, bool) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || (a.hc == nil && a.hcWorker == nil) {
		return remote.TerminalText{}, false
	}
	text := remote.TerminalText{Address: r.Terminal}
	if out := a.outputs[r.Terminal]; out != nil {
		text.Text = truncateUTF8(out.Text, remoteTerminalLimit)
		text.Complete = out.Complete
		if !out.At.IsZero() {
			text.AtMS = out.At.UnixMilli()
		}
	}
	return text, a.reading[r.Terminal]
}

// RequestTerminal schedules a background terminal.read for a subscribed run.
// readLater keeps at most one read in flight per address.
func (a *App) RequestTerminal(runID string) {
	r, ok := a.runByID(runID)
	if !ok || r.Terminal == "" || a.hc == nil {
		return
	}
	a.readLater(r.Terminal, historyLines)
}

func remoteChatStatus(c *chatState, runs []Run) (string, bool) {
	pending := c.itemFacts().hasPending
	return core.ChatActivity(c.meta.ID, runs, c.sending || c.orchWorking, pending), pending
}

// mobileRelayConfig is the persisted Cloudflare relay configuration. Room is
// 32 lowercase hex and HostKey is 32 random bytes in raw base64url; both are
// generated on first enable and never placed in a pairing link (spec §9.3).
// mobileServerAPI is the listener surface the app drives. The real
// implementation is remote.Server; tests replace it through newMobileServer
// so they never bind a socket.
var (
	mobileLogOnce   sync.Once
	mobileLogHandle *log.Logger
)

// mobileLog returns the listener's diagnostic logger. It appends to
// ~/Library/Logs/jijm/mobile.log and mirrors every line to stderr; log.Logger
// serializes the concurrent callers. It is opened once on first use. The
// listener never logs PSK or certificate material.
func mobileLog() *log.Logger {
	mobileLogOnce.Do(func() {
		writers := []io.Writer{os.Stderr}
		if home, err := os.UserHomeDir(); err == nil {
			dir := filepath.Join(home, "Library", "Logs", "jijm")
			if err := os.MkdirAll(dir, 0o755); err == nil {
				path := filepath.Join(dir, "mobile.log")
				if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
					writers = append(writers, f)
				}
			}
		}
		mobileLogHandle = log.New(io.MultiWriter(writers...), "jijm mobile: ", log.LstdFlags|log.Lmicroseconds)
	})
	return mobileLogHandle
}

// mobilePairingState is the pairing modal's state. The URI contains the
// device PSK, so it is never logged, notified, or persisted anywhere but
// mobile.json (spec 8.3).
type mobilePairingState struct {
	open       bool
	deviceName string
	deviceID   string
	uri        string
	mobilePairingQRState
	// resetOpen shows the destructive confirmation for removing every
	// device; the old two-click label was too easy to miss.
	resetOpen bool
	err       string
}

// mobileRestoreDelays is the bounded backoff after a launch restore fails to
// bind. The previous instance can hold the UDP port for a few seconds while
// it exits; the first attempt is immediate, and these delays schedule the
// retries. It is a variable so a test can shorten the episode.
// startMobile binds the listener and records that the person enabled it.
// Callers on the settings path run it directly; generating one certificate
// and binding one socket are short, and the spec asks the toggle to report
// a listen failure inline (spec 8.4). It is a ruling recorded in the
// ledger: unlike Backend calls, this is a user action, not connection I/O.
func (a *App) startMobile() error {
	if err := a.guiHostOwned(); err != nil {
		return err
	}
	err := a.mobileHost.Start()
	a.syncPowerAwake()
	return err
}

func (a *App) stopMobile() {
	a.mobileHost.Stop()
	a.mobilePairing.open = false
	a.mobilePairing.uri = ""
	a.mobilePairing.clearQR()
	a.syncPowerAwake()
}

func (a *App) setMobileEnabled(on bool) error {
	if a.guiClient {
		return a.changeLocalMobile(remote.LocalMobileRequest{Action: "enabled", Enabled: &on}, func(msg string) {
			a.settingsForm.mobileErr = msg
		})
	}
	err := a.mobileHost.SetEnabled(on)
	a.syncPowerAwake()
	return err
}

func (a *App) setMobilePort(port int) error {
	if a.guiClient {
		if err := validateMobilePort(port); err != nil {
			return err
		}
		return a.changeLocalMobile(remote.LocalMobileRequest{Action: "port", Port: port}, func(msg string) {
			a.settingsForm.mobileErr = msg
		})
	}
	return a.mobileHost.SetPort(port)
}

func (a *App) setMobileRelayURL(raw string) error {
	if a.guiClient {
		return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.url", URL: raw}, func(msg string) {
			a.settingsForm.mobileRelayErr = msg
		})
	}
	return a.mobileHost.SetRelayURL(raw)
}

func (a *App) setMobileRelayEnabled(on bool) error {
	if a.guiClient {
		return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.enabled", Enabled: &on}, func(msg string) {
			a.settingsForm.mobileRelayErr = msg
		})
	}
	return a.mobileHost.SetRelayEnabled(on)
}

func (a *App) regenerateMobileRelayRoom() error {
	if a.guiClient {
		return a.changeLocalMobile(remote.LocalMobileRequest{Action: "relay.regenerate"}, func(msg string) {
			a.settingsForm.mobileRelayErr = msg
		})
	}
	return a.mobileHost.RegenerateRelayRoom()
}

func (a *App) mobileNotice(text string, isError bool) { a.mobileHost.Notice(text, isError) }

func (a *App) startMobileIfEnabled() {
	a.mobileHost.StartIfEnabled()
	a.syncPowerAwake()
}

func (a *App) mobileListening() bool {
	if a.guiClient {
		return a.localMobile.state.Listening
	}
	return a.mobileHost.Listening()
}

func (a *App) mobileConnectedCount() int {
	if a.guiClient {
		return a.localMobile.state.Connected
	}
	return a.mobileHost.ConnectedCount()
}

func (a *App) syncMobileLastSeen() bool { return a.mobileHost.SyncLastSeen() }

func (a *App) mobileStateChanged() {
	if a.mobileHost != nil {
		a.mobileHost.PublishSoon()
	}
}

func (a *App) mobileWakePublish() {
	if a.mobileHost != nil {
		a.mobileHost.WakePublish()
	}
}

var (
	orderMobileHosts = mobilehost.OrderHosts
	mobileHostIP     = mobilehost.HostIP
	mobileHostCIDR   = mobilehost.HostCIDR
)

// mobileLastSeenLabel is the device list's quiet last-seen cell.
func mobileLastSeenLabel(ms int64) string {
	if ms <= 0 {
		return "未连接"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

// openMobilePairing shows the pairing modal. With an existing device it
// reuses the last one so the QR is shown immediately; otherwise the person
// presses 新建设备 to create the first one.
func (a *App) openMobilePairing() {
	p := &a.mobilePairing
	p.open = true
	if strings.TrimSpace(p.deviceName) == "" {
		p.deviceName = "iPhone"
	}
	p.resetOpen = false
	p.err = ""
	if a.guiClient {
		p.uri = ""
		p.clearQR()
		devices := a.localMobile.state.Devices
		if a.mobileListening() && len(devices) > 0 {
			_ = a.requestLocalPairing(remote.LocalMobileRequest{Action: "pair", DeviceID: devices[len(devices)-1].ID})
		} else {
			a.refreshLocalMobile()
		}
		return
	}
	a.pruneExpiredMobileDevices()
	if a.mobileHost.Server == nil {
		p.err = "先启用移动端连接"
		p.uri = ""
		p.clearQR()
		return
	}
	if len(a.mobileHost.Config.Devices) > 0 {
		p.deviceID = a.mobileHost.Config.Devices[len(a.mobileHost.Config.Devices)-1].ID
	}
	a.refreshMobilePairing()
}

var pendingPairingExpired = mobilehost.PendingPairingExpired

func (a *App) pruneExpiredMobileDevices() {
	if !a.guiClient {
		a.mobileHost.PruneExpiredDevices()
	}
}

// newMobileDevice creates the device that the current QR will pair. The
// device record exists on the server before the phone connects, so the PSK
// in the URI is already trusted.
func (a *App) newMobileDevice() error {
	if a.guiClient {
		return a.requestLocalPairing(remote.LocalMobileRequest{Action: "pair", Name: a.mobilePairing.deviceName})
	}
	name := strings.TrimSpace(a.mobilePairing.deviceName)
	if name == "" {
		name = "iPhone"
	}
	device, err := remote.NewDevice(name)
	if err != nil {
		a.mobilePairing.err = err.Error()
		return err
	}
	a.mobileHost.Config.Devices = append(a.mobileHost.Config.Devices, device)
	a.mobilePairing.deviceID = device.ID
	a.mobilePairing.resetOpen = false
	if a.mobileHost.Server != nil {
		a.mobileHost.Server.SetDevices(a.mobileHost.Config.Devices)
	}
	if err := a.saveMobileConfig(); err != nil {
		a.mobilePairing.err = err.Error()
		return err
	}
	a.refreshMobilePairing()
	return nil
}

// refreshMobilePairing rebuilds the URI and QR for the selected device. The
// URI is derived on demand and never cached outside the modal state.
func (a *App) refreshMobilePairing() {
	p := &a.mobilePairing
	p.uri = ""
	p.clearQR()
	p.err = ""
	if a.mobileHost.Server == nil {
		return
	}
	device, found := a.mobilePairingDevice(p.deviceID)
	if !found {
		return
	}
	if pendingPairingExpired(device, time.Now()) {
		p.err = "配对已过期，请重新新建设备"
		return
	}
	a.mobileHost.HostAddrs = a.mobileHost.Hosts()
	uri, err := a.mobileHost.Server.PairingURI(device.ID, device.Name, a.mobileHost.HostAddrs)
	if err != nil {
		p.err = err.Error()
		return
	}
	png, err := qrcode.Encode(uri, qrcode.Medium, 512)
	if err != nil {
		p.err = err.Error()
		return
	}
	if err := p.setQRPNG(png); err != nil {
		p.err = err.Error()
		return
	}
	p.uri = uri
}

// mobilePairingDevice resolves the selected device from the listener first:
// its copy carries the LastSeen that a completed handshake sets, while the
// persisted list may lag one publish tick behind.
func (a *App) mobilePairingDevice(id string) (remote.Device, bool) {
	if id == "" {
		return remote.Device{}, false
	}
	if a.mobileHost.Server != nil {
		for _, device := range a.mobileHost.Server.Devices() {
			if device.ID == id {
				return device, true
			}
		}
	}
	for _, device := range a.mobileHost.Config.Devices {
		if device.ID == id {
			return device, true
		}
	}
	return remote.Device{}, false
}

// removeMobileDevice forgets one paired phone; SetDevices closes its live
// connections immediately.
func (a *App) removeMobileDevice(id string) error {
	if a.guiClient {
		return a.requestLocalPairing(remote.LocalMobileRequest{Action: "remove", DeviceID: id})
	}
	kept := make([]remote.Device, 0, len(a.mobileHost.Config.Devices))
	for _, d := range a.mobileHost.Config.Devices {
		if d.ID != id {
			kept = append(kept, d)
		}
	}
	a.mobileHost.Config.Devices = kept
	if a.mobilePairing.deviceID == id {
		a.mobilePairing.deviceID = ""
	}
	if a.mobileHost.Server != nil {
		a.mobileHost.Server.SetDevices(a.mobileHost.Config.Devices)
	}
	if err := a.saveMobileConfig(); err != nil {
		return err
	}
	a.refreshMobilePairing()
	return nil
}

// resetMobilePairing removes every device. The modal asks for confirmation
// before calling this.
func (a *App) resetMobilePairing() {
	if a.guiClient {
		if a.requestLocalPairing(remote.LocalMobileRequest{Action: "reset"}) == nil {
			a.mobilePairing.resetOpen = false
		}
		return
	}
	a.mobileHost.Config.Devices = []remote.Device{}
	if a.mobileHost.Server != nil {
		a.mobileHost.Server.SetDevices(nil)
	}
	a.mobilePairing.deviceID = ""
	a.mobilePairing.uri = ""
	a.mobilePairing.qr = nil
	a.mobilePairing.resetOpen = false
	a.mobilePairing.err = ""
	_ = a.saveMobileConfig()
}
