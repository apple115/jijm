package bottools

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/core"
	"jijm/internal/memory"
)

// targetArgs is the part of every tool's arguments that selects a project:
// either named directly, or implied by the chat the call is about.
type targetArgs struct {
	ProjectID string   `json:"project_id"`
	ChatID    string   `json:"chat_id"`
	ChatIDs   []string `json:"chat_ids"`
	Scope     string   `json:"scope"`
}

// Retarget moves the scope to the work project op acts on, or refuses the
// call. A bot may act in every project it owns, so a call that could mean
// more than one names project_id; a call about a chat takes the chat's
// project and refuses a project_id that disagrees. Calls that touch only the
// bot's own state (wait, cron, notify, bot or global memory) keep the home.
func (s Scope) Retarget(r Reader, op string, raw json.RawMessage) (Scope, error) {
	var args targetArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return Scope{}, err
	}
	want := strings.TrimSpace(args.ProjectID)
	switch strings.ToLower(strings.TrimSpace(op)) {
	case OpProjectBoard, OpChatNew, OpGoalUpdate, OpTerminalRead:
		return s.target(want)
	case OpChatList:
		if s.BotHome && (want == s.HomeID || (want == "" && len(s.Work) == 0)) {
			return s, nil
		}
		return s.target(want)
	case OpRemember, OpMemorySearch:
		kind := strings.ToLower(strings.TrimSpace(args.Scope))
		if kind == "" {
			kind = string(DefaultMemoryScope(s.Bot.MemoryScope))
		}
		if kind == string(memory.ScopeBot) || kind == string(memory.ScopeGlobal) {
			return s.keepHome(want)
		}
		return s.target(want)
	case OpHistorySearch:
		if id := strings.TrimSpace(args.ChatID); id != "" {
			return s.forChats(r, want, id)
		}
		return s.target(want)
	case OpChatRead, OpChatSend, OpChatRename, OpChatInterrupt, OpChatWatch:
		return s.forChats(r, want, args.ChatID)
	case OpChatArchive:
		return s.forChats(r, want, args.ChatIDs...)
	case OpWait:
		if strings.TrimSpace(args.ChatID) == "" {
			return s.keepHome(want)
		}
		return s.forChats(r, want, args.ChatID)
	}
	return s.keepHome(want)
}

// keepHome accepts an optional project_id on a call that needs no project,
// still refusing one the bot does not own.
func (s Scope) keepHome(want string) (Scope, error) {
	if want != "" {
		if _, err := s.find(want); err != nil {
			return Scope{}, err
		}
	}
	return s, nil
}

func (s Scope) find(id string) (core.Project, error) {
	for _, p := range s.Work {
		if strings.TrimSpace(p.ID) == id {
			return p, nil
		}
	}
	return core.Project{}, fmt.Errorf("%w: project %q is not one of this bot's projects", ErrScope, id)
}

// target selects one work project. An omitted project_id is accepted only
// when the bot has exactly one.
func (s Scope) target(want string) (Scope, error) {
	var project core.Project
	switch {
	case want != "":
		found, err := s.find(want)
		if err != nil {
			return Scope{}, err
		}
		project = found
	case len(s.Work) == 1:
		project = s.Work[0]
	case len(s.Work) == 0:
		return Scope{}, fmt.Errorf("%w: this bot has no project to work in", ErrScope)
	default:
		ids := make([]string, 0, len(s.Work))
		for _, p := range s.Work {
			ids = append(ids, p.ID+" ("+p.Name+")")
		}
		return Scope{}, fmt.Errorf("%w: this bot works in several projects; pass project_id, one of %s",
			ErrScope, strings.Join(ids, ", "))
	}
	if s.requireLocal && !ProjectLocal(project, s.deviceID) {
		return Scope{}, fmt.Errorf("%w: project %q is bound to another host", ErrScope, project.ID)
	}
	out := s
	out.ProjectID, out.Project = project.ID, project
	return out, nil
}

// forChats targets the project the named chats belong to. A chat the bot
// cannot see is left for ChatInScope to refuse, so the refusal reads the same
// whether or not the id exists.
func (s Scope) forChats(r Reader, want string, ids ...string) (Scope, error) {
	chats := r.Chats()
	projectID := ""
	for _, id := range ids {
		meta, ok := findChat(chats, id)
		if !ok {
			continue
		}
		p := strings.TrimSpace(meta.ProjectID)
		if want != "" && p != want {
			return Scope{}, fmt.Errorf("%w: chat %q belongs to project %q, not %q", ErrScope, id, p, want)
		}
		if projectID != "" && p != projectID {
			return Scope{}, fmt.Errorf("%w: these chats belong to different projects; pass project_id", ErrScope)
		}
		projectID = p
	}
	if projectID == "" {
		projectID = want
	}
	if projectID == "" || projectID == s.HomeID && s.BotHome {
		return s, nil
	}
	if _, err := s.find(projectID); err != nil {
		return s, nil
	}
	return s.target(projectID)
}
