package app

import (
	"strings"
)

// This file keeps the bot board projections the GUI still renders from live
// chat and run state. The bot runtime and its tools live on the host; these
// helpers only turn local state into plain data for the board, the mobile
// read backend and the bot chat's system prompt.

// botProjectTerminals lists every terminal bound to project (UI-thread safe).
func (a *App) botProjectTerminals(project Project) []BotBoardTerminal {
	pid := strings.TrimSpace(project.ID)
	if pid == "" {
		return nil
	}
	seen := make(map[string]bool)
	var out []BotBoardTerminal
	for _, it := range a.projectTerminalsFor(pid) {
		addr := it.address
		if it.jijmHost != "" {
			addr = it.remoteAddress
		}
		if addr == "" || seen[addr] {
			continue
		}
		seen[addr] = true
		status := "running"
		switch it.phase {
		case shellExited:
			status = "exited"
		case shellStarting:
			status = "starting"
		case shellFailed:
			status = "failed"
		}
		if it.jijmHost == "" {
			if t, ok := a.state.Terminals[addr]; ok && strings.TrimSpace(t.State) != "" {
				status = strings.ToLower(strings.TrimSpace(t.State))
			}
		}
		preset := it.presetID
		if preset != "" {
			if pr, ok := a.terminalPresetByID(preset); ok && pr.Name != "" {
				preset = pr.Name
			}
		}
		out = append(out, BotBoardTerminal{
			Address: addr,
			Name:    it.name,
			Preset:  preset,
			Status:  status,
			Host:    it.machineLabel(),
		})
	}
	for _, t := range a.orderedTerminals() {
		if strings.TrimSpace(t.Labels[terminalProjectLabel]) != pid || seen[t.Address] {
			continue
		}
		seen[t.Address] = true
		label := strings.TrimSpace(t.Labels[terminalNameLabel])
		if label == "" {
			label = t.Address
		}
		preset := strings.TrimSpace(t.Labels[terminalPresetLabel])
		if preset != "" {
			if pr, ok := a.terminalPresetByID(preset); ok && pr.Name != "" {
				preset = pr.Name
			}
		}
		status := strings.ToLower(strings.TrimSpace(t.State))
		if status == "" {
			status = "running"
		}
		out = append(out, BotBoardTerminal{
			Address: t.Address,
			Name:    a.savedTerminalName(t.Address, label),
			Preset:  preset,
			Status:  status,
			Host:    terminalHostLabel(terminalAddressHost(t.Address)),
		})
	}
	return out
}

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
