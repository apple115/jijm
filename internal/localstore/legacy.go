package localstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"jijm/internal/core"
	"jijm/internal/migrate"
	"jijm/internal/transcript"
)

const LegacyMigrationTimeout = 30 * time.Second

func LegacyMigrationDevice(deviceID string) string {
	sum := sha256.Sum256([]byte("jijm.legacy\x00" + deviceID))
	return hex.EncodeToString(sum[:8])
}

func ImportLegacy(ctx context.Context, store core.DocStore, service *Service, workspaceID, deviceID, cwd string) (migrate.Stats, error) {
	projects, _, err := core.LoadProjects(ctx, store)
	if err != nil {
		return migrate.Stats{}, err
	}
	chats, _, err := core.LoadChats(ctx, store)
	if err != nil {
		return migrate.Stats{}, err
	}
	byID := make(map[string]core.Project, len(projects))
	oldProjects := make([]migrate.Project, 0, len(projects))
	for _, project := range projects {
		byID[project.ID] = project
		oldProjects = append(oldProjects, migrate.Project{
			ID: project.ID, Name: project.Name, Machine: project.Machine, Path: project.Path, Created: project.Created,
		})
	}
	oldChats := make([]migrate.Chat, 0, len(chats))
	paths := make(map[string]string)
	config := transcript.ClaudeConfigDir()
	for _, chat := range chats {
		oldChats = append(oldChats, migrate.Chat{
			ID: chat.ID, Title: chat.Title, SessionID: chat.SessionID, ProjectID: chat.ProjectID,
			Model: chat.Model, Effort: chat.Effort, Mode: chat.Mode, Created: chat.Created, Updated: chat.Updated,
		})
		if config == "" || strings.TrimSpace(chat.SessionID) == "" {
			continue
		}
		project := byID[chat.ProjectID]
		chatCwd := core.ChatSidecarCwd(cwd, &project, deviceID)
		if chatCwd == "" {
			continue
		}
		if path, err := transcript.FindSession(transcript.ClaudeProjectDir(config, chatCwd), chat.SessionID); err == nil {
			paths[chat.ID] = path
		}
	}
	result, err := migrate.Build(migrate.Input{
		WorkspaceID: workspaceID, DeviceID: deviceID, LegacyDeviceID: LegacyMigrationDevice(deviceID),
		NowMS: time.Now().UnixMilli(), Projects: oldProjects, Chats: oldChats, TranscriptPath: paths,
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
	slices.Sort(ids)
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
