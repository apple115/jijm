package host

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"jijm/internal/core"
	"jijm/internal/model"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	chatTerminalOwnedLabel  = "jijm.chat.terminal"
	chatTerminalChatLabel   = "jijm.chat"
	chatTerminalNameLabel   = "jijm.terminal.name"
	chatTerminalHCNameLabel = "jijm.terminal.hcname"
	chatTerminalNamePrefix  = "Terminal "
)

var (
	// ErrUnknownChat means the requested chat id is empty or unknown.
	ErrUnknownChat = errors.New("host: unknown chat")
	// ErrChatTerminalLimit means the chat already holds MaxChatTerminals open terminals.
	ErrChatTerminalLimit = errors.New("host: chat terminal limit reached")
)

// ChatTerminalsHC is the narrow hc subset needed to manage chat-scoped PTYs.
type ChatTerminalsHC interface {
	List(ctx context.Context) (model.ListResult, error)
	Run(ctx context.Context, spec model.RunSpec) (model.RunResult, error)
	Kill(ctx context.Context, address string) (model.Terminal, error)
	Rm(ctx context.Context, address string) (model.RemoveResult, error)
}

// ChatTerminalTarget describes where a chat's terminals should start.
type ChatTerminalTarget struct {
	On  string
	Cwd string
}

// HCChatTerminalsConfig configures HCChatTerminals.
type HCChatTerminalsConfig struct {
	HC        func() ChatTerminalsHC
	Resolve   func(chatID, hintProjectID string) (ChatTerminalTarget, error)
	Stopping  func() bool
	LoginArgv func(on string) []string
}

// HCChatTerminals manages chat-scoped interactive shells backed by hc.
// Every terminal carries jijm.chat.terminal=1 + jijm.chat=<chatID> labels so
// it stays strictly isolated to its owning chat and can be torn down together
// when the chat is archived or deleted.
type HCChatTerminals struct {
	cfg HCChatTerminalsConfig

	mu      sync.Mutex
	pending map[string]ChatTerminalInfo
	closing map[string]bool
	seq     map[string]int
}

func NewHCChatTerminals(cfg HCChatTerminalsConfig) *HCChatTerminals {
	return &HCChatTerminals{
		cfg:     cfg,
		pending: make(map[string]ChatTerminalInfo),
		closing: make(map[string]bool),
		seq:     make(map[string]int),
	}
}

func (b *HCChatTerminals) hc() ChatTerminalsHC {
	if b == nil || b.cfg.HC == nil {
		return nil
	}
	return b.cfg.HC()
}

func (b *HCChatTerminals) stopped() bool {
	return b == nil || (b.cfg.Stopping != nil && b.cfg.Stopping())
}

// localShellArgvFallback is the default local login argv when no
// LoginArgv was injected; production wiring (cmd/jijm-host, desktop)
// injects hc.LocalShellArgv, which also consults the OS account shell.
func localShellArgvFallback() []string {
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		shell = "/bin/sh"
	}
	return []string{shell, "-l"}
}

func (b *HCChatTerminals) loginArgv(on string) []string {
	if b.cfg.LoginArgv != nil {
		return b.cfg.LoginArgv(on)
	}
	if strings.TrimSpace(on) != "" {
		return core.RemoteShellArgv()
	}
	return localShellArgvFallback()
}

func isChatTerminal(term model.Terminal) bool {
	return strings.TrimSpace(term.Labels[chatTerminalOwnedLabel]) == "1" &&
		strings.TrimSpace(term.Labels[chatTerminalChatLabel]) != ""
}

func chatTerminalStatus(state string) string {
	s := strings.ToLower(strings.TrimSpace(state))
	if s == "" || s == "live" {
		return "running"
	}
	return s
}

func chatTerminalInfoFromHC(term model.Terminal) ChatTerminalInfo {
	name := strings.TrimSpace(term.Labels[chatTerminalNameLabel])
	if name == "" {
		name = term.Address
	}
	return ChatTerminalInfo{
		Address: term.Address,
		ChatID:  strings.TrimSpace(term.Labels[chatTerminalChatLabel]),
		Name:    name,
		Status:  chatTerminalStatus(term.State),
		Cwd:     term.Cwd,
	}
}

// HasAddress reports whether address is a known chat terminal (created in this
// process or not yet closed). Used so terminal.attach can connect immediately
// after Create without waiting for hc's background poll snapshot.
func (b *HCChatTerminals) HasAddress(address string) bool {
	address = strings.TrimSpace(address)
	if b == nil || address == "" {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closing[address] {
		return false
	}
	_, ok := b.pending[address]
	return ok
}

// ActiveChatIDs returns the set of chat IDs known to have live chat terminals
// tracked in memory, plus any currently listed in hc when client is available.
func (b *HCChatTerminals) ActiveChatIDs(ctx context.Context) []string {
	if b == nil {
		return nil
	}
	seen := make(map[string]bool)
	b.mu.Lock()
	for addr, row := range b.pending {
		if !b.closing[addr] && row.ChatID != "" {
			seen[row.ChatID] = true
		}
	}
	b.mu.Unlock()
	if client := b.hc(); client != nil {
		if ctx == nil {
			ctx = context.Background()
		}
		if res, err := client.List(ctx); err == nil {
			b.mu.Lock()
			for _, term := range res.Terminals {
				if isChatTerminal(term) && !b.closing[term.Address] {
					seen[strings.TrimSpace(term.Labels[chatTerminalChatLabel])] = true
				}
			}
			b.mu.Unlock()
		}
	}
	out := make([]string, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func (b *HCChatTerminals) ListChatTerminals(ctx context.Context, chatID string) ([]ChatTerminalInfo, error) {
	if b.stopped() {
		return nil, ErrNotReady
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil, ErrUnknownChat
	}
	client := b.hc()
	if client == nil {
		return nil, ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}
	res, err := client.List(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	seen := make(map[string]bool)
	out := make([]ChatTerminalInfo, 0)
	for _, term := range res.Terminals {
		if !isChatTerminal(term) {
			continue
		}
		if strings.TrimSpace(term.Labels[chatTerminalChatLabel]) != chatID {
			continue
		}
		if b.closing[term.Address] {
			continue
		}
		info := chatTerminalInfoFromHC(term)
		if p, ok := b.pending[term.Address]; ok && p.StartedAt > 0 {
			info.StartedAt = p.StartedAt
		}
		seen[term.Address] = true
		b.pending[term.Address] = info
		out = append(out, info)
	}
	// Drop stale pending entries for this chat that hc no longer reports
	// (unless created in the last 3 seconds while hc list catches up).
	now := time.Now().UnixMilli()
	for addr, row := range b.pending {
		if row.ChatID != chatID || seen[addr] {
			continue
		}
		if b.closing[addr] || (row.StartedAt > 0 && now-row.StartedAt > 3000) {
			delete(b.pending, addr)
			continue
		}
		out = append(out, row)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].StartedAt != out[j].StartedAt && out[i].StartedAt > 0 && out[j].StartedAt > 0 {
			return out[i].StartedAt < out[j].StartedAt
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (b *HCChatTerminals) CreateChatTerminal(ctx context.Context, chatID string, req CreateChatTerminalReq) (ChatTerminalInfo, error) {
	if b.stopped() {
		return ChatTerminalInfo{}, ErrNotReady
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return ChatTerminalInfo{}, ErrUnknownChat
	}
	client := b.hc()
	if client == nil {
		return ChatTerminalInfo{}, ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}

	existing, err := b.ListChatTerminals(ctx, chatID)
	if err != nil {
		return ChatTerminalInfo{}, err
	}
	if len(existing) >= MaxChatTerminals {
		return ChatTerminalInfo{}, ErrChatTerminalLimit
	}

	var target ChatTerminalTarget
	if b.cfg.Resolve != nil {
		target, err = b.cfg.Resolve(chatID, strings.TrimSpace(req.ProjectID))
		if err != nil {
			return ChatTerminalInfo{}, err
		}
	}
	if cwd := strings.TrimSpace(req.Cwd); cwd != "" && strings.TrimSpace(target.Cwd) != "" && PathWithin(target.Cwd, cwd) {
		target.Cwd = cwd
	}

	n := b.nextSequence(chatID, existing)
	name := fmt.Sprintf("%s%d", chatTerminalNamePrefix, n)
	hcName := chatTerminalHCName(chatID, n)

	argv := b.loginArgv(target.On)
	localShell := ""
	if strings.TrimSpace(target.On) == "" && len(argv) > 0 {
		localShell = argv[0]
	}
	runRes, err := client.Run(ctx, model.RunSpec{
		Env:  core.ShellEnv(localShell),
		Argv: argv,
		Cwd:  target.Cwd,
		On:   target.On,
		Name: hcName,
		Labels: map[string]string{
			chatTerminalOwnedLabel:  "1",
			chatTerminalChatLabel:   chatID,
			chatTerminalNameLabel:   name,
			chatTerminalHCNameLabel: hcName,
		},
		NoParent: true,
	})
	if err != nil {
		return ChatTerminalInfo{}, err
	}
	info := ChatTerminalInfo{
		Address:   runRes.Address,
		ChatID:    chatID,
		Name:      name,
		Status:    "running",
		Cwd:       target.Cwd,
		StartedAt: time.Now().UnixMilli(),
	}
	b.mu.Lock()
	delete(b.closing, info.Address)
	b.pending[info.Address] = info
	b.mu.Unlock()
	return info, nil
}

func (b *HCChatTerminals) CloseChatTerminal(ctx context.Context, chatID, address string) error {
	if b.stopped() {
		return ErrNotReady
	}
	chatID = strings.TrimSpace(chatID)
	address = strings.TrimSpace(address)
	if chatID == "" {
		return ErrUnknownChat
	}
	if address == "" {
		return ErrTerminalUnavailable
	}
	client := b.hc()
	if client == nil {
		return ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// Verify ownership before killing so a chat cannot kill another chat's or a worker's terminal.
	owned := false
	b.mu.Lock()
	if row, ok := b.pending[address]; ok && row.ChatID == chatID {
		owned = true
	}
	b.mu.Unlock()
	if !owned {
		res, err := client.List(ctx)
		if err != nil {
			return err
		}
		for _, term := range res.Terminals {
			if term.Address == address && isChatTerminal(term) && strings.TrimSpace(term.Labels[chatTerminalChatLabel]) == chatID {
				owned = true
				break
			}
		}
	}
	if !owned {
		return ErrTerminalUnavailable
	}

	return b.destroyAddress(ctx, client, address)
}

func (b *HCChatTerminals) CloseChatTerminals(ctx context.Context, chatID string) error {
	if b.stopped() {
		return ErrNotReady
	}
	chatID = strings.TrimSpace(chatID)
	if chatID == "" {
		return nil
	}
	client := b.hc()
	if client == nil {
		return ErrNotReady
	}
	if ctx == nil {
		ctx = context.Background()
	}

	addrs := make(map[string]bool)
	b.mu.Lock()
	for addr, row := range b.pending {
		if row.ChatID == chatID {
			addrs[addr] = true
		}
	}
	b.mu.Unlock()
	if res, err := client.List(ctx); err == nil {
		for _, term := range res.Terminals {
			if isChatTerminal(term) && strings.TrimSpace(term.Labels[chatTerminalChatLabel]) == chatID {
				addrs[term.Address] = true
			}
		}
	}

	var firstErr error
	for addr := range addrs {
		if err := b.destroyAddress(ctx, client, addr); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	b.mu.Lock()
	delete(b.seq, chatID)
	b.mu.Unlock()
	return firstErr
}

func (b *HCChatTerminals) destroyAddress(ctx context.Context, client ChatTerminalsHC, address string) error {
	b.mu.Lock()
	b.closing[address] = true
	delete(b.pending, address)
	b.mu.Unlock()

	_, _ = client.Kill(ctx, address)
	_, err := client.Rm(ctx, address)
	if err != nil {
		// Retry once briefly if hc is still reaping the killed process.
		time.Sleep(150 * time.Millisecond)
		_, err = client.Rm(ctx, address)
	}
	b.mu.Lock()
	delete(b.closing, address)
	b.mu.Unlock()
	return err
}

func (b *HCChatTerminals) nextSequence(chatID string, existing []ChatTerminalInfo) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	maxN := b.seq[chatID]
	for _, item := range existing {
		if rest, ok := strings.CutPrefix(item.Name, chatTerminalNamePrefix); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(rest)); err == nil && n > maxN {
				maxN = n
			}
		}
	}
	next := maxN + 1
	b.seq[chatID] = next
	return next
}

func chatTerminalHCName(chatID string, n int) string {
	sum := sha256.Sum256([]byte(chatID))
	short := hex.EncodeToString(sum[:4])
	return fmt.Sprintf("chat-%s-t%d", short, n)
}
