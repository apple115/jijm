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
// snapshot for one project and sends every acceptance over the same
// authenticated transport the phone uses. A local row is only an optimistic
// projection: after the host accepts, the next snapshot carries the canonical
// row with the host's state.
const (
	mainGroupRPCRefreshEvery = 1500 * time.Millisecond
	mainGroupRPCTimeout      = 15 * time.Second
)

var errMainGroupHostOffline = errors.New("本机 host 未连接，主群组消息不会发送")

// mainGroupProjectID is the project whose feed the page shows. The whiteboard
// owns an explicit project while it is open; elsewhere the selected project
// decides. A project group never falls back to a workspace-wide feed.
func (a *App) mainGroupProjectID() string {
	if a.whiteboard.active {
		if id := a.whiteboardProjectID(); id != "" {
			return id
		}
	}
	return strings.TrimSpace(a.selectedProjectID)
}

// syncMainGroupProject switches the visible feed when the person changes
// projects. Drafts, target selection and cached rows are per project, so an
// in-flight send keeps writing its original project feed.
func (a *App) syncMainGroupProject() {
	projectID := a.mainGroupProjectID()
	if projectID == a.group.projectID {
		return
	}
	if a.group.projectID != "" {
		a.group.drafts[a.group.projectID] = a.group.draft
	}
	a.group.projectID = projectID
	a.group.svc = nil
	a.group.target = maingroup.Target{}
	a.group.targetUp = false
	a.group.err = ""
	a.group.items = nil
	a.group.draft = a.group.drafts[projectID]
	if projectID == "" {
		a.group.err = "先选择一个项目，主群组按项目隔离"
		a.refresh()
		return
	}
	if a.guiClient {
		a.group.loaded[projectID] = true
		a.rebuildMainGroupItems()
		a.refreshMainGroupRemote(true)
		return
	}
	svc := a.mainGroupServiceFor(projectID)
	a.group.svc = svc
	if svc != nil {
		a.group.items = svc.Items()
		a.pumpMainGroup()
	}
	a.refresh()
}

// ensureMainGroupRemote loads the current project's feed on first use.
// Availability is advertised only after a snapshot for that project succeeds.
func (a *App) ensureMainGroupRemote() {
	projectID := a.group.projectID
	if projectID == "" {
		a.group.err = "先选择一个项目，主群组按项目隔离"
		return
	}
	if !a.group.loaded[projectID] {
		a.group.loaded[projectID] = true
		a.refreshMainGroupRemote(true)
		return
	}
	a.rebuildMainGroupItems()
	a.refreshMainGroupRemote(false)
}

// refreshMainGroupRemote asks the host for the newest page of the visible
// project. A refresh already in flight wins; force is for a person action or a
// just-accepted send.
func (a *App) refreshMainGroupRemote(force bool) {
	projectID := a.group.projectID
	if a.stopping || projectID == "" || a.group.refreshing[projectID] {
		return
	}
	if !force && time.Since(a.group.lastRefresh[projectID]) < mainGroupRPCRefreshEvery/2 {
		return
	}
	a.group.refreshing[projectID] = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupSnapshotResult
		err := a.mainGroupCall(ctx, "main-group.snapshot", remote.MainGroupSnapshotParams{
			ProjectID: projectID,
		}, &result)
		a.submit(func() {
			a.group.refreshing[projectID] = false
			if a.stopping {
				return
			}
			if err != nil {
				a.group.hostDown[projectID] = true
				if a.group.projectID == projectID {
					a.group.err = mainGroupRemoteError(err)
					a.rebuildMainGroupItems()
					a.refresh()
				}
				a.scheduleMainGroupRefresh()
				return
			}
			if workspace := a.localMainGroupWorkspace(); result.WorkspaceID != "" &&
				workspace != "" && result.WorkspaceID != workspace {
				if a.group.projectID == projectID {
					a.group.err = "主群组来自另一个工作区，已拒绝"
					a.rebuildMainGroupItems()
					a.refresh()
				}
				return
			}
			if strings.TrimSpace(result.ProjectID) != projectID {
				if a.group.projectID == projectID {
					a.group.err = "主群组响应属于另一个项目，已拒绝"
					a.rebuildMainGroupItems()
					a.refresh()
				}
				return
			}
			items := make([]maingroup.Item, 0, len(result.Entries))
			for _, entry := range result.Entries {
				if entry.ProjectID != "" && entry.ProjectID != projectID {
					continue
				}
				items = append(items, mainGroupItemFromWire(entry))
			}
			a.group.remoteItems[projectID] = items
			a.group.lastRefresh[projectID] = time.Now()
			a.group.hostDown[projectID] = false
			if a.group.projectID == projectID {
				a.group.err = ""
				a.dropConfirmedPending(projectID)
				a.rebuildMainGroupItems()
				a.refresh()
			}
			a.scheduleMainGroupRefresh()
		})
	}()
}

// scheduleMainGroupRefresh keeps the visible feed current while it is the
// active page or the whiteboard root. Leaving both ends the chain after one
// tick.
func (a *App) scheduleMainGroupRefresh() {
	if a.stopping || !a.guiClient || !a.mainGroupVisible() || a.group.projectID == "" {
		return
	}
	time.AfterFunc(mainGroupRPCRefreshEvery, func() {
		a.submit(func() {
			if a.mainGroupVisible() && !a.stopping {
				a.refreshMainGroupRemote(false)
			}
		})
	})
}

func (a *App) mainGroupVisible() bool {
	return a.whiteboard.active || a.workbenchPage == pageGroup
}

// mainGroupRemoteError explains an unavailable feed without pretending the
// rest of the workspace is broken. An older paired host is the common case.
func mainGroupRemoteError(err error) string {
	var protocolErr *remote.ProtocolError
	if errors.As(err, &protocolErr) {
		switch protocolErr.Code {
		case "unsupported":
			return "本机 host 版本过旧，不支持项目主群组；请更新 host 后重试"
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

// dropConfirmedPending removes one project's optimistic row once its host
// snapshot names the same id. The durable row is authoritative from then on.
func (a *App) dropConfirmedPending(projectID string) {
	pending := a.group.pending[projectID]
	if len(pending) == 0 {
		return
	}
	known := make(map[string]bool, len(a.group.remoteItems[projectID]))
	for _, item := range a.group.remoteItems[projectID] {
		known[item.ID] = true
	}
	kept := pending[:0]
	for _, item := range pending {
		if known[item.ID] && !mainGroupPendingOutranksSnapshot(item) {
			continue
		}
		kept = append(kept, item)
	}
	a.group.pending[projectID] = kept
}

// mainGroupPendingOutranksSnapshot reports an optimistic state the snapshot
// predates: a refusal or a memory outcome the host has not published yet.
func mainGroupPendingOutranksSnapshot(item maingroup.Item) bool {
	switch item.MemoryState {
	case maingroup.MemoryPending, maingroup.MemoryWriting, maingroup.MemoryFailed:
		return true
	}
	return item.State == maingroup.StateError || item.State == maingroup.StateInterrupted
}

// mainGroupItemsFor returns one project's durable feed without changing the
// visible page. A host-backed launch reads the project's service; a GUI
// replica merges that project's host snapshot with its own optimistic rows.
// No other project's rows can enter the result.
func (a *App) mainGroupItemsFor(projectID string) []maingroup.Item {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return nil
	}
	if !a.guiClient {
		if svc := a.mainGroupServiceFor(projectID); svc != nil {
			return svc.Items()
		}
		if a.group.svc != nil && a.group.svc.ProjectID() == projectID {
			return a.group.svc.Items()
		}
		return nil
	}
	return mergeMainGroupItems(a.group.remoteItems[projectID], a.group.pending[projectID], projectID)
}

// mergeMainGroupItems overlays one project's optimistic rows on its host
// snapshot and orders the result. It is pure so the visible page and the
// whiteboard project both use the same merge.
func mergeMainGroupItems(remoteItems, pending []maingroup.Item, projectID string) []maingroup.Item {
	out := make([]maingroup.Item, 0, len(remoteItems)+len(pending))
	index := make(map[string]int, len(remoteItems)+len(pending))
	for _, item := range remoteItems {
		if item.Target.Valid() && strings.TrimSpace(item.Target.ProjectID) != "" &&
			item.Target.ProjectID != projectID {
			continue
		}
		index[item.ID] = len(out)
		out = append(out, item)
	}
	for _, item := range pending {
		if strings.TrimSpace(item.Target.ProjectID) != "" && item.Target.ProjectID != projectID {
			continue
		}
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
	return out
}

// rebuildMainGroupItems merges the current project's host snapshot with its
// local optimistic rows. No other project's rows can enter this view.
func (a *App) rebuildMainGroupItems() {
	projectID := a.group.projectID
	if projectID == "" {
		a.group.items = nil
		return
	}
	a.group.items = mergeMainGroupItems(a.group.remoteItems[projectID], a.group.pending[projectID], projectID)
}

func (a *App) mainGroupItem(id string) (maingroup.Item, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		return maingroup.Item{}, false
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

// sendMainGroupRemote inserts one optimistic row into its project and submits
// the stable id. The draft is already cleared, so a second message can be sent
// while the first is on the wire. It returns the optimistic row id, or "" when
// the target belongs to another project and the message was kept.
func (a *App) sendMainGroupRemote(projectID, text string, target *maingroup.Target) string {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		a.group.draft = text
		a.notify("先选择一个项目，主群组消息只属于该项目", true)
		return ""
	}
	item := maingroup.Item{
		ID:     newMainGroupID(),
		Kind:   maingroup.ItemKindUser,
		Text:   text,
		Author: "local",
		Time:   time.Now(),
		State:  maingroup.StatePending,
	}
	if target != nil && target.Valid() {
		if strings.TrimSpace(target.ProjectID) != projectID {
			a.group.draft = text
			a.notify("目标 Bot 属于另一个项目，已保留草稿", true)
			return ""
		}
		item.Target = target.Clone()
	}
	a.group.pending[projectID] = append(a.group.pending[projectID], item)
	if a.group.projectID == projectID {
		a.group.err = ""
		a.rebuildMainGroupItems()
		a.refresh()
	}
	go a.submitMainGroupRemote(projectID, item)
	return item.ID
}

// submitMainGroupRemote is used for both a first send and a retry. The id and
// project are captured here, so switching the visible project during the
// request never changes the destination.
func (a *App) submitMainGroupRemote(projectID string, item maingroup.Item) {
	params := remote.MainGroupSendParams{ProjectID: projectID, ID: item.ID, Text: item.Text}
	if item.Target.Valid() {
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
		a.setPendingMainGroupState(projectID, item.ID, state, errText)
		if a.group.projectID == projectID {
			a.rebuildMainGroupItems()
			a.refresh()
		}
		if state == maingroup.StateQueued && a.group.projectID == projectID {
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

// retryMainGroupRemote resends the original id, project and payload. The host
// treats the exact replay as a retry of its failed row, never as a new
// message, even when the UI has switched to another project.
func (a *App) retryMainGroupRemote(projectID string, item maingroup.Item) {
	if strings.TrimSpace(projectID) == "" {
		return
	}
	if strings.TrimSpace(item.Target.ProjectID) != "" && item.Target.ProjectID != projectID {
		return
	}
	item.State = maingroup.StatePending
	item.Error = ""
	item.Attempt++
	a.upsertPendingMainGroup(projectID, item)
	if a.group.projectID == projectID {
		a.rebuildMainGroupItems()
		a.refresh()
	}
	go a.submitMainGroupRemote(projectID, item)
}

// rememberMainGroupRemote asks the host to attach the scoped write to the
// message in its project feed. The optimistic line shows pending; the next
// snapshot carries committed or failed and the host keeps it across restarts.
func (a *App) rememberMainGroupRemote(projectID, id, scope string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || a.group.projectID != projectID {
		return
	}
	item, ok := a.mainGroupItem(id)
	if !ok {
		return
	}
	if strings.TrimSpace(item.Target.ProjectID) != projectID {
		a.notify("这条消息属于另一个项目，已拒绝记忆写入", true)
		return
	}
	item.MemoryScope = scope
	item.MemoryState = maingroup.MemoryPending
	item.MemoryError = ""
	a.upsertPendingMainGroup(projectID, item)
	a.group.rememberFor = ""
	a.rebuildMainGroupItems()
	a.refresh()
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), mainGroupRPCTimeout)
		defer cancel()
		var result remote.MainGroupRememberResult
		err := a.mainGroupCall(ctx, "main-group.remember", remote.MainGroupRememberParams{
			ProjectID: projectID, ID: id, Scope: scope,
		}, &result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if err == nil && result.Accepted {
				if a.group.projectID == projectID {
					a.refreshMainGroupRemote(true)
				}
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
			a.upsertPendingMainGroup(projectID, item)
			if a.group.projectID == projectID {
				a.rebuildMainGroupItems()
				a.refresh()
			}
			a.notify("记忆写入失败："+reason, true)
		})
	}()
}

func (a *App) upsertPendingMainGroup(projectID string, item maingroup.Item) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	pending := a.group.pending[projectID]
	for i := range pending {
		if pending[i].ID == item.ID {
			pending[i] = item
			a.group.pending[projectID] = pending
			return
		}
	}
	a.group.pending[projectID] = append(pending, item)
}

func (a *App) setPendingMainGroupState(projectID, id, state, errText string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return
	}
	pending := a.group.pending[projectID]
	for i := range pending {
		if pending[i].ID != id {
			continue
		}
		pending[i].State = state
		pending[i].Error = errText
		a.group.pending[projectID] = pending
		return
	}
	// A retry of a row that only exists in the snapshot has no optimistic
	// copy yet; add one so its progress is visible.
	remoteItems := a.group.remoteItems[projectID]
	for _, item := range remoteItems {
		if item.ID != id {
			continue
		}
		item.State = state
		item.Error = errText
		a.group.pending[projectID] = append(pending, item)
		return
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
