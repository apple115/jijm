package app

import (
	"context"
	"errors"
	"time"

	"jijm/internal/core"
	"jijm/internal/memory"
	"jijm/internal/remote"
)

func (a *App) hostedBot(homeID string) bool {
	p, _ := a.projectByID(homeID)
	return p.BotHome || a.remoteHosts != nil
}

func (a *App) botMemoryLink(homeID, botID string, write bool) (*remoteChatLink, error) {
	home, _ := a.projectByID(homeID)
	host := home.HostID
	if host == "" {
		if chat := a.botChatForBot(homeID, botID); chat != nil {
			host = a.chatHostID(chat)
		}
	}
	link, err := a.botHostLink(host)
	if !write && (err != nil || link.State() != remoteChatOnline) && home.BotHome && !a.isLocalHostID(host) {
		if local, localErr := a.botHostLink(a.localExecutionHostID()); localErr == nil && local.State() == remoteChatOnline && link != nil && link.record.WorkspaceID != "" && link.record.WorkspaceID == local.record.WorkspaceID {
			return local, nil
		}
	}
	return link, err
}

func (a *App) requestBotData(homeID, botID, method string, params, result any, done func(error)) {
	link, err := a.botMemoryLink(homeID, botID, method != "bot.memory" && method != "bot.goals")
	if err != nil {
		done(err)
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		err := link.Call(ctx, method, params, result)
		a.submit(func() {
			if a.stopping {
				return
			}
			if a.remoteChatLinkForHost(link.record.HostID) != link {
				err = errRemoteChatOffline
			}
			done(err)
			a.publishUI()
		})
	}()
}

func botTime(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func projectedBotGoals(rows []remote.BotGoal, botID string) []memory.Goal {
	goals := make([]memory.Goal, 0, len(rows))
	for _, row := range rows {
		goal := memory.Goal{ID: row.ID, ProjectID: row.ProjectID, BotID: botID, Title: row.Title, Status: memory.GoalStatus(row.Status), Chats: row.Chats, Runs: row.Runs, Updated: botTime(row.UpdatedMS)}
		for _, step := range row.Plan {
			goal.Plan = append(goal.Plan, memory.PlanStep{Text: step.Text, Done: step.Done})
		}
		for _, progress := range row.Progress {
			goal.Progress = append(goal.Progress, memory.Progress{At: botTime(progress.AtMS), Conclusion: progress.Conclusion})
		}
		goals = append(goals, goal)
	}
	return goals
}

func (a *App) loadHostedBotMemory() {
	s := &a.botSurface
	s.memoryRequest++
	request, homeID, botID := s.memoryRequest, s.memoryProjectID, s.memoryBotID
	var view remote.BotMemoryResult
	params := map[string]string{"project_id": homeID}
	if botID != "" {
		params["bot_id"] = botID
	}
	a.requestBotData(homeID, botID, "bot.memory", params, &view, func(err error) {
		if request != s.memoryRequest || !s.memoryOpen {
			return
		}
		if err != nil {
			s.memoryErr = err.Error()
			return
		}
		if view.ProjectID != homeID {
			s.memoryErr = "无法确认记忆归属"
			return
		}
		s.memoryRevisions = make(map[string]string, len(view.Entries))
		s.memoryTruncated = view.Truncated
		for _, row := range view.Entries {
			e := memory.Entry{ID: row.ID, ProjectID: row.ProjectID, BotID: row.BotID, Scope: memory.Scope(row.Scope), Kind: memory.Kind(row.Kind), Body: row.Body, Tags: row.Tags, Confidence: memory.Confidence(row.Confidence), Source: row.Source, Created: botTime(row.CreatedMS), Updated: botTime(row.UpdatedMS)}
			if !row.Active {
				e.ValidTo = &e.Updated
			}
			if !row.Truncated && row.Revision != "" {
				s.memoryRevisions[e.ID] = row.Revision
			}
			s.memoryEntries = append(s.memoryEntries, e)
		}
		s.memoryGoals = projectedBotGoals(view.Goals, botID)
		for _, row := range view.Pending {
			s.memoryPending = append(s.memoryPending, memory.Candidate{Kind: memory.Kind(row.Kind), Body: row.Body, Created: botTime(row.CreatedMS)})
		}
		for _, row := range view.Tombstones {
			s.memoryTombstones = append(s.memoryTombstones, memory.Tombstone{ID: row.ID, Scope: memory.Scope(row.Scope), ProjectID: row.ProjectID, BotID: row.BotID, Reason: row.Body, DeletedAt: botTime(row.DeletedMS)})
		}
		s.memoryLoaded = true
		a.botMemoryEnsureSelection()
	})
}

func (a *App) submitBotMemorySave(id string, scope memory.Scope, projectID string, kind memory.Kind, body string, fact bool) {
	a.submitBotMemoryEdit(remote.BotMemoryEdit{
		ID:        id,
		Scope:     string(scope),
		ProjectID: projectID,
		Kind:      string(kind),
		Body:      body,
		Fact:      fact,
	}, false)
}

func (a *App) submitBotMemoryDelete(id string) {
	a.submitBotMemoryEdit(remote.BotMemoryEdit{ID: id}, true)
}

func (a *App) submitBotMemoryEdit(edit remote.BotMemoryEdit, deleting bool) {
	s := &a.botSurface
	if s.memorySaving {
		return
	}
	edit.HomeID, edit.BotID = s.memoryProjectID, s.memoryBotID
	edit.Revision = s.memoryRevisions[edit.ID]
	method := "bot.memory.save"
	if deleting {
		method = "bot.memory.delete"
	}
	s.memorySaving = true
	s.memoryRequest++
	request := s.memoryRequest
	a.publishUI()
	var saved remote.BotMemorySaved
	a.requestBotData(edit.HomeID, edit.BotID, method, edit, &saved, func(err error) {
		if request != s.memoryRequest || !s.memoryOpen {
			return
		}
		s.memorySaving = false
		if err == nil && saved.ID == "" {
			err = errors.New("主机没有返回记忆 ID")
		}
		if err != nil {
			if deleting {
				s.memoryDeleteErr = err.Error()
			} else {
				s.memoryEditErr = err.Error()
			}
			a.publishUI()
			return
		}
		a.botMemoryCloseDelete()
		s.memoryEditing = false
		s.memoryEditErr = ""
		if !deleting {
			s.memorySelected = "entry:" + saved.ID
			s.memoryFilter = botMemoryFilterAll
		}
		a.loadBotMemory(edit.HomeID, edit.BotID)
		a.publishUI()
	})
}

func (a *App) botMemoryTargets() []Project {
	s := &a.botSurface
	return core.BotProjects(a.projects, s.memoryProjectID, s.memoryBotID)
}
