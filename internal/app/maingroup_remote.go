package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/maingroup"
	"jijm/internal/remote"
)

// The GUI client owns no main-group feed service. It reads the host's durable
// snapshot and sends every acceptance over the same authenticated transport
// the phone uses. A local row is only an optimistic projection: after the host
// accepts, the next snapshot carries the canonical row with the host's state.
const (
	mainGroupRPCRefreshEvery = 1500 * time.Millisecond
	mainGroupRPCTimeout      = 15 * time.Second
)

var errMainGroupHostOffline = errors.New("本机 host 未连接，主群组消息不会发送")

// ensureMainGroupRemote loads the feed on first use. Nothing here starts a
// model turn; availability is advertised only after a snapshot succeeds.
func (a *App) ensureMainGroupRemote() {
	if a.group.loaded {
		a.rebuildMainGroupItems()
		a.refreshMainGroupRemote(false)
		return
	}
	a.group.loaded = true
	a.rebuildMainGroupItems()
	a.refreshMainGroupRemote(true)
}

// refreshMainGroupRemote asks the host for the newest page. A refresh already
// in flight wins; force is for a person action or a just-accepted send.
func (a *App) refreshMainGroupRemote(force bool) {
	if a.stopping || a.group.refreshing {
		return
	}
	if !force && time.Since(a.group.lastRefresh) < mainGroupRPCRefreshEvery/2 {
		return
	}
	a.group.refreshing = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupSnapshotResult
		err := a.mainGroupCall(ctx, "main-group.snapshot", remote.MainGroupSnapshotParams{}, &result)
		a.submit(func() {
			a.group.refreshing = false
			if a.stopping {
				return
			}
			if err != nil {
				a.group.hostDown = true
				a.group.err = mainGroupRemoteError(err)
				a.rebuildMainGroupItems()
				a.refresh()
				a.scheduleMainGroupRefresh()
				return
			}
			if workspace := a.localMainGroupWorkspace(); result.WorkspaceID != "" &&
				workspace != "" && result.WorkspaceID != workspace {
				a.group.err = "主群组来自另一个工作区，已拒绝"
				a.rebuildMainGroupItems()
				a.refresh()
				return
			}
			items := make([]maingroup.Item, 0, len(result.Entries))
			for _, entry := range result.Entries {
				items = append(items, mainGroupItemFromWire(entry))
			}
			a.group.remoteItems = items
			a.group.lastRefresh = time.Now()
			a.group.hostDown = false
			a.group.err = ""
			a.dropConfirmedPending()
			a.rebuildMainGroupItems()
			a.refresh()
			a.scheduleMainGroupRefresh()
		})
	}()
}

// scheduleMainGroupRefresh keeps the visible feed current while it is the
// active page. Leaving the page ends the chain after one tick.
func (a *App) scheduleMainGroupRefresh() {
	if a.stopping || !a.guiClient || a.workbenchPage != pageGroup {
		return
	}
	time.AfterFunc(mainGroupRPCRefreshEvery, func() {
		a.submit(func() {
			if a.workbenchPage == pageGroup && !a.stopping {
				a.refreshMainGroupRemote(false)
			}
		})
	})
}

// mainGroupRemoteError explains an unavailable feed without pretending the
// rest of the workspace is broken. An older paired host is the common case.
func mainGroupRemoteError(err error) string {
	var protocolErr *remote.ProtocolError
	if errors.As(err, &protocolErr) {
		switch protocolErr.Code {
		case "unsupported":
			return "本机 host 版本过旧，不支持主群组；请更新 host 后重试"
		case "not_ready":
			return "本机 host 尚未就绪，主群组暂时不可用"
		}
	}
	return "主群组暂不可用：" + err.Error()
}

func (a *App) localMainGroupWorkspace() string {
	if a.localDocs == nil {
		return ""
	}
	return a.localDocs.WorkspaceID()
}

// dropConfirmedPending removes an optimistic row once the host snapshot names
// the same id. The durable row is authoritative from then on.
func (a *App) dropConfirmedPending() {
	if len(a.group.pending) == 0 {
		return
	}
	known := make(map[string]bool, len(a.group.remoteItems))
	for _, item := range a.group.remoteItems {
		known[item.ID] = true
	}
	kept := a.group.pending[:0]
	for _, item := range a.group.pending {
		if known[item.ID] && !mainGroupPendingOutranksSnapshot(item) {
			continue
		}
		kept = append(kept, item)
	}
	a.group.pending = kept
}

// rebuildMainGroupItems merges the host snapshot with local optimistic rows.
// A pending row replaces its snapshot copy while both exist, so a retry or a
// remember state is visible before the next snapshot lands.
// mainGroupPendingOutranksSnapshot reports an optimistic state the snapshot
// predates: a refusal or a memory outcome the host has not published yet.
// Such a row must stay visible instead of being replaced by a stale snapshot.
func mainGroupPendingOutranksSnapshot(item maingroup.Item) bool {
	switch item.MemoryState {
	case maingroup.MemoryPending, maingroup.MemoryWriting, maingroup.MemoryFailed:
		return true
	}
	return item.State == maingroup.StateError || item.State == maingroup.StateInterrupted
}

func (a *App) rebuildMainGroupItems() {
	out := make([]maingroup.Item, 0, len(a.group.remoteItems)+len(a.group.pending))
	index := make(map[string]int, len(a.group.remoteItems)+len(a.group.pending))
	for _, item := range a.group.remoteItems {
		index[item.ID] = len(out)
		out = append(out, item)
	}
	for _, item := range a.group.pending {
		if at, ok := index[item.ID]; ok {
			out[at] = item
			continue
		}
		index[item.ID] = len(out)
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.Before(out[j].Time)
		}
		return out[i].ID < out[j].ID
	})
	a.group.items = out
}

func (a *App) mainGroupItem(id string) (maingroup.Item, bool) {
	id = strings.TrimSpace(id)
	for _, item := range a.group.pending {
		if item.ID == id {
			return item, true
		}
	}
	for _, item := range a.group.items {
		if item.ID == id {
			return item, true
		}
	}
	return maingroup.Item{}, false
}

// mainGroupCall runs one request on the local host's live link. The link is
// the same authenticated connection the host sync worker already owns, so it
// costs no extra pairing or relay slot.
func (a *App) mainGroupCall(ctx context.Context, method string, params, result any) error {
	if a.groupRPC != nil {
		return a.groupRPC(ctx, method, params, result)
	}
	link := a.mainGroupHostLink()
	if link == nil {
		return errMainGroupHostOffline
	}
	return link.Call(ctx, method, params, result)
}

func (a *App) mainGroupHostLink() *remoteChatLink {
	return a.groupLink.Load()
}

// sendMainGroupRemote inserts one optimistic row and submits its stable id.
// The draft is already cleared, so a second message can be sent while the
// first is on the wire.
func (a *App) sendMainGroupRemote(text string, target *maingroup.Target) {
	item := maingroup.Item{
		ID:     newMainGroupID(),
		Kind:   maingroup.ItemKindUser,
		Text:   text,
		Author: "local",
		Time:   time.Now(),
		State:  maingroup.StatePending,
	}
	if target != nil && target.Valid() {
		item.Target = target.Clone()
	}
	a.group.pending = append(a.group.pending, item)
	a.group.err = ""
	a.rebuildMainGroupItems()
	a.refresh()
	go a.submitMainGroupRemote(item)
}

// submitMainGroupRemote is used for both a first send and a retry. The id is
// never regenerated, so the host can dedupe a replay after a reconnect.
func (a *App) submitMainGroupRemote(item maingroup.Item) {
	params := remote.MainGroupSendParams{ID: item.ID, Text: item.Text}
	if item.Target.Valid() {
		params.ProjectID = item.Target.ProjectID
		params.BotID = item.Target.BotID
	}
	ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
	defer cancel()
	var result remote.MainGroupSendResult
	err := a.mainGroupCall(ctx, "main-group.send", params, &result)
	a.submit(func() {
		if a.stopping {
			return
		}
		state := maingroup.StateQueued
		errText := ""
		switch {
		case err != nil:
			state = maingroup.StateError
			errText = err.Error()
		case !result.Accepted:
			state = maingroup.StateError
			errText = mainGroupSendRefusal(result.Error)
		}
		a.setPendingMainGroupState(item.ID, state, errText)
		a.rebuildMainGroupItems()
		a.refresh()
		if state == maingroup.StateQueued {
			a.refreshMainGroupRemote(true)
		}
	})
}

func mainGroupSendRefusal(refusal *remote.MainGroupSendError) string {
	if refusal == nil {
		return "host 拒绝了这条消息"
	}
	if strings.TrimSpace(refusal.Message) != "" {
		return refusal.Message
	}
	return refusal.Code
}

// retryMainGroupRemote resends the original id and payload. The host treats
// the exact replay as a retry of its failed row, never as a new message.
func (a *App) retryMainGroupRemote(item maingroup.Item) {
	item.State = maingroup.StatePending
	item.Error = ""
	item.Attempt++
	a.upsertPendingMainGroup(item)
	a.rebuildMainGroupItems()
	a.refresh()
	go a.submitMainGroupRemote(item)
}

// rememberMainGroupRemote asks the host to attach the scoped write. The
// optimistic line shows pending; the next snapshot carries committed or
// failed and the host keeps the outcome across restarts.
func (a *App) rememberMainGroupRemote(id, scope string) {
	item, ok := a.mainGroupItem(id)
	if !ok {
		return
	}
	item.MemoryScope = scope
	item.MemoryState = maingroup.MemoryPending
	item.MemoryError = ""
	a.upsertPendingMainGroup(item)
	a.group.rememberFor = ""
	a.rebuildMainGroupItems()
	a.refresh()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupRememberResult
		err := a.mainGroupCall(ctx, "main-group.remember", remote.MainGroupRememberParams{
			ID: id, Scope: scope,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err == nil && result.Accepted {
				a.refreshMainGroupRemote(true)
				return
			}
			reason := ""
			if err != nil {
				reason = err.Error()
			} else {
				reason = mainGroupSendRefusal(result.Error)
			}
			item.MemoryState = maingroup.MemoryFailed
			item.MemoryError = reason
			a.upsertPendingMainGroup(item)
			a.rebuildMainGroupItems()
			a.refresh()
			a.notify("记忆写入失败："+reason, true)
		})
	}()
}

func (a *App) upsertPendingMainGroup(item maingroup.Item) {
	for i := range a.group.pending {
		if a.group.pending[i].ID == item.ID {
			a.group.pending[i] = item
			return
		}
	}
	a.group.pending = append(a.group.pending, item)
}

func (a *App) setPendingMainGroupState(id, state, errText string) {
	for i := range a.group.pending {
		if a.group.pending[i].ID != id {
			continue
		}
		a.group.pending[i].State = state
		a.group.pending[i].Error = errText
		return
	}
	// A retry of a row that only exists in the snapshot has no optimistic
	// copy yet; add one so its progress is visible.
	if item, ok := a.mainGroupItem(id); ok {
		item.State = state
		item.Error = errText
		a.group.pending = append(a.group.pending, item)
	}
}

func newMainGroupID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%016x", uint64(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}

func mainGroupItemFromWire(entry remote.MainGroupEntry) maingroup.Item {
	item := maingroup.Item{
		ID:          entry.ID,
		Kind:        entry.Kind,
		Text:        entry.Text,
		Time:        time.UnixMilli(entry.CreatedMS),
		State:       entry.State,
		Error:       entry.Error,
		Attempt:     entry.Attempt,
		ReplyTo:     entry.ReplyTo,
		ChatID:      entry.SourceChatID,
		ChatTitle:   entry.ChatTitle,
		RowID:       entry.SourceItemID,
		MemoryScope: entry.MemoryScope,
		MemoryState: entry.MemoryState,
		MemoryError: entry.MemoryError,
	}
	switch entry.Kind {
	case "bot":
		item.Kind = maingroup.ItemKindReply
	case "event":
		item.Kind = maingroup.ItemKindNotice
	default:
		item.Kind = maingroup.ItemKindUser
	}
	if entry.ProjectID != "" || entry.BotID != "" {
		item.Target = maingroup.Target{
			ProjectID: entry.ProjectID,
			BotID:     entry.BotID,
			BotName:   entry.BotName,
		}
	}
	for _, assoc := range entry.Associations {
		item.Associations = append(item.Associations, maingroup.Association{
			ChatID: assoc.ChatID, Title: assoc.Title, RowID: assoc.RowID, Kind: assoc.Kind,
		})
	}
	return item
}
