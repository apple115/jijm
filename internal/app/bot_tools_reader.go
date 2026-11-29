package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/host"
	"jijm/internal/memory"
)

var _ bottools.Reader = (*App)(nil)

func (a *App) DeviceID() string {
	return a.localDeviceID()
}

func (a *App) Projects() []Project {
	return a.projects
}

func (a *App) Chats() []Chat {
	out := make([]Chat, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		out = append(out, c.meta)
	}
	return out
}

func (a *App) ChatItems(chatID string) ([]ChatItem, error) {
	c := a.chatByID(chatID)
	if c == nil {
		return nil, fmt.Errorf("%w: chat %q is not loaded", ErrBotToolScope, chatID)
	}
	return c.items, nil
}

func (a *App) BoardChat(chatID string) (BoardChat, bool) {
	c := a.chatByID(chatID)
	if c == nil {
		return BoardChat{}, false
	}
	return botToolBoardChat(c), true
}

func (a *App) BoardChats() []BoardChat {
	out := make([]BoardChat, 0, len(a.chats))
	for _, c := range a.chats {
		if c == nil {
			continue
		}
		out = append(out, botToolBoardChat(c))
	}
	return out
}

func (a *App) Runs() []Run {
	return a.runs
}

func (a *App) MemoryStore() (*memory.Store, error) {
	root, err := BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return memory.Open(root)
}

func (a *App) HistoryRows(projectID, botID string) ([]core.BotHistoryRow, error) {
	if a.localDocs == nil {
		return nil, nil
	}
	return a.localDocs.BotHistoryRows(projectID, botID)
}

func (a *App) Terminals(projectID string) []BotBoardTerminal {
	project, ok := a.projectByID(projectID)
	if !ok {
		return nil
	}
	return a.botProjectTerminals(project)
}

func (a *App) TerminalTail(ctx context.Context, projectID, address string, lines int) (string, bool, error) {
	project, ok := a.projectByID(projectID)
	if !ok {
		return "", false, fmt.Errorf("%w: project %q is not loaded", ErrBotToolScope, projectID)
	}
	if a.botTerminalRead != nil {
		return a.botTerminalRead(ctx, project, address, lines)
	}
	hostID := strings.TrimSpace(project.HostID)
	localID := strings.TrimSpace(a.localDeviceID())
	if hostID != "" && hostID != localID {
		h := a.hostForProject(project)
		if h == nil {
			return "", false, fmt.Errorf("remote host offline for project %q", projectID)
		}
		if !h.ProjectTerminals().Supported() {
			return "", false, fmt.Errorf("remote host is too old to read project terminals")
		}
		res, err := h.ProjectTerminals().Read(ctx, host.ProjectRef{ProjectID: projectID}, address, lines)
		if err != nil {
			return "", false, err
		}
		return res.Text, res.Truncated, nil
	}
	if a.hc == nil {
		return "", false, errors.New("hc not connected")
	}
	res, err := a.hc.Read(ctx, address, lines)
	if err != nil {
		return "", false, err
	}
	return res.Text, false, nil
}

func botToolError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, bottools.ErrPolicy):
		return fmt.Errorf("%w: %s", ErrBotToolPolicy, strings.TrimPrefix(err.Error(), bottools.ErrPolicy.Error()+": "))
	case errors.Is(err, bottools.ErrScope):
		return fmt.Errorf("%w: %s", ErrBotToolScope, strings.TrimPrefix(err.Error(), bottools.ErrScope.Error()+": "))
	case errors.Is(err, bottools.ErrNotBotChat):
		return fmt.Errorf("%w: %s", ErrBotToolNotBotChat, strings.TrimPrefix(err.Error(), bottools.ErrNotBotChat.Error()+": "))
	}
	return err
}
