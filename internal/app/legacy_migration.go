package app

import (
	"context"
	"fmt"

	"jijm/internal/localstore"
)

var legacyMigrationDeviceFor = localstore.LegacyMigrationDevice

const legacyMigrationTimeout = localstore.LegacyMigrationTimeout

// holdStartupChatForMigration keeps the untouched chat New made out of the
// workspace document while the legacy marker is absent. Saving it first
// would leave a phantom chat beside the imported ones; a message typed into
// it clears the hold (sendTurn), and a finished migration clears it too.
func (a *App) holdStartupChatForMigration() {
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
	if a.guiClient {
		// The host owns the authoritative documents and runs the one-time
		// migration; the GUI replica joins already-migrated data through sync.
		return
	}
	service := a.localDocs
	if service == nil || a.legacyMigrationRunning {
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
	if service.MigrationDone() {
		a.submit(func() { a.legacyMigrationRunning = false })
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), legacyMigrationTimeout)
	defer cancel()

	stats, err := localstore.ImportLegacy(ctx, store, service, workspaceID, deviceID, cwd)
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
