package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"jijm/internal/migrate"
	"jijm/internal/transcript"
)

// legacyMigrationDeviceFor authors every op the one-time import builds. It is
// derived from this install's device id, so a retry after a crash carries the
// same sequences while two desktops migrating their own legacy history do not
// share a sequence space when their workspaces later sync.
func legacyMigrationDeviceFor(deviceID string) string {
	sum := sha256.Sum256([]byte("jijm.legacy\x00" + deviceID))
	return hex.EncodeToString(sum[:8])
}

// legacyMigrationTimeout bounds one attempt. Reading the two hc documents is
// a short RPC; transcript files are local.
const legacyMigrationTimeout = 30 * time.Second

// holdStartupChatForMigration keeps the untouched chat New made out of the
// workspace document while the legacy marker is absent. Saving it first
// would leave a phantom chat beside the imported ones; a message typed into
// it clears the hold (sendTurn), and a finished migration clears it too.
func (a *App) holdStartupChatForMigration() {
	if a.localDocs == nil || a.localDocs.MigrationDone() {
		return
	}
	if c := a.chatByID(a.startupChatID); c != nil {
		c.migrationHold = true
	}
}

// legacyDocStore is the read-only hc document store the migration reads.
// Production uses the live hc client; a test installs a fake.
func (a *App) legacyDocStore() DocStore {
	if a.legacyDocs != nil {
		return a.legacyDocs
	}
	return a.hc
}

// maybeMigrateLegacy starts the one-time import when the local service is
// open and the marker is absent. One attempt runs at a time; a failed
// attempt leaves the marker absent, so the next hc connection retries it.
func (a *App) maybeMigrateLegacy() {
	service := a.localDocs
	if service == nil || a.legacyMigrationRunning || service.MigrationDone() {
		return
	}
	store := a.legacyDocStore()
	if store == nil {
		return
	}
	a.legacyMigrationRunning = true
	go a.runLegacyMigration(store, service, service.WorkspaceID(), service.DeviceID(), a.cwd)
}

// runLegacyMigration performs one attempt off the UI thread and reports the
// outcome there.
func (a *App) runLegacyMigration(store DocStore, service *localDocsService, workspaceID, deviceID, cwd string) {
	ctx, cancel := context.WithTimeout(context.Background(), legacyMigrationTimeout)
	defer cancel()

	stats, err := importLegacy(ctx, store, service, workspaceID, deviceID, cwd)
	a.submit(func() {
		a.legacyMigrationRunning = false
		if err != nil {
			a.notify("迁移旧数据失败，将在下次连接重试："+err.Error(), true)
			return
		}
		if stats.Skipped > 0 {
			a.notify(fmt.Sprintf("有 %d 个会话的历史未能读取，其余历史已迁移", stats.Skipped), true)
		}
		a.applyMigratedDocuments()
	})
}

// importLegacy reads the legacy hc documents, builds the document ops from
// the transcripts, imports them, and writes the marker last. Every step is
// idempotent, so a failure before the marker leaves a retry that converges.
func importLegacy(ctx context.Context, store DocStore, service *localDocsService, workspaceID, deviceID, cwd string) (migrate.Stats, error) {
	projects, _, err := LoadProjects(ctx, store)
	if err != nil {
		return migrate.Stats{}, err
	}
	chats, _, err := LoadChats(ctx, store)
	if err != nil {
		return migrate.Stats{}, err
	}

	result, err := migrate.Build(migrate.Input{
		WorkspaceID:    workspaceID,
		DeviceID:       deviceID,
		LegacyDeviceID: legacyMigrationDeviceFor(deviceID),
		NowMS:          time.Now().UnixMilli(),
		Projects:       legacyProjects(projects),
		Chats:          legacyChats(chats),
		TranscriptPath: legacyTranscriptPaths(cwd, claudeConfigDir(), projects, chats, deviceID),
	})
	if err != nil {
		return migrate.Stats{}, err
	}

	if err := service.ImportWorkspaceOps(result.WorkspaceOps); err != nil {
		return migrate.Stats{}, err
	}
	ids := make([]string, 0, len(result.ChatOps))
	for id := range result.ChatOps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if err := service.ImportChatOps(id, result.ChatOps[id]); err != nil {
			return migrate.Stats{}, fmt.Errorf("chat %s: %w", id, err)
		}
	}
	if err := service.MarkMigrationDone(result.Stats); err != nil {
		return migrate.Stats{}, err
	}
	return result.Stats, nil
}

// applyMigratedDocuments installs the imported workspace projection and
// replays every chat from its document. It runs on the UI thread once the
// marker exists.
func (a *App) applyMigratedDocuments() {
	service := a.localDocs
	if service == nil {
		return
	}
	for _, c := range a.chats {
		c.migrationHold = false
	}
	// A document read that started before the import would install the
	// empty pre-migration lists over the migrated ones; supersede it. The
	// same goes for a list write captured before the import: its callback
	// must not install the old version, and the local service's moved CAS
	// token makes the write itself merge instead of replace.
	a.projectsEpoch++
	a.projectsLoading = false
	a.projectSaving = false
	a.projectSaveSeq++
	a.chatsLoadSeq++
	a.chatsLoading = false
	a.chatsLoadAgain = loadOnce
	a.chatsLoadAfter = nil
	a.chatsSaveSeq++
	a.chatsSaving = false

	ctx := context.Background()
	if projects, version, err := LoadProjects(ctx, service); err != nil {
		a.notify("读取迁移后的项目失败："+err.Error(), true)
	} else {
		a.projectsLoaded = true
		a.projectsBaseline = cloneProjects(projects)
		a.applyProjects(projects, version)
	}
	chats, version, err := LoadChats(ctx, service)
	if err != nil {
		a.notify("读取迁移后的聊天失败："+err.Error(), true)
		return
	}
	a.chatsLoaded = true
	a.chatsVersion = version
	a.chatsBaseline = cloneChats(chats)
	a.applyLoadedChats(chats, version)
}

// legacyProjects converts the hc project list to the migration builder's
// input shape.
func legacyProjects(projects []Project) []migrate.Project {
	out := make([]migrate.Project, 0, len(projects))
	for _, p := range projects {
		out = append(out, migrate.Project{
			ID: p.ID, Name: p.Name, Machine: p.Machine, Path: p.Path, Created: p.Created,
		})
	}
	return out
}

// legacyChats converts the hc chat list to the migration builder's input
// shape.
func legacyChats(chats []Chat) []migrate.Chat {
	out := make([]migrate.Chat, 0, len(chats))
	for _, c := range chats {
		out = append(out, migrate.Chat{
			ID: c.ID, Title: c.Title, SessionID: c.SessionID, ProjectID: c.ProjectID,
			Model: c.Model, Effort: c.Effort, Mode: c.Mode,
			Created: c.Created, Updated: c.Updated,
		})
	}
	return out
}

// legacyTranscriptPaths resolves every chat's session file with the same
// local project/cwd helpers the live replay uses; deviceID is this install's
// id, so a project on another host never contributes a local path. A session
// that cannot be resolved is left out, which the builder treats as "no
// history".
func legacyTranscriptPaths(cwd, config string, projects []Project, chats []Chat, deviceID string) map[string]string {
	if config == "" {
		return nil
	}
	byID := make(map[string]Project, len(projects))
	for _, p := range projects {
		byID[p.ID] = p
	}
	paths := make(map[string]string)
	for _, chat := range chats {
		if strings.TrimSpace(chat.SessionID) == "" {
			continue
		}
		var project *Project
		if p, ok := byID[chat.ProjectID]; ok {
			project = &p
		}
		chatCwd := chatSidecarCwd(cwd, project, deviceID)
		if chatCwd == "" {
			continue
		}
		path, err := transcript.FindSession(localProjectDir(config, chatCwd), chat.SessionID)
		if err != nil {
			continue
		}
		paths[chat.ID] = path
	}
	return paths
}
