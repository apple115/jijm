//go:build e2e

// Package chate2e is the black-box regression suite for basic chat. It starts
// the real jijm-host binary with an isolated config directory and drives it
// through the same local-socket protocol the desktop app uses, with a fake
// Claude CLI behind JIJM_CLAUDE so the suite is deterministic and needs no
// network, account or GUI.
package chate2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/remote"
)

const (
	hostStartTimeout = 15 * time.Second
	chatWaitTimeout  = 20 * time.Second
)

type harness struct {
	t    *testing.T
	root string

	home       string
	workdir    string
	stateDir   string
	docs       string
	settings   string
	mobile     string
	endpoint   string
	stderrPath string
	hostBin    string
	env        []string

	cmd        *exec.Cmd
	done       chan error
	stderrFile *os.File

	client     core.PairedClient
	connCancel context.CancelFunc
	stream     *eventStream
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	hostBin := hostBinary(t)

	// Keep the Unix socket path short: the macOS limit is about 104 bytes.
	root, err := os.MkdirTemp("/tmp", "jijm-e2e-")
	if err != nil {
		t.Fatalf("create temp root: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })

	h := &harness{
		t:          t,
		root:       root,
		home:       filepath.Join(root, "home"),
		workdir:    filepath.Join(root, "work"),
		stateDir:   filepath.Join(root, "state"),
		docs:       filepath.Join(root, "docs"),
		settings:   filepath.Join(root, "settings.json"),
		mobile:     filepath.Join(root, "mobile.json"),
		endpoint:   filepath.Join(root, "host.local.json"),
		stderrPath: filepath.Join(root, "host-stderr.log"),
		hostBin:    hostBin,
	}
	for _, dir := range []string{h.home, h.workdir, h.stateDir, h.docs, filepath.Join(root, "claude"), filepath.Join(root, "cache"), filepath.Join(root, "memory")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("locate test binary: %v", err)
	}
	claudeWrapper := filepath.Join(root, "claude-wrapper")
	script := "#!/bin/sh\nexec " + shellQuote(exe) + " \"$@\"\n"
	if err := os.WriteFile(claudeWrapper, []byte(script), 0o700); err != nil {
		t.Fatalf("write fake claude wrapper: %v", err)
	}

	overrides := map[string]string{
		"HOME":                    h.home,
		"XDG_CONFIG_HOME":         filepath.Join(h.home, ".config"),
		"JIJM_SETTINGS":           h.settings,
		"JIJM_MOBILE":             h.mobile,
		"JIJM_DOCS":               h.docs,
		"JIJM_HOSTS":              filepath.Join(root, "hosts.json"),
		"JIJM_PROJECT_MEMORY_DIR": filepath.Join(root, "memory"),
		"JIJM_GUI_CACHE":          filepath.Join(root, "cache"),
		"JIJM_HC":                 filepath.Join(root, "missing-hc"),
		"JIJM_CLAUDE":             claudeWrapper,
		"JIJM_LOCAL_SOCKET":       filepath.Join(root, "host.sock"),
		"JIJM_LOCAL_ENDPOINT":     h.endpoint,
		"CLAUDE_CONFIG_DIR":       filepath.Join(root, "claude"),
		fakeClaudeEnv:             "1",
		"JIJM_E2E_STATE_DIR":      h.stateDir,
	}
	h.env = isolatedEnv(overrides)

	t.Cleanup(func() {
		if err := h.stop(); err != nil && !t.Failed() {
			t.Errorf("stop jijm-host: %v", err)
		}
	})
	return h
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// isolatedEnv drops the developer's JIJM_* and CLAUDE* variables before adding
// the test overrides, so a local login or config directory never leaks in.
func isolatedEnv(overrides map[string]string) []string {
	env := make([]string, 0, len(os.Environ())+len(overrides))
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if _, overridden := overrides[key]; overridden {
			continue
		}
		if strings.HasPrefix(key, "JIJM_") || strings.HasPrefix(key, "CLAUDE") {
			continue
		}
		env = append(env, kv)
	}
	for key, value := range overrides {
		env = append(env, key+"="+value)
	}
	return env
}

func (h *harness) start() {
	h.t.Helper()
	stderrFile, err := os.OpenFile(h.stderrPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		h.t.Fatalf("open host stderr log: %v", err)
	}
	cmd := exec.Command(h.hostBin, "run")
	cmd.Dir = h.workdir
	cmd.Env = h.env
	cmd.Stdout = io.Discard
	cmd.Stderr = stderrFile
	if err := cmd.Start(); err != nil {
		_ = stderrFile.Close()
		h.t.Fatalf("start jijm-host: %v", err)
	}
	h.cmd = cmd
	h.stderrFile = stderrFile
	done := make(chan error, 1)
	h.done = done
	go func() { done <- cmd.Wait() }()

	deadline := time.Now().Add(hostStartTimeout)
	var endpoint remote.LocalEndpoint
	for {
		ep, err := remote.ReadLocalEndpoint(h.endpoint)
		if err == nil && ep.Socket != "" {
			endpoint = ep
			break
		}
		select {
		case err := <-done:
			h.cmd = nil
			h.done = nil
			_ = stderrFile.Close()
			h.stderrFile = nil
			h.t.Fatalf("jijm-host exited before serving its local socket: %v\nhost stderr:\n%s", err, h.stderr())
		default:
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for the local endpoint %s\nhost stderr:\n%s", h.endpoint, h.stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}

	connCtx, cancel := context.WithCancel(h.t.Context())
	client, err := remote.NewLocalTransport(endpoint.Socket).OpenClient(connCtx, remote.ClientConfig{
		DeviceID:   "e2e-gui",
		DeviceName: "E2E client",
	})
	if err != nil {
		cancel()
		h.t.Fatalf("connect to local host socket: %v\nhost stderr:\n%s", err, h.stderr())
	}
	h.client = client
	h.connCancel = cancel
	h.stream = newEventStream(client)
}

// stop closes the client connection, asks the host to exit with SIGINT, and
// waits for it to finish. It returns the host's exit error, if any.
func (h *harness) stop() error {
	if h.client != nil {
		_ = h.client.Close()
		h.client = nil
	}
	if h.connCancel != nil {
		h.connCancel()
		h.connCancel = nil
	}
	h.stream = nil
	if h.cmd == nil {
		if h.stderrFile != nil {
			_ = h.stderrFile.Close()
			h.stderrFile = nil
		}
		h.done = nil
		return nil
	}
	cmd := h.cmd
	done := h.done
	h.cmd = nil
	h.done = nil

	var waitErr error
	if err := cmd.Process.Signal(os.Interrupt); err != nil {
		_ = cmd.Process.Kill()
		waitErr = <-done
	} else {
		select {
		case waitErr = <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			waitErr = <-done
			if waitErr == nil {
				waitErr = fmt.Errorf("jijm-host did not exit within 5s after SIGINT")
			}
		}
	}
	if h.stderrFile != nil {
		_ = h.stderrFile.Close()
		h.stderrFile = nil
	}
	return waitErr
}

func (h *harness) stderr() string {
	raw, err := os.ReadFile(h.stderrPath)
	if err != nil {
		return "(stderr unavailable: " + err.Error() + ")"
	}
	text := string(raw)
	if len(text) > 6000 {
		return "...(truncated)...\n" + text[len(text)-6000:]
	}
	if strings.TrimSpace(text) == "" {
		return "(empty)"
	}
	return text
}

func (h *harness) call(method string, params, result any) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(h.t.Context(), 10*time.Second)
	defer cancel()
	if err := h.client.Call(ctx, method, params, result); err != nil {
		h.t.Fatalf("%s failed: %v\nhost stderr:\n%s", method, err, h.stderr())
	}
}

func (h *harness) newChat(title string) string {
	h.t.Helper()
	var result struct {
		ChatID string `json:"chat_id"`
	}
	// The fake CLI speaks the Claude Code stream-json protocol; new chats
	// default to pi, so pick the claude engine explicitly.
	h.call("chat.new", map[string]any{
		"title":    title,
		"settings": map[string]any{"engine": "claude"},
	}, &result)
	if result.ChatID == "" {
		h.t.Fatalf("chat.new returned no chat_id")
	}
	h.openChat(result.ChatID)
	return result.ChatID
}

// openChat subscribes to a chat and waits for the snapshot the server pushes
// in response, not a stale snapshot left over from an earlier open.
func (h *harness) openChat(chatID string) remote.ChatSnapshot {
	h.t.Helper()
	before := h.stream.chatGen(chatID)
	h.call("chat.open", map[string]any{"chat_id": chatID}, nil)
	deadline := time.Now().Add(chatWaitTimeout)
	for {
		if h.stream.chatGen(chatID) > before {
			snap, _ := h.stream.chat(chatID)
			return snap
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("chat.open %s did not push a snapshot\nrecent events: %s\nhost stderr:\n%s", chatID, h.stream.recentEvents(), h.stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) send(chatID, text string) {
	h.t.Helper()
	h.call("chat.send", map[string]any{"chat_id": chatID, "text": text}, nil)
}

func (h *harness) waitChat(chatID, what string, pred func(remote.ChatSnapshot) bool) remote.ChatSnapshot {
	h.t.Helper()
	deadline := time.Now().Add(chatWaitTimeout)
	var last remote.ChatSnapshot
	for {
		if h.stream != nil {
			if snap, ok := h.stream.chat(chatID); ok {
				last = snap
				if pred(snap) {
					return snap
				}
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s in chat %s\nsnapshot:%s\nrecent events: %s\nhost stderr:\n%s",
				what, chatID, dumpSnapshot(last), h.stream.recentEvents(), h.stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitSummary(chatID, what string, pred func(remote.ChatSummary) bool) remote.ChatSummary {
	h.t.Helper()
	deadline := time.Now().Add(chatWaitTimeout)
	for {
		if h.stream != nil {
			if summary, ok := h.stream.summary(chatID); ok && pred(summary) {
				return summary
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s in chat %s\nsummaries: %s\nrecent events: %s\nhost stderr:\n%s",
				what, chatID, dumpSummaries(h.stream.allSummaries()), h.stream.recentEvents(), h.stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitSummaries(what string, pred func([]remote.ChatSummary) bool) {
	h.t.Helper()
	deadline := time.Now().Add(chatWaitTimeout)
	for {
		var list []remote.ChatSummary
		if h.stream != nil {
			list = h.stream.allSummaries()
			if pred(list) {
				return
			}
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out waiting for %s\nsummaries: %s\nrecent events: %s\nhost stderr:\n%s",
				what, dumpSummaries(list), h.stream.recentEvents(), h.stderr())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *harness) waitAssistant(chatID, want string) remote.ChatSnapshot {
	h.t.Helper()
	return h.waitChat(chatID, fmt.Sprintf("assistant reply %q", want), func(s remote.ChatSnapshot) bool {
		return hasAssistantText(s.Items, want)
	})
}

// waitTurnCompleted waits until the host lists this user item as the chat's
// last completed turn, which is only published after the turn has ended and
// the chat is idle.
func (h *harness) waitTurnCompleted(chatID, itemID string) {
	h.t.Helper()
	if itemID == "" {
		h.t.Fatalf("cannot wait for completion: no user item id")
	}
	h.waitSummary(chatID, "turn completion for item "+itemID, func(s remote.ChatSummary) bool {
		return s.CompletedTurnID == itemID
	})
}

// eventStream keeps the latest full chat snapshot per chat and the latest chat
// summary list from the server's pushed events.
type eventStream struct {
	mu        sync.Mutex
	chats     map[string]remote.ChatSnapshot
	chatGens  map[string]uint64
	summaries []remote.ChatSummary
	events    []string
}

func newEventStream(client core.PairedClient) *eventStream {
	stream := &eventStream{
		chats:    make(map[string]remote.ChatSnapshot),
		chatGens: make(map[string]uint64),
	}
	go func() {
		for ev := range client.Events() {
			stream.handle(ev)
		}
	}()
	return stream
}

func (s *eventStream) handle(ev remote.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.events) < 80 {
		s.events = append(s.events, ev.Name)
	}
	switch ev.Name {
	case "chat":
		var body struct {
			ChatID    string            `json:"chat_id"`
			Version   uint64            `json:"version"`
			Items     []remote.ChatItem `json:"items"`
			Truncated bool              `json:"truncated"`
		}
		if json.Unmarshal(ev.Data, &body) != nil || body.ChatID == "" {
			return
		}
		if current, ok := s.chats[body.ChatID]; ok && current.Version > body.Version {
			return
		}
		s.chats[body.ChatID] = remote.ChatSnapshot{Version: body.Version, Items: body.Items, Truncated: body.Truncated}
		s.chatGens[body.ChatID]++
	case "chats":
		var body struct {
			Version uint64               `json:"version"`
			Chats   []remote.ChatSummary `json:"chats"`
		}
		if json.Unmarshal(ev.Data, &body) == nil {
			s.summaries = body.Chats
		}
	}
}

func (s *eventStream) chat(chatID string) (remote.ChatSnapshot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, ok := s.chats[chatID]
	return snap, ok
}

func (s *eventStream) chatGen(chatID string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chatGens[chatID]
}

func (s *eventStream) summary(chatID string) (remote.ChatSummary, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, summary := range s.summaries {
		if summary.ID == chatID {
			return summary, true
		}
	}
	return remote.ChatSummary{}, false
}

func (s *eventStream) allSummaries() []remote.ChatSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]remote.ChatSummary(nil), s.summaries...)
}

func (s *eventStream) recentEvents() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.events, ", ")
}

func readInvocations(t *testing.T, stateDir string) []claudeInvocation {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(stateDir, "invocations.jsonl"))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatalf("read fake claude invocations: %v", err)
	}
	var out []claudeInvocation
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var inv claudeInvocation
		if err := json.Unmarshal([]byte(line), &inv); err != nil {
			t.Fatalf("parse fake claude invocation %q: %v", line, err)
		}
		// One-shot helper calls (such as sidebar title generation) share the
		// configured claude binary but are not chat processes; callers of
		// readInvocations assert conversation process reuse.
		if !isChatInvocation(inv.Args) {
			continue
		}
		out = append(out, inv)
	}
	return out
}

func hasAssistantText(items []remote.ChatItem, want string) bool {
	for _, item := range items {
		if item.Kind == "assistant" && item.Text == want {
			return true
		}
	}
	return false
}

func hasUserText(items []remote.ChatItem, want string) bool {
	for _, item := range items {
		if item.Kind == "user" && item.Text == want {
			return true
		}
	}
	return false
}

func hasErrorNotice(items []remote.ChatItem, wantSubstring string) bool {
	for _, item := range items {
		if item.Kind == "notice" && item.IsErr && strings.Contains(item.Text, wantSubstring) {
			return true
		}
	}
	return false
}

func hasToolItem(items []remote.ChatItem, name string) bool {
	for _, item := range items {
		if item.Kind == "tool" && item.ToolName == name && item.ToolDone {
			return true
		}
	}
	return false
}

func toolItem(items []remote.ChatItem, name string) (remote.ChatItem, bool) {
	for _, item := range items {
		if item.Kind == "tool" && item.ToolName == name {
			return item, true
		}
	}
	return remote.ChatItem{}, false
}

func countKind(items []remote.ChatItem, kind string) int {
	count := 0
	for _, item := range items {
		if item.Kind == kind {
			count++
		}
	}
	return count
}

func userItemID(items []remote.ChatItem, text string) string {
	id := ""
	for _, item := range items {
		if item.Kind == "user" && item.Text == text {
			id = item.ID
		}
	}
	return id
}

// assertConversation checks the exact ordered transcript, which catches lost
// turns, duplicated streamed replies and swapped ordering in one place.
func assertConversation(t *testing.T, label string, snap remote.ChatSnapshot, wantKinds, wantTexts []string) {
	t.Helper()
	if len(wantKinds) != len(wantTexts) {
		t.Fatalf("%s: test bug: kinds/texts length mismatch", label)
	}
	if len(snap.Items) != len(wantKinds) {
		t.Fatalf("%s: transcript has %d items, want %d\nsnapshot:%s", label, len(snap.Items), len(wantKinds), dumpSnapshot(snap))
	}
	for i, item := range snap.Items {
		if item.Kind != wantKinds[i] || item.Text != wantTexts[i] {
			t.Fatalf("%s: item %d = (%s, %q), want (%s, %q)\nsnapshot:%s",
				label, i, item.Kind, item.Text, wantKinds[i], wantTexts[i], dumpSnapshot(snap))
		}
	}
}

func summaryTitle(list []remote.ChatSummary, id string) string {
	for _, summary := range list {
		if summary.ID == id {
			return summary.Title
		}
	}
	return ""
}

func hasResumeArg(args []string, session string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "--resume" && args[i+1] == session {
			return true
		}
	}
	return false
}

func dumpSnapshot(snap remote.ChatSnapshot) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n  version=%d items=%d truncated=%v", snap.Version, len(snap.Items), snap.Truncated)
	for i, item := range snap.Items {
		fmt.Fprintf(&b, "\n  [%d] id=%q kind=%s text=%q", i, item.ID, item.Kind, item.Text)
		if item.ToolName != "" || item.ToolDone {
			fmt.Fprintf(&b, " tool=%s done=%v ok=%v", item.ToolName, item.ToolDone, item.ToolOK)
		}
		if item.IsErr {
			b.WriteString(" is_err=true")
		}
	}
	return b.String()
}

func dumpSummaries(list []remote.ChatSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "(%d chats)", len(list))
	for _, summary := range list {
		running := false
		if summary.TurnRunning != nil {
			running = *summary.TurnRunning
		}
		fmt.Fprintf(&b, "\n  id=%s title=%q status=%s turn_running=%v completed=%q",
			summary.ID, summary.Title, summary.Status, running, summary.CompletedTurnID)
	}
	return b.String()
}

func TestBasicChatEndToEnd(t *testing.T) {
	h := newHarness(t)
	h.start()

	t.Log("phase 1: new chat, one message, streamed reply lands once in order")
	chatA := h.newChat("E2E Chat A")
	h.send(chatA, "hello world")
	snap := h.waitAssistant(chatA, "echo[1]: hello world")
	assertConversation(t, "chat A first turn", snap,
		[]string{"user", "assistant"},
		[]string{"hello world", "echo[1]: hello world"})
	h.waitTurnCompleted(chatA, userItemID(snap.Items, "hello world"))
	if inv := readInvocations(t, h.stateDir); len(inv) != 1 {
		t.Fatalf("after the first turn: got %d claude invocations, want 1: %+v", len(inv), inv)
	}

	t.Log("phase 2: a second turn reuses the same CLI session")
	h.send(chatA, "second turn")
	snap = h.waitAssistant(chatA, "echo[2]: second turn")
	assertConversation(t, "chat A second turn", snap,
		[]string{"user", "assistant", "user", "assistant"},
		[]string{"hello world", "echo[1]: hello world", "second turn", "echo[2]: second turn"})
	h.waitTurnCompleted(chatA, userItemID(snap.Items, "second turn"))
	if inv := readInvocations(t, h.stateDir); len(inv) != 1 {
		t.Fatalf("second turn in the same chat started a new claude process: %+v", inv)
	}

	t.Log("phase 3: two chats keep separate transcripts and sessions")
	chatB := h.newChat("E2E Chat B")
	h.send(chatB, "hello bob")
	snapB := h.waitAssistant(chatB, "echo[1]: hello bob")
	assertConversation(t, "chat B first turn", snapB,
		[]string{"user", "assistant"},
		[]string{"hello bob", "echo[1]: hello bob"})
	h.waitTurnCompleted(chatB, userItemID(snapB.Items, "hello bob"))

	h.openChat(chatA)
	h.send(chatA, "hello alice")
	snap = h.waitAssistant(chatA, "echo[3]: hello alice")
	assertConversation(t, "chat A after interleaving", snap,
		[]string{"user", "assistant", "user", "assistant", "user", "assistant"},
		[]string{"hello world", "echo[1]: hello world", "second turn", "echo[2]: second turn", "hello alice", "echo[3]: hello alice"})
	h.waitTurnCompleted(chatA, userItemID(snap.Items, "hello alice"))

	snapB = h.openChat(chatB)
	assertConversation(t, "chat B stays isolated", snapB,
		[]string{"user", "assistant"},
		[]string{"hello bob", "echo[1]: hello bob"})
	inv := readInvocations(t, h.stateDir)
	if len(inv) != 2 {
		t.Fatalf("two chats should use two claude processes, got %d: %+v", len(inv), inv)
	}
	if inv[0].SessionID == inv[1].SessionID {
		t.Fatalf("two chats shared one claude session: %+v", inv)
	}

	t.Log("phase 4: a tool call renders a finished tool row next to the reply")
	h.send(chatB, "[tool] run a tool")
	snapB = h.waitChat(chatB, "tool row and final assistant text", func(s remote.ChatSnapshot) bool {
		return hasAssistantText(s.Items, "tool output ready") && hasToolItem(s.Items, "Bash")
	})
	h.waitTurnCompleted(chatB, userItemID(snapB.Items, "[tool] run a tool"))
	if !hasAssistantText(snapB.Items, "running tool") {
		t.Fatalf("chat B lost the assistant text before the tool call:%s", dumpSnapshot(snapB))
	}
	tool, ok := toolItem(snapB.Items, "Bash")
	if !ok || !tool.ToolDone || !tool.ToolOK {
		t.Fatalf("chat B tool row is not finished ok: %+v%s", tool, dumpSnapshot(snapB))
	}

	t.Log("phase 5: a failed turn shows an error and the chat keeps working")
	h.send(chatB, "[fail] trigger failure")
	h.waitChat(chatB, "error notice", func(s remote.ChatSnapshot) bool {
		return hasErrorNotice(s.Items, "e2e synthetic failure")
	})
	h.send(chatB, "recover after failure")
	snapB = h.waitAssistant(chatB, "echo[4]: recover after failure")
	h.waitTurnCompleted(chatB, userItemID(snapB.Items, "recover after failure"))
	if countKind(snapB.Items, "notice") == 0 {
		t.Fatalf("chat B error notice disappeared after recovery:%s", dumpSnapshot(snapB))
	}

	t.Log("phase 6: interrupt stops a slow turn and the queued message still runs")
	h.send(chatB, "[slow] hold on")
	h.waitChat(chatB, "slow turn assistant text", func(s remote.ChatSnapshot) bool {
		return hasAssistantText(s.Items, "working")
	})
	h.waitSummary(chatB, "slow turn marked running", func(s remote.ChatSummary) bool {
		return s.TurnRunning != nil && *s.TurnRunning
	})
	h.send(chatB, "queued after slow")
	h.waitChat(chatB, "queued user row", func(s remote.ChatSnapshot) bool {
		return hasUserText(s.Items, "queued after slow")
	})
	h.call("chat.interrupt", map[string]any{"chat_id": chatB}, nil)
	snapB = h.waitAssistant(chatB, "echo[6]: queued after slow")
	h.waitTurnCompleted(chatB, userItemID(snapB.Items, "queued after slow"))
	if hasAssistantText(snapB.Items, "slow finished") {
		t.Fatalf("slow turn was not interrupted:%s", dumpSnapshot(snapB))
	}

	t.Log("phase 7: restart host; history survives and the next turn resumes the session")
	before := readInvocations(t, h.stateDir)
	if len(before) != 2 {
		t.Fatalf("before restart: got %d claude invocations, want 2: %+v", len(before), before)
	}
	for _, call := range before {
		if call.ResumeID != "" {
			t.Fatalf("unexpected --resume before restart: %+v", call)
		}
		if call.SessionID == "" {
			t.Fatalf("fake claude recorded an empty session id: %+v", call)
		}
	}
	sessionA := before[0].SessionID
	if err := h.stop(); err != nil {
		t.Fatalf("jijm-host did not stop cleanly before restart: %v\nhost stderr:\n%s", err, h.stderr())
	}
	h.start()
	h.waitSummaries("both chats listed after restart", func(list []remote.ChatSummary) bool {
		return summaryTitle(list, chatA) == "E2E Chat A" && summaryTitle(list, chatB) == "E2E Chat B"
	})

	snap = h.openChat(chatA)
	assertConversation(t, "chat A after host restart", snap,
		[]string{"user", "assistant", "user", "assistant", "user", "assistant"},
		[]string{"hello world", "echo[1]: hello world", "second turn", "echo[2]: second turn", "hello alice", "echo[3]: hello alice"})

	h.send(chatA, "after restart")
	snap = h.waitAssistant(chatA, "echo[4]: after restart")
	h.waitTurnCompleted(chatA, userItemID(snap.Items, "after restart"))

	after := readInvocations(t, h.stateDir)
	if len(after) != len(before)+1 {
		t.Fatalf("after restart turn: got %d claude invocations, want %d: %+v", len(after), len(before)+1, after)
	}
	resumed := after[len(after)-1]
	if resumed.ResumeID != sessionA || resumed.SessionID != sessionA {
		t.Fatalf("restarted chat A did not resume session %q: %+v", sessionA, resumed)
	}
	if !hasResumeArg(resumed.Args, sessionA) {
		t.Fatalf("restarted claude was not started with --resume %s: %v", sessionA, resumed.Args)
	}

	snapB = h.openChat(chatB)
	if !hasAssistantText(snapB.Items, "echo[6]: queued after slow") || !hasErrorNotice(snapB.Items, "e2e synthetic failure") {
		t.Fatalf("chat B history lost after restart:%s", dumpSnapshot(snapB))
	}
}
