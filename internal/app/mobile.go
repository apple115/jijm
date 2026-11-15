package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	qrcode "github.com/skip2/go-qrcode"

	"github.com/egoist/mygo/ui"

	"jijm/internal/remote"
)

// Mobile projection limits (spec 8.2, 9.5).
const (
	remoteChatItems        = 200
	remoteChatTextLimit    = 16 << 10
	remoteToolSummaryLimit = 2 << 10
	remoteTerminalLimit    = 64 << 10
	remotePreviewRunes     = 120
	// remoteEventBudget leaves room for the event envelope and AEAD overhead
	// under MaxFrameSize. A frame over the cap is silently dropped by Seal,
	// so the projections must stay below it on their own.
	remoteEventBudget = remote.MaxFrameSize - (64 << 10)
)

// Snapshot projects the desktop's in-memory state for the mobile client.
// It is called on the UI thread and performs no I/O.
func (a *App) Snapshot() remote.Snapshot {
	snapshot := remote.Snapshot{Version: a.state.Seq}
	snapshot.Chats = make([]remote.ChatSummary, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		updated := c.meta.Updated
		if updated == 0 {
			updated = c.meta.Created * 1000
		}
		status, needsApproval := remoteChatStatus(c, a.runs)
		snapshot.Chats = append(snapshot.Chats, remote.ChatSummary{
			ID:            c.meta.ID,
			Title:         c.meta.Title,
			ProjectID:     c.meta.ProjectID,
			ProjectName:   a.remoteProjectName(c.meta.ProjectID),
			UpdatedMS:     updated,
			Preview:       remoteChatPreview(c.items),
			Status:        status,
			NeedsApproval: needsApproval,
			NeedsAnswer:   remoteChatNeedsAnswer(c),
			RunIDs:        remoteChatRunIDs(c.meta.ID, a.runs),
		})
	}
	snapshot.Runs = make([]remote.RunSummary, 0, len(a.runs))
	for _, r := range a.runs {
		snapshot.Runs = append(snapshot.Runs, remote.RunSummary{
			ID:         r.ID,
			Terminal:   r.Terminal,
			Kind:       r.Kind,
			ProjectID:  r.Project,
			ChatID:     r.ChatID,
			Host:       r.Host,
			Name:       r.Name,
			Cwd:        r.Cwd,
			State:      r.State,
			Status:     r.Status,
			StatusKind: r.StatusKind,
			StatusMsg:  r.StatusMsg,
			Turn:       int(r.Turn),
			CreatedMS:  int64(r.CreatedMS),
			FinishedMS: int64(r.FinishedMS),
		})
	}
	snapshot.Projects = make([]remote.ProjectSummary, 0, len(a.projects))
	for _, p := range a.projects {
		snapshot.Projects = append(snapshot.Projects, remote.ProjectSummary{
			ID:      p.ID,
			Name:    p.Name,
			Machine: p.Host(),
			Path:    p.Path,
		})
	}
	snapshot.Chats = trimRemoteList(snapshot.Chats, remoteEventBudget)
	snapshot.Runs = trimRemoteList(snapshot.Runs, remoteEventBudget)
	snapshot.Projects = trimRemoteList(snapshot.Projects, remoteEventBudget)
	return snapshot
}

// trimRemoteList keeps the newest entries of a list whose encoded body would
// otherwise exceed one encrypted frame. The oldest entries come first.
func trimRemoteList[T any](items []T, budget int) []T {
	total := 0
	start := len(items)
	for i := len(items) - 1; i >= 0; i-- {
		raw, err := json.Marshal(items[i])
		if err != nil {
			continue
		}
		size := len(raw) + 1
		if total+size > budget && start < len(items) {
			break
		}
		total += size
		start = i
	}
	return items[start:]
}

// Chat returns the projection of one open chat, capped at 200 items and the
// protocol's per-field limits.
func (a *App) Chat(chatID string) (remote.ChatSnapshot, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSnapshot{}, remote.ErrUnknownChat
	}
	start := 0
	truncated := false
	if len(c.items) > remoteChatItems {
		start = len(c.items) - remoteChatItems
		truncated = true
	}
	items, truncated := remoteChatItemsFor(a, c.items, start, truncated)
	return remote.ChatSnapshot{
		Version:   uint64(c.itemsRev),
		Items:     items,
		Truncated: truncated,
	}, nil
}

// remoteChatItemsFor projects the newest items from items[start:] that fit
// one frame. A single item can be tens of KiB; without this aggregate
// budget a full 200-item chat would exceed MaxFrameSize and Seal would drop
// the whole event after chat.open had already reported success.
func remoteChatItemsFor(a *App, items []ChatItem, start int, truncated bool) ([]remote.ChatItem, bool) {
	if start > 0 {
		truncated = true
	}
	kept := make([]remote.ChatItem, 0, len(items)-start)
	used := 0
	for i := len(items) - 1; i >= start; i-- {
		item := remoteChatItem(a, items[i])
		raw, err := json.Marshal(item)
		if err != nil {
			continue
		}
		size := len(raw) + 1
		if used+size > remoteEventBudget && len(kept) > 0 {
			truncated = true
			break
		}
		used += size
		kept = append(kept, item)
	}
	for i, j := 0, len(kept)-1; i < j; i, j = i+1, j-1 {
		kept[i], kept[j] = kept[j], kept[i]
	}
	return kept, truncated
}

// ChatSettings projects one chat's model, reasoning effort and permission
// mode for the phone's settings chips. It is called on the UI thread and
// only reads in-memory state, so Publish can afford one call every tick.
func (a *App) ChatSettings(chatID string) (remote.ChatSettings, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return remote.ChatSettings{}, remote.ErrUnknownChat
	}
	mode := permissionModeForChat(c.meta)
	settings := remote.ChatSettings{
		Model:         c.meta.Model,
		ModelName:     a.composerModelName(c),
		ModelsLoaded:  c.modelsLoaded,
		Models:        make([]remote.ChatSettingsChoice, 0, len(c.models)+1),
		Effort:        c.meta.Effort,
		EffortName:    effortName(c.meta.Effort),
		Efforts:       make([]remote.ChatSettingsChoice, 0, len(effortChoices)),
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
	for _, choice := range effortChoices {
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
			if err := a.localDocs.putChatBlobs(c.meta.ID, images); err != nil {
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

// remoteProjectName resolves the display name of a chat's project.
func (a *App) remoteProjectName(projectID string) string {
	if projectID == "" {
		return ""
	}
	if p, ok := a.projectByID(projectID); ok {
		return p.Name
	}
	return ""
}

// remoteFileProject resolves the local directory a files RPC may browse. The
// App's project list is UI state, so the lookup is posted to the UI thread and
// waited for, exactly like the Git reads. A project whose path lives on
// another machine, or whose workspace row is bound to another host, is not
// this host's to serve.
func (a *App) remoteFileProject(projectID string) (string, error) {
	type target struct {
		root string
		err  error
	}
	ch := make(chan target, 1)
	a.submit(func() {
		p, ok := a.projectByID(projectID)
		if !ok || p.Host() != "local" || strings.TrimSpace(p.Path) == "" {
			ch <- target{err: remote.ErrUnknownProject}
			return
		}
		if hostID, _ := a.projectHostBinding(projectID); hostID != "" && hostID != a.localDeviceID() {
			ch <- target{err: remote.ErrUnknownProject}
			return
		}
		ch <- target{root: p.Path}
	})
	select {
	case t := <-ch:
		return t.root, t.err
	case <-time.After(remoteGitCaptureTimeout):
		return "", remote.ErrNotReady
	}
}

// projectHostBinding is localDocs.ChatHostBinding that tolerates a document
// service that is not open: without one every project is this host's.
func (a *App) projectHostBinding(projectID string) (hostID, name string) {
	if a.localDocs == nil {
		return "", ""
	}
	return a.localDocs.ChatHostBinding(projectID)
}

// filesRelPath validates a client-supplied project-relative path. It refuses
// absolute paths, NUL bytes and any ".." component before the path reaches
// the filesystem. The result is slash-separated and clean; empty means the
// project root.
func filesRelPath(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if strings.IndexByte(raw, 0) >= 0 || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", remote.ErrFileInvalid
	}
	for _, part := range strings.Split(raw, "/") {
		if part == ".." {
			return "", remote.ErrFileInvalid
		}
	}
	clean := path.Clean(raw)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", remote.ErrFileInvalid
	}
	return clean, nil
}

// filesRealPath resolves root and rel through symlinks and reports the real
// path. A final target outside the project root is refused, so a symlink
// planted in a checkout cannot serve files from elsewhere on the host.
func filesRealPath(root, rel string) (string, error) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	full := realRoot
	if rel != "" {
		full = filepath.Join(realRoot, filepath.FromSlash(rel))
	}
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return "", err
	}
	if !filesPathWithin(realRoot, real) {
		return "", remote.ErrFileInvalid
	}
	return real, nil
}

// filesPathWithin reports whether target, an absolute resolved path, is root
// or below it.
func filesPathWithin(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// FilesList lists one directory of a project's worktree for a remote client.
// dir is project-relative; empty means the project root. The listing is one
// level, dirs first and then by name, capped at remote.MaxFilesListEntries.
func (a *App) FilesList(projectID, dir string) (remote.FilesListResult, error) {
	root, err := a.remoteFileProject(projectID)
	if err != nil {
		return remote.FilesListResult{}, err
	}
	rel, err := filesRelPath(dir)
	if err != nil {
		return remote.FilesListResult{}, err
	}
	real, err := filesRealPath(root, rel)
	if err != nil {
		return remote.FilesListResult{}, err
	}
	entries, err := os.ReadDir(real)
	if err != nil {
		return remote.FilesListResult{}, err
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir() != entries[j].IsDir() {
			return entries[i].IsDir()
		}
		return entries[i].Name() < entries[j].Name()
	})
	result := remote.FilesListResult{
		Path:    rel,
		Entries: make([]remote.FileEntry, 0, min(len(entries), remote.MaxFilesListEntries)),
	}
	for _, entry := range entries {
		if len(result.Entries) >= remote.MaxFilesListEntries {
			break
		}
		item := remote.FileEntry{
			Name: entry.Name(),
			Path: path.Join(rel, entry.Name()),
			Dir:  entry.IsDir(),
		}
		if !item.Dir {
			if info, infoErr := entry.Info(); infoErr == nil {
				item.Size = info.Size()
			}
		}
		result.Entries = append(result.Entries, item)
	}
	return result, nil
}

// DirList lists one directory of the host's own filesystem for a paired
// client choosing where a project will live. path is absolute; empty means
// this user's home, and the answer carries the resolved directory. The
// listing is one level, dirs first then by name, capped at
// remote.MaxFilesListEntries. A symlink to a directory is a directory, so
// the picker can enter it; a file carries its size.
func (a *App) DirList(dir string) (remote.DirListResult, error) {
	if !remote.ValidDirListPath(dir) {
		return remote.DirListResult{}, remote.ErrFileInvalid
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return remote.DirListResult{}, err
		}
		dir = home
	}
	dir = filepath.Clean(dir)
	raw, err := os.ReadDir(dir)
	if err != nil {
		return remote.DirListResult{}, err
	}
	entries := make([]remote.DirEntry, 0, min(len(raw), remote.MaxFilesListEntries))
	for _, entry := range raw {
		item := remote.DirEntry{Name: entry.Name(), Dir: entry.IsDir()}
		if !item.Dir {
			// os.Stat follows a symlink, so a link to a directory is
			// browsable and a link to a file reports the target's size. A
			// broken link stays a plain entry.
			if info, statErr := os.Stat(filepath.Join(dir, entry.Name())); statErr == nil {
				item.Dir = info.IsDir()
				if !item.Dir {
					item.Size = info.Size()
				}
			}
		}
		entries = append(entries, item)
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].Dir != entries[j].Dir {
			return entries[i].Dir
		}
		return entries[i].Name < entries[j].Name
	})
	if len(entries) > remote.MaxFilesListEntries {
		entries = entries[:remote.MaxFilesListEntries]
	}
	return remote.DirListResult{Path: dir, Entries: entries}, nil
}

// FilesRead reads one project-relative file for a remote client. The first
// remote.MaxFilesReadBytes are kept; a longer file is marked truncated. A file
// whose first remote.FilesBinarySampleBytes holds a NUL byte or is not valid
// UTF-8 is binary and carries no text. Directories and other non-regular
// files are refused.
func (a *App) FilesRead(projectID, filePath string) (remote.FilesReadResult, error) {
	root, err := a.remoteFileProject(projectID)
	if err != nil {
		return remote.FilesReadResult{}, err
	}
	rel, err := filesRelPath(filePath)
	if err != nil || rel == "" {
		return remote.FilesReadResult{}, remote.ErrFileInvalid
	}
	real, err := filesRealPath(root, rel)
	if err != nil {
		return remote.FilesReadResult{}, err
	}
	// Stat before opening: os.Open on a FIFO blocks until a writer appears.
	info, err := os.Stat(real)
	if err != nil {
		return remote.FilesReadResult{}, err
	}
	if !info.Mode().IsRegular() {
		return remote.FilesReadResult{}, remote.ErrFileNotRegular
	}
	f, err := os.Open(real)
	if err != nil {
		return remote.FilesReadResult{}, err
	}
	defer f.Close()
	// Re-stat through the open handle so the size matches the bytes read.
	if handleInfo, statErr := f.Stat(); statErr == nil {
		if !handleInfo.Mode().IsRegular() {
			return remote.FilesReadResult{}, remote.ErrFileInvalid
		}
		info = handleInfo
	}
	limit := int64(remote.MaxFilesReadBytes)
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return remote.FilesReadResult{}, err
	}
	truncated := int64(len(data)) > limit
	if truncated {
		data = data[:limit]
	}
	result := remote.FilesReadResult{Path: rel, Size: info.Size(), Truncated: truncated}
	sample := data
	if len(sample) > remote.FilesBinarySampleBytes {
		sample = sample[:remote.FilesBinarySampleBytes]
	}
	if bytes.IndexByte(sample, 0) >= 0 || !utf8.Valid(sample) {
		result.Binary = true
		return result, nil
	}
	if truncated {
		data = filesRuneCut(data)
	}
	result.Text = string(data)
	return result, nil
}

// filesRuneCut drops a partial rune at the end of a truncated read so the
// text stays valid UTF-8. At most utf8.UTFMax-1 bytes are lost.
func filesRuneCut(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	cut := len(data)
	for cut > 0 && !utf8.RuneStart(data[cut-1]) {
		cut--
	}
	return data[:cut]
}

// remoteChatNeedsAnswer reports whether a chat waits on an AskUserQuestion
// card rather than a plain approval. Such a row is still a pending
// permission; the question payload is the distinguishing part.
func remoteChatNeedsAnswer(c *chatState) bool {
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending &&
			len(item.Questions) > 0 {
			return true
		}
	}
	return false
}

// remoteChatStatus maps a chat's runs, its own in-flight turn and pending
// permissions onto the mobile status vocabulary. A turn the host executes
// from this chat's own sidecar (typed on the desktop, or queued by the phone
// and claimed by the document executor) creates no Run, so sending and
// orchWorking are the only evidence it is still running. A pending card
// outranks both, exactly as it does for a live run.
func remoteChatStatus(c *chatState, runs []Run) (string, bool) {
	needsApproval := false
	for _, item := range c.items {
		if item.Kind == ChatPermission && item.PermissionState == permissionPending {
			needsApproval = true
			break
		}
	}
	anyRun, live, working, blocked := false, false, false, false
	for _, r := range runs {
		if r.ChatID != c.meta.ID {
			continue
		}
		anyRun = true
		if r.State != "live" {
			continue
		}
		live = true
		switch r.Status {
		case "working":
			working = true
		case "blocked":
			blocked = true
		}
	}
	// sending covers a turn queued or still being written to the sidecar,
	// and orchWorking covers the whole turn it runs; both are cleared as the
	// turn settles, so neither outlives it.
	ownTurn := c.sending || c.orchWorking
	switch {
	case needsApproval || blocked:
		return "blocked", needsApproval
	case working || ownTurn:
		return "running", false
	case live:
		return "idle", false
	case anyRun:
		return "done", false
	default:
		return "idle", false
	}
}

// remoteChatRunIDs lists the runs attached to one chat.
func remoteChatRunIDs(chatID string, runs []Run) []string {
	ids := make([]string, 0, 2)
	seen := make(map[string]bool)
	for _, r := range runs {
		if r.ChatID != chatID || seen[r.ID] {
			continue
		}
		seen[r.ID] = true
		ids = append(ids, r.ID)
	}
	return ids
}

// remoteChatPreview is the last displayable text in a chat, at most
// remotePreviewRunes runes.
func remoteChatPreview(items []ChatItem) string {
	for i := len(items) - 1; i >= 0; i-- {
		text := strings.TrimSpace(items[i].Text)
		if text == "" {
			continue
		}
		if r := []rune(text); len(r) > remotePreviewRunes {
			return string(r[:remotePreviewRunes])
		}
		return text
	}
	return ""
}

// remoteChatItem maps one row, applying the mobile field limits. Image refs
// name the pictures chat.image can serve; their bytes stay on this machine.
func remoteChatItem(a *App, item ChatItem) remote.ChatItem {
	// The document id is the row's cross-device identity. A live row's own
	// id (msg:12) is local to this process; a replayed row uses doc:<id>.
	// Sending the document id lets the phone store the same item the host
	// wrote, so the two documents merge instead of duplicating rows.
	id := item.DocID
	if id == "" {
		id = item.ID
	}
	return remote.ChatItem{
		ID:              id,
		Kind:            string(item.Kind),
		Text:            truncateUTF8(item.Text, remoteChatTextLimit),
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      truncateUTF8(item.ToolDetail, remoteToolSummaryLimit),
		ToolSummary:     truncateUTF8(item.ToolSummary, remoteToolSummaryLimit),
		ToolDone:        item.ToolDone,
		ToolOK:          item.ToolOK,
		ToolUnknown:     item.ToolUnknown,
		PermissionID:    item.PermissionID,
		PermissionState: item.PermissionState,
		PermissionNote:  truncateUTF8(item.PermissionNote, remoteToolSummaryLimit),
		PermissionError: truncateUTF8(item.PermissionError, remoteToolSummaryLimit),
		Questions:       remoteChatQuestions(item.Questions),
		QuestionAnswers: remoteChatQuestionAnswers(item.QuestionAnswers),
		HasImages:       len(item.Images) > 0,
		Images:          remoteChatImageRefs(a, item),
		ExecState:       item.ExecState,
		ExecAttempt:     item.ExecAttempt,
		ExecError:       truncateUTF8(item.ExecError, remoteToolSummaryLimit),
	}
}

// remoteChatQuestions projects an AskUserQuestion card's questions. The card
// is still a permission row, so kind and permission_id stay authoritative.
func remoteChatQuestions(questions []ChatQuestion) []remote.ChatQuestion {
	if len(questions) == 0 {
		return nil
	}
	out := make([]remote.ChatQuestion, 0, len(questions))
	for _, question := range questions {
		options := make([]remote.ChatQuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, remote.ChatQuestionOption{
				Label:       option.Label,
				Description: option.Description,
			})
		}
		out = append(out, remote.ChatQuestion{
			Header:      question.Header,
			Question:    question.Question,
			MultiSelect: question.MultiSelect,
			Options:     options,
		})
	}
	return out
}

// remoteChatQuestionAnswers copies the settled answers, keyed by question
// text. An unanswered card sends none at all.
func remoteChatQuestionAnswers(answers map[string]string) map[string]string {
	if len(answers) == 0 {
		return nil
	}
	out := make(map[string]string, len(answers))
	for question, answer := range answers {
		out[question] = answer
	}
	return out
}

// remoteChatImageRefs lists the pictures a phone may fetch for one row.
// A person's row offers only attachments whose bytes are still in memory;
// a replayed placeholder has none. An assistant row offers local Markdown
// pictures that resolve against the message's own origin, matching the
// desktop's assistantImages. A remote project's files are not read here.
func remoteChatImageRefs(a *App, item ChatItem) []remote.ChatImageRef {
	var refs []remote.ChatImageRef
	switch item.Kind {
	case ChatUser:
		for i, img := range item.Images {
			if len(img.Data) == 0 || img.MediaType == "" {
				continue
			}
			refs = append(refs, remote.ChatImageRef{
				Index:     i,
				Name:      img.Name,
				MediaType: img.MediaType,
			})
		}
	case ChatAssistant:
		origin := a.messageFileOrigin(item)
		if origin.err != "" || origin.target.on != "" {
			return nil
		}
		for i, dest := range markdownImageDest(item.Text) {
			path, ok := resolveChatImagePath(dest, []string{origin.target.root})
			if !ok {
				continue
			}
			mime, ok := imageMime(path)
			if !ok {
				continue
			}
			refs = append(refs, remote.ChatImageRef{
				Index:     i,
				Name:      filepath.Base(path),
				MediaType: mime,
			})
		}
	}
	return refs
}

// truncateUTF8 cuts s to at most limit bytes without splitting a rune.
func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// mobileRelayConfig is the persisted Cloudflare relay configuration. Room is
// 32 lowercase hex and HostKey is 32 random bytes in raw base64url; both are
// generated on first enable and never placed in a pairing link (spec §9.3).
type mobileRelayConfig struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
	Room    string `json:"room"`
	HostKey string `json:"host_key"`
	// AllowComputer permits computer mirroring over the relay. Off by
	// default: each frame is one relay request and metered bandwidth
	// (spec §12.5).
	AllowComputer bool `json:"allow_computer"`
}

// mobileConfig is the persisted mobile listener configuration (spec 8.3).
// The certificate and each device's PSK are only generated on first enable
// or pairing and then kept in this file, so the phone can reconnect after
// a desktop restart without pairing again.
type mobileConfig struct {
	Enabled bool              `json:"enabled"`
	Port    int               `json:"port"`
	CertPEM string            `json:"cert_pem"`
	KeyPEM  string            `json:"key_pem"`
	Devices []remote.Device   `json:"devices"`
	Relay   mobileRelayConfig `json:"relay"`
}

// mobileServerAPI is the listener surface the app drives. The real
// implementation is remote.Server; tests replace it through newMobileServer
// so they never bind a socket.
type mobileServerAPI interface {
	Start() error
	Stop()
	Publish()
	Notice(text string, isError bool)
	Connected() int
	SetDevices([]remote.Device)
	Devices() []remote.Device
	PairingURI(deviceID, deviceName string, hosts []string) (string, error)
	// SetRelay updates the endpoint pairing links and hello report without
	// restarting the listener, so live QUIC connections are untouched.
	SetRelay(relayURL, room string)
	// SetRelayComputerAllowed applies the Computer-over-relay setting to the
	// running listener without restarting it.
	SetRelayComputerAllowed(allow bool)
	// ServeStream runs the mobile protocol over one relay virtual stream.
	ServeStream(stream remote.StreamConn, remoteAddr string, closeFn func())
}

// newMobileServer is the test seam for the listener.
var newMobileServer = func(cfg remote.Config, backend remote.Backend, post func(func())) mobileServerAPI {
	return remote.New(cfg, backend, post)
}

// mobileRelayAPI is the relay surface the app drives. Tests replace it
// through newMobileRelay so they never dial a worker.
type mobileRelayAPI interface {
	Start(serve func(stream remote.StreamConn, remoteAddr string, closeFn func())) error
	Stop()
	Connected() bool
	LastError() string
}

// newMobileRelay is the test seam for the relay client.
var newMobileRelay = func(cfg remote.RelayConfig, logf func(string, ...any)) mobileRelayAPI {
	return remote.NewRelay(cfg, logf)
}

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
	qr         ui.ImageSource
	// resetOpen shows the destructive confirmation for removing every
	// device; the old two-click label was too easy to miss.
	resetOpen bool
	err       string
}

const mobilePublishEvery = 100 * time.Millisecond

// mobileRestoreDelays is the bounded backoff after a launch restore fails to
// bind. The previous instance can hold the UDP port for a few seconds while
// it exits; the first attempt is immediate, and these delays schedule the
// retries. It is a variable so a test can shorten the episode.
var mobileRestoreDelays = []time.Duration{time.Second, 3 * time.Second, 10 * time.Second, 30 * time.Second}

var (
	errMobilePortLocked = errors.New("已配对设备时不能修改端口，请先移除全部配对设备")
	errMobilePortRange  = fmt.Errorf("端口必须在 %d–%d 之间", remote.MinPort, remote.MaxPort)
)

// mobilePath returns mobile.json's location: an explicit JIJM_MOBILE, else
// next to settings.json in the platform's config directory. Deriving it
// from settingsPath keeps test runs inside their temporary config.
func mobilePath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_MOBILE")); p != "" {
		return p
	}
	settings := settingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "mobile.json")
}

// loadMobileConfig installs mobile.json. A missing file is a first run and
// leaves the listener disabled; a damaged file falls back to defaults and
// reports one notice. It loads once per App: the headless CLI reads the file
// before Start and must not replace the devices it paired in between.
func (a *App) loadMobileConfig() {
	if a.mobileLoaded {
		return
	}
	a.mobileLoaded = true
	cfg := mobileConfig{Port: remote.DefaultPort}
	path := mobilePath()
	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			if err := json.Unmarshal(raw, &cfg); err != nil {
				cfg = mobileConfig{Port: remote.DefaultPort}
				a.notify("移动端配置损坏，已使用默认值", true)
			}
		case !os.IsNotExist(err):
			a.notify("无法读取移动端配置，已使用默认值", true)
		}
	}
	if cfg.Port == 0 {
		cfg.Port = remote.DefaultPort
	}
	if cfg.Devices == nil {
		cfg.Devices = []remote.Device{}
	}
	a.mobile = cfg
}

// saveMobileConfig writes mobile.json atomically with mode 0600. It holds
// each device's PSK, so the file is private.
func (a *App) saveMobileConfig() error {
	path := mobilePath()
	if path == "" {
		return nil
	}
	cfg := a.mobile
	if cfg.Devices == nil {
		cfg.Devices = []remote.Device{}
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".mobile-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// startMobile binds the listener and records that the person enabled it.
// Callers on the settings path run it directly; generating one certificate
// and binding one socket are short, and the spec asks the toggle to report
// a listen failure inline (spec 8.4). It is a ruling recorded in the
// ledger: unlike Backend calls, this is a user action, not connection I/O.
func (a *App) startMobile() error {
	if a.mobileServer != nil {
		return nil
	}
	cfg := a.mobile
	if cfg.Port == 0 {
		cfg.Port = remote.DefaultPort
	}
	if err := validateMobilePort(cfg.Port); err != nil {
		a.mobileLastError = err.Error()
		return err
	}
	if cfg.CertPEM == "" || cfg.KeyPEM == "" {
		certPEM, keyPEM, err := remote.GenerateCertificate()
		if err != nil {
			a.mobileLastError = err.Error()
			return err
		}
		cfg.CertPEM, cfg.KeyPEM = string(certPEM), string(keyPEM)
	}
	relayURL, room := "", ""
	if cfg.Relay.Enabled && cfg.Relay.URL != "" && cfg.Relay.Room != "" {
		relayURL, room = cfg.Relay.URL, cfg.Relay.Room
	}
	// Pairing links from the GUI name the same workspace identity the
	// headless path puts in its direct links, so both join one document set.
	workspaceID, hostID, hostKind := "", "", ""
	if a.localDocs != nil {
		workspaceID = a.localDocs.WorkspaceID()
		hostID = a.localDocs.DeviceID()
		hostKind = localDocsHostKind()
	}
	srv := newMobileServer(remote.Config{
		Port:                   cfg.Port,
		CertPEM:                []byte(cfg.CertPEM),
		KeyPEM:                 []byte(cfg.KeyPEM),
		Devices:                append([]remote.Device(nil), cfg.Devices...),
		Hosts:                  a.mobileHosts,
		Version:                a.runningVersion(),
		Logf:                   mobileLog().Printf,
		RelayURL:               relayURL,
		Room:                   room,
		AllowComputerOverRelay: cfg.Relay.AllowComputer,
		WorkspaceID:            workspaceID,
		HostID:                 hostID,
		HostKind:               hostKind,
	}, a, a.submit)
	if err := srv.Start(); err != nil {
		cfg.Enabled = false
		a.mobile = cfg
		a.mobileLastError = err.Error()
		_ = a.saveMobileConfig()
		return err
	}
	cfg.Enabled = true
	a.mobile = cfg
	a.mobileServer = srv
	a.mobileHostAddrs = a.mobileHosts()
	a.mobileLastError = ""
	if err := a.saveMobileConfig(); err != nil {
		srv.Stop()
		a.mobileServer = nil
		a.mobile.Enabled = false
		a.mobileLastError = err.Error()
		return err
	}
	if err := a.startMobileRelay(); err != nil {
		// A relay failure never disables the direct listener: the phone can
		// still reach this Mac over LAN or Tailscale.
		a.notify("中转连接失败："+err.Error(), true)
	}
	a.startMobilePublish()
	a.refreshMobilePairing()
	return nil
}

// stopMobile closes the listener but leaves the saved enabled flag alone:
// quitting jijm must not disable the phone's automatic reconnect. Disabling
// goes through setMobileEnabled, which clears the flag and saves.
func (a *App) stopMobile() {
	a.cancelMobileRestore()
	a.stopMobileRelay()
	if a.mobilePublishStop != nil {
		close(a.mobilePublishStop)
		a.mobilePublishStop = nil
	}
	if a.mobileServer != nil {
		a.mobileServer.Stop()
		a.mobileServer = nil
	}
	a.mobilePairing.open = false
	a.mobilePairing.uri = ""
	a.mobilePairing.qr = nil
}

// setMobileEnabled is the settings toggle. Enabling starts the listener and
// persists enabled=true only after the bind succeeds; a failure keeps the
// toggle off and leaves the error for the settings row.
func (a *App) setMobileEnabled(on bool) error {
	if on {
		return a.startMobile()
	}
	a.stopMobile()
	a.mobile.Enabled = false
	a.mobileLastError = ""
	return a.saveMobileConfig()
}

var (
	errMobileRelayURLRequired = errors.New("请先填写中转地址")
	errMobileRelayHTTPS       = errors.New("中转地址必须是 https:// 开头")
)

// validateMobileRelayURL accepts only an https worker base. The relay itself
// also accepts http for the loopback fixture, but this setting is the real
// remote path and must never silently downgrade to plaintext.
func validateMobileRelayURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errMobileRelayHTTPS
	}
	return nil
}

// setMobileRelayURL applies a new worker base. Enabling requires a URL; a
// running relay restarts so the change takes effect, while the QUIC listener
// and its connections are untouched.
func (a *App) setMobileRelayURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if a.mobile.Relay.Enabled {
			return errMobileRelayURLRequired
		}
	} else if err := validateMobileRelayURL(raw); err != nil {
		return err
	}
	next := a.mobile.Relay
	if raw == next.URL {
		return nil
	}
	next.URL = raw
	return a.applyMobileRelayConfig(next)
}

// setMobileRelayEnabled flips the relay switch. The first enable generates
// the room and host key; the host key never leaves mobile.json.
func (a *App) setMobileRelayEnabled(on bool) error {
	next := a.mobile.Relay
	if on {
		raw := strings.TrimSpace(next.URL)
		if raw == "" {
			return errMobileRelayURLRequired
		}
		if err := validateMobileRelayURL(raw); err != nil {
			return err
		}
		next.URL = raw
		if next.Room == "" || next.HostKey == "" {
			room, err := remote.GenerateRelayRoom()
			if err != nil {
				return err
			}
			key, err := remote.GenerateRelayHostKey()
			if err != nil {
				return err
			}
			next.Room, next.HostKey = room, key
		}
	}
	next.Enabled = on
	return a.applyMobileRelayConfig(next)
}

// setMobileRelayAllowComputer stores the Computer-over-relay setting and
// hands it to the running listener. It never restarts the relay: that would
// drop every phone that is currently connected through it.
func (a *App) setMobileRelayAllowComputer(on bool) error {
	if a.mobile.Relay.AllowComputer == on {
		return nil
	}
	old := a.mobile.Relay
	a.mobile.Relay.AllowComputer = on
	if err := a.saveMobileConfig(); err != nil {
		a.mobile.Relay = old
		return err
	}
	a.syncMobileRelayServer()
	return nil
}

// regenerateMobileRelayRoom rotates the room and host key. Old pairing
// links lose access; the caller asks for confirmation first (spec §9.5).
func (a *App) regenerateMobileRelayRoom() error {
	room, err := remote.GenerateRelayRoom()
	if err != nil {
		return err
	}
	key, err := remote.GenerateRelayHostKey()
	if err != nil {
		return err
	}
	next := a.mobile.Relay
	next.Room, next.HostKey = room, key
	return a.applyMobileRelayConfig(next)
}

// applyMobileRelayConfig saves next, restarts the relay client when needed,
// and updates what the listener reports. A failed start restores the old
// config, matching the spec's "keep the old config and show the error".
func (a *App) applyMobileRelayConfig(next mobileRelayConfig) error {
	old := a.mobile.Relay
	a.mobile.Relay = next
	if err := a.saveMobileConfig(); err != nil {
		a.mobile.Relay = old
		return err
	}
	if next.Enabled {
		if err := a.startMobileRelay(); err != nil {
			a.mobile.Relay = old
			_ = a.saveMobileConfig()
			_ = a.startMobileRelay()
			return err
		}
	} else {
		a.stopMobileRelay()
	}
	a.syncMobileRelayServer()
	a.refreshMobilePairing()
	return nil
}

// startMobileRelay runs the relay client alongside the QUIC listener. It is
// a no-op unless the relay is enabled and the listener is up.
func (a *App) startMobileRelay() error {
	a.stopMobileRelay()
	cfg := a.mobile.Relay
	srv := a.mobileServer
	if !cfg.Enabled || srv == nil || strings.TrimSpace(cfg.URL) == "" || cfg.Room == "" || cfg.HostKey == "" {
		return nil
	}
	if err := validateMobileRelayURL(cfg.URL); err != nil {
		a.mobileRelayErr = err.Error()
		return err
	}
	relay := newMobileRelay(remote.RelayConfig{
		URL: cfg.URL, Room: cfg.Room, HostKey: cfg.HostKey,
	}, mobileLog().Printf)
	if relay == nil {
		a.mobileRelayErr = "中转客户端不可用"
		return errors.New(a.mobileRelayErr)
	}
	if err := relay.Start(srv.ServeStream); err != nil {
		a.mobileRelayErr = err.Error()
		return err
	}
	a.mobileRelay = relay
	a.mobileRelayErr = ""
	return nil
}

// stopMobileRelay ends the relay client and every virtual stream it carried.
func (a *App) stopMobileRelay() {
	if a.mobileRelay != nil {
		a.mobileRelay.Stop()
		a.mobileRelay = nil
	}
	a.mobileRelayErr = ""
}

// syncMobileRelayServer tells the running listener which endpoint to put in
// pairing links and hello events. It deliberately does not restart QUIC.
func (a *App) syncMobileRelayServer() {
	if a.mobileServer == nil {
		return
	}
	relayURL, room := "", ""
	if cfg := a.mobile.Relay; cfg.Enabled && cfg.URL != "" && cfg.Room != "" {
		relayURL, room = cfg.URL, cfg.Room
	}
	a.mobileServer.SetRelay(relayURL, room)
	a.mobileServer.SetRelayComputerAllowed(a.mobile.Relay.AllowComputer)
}

// mobileNotice tells connected phones about an outcome that will not appear
// in the next state snapshot, as spec 8.1 does for a failed interrupt.
func (a *App) mobileNotice(text string, isError bool) {
	if a.mobileServer != nil {
		a.mobileServer.Notice(text, isError)
	}
}

// startMobileIfEnabled restores the listener after a launch when the person
// had enabled it. A failed restore keeps the saved switch on and reports why,
// then retries a bounded number of times in-run: the previous jijm can hold
// the UDP port for a few seconds while it exits, and giving up would leave
// the phone unable to reach this Mac until the next launch.
func (a *App) startMobileIfEnabled() {
	if !a.mobile.Enabled || a.mobileServer != nil {
		return
	}
	if a.mobileRestoreTimer != nil || a.mobileRestoreAttempts > 0 {
		// This restore episode is still waiting or already spent its budget;
		// a repeated launch restore must not stack another timer.
		return
	}
	a.mobileRestoreGen++
	a.mobileRestoreTry(a.mobileRestoreGen)
}

// mobileRestoreTry makes one launch-restore bind attempt on the UI thread,
// either directly from startMobileIfEnabled or from the retry timer. The
// generation check drops a callback that stopMobile or a newer episode
// cancelled.
func (a *App) mobileRestoreTry(gen int) {
	if gen != a.mobileRestoreGen {
		return
	}
	a.mobileRestoreTimer = nil
	if a.mobileServer != nil || !a.mobile.Enabled {
		return
	}
	first := a.mobileRestoreAttempts == 0
	err := a.startMobile()
	if err == nil {
		a.mobileRestoreAttempts = 0
		return
	}
	// startMobile turns the saved switch off on failure; a restore keeps it
	// on, so a transient bind error does not silently cut the phone off.
	a.mobile.Enabled = true
	a.mobileLastError = err.Error()
	_ = a.saveMobileConfig()
	if first {
		a.notify("移动端监听失败："+err.Error(), true)
	} else {
		mobileLog().Printf("mobile listener restore retry failed: %v", err)
	}
	a.scheduleMobileRestore(gen)
}

// scheduleMobileRestore waits one backoff step before the next bind attempt,
// or stops when the retry budget is spent. The switch stays on either way, so
// the next launch tries again.
func (a *App) scheduleMobileRestore(gen int) {
	if gen != a.mobileRestoreGen || a.mobileServer != nil || !a.mobile.Enabled {
		return
	}
	if a.mobileRestoreAttempts >= len(mobileRestoreDelays) {
		return
	}
	delay := mobileRestoreDelays[a.mobileRestoreAttempts]
	a.mobileRestoreAttempts++
	a.mobileRestoreTimer = time.AfterFunc(delay, func() {
		a.submit(func() { a.mobileRestoreTry(gen) })
	})
}

// cancelMobileRestore ends a pending launch retry. The generation bump drops
// a callback that already left the timer but has not reached the UI thread.
func (a *App) cancelMobileRestore() {
	a.mobileRestoreGen++
	if a.mobileRestoreTimer != nil {
		a.mobileRestoreTimer.Stop()
		a.mobileRestoreTimer = nil
	}
	a.mobileRestoreAttempts = 0
}

// startMobilePublish runs the 100ms publish tick on the UI thread. Publish
// only reads in-memory state and compares encoded bytes (spec 8.2).
func (a *App) startMobilePublish() {
	srv := a.mobileServer
	if srv == nil {
		return
	}
	stop := make(chan struct{})
	a.mobilePublishStop = stop
	go func() {
		ticker := time.NewTicker(mobilePublishEvery)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				a.submit(func() {
					srv.Publish()
					// Persist the first handshake so the device is no longer a
					// pending pairing and survives a desktop restart.
					a.syncMobileLastSeen()
				})
			}
		}
	}()
}

// mobileListening reports whether the listener is bound.
func (a *App) mobileListening() bool { return a.mobileServer != nil }

// mobileConnectedCount is the number of live phone connections.
func (a *App) mobileConnectedCount() int {
	if a.mobileServer == nil {
		return 0
	}
	return a.mobileServer.Connected()
}

var (
	tailscaleIPv4 = mobileHostCIDR("100.64.0.0/10")
	tailscaleIPv6 = mobileHostCIDR("fd7a:115c:a1e0::/48")
)

func mobileHostCIDR(cidr string) *net.IPNet {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		panic("invalid mobile host CIDR: " + cidr)
	}
	return network
}

// mobileHosts lists the current addresses the phone should try (spec 9.1).
func (a *App) mobileHosts() []string {
	addrs, _ := net.InterfaceAddrs()
	return orderMobileHosts(addrs)
}

// orderMobileHosts sorts listener addresses into the order a phone should try
// them. Tailscale comes first because it survives LAN changes, then the LAN,
// and the simulator's loopback last. Loopback and IPv6 link-local addresses
// are not candidates.
func orderMobileHosts(addrs []net.Addr) []string {
	var tailscale4, tailscale6, lan []string
	seen := map[string]bool{}
	add := func(bucket *[]string, host string) {
		if seen[host] {
			return
		}
		seen[host] = true
		*bucket = append(*bucket, host)
	}
	for _, addr := range addrs {
		ip := mobileHostIP(addr)
		if ip == nil || ip.IsLoopback() {
			continue
		}
		host := ip.String()
		switch {
		case ip.To4() != nil && tailscaleIPv4.Contains(ip):
			add(&tailscale4, host)
		case ip.To4() == nil && tailscaleIPv6.Contains(ip):
			add(&tailscale6, host)
		case ip.To4() != nil:
			add(&lan, host)
		}
	}
	hosts := make([]string, 0, len(tailscale4)+len(tailscale6)+len(lan)+1)
	hosts = append(hosts, tailscale4...)
	hosts = append(hosts, tailscale6...)
	hosts = append(hosts, lan...)
	return append(hosts, "127.0.0.1")
}

func mobileHostIP(addr net.Addr) net.IP {
	switch a := addr.(type) {
	case *net.IPNet:
		return a.IP
	case *net.IPAddr:
		return a.IP
	default:
		return nil
	}
}

// setMobilePort validates and applies a new listen port. A paired phone
// retries its saved port, so the port is locked until every device is
// removed (spec 8.4). A running listener restarts on the new port.
func (a *App) setMobilePort(port int) error {
	if err := validateMobilePort(port); err != nil {
		return err
	}
	if len(a.mobile.Devices) > 0 {
		return errMobilePortLocked
	}
	wasRunning := a.mobileServer != nil
	if wasRunning {
		a.stopMobile()
	}
	a.mobile.Port = port
	if !wasRunning {
		return a.saveMobileConfig()
	}
	return a.startMobile()
}

// syncMobileLastSeen copies handshake times the listener recorded into the
// persisted device list. A non-zero LastSeen marks the device as paired
// rather than pending, which keeps it valid after the pairing TTL and across
// desktop restarts.
func (a *App) syncMobileLastSeen() {
	if a.mobileServer == nil {
		return
	}
	seen := make(map[string]int64)
	for _, device := range a.mobileServer.Devices() {
		seen[device.ID] = device.LastSeen
	}
	changed := false
	for i := range a.mobile.Devices {
		if last := seen[a.mobile.Devices[i].ID]; last > a.mobile.Devices[i].LastSeen {
			a.mobile.Devices[i].LastSeen = last
			changed = true
		}
	}
	if changed {
		_ = a.saveMobileConfig()
	}
}

// mobileLastSeenLabel is the device list's quiet last-seen cell.
func mobileLastSeenLabel(ms int64) string {
	if ms <= 0 {
		return "未连接"
	}
	return time.UnixMilli(ms).Format("2006-01-02 15:04")
}

func validateMobilePort(port int) error {
	if port < remote.MinPort || port > remote.MaxPort {
		return errMobilePortRange
	}
	return nil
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
	a.pruneExpiredMobileDevices()
	if a.mobileServer == nil {
		p.err = "先启用移动端连接"
		p.uri = ""
		p.qr = nil
		return
	}
	if len(a.mobile.Devices) > 0 {
		p.deviceID = a.mobile.Devices[len(a.mobile.Devices)-1].ID
	}
	a.refreshMobilePairing()
}

// pendingPairingExpired reports a device created by a QR that never
// completed a handshake within remote.PendingPairingTTL.
func pendingPairingExpired(device remote.Device, now time.Time) bool {
	return device.LastSeen == 0 && device.PairedAt > 0 &&
		now.Sub(time.UnixMilli(device.PairedAt)) > remote.PendingPairingTTL
}

// pruneExpiredMobileDevices removes pending devices whose pairing link has
// expired. Connected devices (LastSeen > 0) are never pruned here.
func (a *App) pruneExpiredMobileDevices() {
	now := time.Now()
	kept := make([]remote.Device, 0, len(a.mobile.Devices))
	for _, device := range a.mobile.Devices {
		if pendingPairingExpired(device, now) {
			continue
		}
		kept = append(kept, device)
	}
	if len(kept) == len(a.mobile.Devices) {
		return
	}
	a.mobile.Devices = kept
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(kept)
	}
	_ = a.saveMobileConfig()
}

// newMobileDevice creates the device that the current QR will pair. The
// device record exists on the server before the phone connects, so the PSK
// in the URI is already trusted.
func (a *App) newMobileDevice() error {
	name := strings.TrimSpace(a.mobilePairing.deviceName)
	if name == "" {
		name = "iPhone"
	}
	device, err := remote.NewDevice(name)
	if err != nil {
		a.mobilePairing.err = err.Error()
		return err
	}
	a.mobile.Devices = append(a.mobile.Devices, device)
	a.mobilePairing.deviceID = device.ID
	a.mobilePairing.resetOpen = false
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(a.mobile.Devices)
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
	p.qr = nil
	p.err = ""
	if a.mobileServer == nil {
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
	a.mobileHostAddrs = a.mobileHosts()
	uri, err := a.mobileServer.PairingURI(device.ID, device.Name, a.mobileHostAddrs)
	if err != nil {
		p.err = err.Error()
		return
	}
	png, err := qrcode.Encode(uri, qrcode.Medium, 512)
	if err != nil {
		p.err = err.Error()
		return
	}
	src, err := ui.DecodeImage(png)
	if err != nil {
		p.err = err.Error()
		return
	}
	p.uri = uri
	p.qr = src
}

// mobilePairingDevice resolves the selected device from the listener first:
// its copy carries the LastSeen that a completed handshake sets, while the
// persisted list may lag one publish tick behind.
func (a *App) mobilePairingDevice(id string) (remote.Device, bool) {
	if id == "" {
		return remote.Device{}, false
	}
	if a.mobileServer != nil {
		for _, device := range a.mobileServer.Devices() {
			if device.ID == id {
				return device, true
			}
		}
	}
	for _, device := range a.mobile.Devices {
		if device.ID == id {
			return device, true
		}
	}
	return remote.Device{}, false
}

// removeMobileDevice forgets one paired phone; SetDevices closes its live
// connections immediately.
func (a *App) removeMobileDevice(id string) error {
	kept := make([]remote.Device, 0, len(a.mobile.Devices))
	for _, d := range a.mobile.Devices {
		if d.ID != id {
			kept = append(kept, d)
		}
	}
	a.mobile.Devices = kept
	if a.mobilePairing.deviceID == id {
		a.mobilePairing.deviceID = ""
	}
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(a.mobile.Devices)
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
	a.mobile.Devices = []remote.Device{}
	if a.mobileServer != nil {
		a.mobileServer.SetDevices(nil)
	}
	a.mobilePairing.deviceID = ""
	a.mobilePairing.uri = ""
	a.mobilePairing.qr = nil
	a.mobilePairing.resetOpen = false
	a.mobilePairing.err = ""
	_ = a.saveMobileConfig()
}
