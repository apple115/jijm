package app

import (
	"strings"
)

// This file keeps the bot board projections the GUI still renders from live
// chat and run state. The bot runtime and its tools live on the host; these
// helpers only turn local state into plain data for the board, the mobile
// read backend and the bot chat's system prompt.

// botToolBoardChat projects one live chat into the board's plain-data input.
// Running is the chat's own turn; waiting names the card a person owes, and
// error is the last settled failure the chat itself recorded.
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

// botToolBoardRuns projects the app's runs into the board's run input.
func botToolBoardRuns(runs []Run) []BoardRun {
	out := make([]BoardRun, 0, len(runs))
	for _, r := range runs {
		out = append(out, botToolBoardRun(r))
	}
	return out
}

// botToolBoardRun projects one app run into the board's run input.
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
