package core

func ChatActivity(chatID string, runs []Run, ownTurn, pendingApproval bool) string {
	if pendingApproval {
		return "blocked"
	}
	hasRuns, live, working := false, false, false
	for _, run := range runs {
		if run.ChatID != chatID {
			continue
		}
		hasRuns = true
		if run.State != "live" {
			continue
		}
		live = true
		switch run.Status {
		case "blocked":
			return "blocked"
		case "working":
			working = true
		}
	}
	switch {
	case working || ownTurn:
		return "running"
	case live:
		return "idle"
	case hasRuns:
		return "done"
	default:
		return "idle"
	}
}
