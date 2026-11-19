package app

import (
	"context"
	"errors"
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
	terminalLabel     = "jijm.terminal"
	terminalNameLabel = "jijm.terminal.name"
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
	// legacy marks a terminal adopted from an earlier build's per-scope
	// shell. It has no terminal label of its own.
	legacy bool
	// host is the hc machine the terminal runs on; empty or "local" is this
	// machine.
	host string
	cwd  string

	phase   shellPhase
	err     string
	exitErr error

	conn   terminalConn
	screen terminalScreen
	cancel context.CancelFunc
	// gen invalidates results from a stream the entry has already left.
	gen     int
	retries int
	// retryTimer is the pending reconnect backoff. A late callback only meets
	// a generation check.
	retryTimer  *time.Timer
	connectedAt time.Time
	// start is the Run still in flight, nil once it answered.
	start *shellStart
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

// removeTerminalItem drops one entry from the list.
func (a *App) removeTerminalItem(item *terminalItem) {
	for i, it := range a.terminals.items {
		if it == item {
			a.terminals.items = append(a.terminals.items[:i], a.terminals.items[i+1:]...)
			return
		}
	}
}

// syncTerminals reconciles the list with hc's projection: terminals started by
// an earlier launch are adopted, a row follows the state hc reports while it
// has no stream, and a terminal hc removed leaves the list. It is called from
// refresh, on the UI thread.
func (a *App) syncTerminals() {
	if a.stopping || a.hcReconnecting || a.terminals.stale || a.shellClient() == nil {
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
		a.adoptTerminal(term)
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
// automatic name, because its label only carries a scope hash.
func (a *App) adoptTerminal(term hc.Terminal) {
	item := &terminalItem{
		address: term.Address,
		host:    terminalAddressHost(term.Address),
		cwd:     term.Cwd,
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
	a.applyTerminalProjection(item, term)
	a.terminals.items = append(a.terminals.items, item)
}

// refreshTerminalItem keeps one row honest about hc's record. An entry with a
// stream is driven by that stream, not by the projection, so a reattach's own
// state is never overwritten by a stale row.
func (a *App) refreshTerminalItem(item *terminalItem, term hc.Terminal) {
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
	}
	return terminalPhaseWord(item.phase)
}

// nextTerminalName is the next automatic name: 终端 N after the highest N in
// the list.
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
// call, so the name lives in this machine's settings, keyed by address and
// guarded by the label hc does keep.
func (a *App) renameTerminal(address, name string) bool {
	item := a.terminalByAddress(address)
	if item == nil {
		return false
	}
	name = truncateRunes(cleanName(name), maxTerminalNameRunes)
	if name == "" {
		a.notify("终端名称不能为空", true)
		return false
	}
	item.name = name
	if a.cfg.TerminalNames == nil {
		a.cfg.TerminalNames = make(map[string]settingsTerminalName)
	}
	a.cfg.TerminalNames[address] = settingsTerminalName{Label: item.label, Name: name}
	queueSettings(func(s *settingsState) {
		if s.TerminalNames == nil {
			s.TerminalNames = make(map[string]settingsTerminalName)
		}
		s.TerminalNames[address] = settingsTerminalName{Label: item.label, Name: name}
	})
	return true
}

// terminalHomeDir is the directory a terminal starts in when the person is
// not inside a project.
func (a *App) terminalHomeDir() string {
	if home, err := os.UserHomeDir(); err == nil {
		return home
	}
	return a.cwd
}

// projectOnRemoteHost reports whether a project is bound to another jijm
// host, whose paths mean nothing on this machine.
func (a *App) projectOnRemoteHost(p Project) bool {
	hostID := strings.TrimSpace(p.HostID)
	return hostID != "" && hostID != a.localDeviceID()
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
	Name   string
	Label  string
	Local  bool
	Online bool
}

// terminalHostOptions is this machine, then every hc machine, in machine.list
// order.
func (a *App) terminalHostOptions() []terminalHostOption {
	options := []terminalHostOption{{
		Name: "", Label: "本机", Local: true, Online: a.conn.Connected(),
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
	return options
}

// terminalOnlineHosts counts the machines a new terminal could open on,
// including this one.
func (a *App) terminalOnlineHosts() int {
	n := 0
	for _, option := range a.terminalHostOptions() {
		if option.Online {
			n++
		}
	}
	return n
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

// newTerminalFromSidebar is the + control: it opens a terminal on the
// project's machine, or asks which machine when more than one is online.
func (a *App) newTerminalFromSidebar() {
	a.terminalsView().picker = false
	if a.shellClient() == nil {
		a.notify("hc 未连接，无法新建终端", true)
		return
	}
	online := a.terminalOnlineHosts()
	if online > 1 {
		a.terminals.picker = true
		return
	}
	on, _ := a.terminalDefaultTarget()
	a.newTerminal(on)
}

// newTerminalKey is the ⌘T shortcut: it never asks, it opens on the default
// machine, because a shortcut that opened a menu would be a slower +.
func (a *App) newTerminalKey() {
	a.terminalsView().picker = false
	if a.shellClient() == nil {
		a.notify("hc 未连接，无法新建终端", true)
		return
	}
	on, _ := a.terminalDefaultTarget()
	a.newTerminal(on)
}

// newTerminal adds one terminal to the list, runs its login shell and shows
// its page.
func (a *App) newTerminal(on string) {
	if a.stopping || a.hcReconnecting || a.shellClient() == nil {
		a.notify("hc 未连接，无法新建终端", true)
		return
	}
	if on == "local" {
		on = ""
	}
	cwd := a.terminalCwdFor(on)
	name := a.nextTerminalName()
	item := &terminalItem{name: name, label: name, host: on, cwd: cwd}
	a.terminals.items = append(a.terminals.items, item)
	a.selectTerminal(item)
}

// selectTerminal shows one terminal's page and attaches it. The previous
// entry keeps running in hc; only its stream closes.
func (a *App) selectTerminal(item *terminalItem) {
	if item == nil {
		return
	}
	a.terminalsView().picker = false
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
	switch {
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
	if a.terminals.selected == item {
		a.leaveTerminalPage()
	}
	var addresses []string
	if item.address != "" {
		addresses = append(addresses, item.address)
	}
	if item.start != nil {
		if address := item.start.takeIfStarted(); address != "" {
			addresses = append(addresses, address)
		}
	}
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
	if item == nil || a.stopping || a.hcReconnecting {
		return
	}
	a.selectTerminal(item)
	var olds []string
	if item.address != "" {
		olds = append(olds, item.address)
	}
	if item.start != nil {
		if address := item.start.takeIfStarted(); address != "" {
			olds = append(olds, address)
		}
	}
	a.detachTerminal(item)
	item.address = ""
	item.phase = shellStarting
	item.err, item.exitErr = "", nil
	item.start = nil
	for _, address := range olds {
		a.forgetTerminal(address)
	}
	gen := item.gen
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
			if item.gen != gen || a.stopping {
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

// abandonTerminals ends every terminal the list knows and forgets them. It is
// what an hc client swap uses: the addresses belong to the daemon that is
// going away, so the new one could neither attach nor adopt them.
func (a *App) abandonTerminals() []string {
	var addresses []string
	for _, item := range a.terminals.items {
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
	a.terminals.items = nil
	a.terminals.selected = nil
	a.terminals.closed = nil
	a.terminals.stale = true
	return addresses
}
