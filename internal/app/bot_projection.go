package app

import (
	"strings"
)

func (a *App) botToolBoardChat(c *chatState) BoardChat {
	if c == nil {
		return BoardChat{}
	}
	f := c.itemFacts()
	waitKind := ""
	if f.hasPending {
		if f.pendingIsQuestion {
			waitKind = "question"
		} else {
			waitKind = "permission"
		}
	}
	return BoardChat{
		ID:        c.meta.ID,
		Title:     c.meta.Title,
		Role:      ChatRoleOf(c.meta),
		ProjectID: strings.TrimSpace(c.meta.ProjectID),
		BotID:     strings.TrimSpace(c.meta.BotID),
		UpdatedMS: chatUpdatedMS(c),
		Running:   a.remoteChatWorking(c) || c.sending,
		Waiting:   f.hasPending,
		WaitKind:  waitKind,
		Error:     f.boardError,
		Turns:     f.turns,
	}
}

func botToolBoardRuns(runs []Run) []BoardRun {
	out := make([]BoardRun, 0, len(runs))
	for _, r := range runs {
		out = append(out, botToolBoardRun(r))
	}
	return out
}

func botToolBoardRun(r Run) BoardRun {
	return BoardRun{
		ChatID:     r.ChatID,
		State:      r.State,
		Status:     r.Status,
		StatusKind: r.StatusKind,
		Message:    r.StatusMsg,
		CreatedMS:  r.CreatedMS,
		FinishedMS: r.FinishedMS,
	}
}
