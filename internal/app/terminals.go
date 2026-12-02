package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"jijm/internal/hc"
)

// The 终端 section of the sidebar owns the person's own terminals, and hc
// owns the terminals themselves. Every entry here is one hc terminal: an
// address, the name it was given, the machine it runs on and the directory it
// started in. The list is not tied to a chat or a project, so switching views
// never ends a program, and deleting a chat or a project never touches one.
//
// A terminal is visible to every launch because it carries
// jijm.terminal=1 + jijm.terminal.name=<name> in hc's label map; the next
// launch adopts it from hc's own record. Terminals an earlier build started
// for one chat or project scope (jijm.shell=1) are adopted once as ordinary
// terminals, since hc has no call that would rewrite their labels.
const (
	terminalLabel        = "jijm.terminal"
	terminalNameLabel    = "jijm.terminal.name"
	terminalProjectLabel = "jijm.project"
	terminalPresetLabel  = "jijm.terminal.preset"
	// terminalHCNameLabel carries the Run's own name (terminal-N) in hc's
	// labels. The projection can report a terminal before the Run's reply
	// reaches its row, and the display name is not unique enough to match by;
	// this name is.
	terminalHCNameLabel = "jijm.terminal.hcname"
	// terminalNamePrefix is the automatic name every new terminal gets.
	terminalNamePrefix = "终端 "
	// maxTerminalNameRunes is the longest name the rename form accepts.
	maxTerminalNameRunes = 40
	// terminalHomeCwd stands in for "start in the home directory" when hc
	// runs the shell on another machine.
	terminalNoCwd = ""
)

// terminalItem is one row of the 终端 section and, while it is selected, the
// page's live view of that terminal. Only the selected entry holds a stream
// and an emulator; the others are exactly what hc reports about them.
type terminalItem struct {
	address string
	// name is the display name. label is the name written into hc's labels,
	// which never changes: a rename is a local display name (hc has no
	// label-update call), kept in the settings file and applied on adoption
	// while label still matches.
	name  string
	label string
	// hcName is the name hc keeps for this terminal. It must be one
	// hc.ValidName accepts, so it is a separate ASCII name: the display
	// name is Chinese, and hc refuses it. A restart reuses it.
	hcName string
	// legacy marks a terminal adopted from an earlier build's per-scope
	// shell. It has no terminal label of its own.
	legacy bool
	// host is the hc machine the terminal runs on; empty or "local" is this
	// machine.
	host string
	// jijmHost is the paired jijm host whose personal shell this row follows
	// through the host interface. Empty means an hc terminal (host above).
	// hostName displays jijmHost: the pairing record's name.
	jijmHost string
	hostName string
	// projectID binds this terminal to a project so it renders under that
	// project in the sidebar and is readable by the project bot. Empty means
	// a global personal terminal in the bottom 终端 section.
	projectID string
	// presetID records the quick-launch preset used to start this terminal.
	presetID string
	// launchCommand is sent into the login shell once after hc.Run starts.
	launchCommand string
	// remoteAddress is the raw hc address on jijmHost for a remote project
	// terminal (used for terminal.attach and terminal.project.* RPCs).
	remoteAddress string
	cwd           string

	phase   shellPhase
	err     string
	exitErr error

	conn    terminalConn
	screen  terminalScreen
	observe bool
	cancel  context.CancelFunc
	// gen invalidates results from a stream the entry has already left.
	gen     int
	retries int
	// retryTimer is the pending reconnect backoff. A late callback only meets
	// a generation check.
	retryTimer  *time.Timer
	connectedAt time.Time
	// start is the Run still in flight, nil once it answered.
	start *shellStart
	// startGen identifies the Run that may install a stream. Only a close, a
	// restart or a new start bumps it: leaving the page never cancels a start.
	startGen int
	// restartGen identifies one restart, so navigating away cannot cancel the
	// new Run that follows the old terminal's kill.
	restartGen int
	// seen records that hc's projection listed this address once. A row is
	// only dropped for absence after it was seen: a Run's address may not be
	// in a snapshot that was taken just before it was created.
	seen bool
	// hostAttaching marks a paired host's attach in flight, and hostRetryAt
	// delays the next attempt after a failure. They belong to rows with
	// jijmHost set; an hc terminal uses start and retryTimer instead.
	hostAttaching bool
	hostRetryAt   time.Time
}

// attached reports whether the entry holds a live view of its terminal.
func (t *terminalItem) attached() bool {
	return t.conn != nil || t.screen != nil || t.cancel != nil
}

// terminalsState is the 终端 section's plain state. It lives on the UI
// thread; background Run/attach work hands results back through shellPost.
type terminalsState struct {
	items []*terminalItem
	// selected is the entry whose page replaces the chat column, and the one
	// terminal with an attach stream. Nil means the chat is on view.
	selected *terminalItem
	panel    *terminalItem
	// closed names terminals an explicit action ended in this process, so a
	// stale hc projection cannot offer them again.
	closed map[string]bool
	// stale means the hc client changed and the list still describes the old
	// daemon: adoption waits for the new client's snapshot.
	stale bool
	// picker is the host chooser the + control opens when more than one
	// machine is online.
	picker bool
	// restoreComposer asks the chat's composer to take the keyboard back on
	// the frame after the page closes, exactly as the find bar does.
	restoreComposer bool
}

// terminalsView returns the section's state with its maps ready.
func (a *App) terminalsView() *terminalsState {
	if a.terminals.closed == nil {
		a.terminals.closed = make(map[string]bool)
	}
	return &a.terminals
}

// terminalPageOpen reports whether a terminal page replaces the chat column.
func (a *App) terminalPageOpen() bool {
	return a.terminals.selected != nil
}

// terminalSelected is the entry on view, or nil for the chat.
func (a *App) terminalSelected() *terminalItem {
	return a.terminals.selected
}

// terminalByAddress finds the entry one hc address belongs to.
func (a *App) terminalByAddress(address string) *terminalItem {
	if address == "" {
		return nil
	}
	for _, item := range a.terminals.items {
		if item.address == address {
			return item
		}
	}
	return nil
}

// key is the stable name a row is renamed and remembered by: its hc address,
// or the paired host it follows. A host-backed row has no hc address, and the
// prefix cannot collide with one.
func (t *terminalItem) key() string {
	if t == nil {
		return ""
	}
	if t.jijmHost != "" {
		if t.remoteAddress != "" {
			return "jijm:" + t.jijmHost + ":" + t.remoteAddress
		}
		return "jijm:" + t.jijmHost
	}
	return t.address
}

// terminalRowKey returns a UI transition key unique across every terminal row,
// including multiple remote project terminals on the same paired host.
func terminalRowKey(t *terminalItem) string {
	if t == nil {
		return ""
	}
	if t.jijmHost != "" {
		if t.remoteAddress != "" {
			return "jijm:" + t.jijmHost + ":" + t.remoteAddress
		}
		return fmt.Sprintf("jijm:%s:%p", t.jijmHost, t)
	}
	if t.address != "" {
		return t.address
	}
	return fmt.Sprintf("ptr:%p", t)
}

// terminalByKey finds the entry one row key belongs to.
func (a *App) terminalByKey(key string) *terminalItem {
	if key == "" {
		return nil
	}
	for _, item := range a.terminals.items {
		if item.key() == key {
			return item
		}
	}
	return nil
}

// machineLabel names the machine a row and a page show for this terminal: an
// hc machine, this machine, or the paired host the row follows.
func (t *terminalItem) machineLabel() string {
	if t == nil {
		return ""
	}
	if t.jijmHost != "" {
		if t.hostName != "" {
			return t.hostName
		}
		return "host"
	}
	return terminalHostLabel(t.host)
}

// terminalInList reports whether this row is still the list's own.
func (a *App) terminalInList(item *terminalItem) bool {
	for _, it := range a.terminals.items {
		if it == item {
			return true
		}
	}
	return false
}

// removeTerminalItem drops one entry from the list.
func (a *App) removeTerminalItem(item *terminalItem) {
	if a.terminals.panel == item {
		a.leaveTerminalPanel()
	}
	for i, it := range a.terminals.items {
		if it == item {
			a.terminals.items = append(a.terminals.items[:i], a.terminals.items[i+1:]...)
			return
		}
	}
}

// syncTerminals reconciles the list with hc's projection: terminals started by
// an earlier launch are adopted, a terminal a Run is still starting is bound to
// its own row, a row follows the state hc reports while it has no stream, and a
// terminal hc removed leaves the list. It is called from refresh, on the UI
// thread.
func (a *App) syncTerminals() {
	if a.stopping {
		return
	}
	// Paired hosts are independent of the hc client, so their rows sync even
	// while hc is reconnecting or missing.
	a.syncHostTerminals()
	if a.hcReconnecting || a.terminals.stale || a.shellClient() == nil {
		return
	}
	for _, term := range a.orderedTerminals() {
		if a.terminals.closed[term.Address] {
			continue
		}
		if item := a.terminalByAddress(term.Address); item != nil {
			a.refreshTerminalItem(item, term)
			continue
		}
		if a.bindStartingTerminal(term) {
			// hc reported this terminal before the Run's reply reached the
			// row that is starting it; the row now owns the address.
			continue
		}
		if a.terminalAddressInFlight(term.Address) {
			// A Run just created this terminal and its row is still starting;
			// adopting it here would add a second row for one address.
			continue
		}
		a.adoptTerminal(term)
	}
	a.pruneTerminalsAbsentFromProjection()
}

// terminalAddressInFlight reports whether a Run in flight already owns this
// hc address, whether or not its row has recorded it yet.
func (a *App) terminalAddressInFlight(address string) bool {
	if address == "" {
		return false
	}
	for _, st := range a.shell.starts {
		st.mu.Lock()
		got := st.address
		st.mu.Unlock()
		if got == address {
			return true
		}
	}
	return false
}

// bindStartingTerminal matches one projection row to the list row whose Run is
// still starting. hc can report the terminal before the Run's reply reaches the
// row, and the row has no address to match by yet: without this, adoption adds
// a second row for one terminal. The Run's own name is the key, and the
// machine must be the same so two machines that hand out the same name never
// bind. The phase stays shellStarting: the Run's reply installs its stream.
func (a *App) bindStartingTerminal(term hc.Terminal) bool {
	for _, item := range a.terminals.items {
		if item.start == nil || item.address != "" || item.phase != shellStarting {
			continue
		}
		if !terminalMachineMatches(item.host, term.Address) || !terminalProjectionNamesRow(term, item) {
			continue
		}
		item.address = term.Address
		item.seen = true
		if item.cwd == "" {
			item.cwd = term.Cwd
		}
		return true
	}
	return false
}

// terminalProjectionNamesRow reports whether a projection row names the Run of
// one list row. The hcname label is written by this build; an older row has
// none, so hc's own Name is the fallback.
func terminalProjectionNamesRow(term hc.Terminal, item *terminalItem) bool {
	if item.hcName == "" {
		return false
	}
	if name := strings.TrimSpace(term.Labels[terminalHCNameLabel]); name != "" {
		return name == item.hcName
	}
	return term.Name != nil && strings.TrimSpace(*term.Name) == item.hcName
}

// terminalMachineMatches compares a row's machine with the one an address
// names: empty and "local" both mean this machine.
func terminalMachineMatches(host, address string) bool {
	local := func(machine string) string {
		if machine == "" || machine == "local" {
			return "local"
		}
		return machine
	}
	return local(host) == local(terminalAddressHost(address))
}

// pruneTerminalsAbsentFromProjection drops rows for terminals hc no longer
// lists. The reducer deletes a removed terminal outright, so absence is the
// only signal a running app gets. Rows that never appeared in a projection, a
// starting row, a paired host's row and a closed address are never dropped.
func (a *App) pruneTerminalsAbsentFromProjection() {
	if a.state.Seq == 0 {
		return
	}
	for _, item := range append([]*terminalItem(nil), a.terminals.items...) {
		if item == nil || item.jijmHost != "" || item.address == "" || !item.seen {
			continue
		}
		if item.start != nil || item.phase == shellStarting {
			continue
		}
		if a.terminals.closed[item.address] {
			continue
		}
		if _, ok := a.state.Terminals[item.address]; ok {
			continue
		}
		a.dropTerminal(item)
	}
}

// orderedTerminals is hc's terminals in address order, so adoption and the
// automatic names of adopted legacy shells do not depend on map order. New
// terminals (jijm.terminal=1) come first: their names are stable in their own
// labels, and numbering the legacy ones after them avoids a collision.
func (a *App) orderedTerminals() []hc.Terminal {
	terms := make([]hc.Terminal, 0, len(a.state.Terminals))
	for _, term := range a.state.Terminals {
		if term.Address == "" {
			continue
		}
		if !terminalOwned(&term) {
			continue
		}
		terms = append(terms, term)
	}
	sort.SliceStable(terms, func(i, j int) bool {
		return terms[i].Address < terms[j].Address
	})
	return terms
}

// terminalOwned reports whether a terminal belongs in the 终端 section: ours,
// or one an earlier build started as a chat or project shell.
func terminalOwned(term *hc.Terminal) bool {
	if term.Labels[terminalLabel] == "1" {
		return true
	}
	return term.Labels[shellLabel] == "1"
}

// adoptTerminal adds one hc terminal to the list. A terminal of ours keeps its
// label name (and any local rename); a legacy scope shell gets the next
// automatic name, because its label only carries a scope hash. The Run name hc
// reports is kept when it is legal, and replaced otherwise.
func (a *App) adoptTerminal(term hc.Terminal) {
	if a.terminalByAddress(term.Address) != nil {
		// One address is one row: a second row for one terminal would kill
		// and close the same program from either one.
		return
	}
	item := &terminalItem{
		address:   term.Address,
		host:      terminalAddressHost(term.Address),
		projectID: strings.TrimSpace(term.Labels[terminalProjectLabel]),
		presetID:  strings.TrimSpace(term.Labels[terminalPresetLabel]),
		cwd:       term.Cwd,
	}
	if term.Labels[terminalLabel] != "1" {
		item.legacy = true
		item.name = a.nextTerminalName()
		item.label = item.name
	} else {
		item.label = strings.TrimSpace(term.Labels[terminalNameLabel])
		if item.label == "" {
			item.label = a.nextTerminalName()
		}
		item.name = a.savedTerminalName(term.Address, item.label)
	}
	item.hcName = a.adoptedHcName(term)
	item.seen = true
	a.applyTerminalProjection(item, term)
	a.terminals.items = append(a.terminals.items, item)
}

// refreshTerminalItem keeps one row honest about hc's record. An entry with a
// stream is driven by that stream, not by the projection, so a reattach's own
// state is never overwritten by a stale row.
func (a *App) refreshTerminalItem(item *terminalItem, term hc.Terminal) {
	item.seen = true
	if item.cwd == "" {
		item.cwd = term.Cwd
	}
	if item.attached() {
		if term.State == "removed" {
			a.dropTerminal(item)
		}
		return
	}
	if term.State == "removed" {
		a.dropTerminal(item)
		return
	}
	if item.phase == shellFailed && item.err != "" {
		// A failure the person can retry stays readable until they do. A
		// live projection here would make the page look healthy while no
		// stream stands behind it.
		return
	}
	a.applyTerminalProjection(item, term)
}

// applyTerminalProjection turns hc's terminal state into the entry's phase.
func (a *App) applyTerminalProjection(item *terminalItem, term hc.Terminal) {
	switch term.State {
	case "live":
		item.phase = shellLive
		item.err, item.exitErr = "", nil
	case "finished":
		item.phase = shellExited
		item.exitErr = shellGoneExit(term)
	default:
		item.phase = shellFailed
		item.err = shellUnverifiedStateMessage(term.State)
	}
}

// dropTerminal removes a terminal hc no longer has. Its address is marked
// closed so the same projection cannot adopt it again on the next reconcile.
func (a *App) dropTerminal(item *terminalItem) {
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	a.forgetTerminal(item.address)
	a.removeTerminalItem(item)
}

// terminalAddressHost reads the machine from an address like box/t7.
func terminalAddressHost(address string) string {
	if i := strings.LastIndex(address, "/"); i > 0 && i < len(address)-1 {
		return address[:i]
	}
	return ""
}

// terminalHostLabel names a terminal's machine: this one, or the hc machine
// name the address carries.
func terminalHostLabel(host string) string {
	if host == "" || host == "local" {
		return "本机"
	}
	return host
}

// terminalPhaseWord is the one word a row and the page header show.
func terminalPhaseWord(phase shellPhase) string {
	switch phase {
	case shellStarting:
		return "启动中"
	case shellLive:
		return "运行中"
	case shellReconnecting:
		return "重连中"
	case shellExited:
		return "已退出"
	case shellFailed:
		return "连接失败"
	default:
		return "未连接"
	}
}

// terminalStatusText is the row's tooltip and the page header's state: the
// phase, plus the reason or the exit code when there is one.
func terminalStatusText(item *terminalItem) string {
	switch item.phase {
	case shellExited:
		text, _ := shellExitSummary(item.exitErr)
		return "已退出 · " + text
	case shellFailed:
		if item.err != "" {
			return "连接失败 · " + item.err
		}
	case shellReconnecting:
		// A reconnect names what it is waiting for: a lost stream, an
		// offline host, or a spent attempt that has a retry button.
		if item.err != "" {
			return "重连中 · " + item.err
		}
	}
	return terminalPhaseWord(item.phase)
}

// nextTerminalName is the next automatic display name: 终端 N after the
// highest N in the list.
func (a *App) nextTerminalName() string {
	max := 0
	for _, item := range a.terminals.items {
		n, ok := terminalNameNumber(item.name)
		if ok && n > max {
			max = n
		}
	}
	return terminalNamePrefix + strconv.Itoa(max+1)
}

// nextTerminalHcName is the next name to give hc's Run: terminal-N, legal
// ASCII hc accepts. It skips every name hc already reports and every name this
// list has handed out, including Runs still in flight, because hc keeps names
// unique among live terminals.
func (a *App) nextTerminalHcName() string {
	used := make(map[string]bool)
	for _, term := range a.state.Terminals {
		if term.Name != nil {
			used[*term.Name] = true
		}
	}
	for _, item := range a.terminals.items {
		if item.hcName != "" {
			used[item.hcName] = true
		}
	}
	for n := 1; ; n++ {
		name := "terminal-" + strconv.Itoa(n)
		if !used[name] && hc.ValidName(name) {
			return name
		}
	}
}

// adoptedHcName keeps the name hc reports for a terminal when a Run could use
// it again, and otherwise names the next Run. An earlier build may have sent
// no name, or the display name, which hc refuses.
func (a *App) adoptedHcName(term hc.Terminal) string {
	if term.Name != nil {
		if name := strings.TrimSpace(*term.Name); hc.ValidName(name) {
			return name
		}
	}
	return a.nextTerminalHcName()
}

// terminalNameNumber reads the N of one automatic name.
func terminalNameNumber(name string) (int, bool) {
	if !strings.HasPrefix(name, terminalNamePrefix) {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(name, terminalNamePrefix)))
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// savedTerminalName is the display name a previous launch gave this hc
// terminal, when its label still matches the rename's record.
func (a *App) savedTerminalName(address, label string) string {
	rec, ok := a.cfg.TerminalNames[address]
	if ok && rec.Label == label && strings.TrimSpace(rec.Name) != "" {
		return rec.Name
	}
	return label
}

// renameTerminal sets one terminal's display name. hc has no label-update
// call, so the name lives in this machine's settings, keyed by the row's key
// and guarded by the label hc does keep.
func (a *App) renameTerminal(key, name string) bool {
	item := a.terminalByKey(key)
	if item == nil {
		return false
	}
	name = truncateRunes(cleanName(name), maxTerminalNameRunes)
	if name == "" {
		a.notify("终端名称不能为空", true)
		return false
	}
	item.name = name
	a.rememberTerminalName(item)
	return true
}

// rememberTerminalName keeps one terminal's display name for its current key.
// A restart creates a new hc address under the same label, so the name is
// written again for it; the label stays the guard against a reused address.
func (a *App) rememberTerminalName(item *terminalItem) {
	if item == nil {
		return
	}
	key := item.key()
	if key == "" || item.name == "" || item.name == item.label {
		return
	}
	rec := settingsTerminalName{Label: item.label, Name: item.name}
	if a.cfg.TerminalNames == nil {
		a.cfg.TerminalNames = make(map[string]settingsTerminalName)
	}
	if cur, ok := a.cfg.TerminalNames[key]; ok && cur == rec {
		return
	}
	a.cfg.TerminalNames[key] = rec
	queueSettings(func(s *settingsState) {
		if s.TerminalNames == nil {
			s.TerminalNames = make(map[string]settingsTerminalName)
		}
		s.TerminalNames[key] = rec
	})
}

// terminalHomeDir is the directory a terminal starts in when the person is
// not inside a project.
func (a *App) terminalHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return a.cwd
}

// isLocalHostID reports whether hostID refers to this machine (either the local
// process or its bundled local host in guiClient mode).
func (a *App) isLocalHostID(hostID string) bool {
	hostID = strings.TrimSpace(hostID)
	if hostID == "" || hostID == strings.TrimSpace(a.localDeviceID()) {
		return true
	}
	if a.guiClient {
		if execID := strings.TrimSpace(a.localExecutionHostID()); execID != "" && hostID == execID {
			return true
		}
	}
	return false
}

// projectOnRemoteHost reports whether a project is bound to another jijm
// host, whose paths mean nothing on this machine.
func (a *App) projectOnRemoteHost(p Project) bool {
	return !a.isLocalHostID(p.HostID)
}

// terminalDefaultTarget is the machine and directory a new terminal opens
// in: the active project's hc machine and root, or this machine and home.
func (a *App) terminalDefaultTarget() (on, cwd string) {
	if p, ok := a.selectedProject(); ok {
		if machine := strings.TrimSpace(p.Machine); machine != "" && machine != "local" {
			return machine, strings.TrimSpace(p.Path)
		}
		if a.projectOnRemoteHost(p) {
			// Another jijm host is not an hc machine: its project path is not
			// a directory here, so the terminal starts at home.
			return "", a.terminalHomeDir()
		}
		if path := strings.TrimSpace(p.Path); path != "" {
			return "", path
		}
	}
	return "", a.terminalHomeDir()
}

// terminalHostOption is one choice in the new terminal's machine picker.
type terminalHostOption struct {
	// Name is the hc machine a new terminal runs on; empty is this machine.
	Name  string
	Label string
	Local bool
	// HostID names a paired jijm host instead: the terminal follows that
	// host's personal shell through shell.attach.
	HostID string
	Online bool
}

// localTerminalAvailable reports whether this app can run a terminal on this
// machine: its hc client is connected, or a test drives the section through
// its own client.
func (a *App) localTerminalAvailable() bool {
	if a.shell.rpc != nil {
		return true
	}
	return a.hc != nil && a.conn.Connected()
}

// terminalHostOptions is this machine, then every hc machine in machine.list
// order, then every paired jijm host by name. A paired host runs the
// terminal itself; this app only attaches its screen.
func (a *App) terminalHostOptions() []terminalHostOption {
	options := []terminalHostOption{{
		Name: "", Label: "本机", Local: true, Online: a.localTerminalAvailable(),
	}}
	for _, m := range a.machines {
		if m.Local || m.Name == "" || m.Name == "local" {
			continue
		}
		options = append(options, terminalHostOption{
			Name:   m.Name,
			Label:  m.Name,
			Online: m.State == "connected",
		})
	}
	if a.remoteHosts != nil {
		for _, rec := range a.remoteHosts.registry.list() {
			if rec.Local {
				continue
			}
			label := strings.TrimSpace(rec.Name)
			if label == "" {
				label = rec.HostID
			}
			link := a.remoteChatLinkForHost(rec.HostID)
			options = append(options, terminalHostOption{
				HostID: rec.HostID,
				Label:  label,
				Online: link != nil && link.State() == remoteChatOnline,
			})
		}
	}
	return options
}

// terminalOnlineOptions returns the options a new terminal could open on now.
func (a *App) terminalOnlineOptions() []terminalHostOption {
	var online []terminalHostOption
	for _, option := range a.terminalHostOptions() {
		if option.Online {
			online = append(online, option)
		}
	}
	return online
}

// newTerminalTarget opens a terminal on one picker option: an hc machine, or
// a paired host whose personal shell the row follows.
func (a *App) newTerminalTarget(option terminalHostOption) {
	if hostShellMachine(option) {
		if a.workbenchShell {
			if p, ok := a.selectedProject(); ok && a.projectOnRemoteHost(p) && strings.TrimSpace(p.HostID) == option.HostID {
				a.newProjectTerminal(p, nil)
				return
			}
		}
		a.newHostTerminal(option)
		return
	}
	a.newTerminal(option.Name)
}

// terminalCwdFor is the directory a new terminal starts in on one machine:
// the project root when that machine is the project's, and home otherwise.
func (a *App) terminalCwdFor(on string) string {
	local := on == "" || on == "local"
	if p, ok := a.selectedProject(); ok {
		if machine := strings.TrimSpace(p.Machine); machine != "" && machine != "local" {
			if local || on != machine {
				return terminalNoCwd
			}
			if path := strings.TrimSpace(p.Path); path != "" {
				return path
			}
			return terminalNoCwd
		}
		switch {
		case a.projectOnRemoteHost(p):
			// The project lives on another jijm host, whose path is not a
			// directory here; the terminal starts at home instead.
			if local {
				return a.terminalHomeDir()
			}
			return terminalNoCwd
		case !local:
			return terminalNoCwd
		}
		if path := strings.TrimSpace(p.Path); path != "" {
			return path
		}
	}
	if local {
		return a.terminalHomeDir()
	}
	return terminalNoCwd
}

// newTerminalFromSidebar is the + control: it opens a terminal on the default
// machine, or asks which machine when more than one is online. The default is
// hc's (the project's machine, else this one) whenever hc can start one; with
// no hc client, a paired host is the only target.
func (a *App) newTerminalFromSidebar() {
	a.terminalsView().picker = false
	if a.workbenchShell {
		if p, ok := a.selectedProject(); ok && a.projectOnRemoteHost(p) {
			a.newProjectTerminal(p, nil)
			return
		}
	}
	online := a.terminalOnlineOptions()
	switch {
	case len(online) > 1:
		a.terminals.picker = true
	case a.localTerminalAvailable():
		on, _ := a.terminalDefaultTarget()
		a.newTerminal(on)
	case len(online) == 1:
		a.newTerminalTarget(online[0])
	case a.localTerminalClient():
		// An hc client exists but reports no connection: a start still has
		// the page's own failure state to explain a daemon that is down.
		on, _ := a.terminalDefaultTarget()
		a.newTerminal(on)
	default:
		a.notify("hc 未连接，无法新建终端", true)
	}
}

// localTerminalClient reports whether this app has an hc client at all, even
// one whose status is still reconnecting.
func (a *App) localTerminalClient() bool {
	return a.shell.rpc != nil || a.hc != nil
}

// newTerminalKey is the ⌘T shortcut: it never asks, it opens on the default
// machine, because a shortcut that opened a menu would be a slower +. A
// project bound to a paired host defaults there; without hc the first online
// paired host is the only machine that can run one.
func (a *App) newTerminalKey() {
	a.terminalsView().picker = false
	if a.workbenchShell {
		if p, ok := a.selectedProject(); ok && a.projectOnRemoteHost(p) {
			a.newProjectTerminal(p, nil)
			return
		}
	}
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		a.notify("hc 未连接，无法新建终端", true)
		return
	}
	if host.HostID != "" {
		a.newTerminalTarget(host)
		return
	}
	a.newTerminal(on)
}

func (a *App) newTerminalTargetFor() (on string, host terminalHostOption, ok bool) {
	if p, hasProject := a.selectedProject(); hasProject && a.projectOnRemoteHost(p) {
		hostID := strings.TrimSpace(p.HostID)
		for _, option := range a.terminalOnlineOptions() {
			if option.HostID == hostID {
				return "", option, true
			}
		}
	}
	if a.shellClient() != nil || a.shell.rpc != nil {
		target, _ := a.terminalDefaultTarget()
		return target, terminalHostOption{}, true
	}
	for _, option := range a.terminalOnlineOptions() {
		if hostShellMachine(option) {
			return "", option, true
		}
	}
	return "", terminalHostOption{}, false
}

// newTerminal adds one terminal to the list, runs its login shell and shows
// its page.
func (a *App) newTerminal(on string) {
	item := a.createTerminal(on)
	if item == nil {
		return
	}
	a.selectTerminal(item)
}

func (a *App) createTerminal(on string) *terminalItem {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		a.notify("hc 未连接，无法新建终端", true)
		return nil
	}
	if on == "local" {
		on = ""
	}
	cwd := a.terminalCwdFor(on)
	name := a.nextTerminalName()
	projectID := ""
	if a.workbenchShell {
		if p, ok := a.selectedProject(); ok {
			projectID = strings.TrimSpace(p.ID)
		}
	}
	item := &terminalItem{
		name:      name,
		label:     name,
		hcName:    a.nextTerminalHcName(),
		host:      on,
		projectID: projectID,
		cwd:       cwd,
	}
	a.terminals.items = append(a.terminals.items, item)
	return item
}

func (a *App) newTerminalInPanel() {
	a.terminalsView().picker = false
	on, host, ok := a.newTerminalTargetFor()
	if !ok {
		a.notify("hc 未连接，无法新建终端", true)
		return
	}
	if host.HostID != "" {
		a.showTerminalInPanel(a.createHostTerminal(host))
		return
	}
	a.showTerminalInPanel(a.createTerminal(on))
}

func (a *App) showTerminalInPanel(item *terminalItem) {
	if item == nil || a.stopping {
		return
	}
	if prev := a.terminals.panel; prev != nil && prev != item {
		prev.observe = false
		a.detachTerminal(prev)
	}
	if a.terminals.selected != nil {
		a.leaveTerminalPage()
	}
	a.terminals.panel = item
	item.observe = false
	a.git.open = true
	a.inspector.tab = inspectorTerminal
	a.stopTerminal()
	a.shell.wantFocus = true
	a.openTerminalStream(item)
}

func (a *App) leaveTerminalPanel() {
	item := a.terminals.panel
	a.terminals.panel = nil
	if item == nil {
		return
	}
	item.observe = false
	if a.terminals.selected != item {
		a.detachTerminal(item)
	}
}

func (a *App) terminalOnView(item *terminalItem) bool {
	return item != nil && (a.terminals.selected == item || a.terminals.panel == item)
}

// selectTerminal shows one terminal's page and attaches it. The previous
// entry keeps running in hc; only its stream closes.
func (a *App) selectTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	a.terminalsView().picker = false
	a.leaveTerminalPanel()
	if a.workbenchShell {
		a.workbenchPage = pageTerminal
	}
	if a.terminals.selected == item {
		a.shell.wantFocus = true
		a.openTerminalStream(item)
		return
	}
	prev := a.terminals.selected
	a.terminals.selected = item
	a.shell.wantFocus = true
	if prev != nil {
		a.detachTerminal(prev)
	}
	a.openTerminalStream(item)
}

// openTerminalStream starts or attaches the selected terminal's stream.
func (a *App) openTerminalStream(item *terminalItem) {
	if item.jijmHost != "" {
		a.openHostTerminalStream(item)
		return
	}
	switch {
	case item.phase == shellLive && item.conn != nil:
		// Already on view: re-selecting keeps the stream it has.
	case item.phase == shellStarting && item.start != nil:
		// Its Run is already on its way; the reply installs the stream.
	case item.address == "":
		a.startShell(item)
	case item.phase == shellExited:
		// Nothing to attach: the page shows the exit and offers a restart.
	case item.phase == shellFailed && item.conn == nil:
		// The page shows the failure and offers a retry.
	default:
		item.retries = 0
		item.phase = shellReconnecting
		a.startShellReconnect(item, item.gen, errors.New(errShellConnectionLost.Error()))
	}
}

// leaveTerminalPage returns to the chat. The terminal keeps running; only the
// stream and the emulator go away, and selecting it again reattaches.
func (a *App) leaveTerminalPage() {
	item := a.terminals.selected
	a.terminals.selected = nil
	a.shell.wantFocus = false
	a.terminals.picker = false
	a.terminals.restoreComposer = true
	if item != nil {
		a.detachTerminal(item)
	}
}

// closeShell ends one terminal for good: kill and remove in hc, then drop
// the row. Closing is the one action that ends a program.
func (a *App) closeShell(item *terminalItem) {
	if item == nil {
		return
	}
	if item.jijmHost != "" {
		if item.remoteAddress != "" {
			a.closeProjectTerminal(item)
			return
		}
		// The terminal belongs to the host: closing the view must not end a
		// program this app never started.
		a.closeHostTerminal(item)
		return
	}
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	var addresses []string
	if item.address != "" {
		addresses = append(addresses, item.address)
	}
	if item.start != nil {
		// Close is the one action that ends a program: a start still in flight
		// is fenced so its terminal is killed once hc answers, whether the row
		// was on view or not.
		item.start.abandonStart()
		if address := item.start.takeIfStarted(); address != "" {
			addresses = append(addresses, address)
		}
		item.start = nil
	}
	item.startGen++
	for _, address := range addresses {
		a.forgetTerminal(address)
	}
	a.removeTerminalItem(item)
	for _, address := range addresses {
		a.shellKillRmAsync(address)
	}
}

// forgetTerminal records a terminal an explicit action ended, so a stale hc
// projection cannot offer it again, and drops it from the projection the UI
// reads.
func (a *App) forgetTerminal(address string) {
	if address == "" {
		return
	}
	a.terminalsView().closed[address] = true
	delete(a.state.Terminals, address)
}

// restartShell ends one terminal and starts a fresh one with the same
// name, machine and directory. The old address is gone before the new Run
// begins.
func (a *App) restartShell(item *terminalItem) {
	if item == nil || a.stopping {
		return
	}
	if item.jijmHost != "" {
		if item.remoteAddress != "" {
			a.restartProjectTerminal(item)
			return
		}
		// A paired host's terminal does not run through hc, so an hc client
		// swap never blocks its restart.
		a.restartHostShell(item)
		return
	}
	if a.hcReconnecting {
		return
	}
	a.selectTerminal(item)
	var olds []string
	if item.address != "" {
		olds = append(olds, item.address)
	}
	if item.start != nil {
		item.start.abandonStart()
		if address := item.start.takeIfStarted(); address != "" {
			olds = append(olds, address)
		}
		item.start = nil
	}
	item.restartGen++
	rgen := item.restartGen
	a.detachTerminal(item)
	// A late reply from the start this restart replaced is ended, never
	// installed under the new one.
	item.startGen++
	item.address = ""
	item.phase = shellStarting
	item.err, item.exitErr = "", nil
	for _, address := range olds {
		a.forgetTerminal(address)
	}
	rpc := a.shellClient()
	if rpc == nil {
		item.phase = shellFailed
		item.err = errTerminalNoHC.Error()
		return
	}
	a.shell.cleanupWG.Add(1)
	go func() {
		defer a.shell.cleanupWG.Done()
		for _, address := range olds {
			a.shellKillRmThrough(rpc, address)
		}
		a.shellPost(func() {
			// The restart token, not the page's stream generation: switching
			// pages must not leave the old terminal killed and no new one.
			if item.restartGen != rgen || a.stopping || !a.terminalInList(item) {
				return
			}
			item.phase = shellIdle
			a.startShell(item)
		})
	}()
}

// retryShell reattaches a terminal whose stream was lost, or starts one
// that never got an address.
func (a *App) retryShell(item *terminalItem) {
	if item == nil || a.stopping || a.hcReconnecting {
		return
	}
	if item.jijmHost != "" {
		a.retryHostShell(item)
		return
	}
	a.shell.wantFocus = true
	if item.address == "" {
		item.phase = shellIdle
		a.startShell(item)
		return
	}
	item.retries = 0
	item.phase = shellReconnecting
	a.startShellReconnect(item, item.gen, errors.New(item.err))
}

// reusableTerminal is the row the phone's Start and Restart fall back to when
// nothing is selected: the most recent live one, else the most recent row. A
// phone never makes the desktop pile up new terminals.
func (a *App) reusableTerminal() *terminalItem {
	var last, live *terminalItem
	for _, item := range a.terminals.items {
		last = item
		if item.phase == shellLive || item.phase == shellStarting {
			live = item
		}
	}
	if live != nil {
		return live
	}
	return last
}

// abandonTerminals ends every terminal the list knows and forgets them. It is
// what an hc client swap uses: the addresses belong to the daemon that is
// going away, so the new one could neither attach nor adopt them.
func (a *App) abandonTerminals() []string {
	var addresses []string
	// A paired host's row follows a link, not the hc daemon being swapped: it
	// keeps its row and its stream while the hc terminals end.
	kept := a.terminals.items[:0]
	for _, item := range a.terminals.items {
		if item.jijmHost != "" {
			kept = append(kept, item)
			continue
		}
		if item.address != "" {
			addresses = append(addresses, item.address)
		}
		if item.start != nil {
			if address := item.start.takeIfStarted(); address != "" {
				addresses = append(addresses, address)
			}
		}
		a.detachTerminal(item)
	}
	if sel := a.terminals.selected; sel != nil && sel.jijmHost == "" {
		a.terminals.selected = nil
	}
	a.terminals.items = kept
	a.terminals.closed = nil
	a.terminals.stale = true
	return addresses
}
