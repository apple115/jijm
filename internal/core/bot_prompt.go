package core

import (
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"jijm/internal/bot"
	"jijm/internal/memory"
)

// BotPromptScene is one run's three prompt parts plus the memory core. The
// design fixes the split (docs/project-bot.md 7): instructions come from the
// Bot record, the scene is the project snapshot, the events are this run's
// inbox batch, and the memory core is injected on its own, labeled as data.
type BotPromptScene struct {
	Instructions  string
	Scene         string
	Events        string
	MemoryCore    string
	RecentHistory string
}

// BotPromptPartsFor assembles the parts for one batch. It is pure: everything
// it reads was captured into the snapshot on the UI thread or is part of the
// run request, so a run can build its prompt off that thread.
func BotPromptPartsFor(snap BotRunSnapshot, req bot.RunRequest) BotPromptScene {
	return BotPromptScene{
		Instructions: snap.Bot.Instructions,
		Scene:        botSceneText(snap),
		Events:       BotEventsText(snap, req),
		MemoryCore:   snap.MemoryCore,
	}
}

// botSystemPrompt is the static half of a run's prompt: the parts that do not
// change with the event batch. The events travel as the turn text instead, so
// a resumed session never carries an older batch in its system prompt.
func BotSystemPrompt(snap BotRunSnapshot, parts BotPromptScene) string {
	return BotPrompt(BotPromptParts{
		BotName:       snap.Bot.Name,
		ProjectID:     snap.ProjectID,
		ProjectName:   snap.ProjectName,
		MultiProject:  snap.MultiProject(),
		BotHome:       snap.BotHome,
		Instructions:  parts.Instructions,
		Scene:         parts.Scene,
		MemoryCore:    parts.MemoryCore,
		RecentHistory: parts.RecentHistory,
	})
}

// botFullPrompt renders the whole prompt including the event batch. It is the
// form a caller inspects or a one-shot caller uses; the runtime keeps the
// events out of the system prompt.
func BotFullPrompt(snap BotRunSnapshot, parts BotPromptScene) string {
	return BotPrompt(BotPromptParts{
		BotName:       snap.Bot.Name,
		ProjectID:     snap.ProjectID,
		ProjectName:   snap.ProjectName,
		MultiProject:  snap.MultiProject(),
		BotHome:       snap.BotHome,
		Instructions:  parts.Instructions,
		Scene:         parts.Scene,
		Events:        parts.Events,
		MemoryCore:    parts.MemoryCore,
		RecentHistory: parts.RecentHistory,
	})
}

const (
	// botSceneChatLimit bounds how many chats the scene lists. A project
	// with more is summarised by the board; the bot can read a chat anyway.
	botSceneChatLimit = 20
	// botSceneGoalLimit bounds the goals listed in the scene.
	botSceneGoalLimit = 10
	// botEventPayloadRunes bounds one event payload in the prompt. The full
	// event stays in the inbox for a tool call or a later run.
	botEventPayloadRunes = 600
)

// botSceneText renders the project snapshot: the board summary, the active
// chats, the due goals and the current date. Every line is deterministic data
// the bot could also read with a tool; the scene exists so the common case
// needs no tool calls before deciding what to do.
func botSceneText(snap BotRunSnapshot) string {
	var b strings.Builder
	name := strings.TrimSpace(snap.ProjectName)
	if name == "" {
		name = snap.ProjectID
	}
	fmt.Fprintf(&b, "Project: %s (%s)\n", name, snap.ProjectID)
	if botName := strings.TrimSpace(snap.Bot.Name); botName != "" {
		fmt.Fprintf(&b, "Bot: %s\n", botName)
	}
	if len(snap.PeerBots) > 0 {
		b.WriteString("\nOther bots in this project (peer domain bots; stay within your own scope and suggest the matching bot if a request belongs to them):\n")
		for _, peer := range snap.PeerBots {
			peerName := strings.TrimSpace(peer.Name)
			if peerName == "" {
				peerName = peer.Key()
			}
			summary := strings.TrimSpace(strings.Join(strings.Fields(peer.Instructions), " "))
			if summary != "" {
				fmt.Fprintf(&b, "- %s: %s\n", peerName, BotCapRunes(summary, 120))
			} else {
				fmt.Fprintf(&b, "- %s\n", peerName)
			}
		}
	}
	// No clock in the scene: this is the system prompt prefix, and a date
	// here both missed the provider cache (perf/measure RESULTS 4.1) and went
	// stale in a long-lived sidecar. Every bot turn, typed or claimed, carries
	// the local exact time instead.

	if snap.MultiProject() {
		botSceneProjects(&b, snap)
	}
	b.WriteString("\nBoard summary (deterministic, from chat and run state):\n")
	if len(snap.Board.Groups) == 0 {
		b.WriteString("- the board is empty\n")
	}
	for _, group := range snap.Board.Groups {
		fmt.Fprintf(&b, "%s (%d):\n", group.Title, len(group.Rows))
		if len(group.Rows) == 0 {
			b.WriteString("- none\n")
			continue
		}
		for _, row := range group.Rows {
			line := fmt.Sprintf("- %s — %s (chat %s", row.Title, row.Status, row.ChatID)
			if at := botSceneMillis(row.LastActivity); at != "" {
				line += ", last activity " + at
			}
			b.WriteString(line + ")\n")
		}
	}

	b.WriteString("\nActive chats (owned by this bot; call chat_list to inspect other project chats):\n")
	chats := botSceneChats(snap)
	totalOwnedChats := botSceneProjectChatCount(snap)
	if len(chats) == 0 {
		b.WriteString("- none\n")
	}
	for _, chat := range chats {
		fmt.Fprintf(&b, "- %s (chat %s, %s turns, %s)\n",
			chat.Title, chat.ID, botSceneCount(chat.Turns), botSceneChatStatus(chat))
	}
	if totalOwnedChats > len(chats) {
		fmt.Fprintf(&b, "- ... showing %d of %d chats owned by this bot; call chat_list for all chats\n", len(chats), totalOwnedChats)
	}

	if len(snap.Terminals) > 0 {
		b.WriteString("\nProject terminals (read-only via terminal_read):\n")
		for _, term := range snap.Terminals {
			line := fmt.Sprintf("- %s (terminal %s, status %s", term.Name, term.Address, term.Status)
			if term.Preset != "" {
				line += ", preset " + term.Preset
			}
			b.WriteString(line + ")\n")
		}
	}

	b.WriteString("\nDue goals:\n")
	goals := botSceneGoals(snap)
	if len(goals) == 0 {
		b.WriteString("- none\n")
	}
	for _, goal := range goals {
		line := fmt.Sprintf("- %s (goal %s, status %s", goal.Title, goal.ID, goal.Status)
		if steps := goal.OpenSteps(); len(steps) > 0 {
			next := make([]string, 0, 3)
			for _, step := range steps {
				next = append(next, step.Text)
				if len(next) == 3 {
					break
				}
			}
			line += "; next: " + strings.Join(next, "; ")
		}
		if conclusion := strings.TrimSpace(goal.LastConclusion()); conclusion != "" {
			line += "; last conclusion: " + conclusion
		}
		b.WriteString(line + ")\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func botSceneOwnerID(snap BotRunSnapshot) string {
	if id := NormalizeChatRef(snap.Bot.Key()); id != "" {
		return id
	}
	return NormalizeChatRef(snap.ProjectID)
}

// botSceneProjectChatCount counts all non-bot chats owned by this bot in the
// snapshot's project, including unstarted ones and chats beyond
// botSceneChatLimit.
func botSceneProjectChatCount(snap BotRunSnapshot) int {
	ownerID := botSceneOwnerID(snap)
	total := 0
	for _, chat := range snap.Chats {
		if strings.TrimSpace(chat.ProjectID) != snap.ProjectID {
			continue
		}
		if NormalizeChatRef(chat.BotID) != ownerID {
			continue
		}
		if NormalizeChatRole(chat.Role) == ChatRoleBot {
			continue
		}
		total++
	}
	return total
}

// botSceneChats is the chats the scene lists: this bot's own work chats in the
// project, running or waiting first, then the most recently active.
func botSceneChats(snap BotRunSnapshot) []BoardChat {
	ownerID := botSceneOwnerID(snap)
	out := make([]BoardChat, 0, len(snap.Chats))
	for _, chat := range snap.Chats {
		if strings.TrimSpace(chat.ProjectID) != snap.ProjectID {
			continue
		}
		if NormalizeChatRef(chat.BotID) != ownerID {
			continue
		}
		if NormalizeChatRole(chat.Role) == ChatRoleBot {
			continue
		}
		if chat.Turns == 0 && !chat.Running && !chat.Waiting && chat.Error == "" {
			// An untouched chat is not work yet; the board says the same.
			continue
		}
		out = append(out, chat)
	}
	sort.SliceStable(out, func(i, j int) bool {
		left, right := botSceneChatRank(out[i]), botSceneChatRank(out[j])
		if left != right {
			return left < right
		}
		if out[i].UpdatedMS != out[j].UpdatedMS {
			return out[i].UpdatedMS > out[j].UpdatedMS
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > botSceneChatLimit {
		out = out[:botSceneChatLimit]
	}
	return out
}

// botSceneChatRank orders the scene's chats: waiting, running, error, then
// everything else.
func botSceneChatRank(chat BoardChat) int {
	switch {
	case chat.Waiting:
		return 0
	case chat.Running:
		return 1
	case chat.Error != "":
		return 2
	}
	return 3
}

// botSceneChatStatus is the one-line state the scene prints for a chat.
func botSceneChatStatus(chat BoardChat) string {
	switch {
	case chat.Error != "":
		return "异常: " + chat.Error
	case chat.Waiting:
		if chat.WaitKind != "" {
			return "等你（" + chat.WaitKind + "）"
		}
		return "等你"
	case chat.Running:
		return "进行中"
	}
	return "空闲"
}

// botSceneGoals lists the active goals with a plan, in stable title order.
func botSceneGoals(snap BotRunSnapshot) []memory.Goal {
	out := make([]memory.Goal, 0, len(snap.Goals))
	for _, goal := range snap.Goals {
		if goal.IsActive() {
			out = append(out, goal)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Title < out[j].Title })
	if len(out) > botSceneGoalLimit {
		out = out[:botSceneGoalLimit]
	}
	return out
}

// botSceneMillis renders a board timestamp, leaving zero empty rather than
// claiming 1970.
func botSceneMillis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

// botSceneCount keeps a zero turn count readable.
func botSceneCount(n int) string {
	if n <= 0 {
		return "0"
	}
	return fmt.Sprintf("%d", n)
}

// botEventsText renders the claimed inbox batch. Consecutive events for one
// chat are already grouped by the inbox; the scene names the chat and the
// batch preserves inbox order and the dedupe state each event carries.
func BotEventsText(snap BotRunSnapshot, req bot.RunRequest) string {
	events := req.Events()
	if len(events) == 0 {
		return ""
	}
	var b strings.Builder
	now := snap.Now
	if now.IsZero() {
		now = time.Now()
	}
	fmt.Fprintf(&b, "Current time: %s\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "Run %s claimed %d event(s) in %d group(s).\n",
		strings.TrimSpace(req.ID), len(events), len(req.Groups))
	for _, group := range req.Groups {
		chatID := strings.TrimSpace(group.ChatID)
		if chatID != "" {
			fmt.Fprintf(&b, "\n### chat %s", chatID)
			if chat, ok := botChatByID(snap.Chats, chatID); ok {
				if title := strings.TrimSpace(chat.Title); title != "" {
					fmt.Fprintf(&b, " — %s", title)
				}
				fmt.Fprintf(&b, " [%s, %s turns]", botSceneChatStatus(chat), botSceneCount(chat.Turns))
			}
			b.WriteString("\n")
		} else {
			b.WriteString("\n### no chat\n")
		}
		for _, event := range group.Events {
			b.WriteString("- ")
			b.WriteString(botEventLine(event))
			b.WriteString("\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// botEventLine is one event as a single prompt line.
func botEventLine(event bot.Event) string {
	line := event.Type
	if state := strings.TrimSpace(event.State); state != "" {
		line += " state=" + state
	}
	if turn := strings.TrimSpace(event.TurnID); turn != "" {
		line += " turn=" + turn
	}
	if !event.At.IsZero() {
		line += " at=" + event.At.UTC().Format(time.RFC3339)
	}
	if payload := strings.TrimSpace(string(event.Payload)); payload != "" && payload != "null" {
		if event.Type != bot.CronEventType {
			payload = BotCapRunes(payload, botEventPayloadRunes)
		}
		line += " payload=" + payload
	}
	return line
}

// botChatByID finds a chat in the snapshot.
func botChatByID(chats []BoardChat, chatID string) (BoardChat, bool) {
	for _, chat := range chats {
		if chat.ID == chatID {
			return chat, true
		}
	}
	return BoardChat{}, false
}

// FormatBotRecentHistory renders the tail of a bot chat's own messages as
// structured, timestamped turns. Consecutive assistant bubbles with no
// intervening user message are collapsed into a single logical entry (keeping
// the trailing conclusion when capped) so intermediate progress chatter neither
// crowds out real user messages nor teaches the model to imitate fragmented
// replies.
func FormatBotRecentHistory(items []ChatItem, cleanAssistant func(string) string) string {
	if len(items) == 0 {
		return ""
	}
	const maxEntries = 20
	const maxRunes = 800

	type histEntry struct {
		role  string
		at    time.Time
		parts []string // collected newest-first for consecutive assistant bubbles
	}

	var entries []histEntry
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Subagent {
			continue
		}
		text := strings.TrimSpace(item.Text)
		if text == "" {
			continue
		}
		var role string
		switch item.Kind {
		case ChatUser:
			role = "User"
		case ChatAssistant:
			role = "Assistant"
			if cleanAssistant != nil {
				text = strings.TrimSpace(cleanAssistant(text))
			}
			if text == "" {
				continue
			}
		default:
			continue
		}
		if role == "Assistant" && len(entries) > 0 && entries[len(entries)-1].role == "Assistant" {
			// Collapse consecutive assistant messages into one logical turn.
			// Keep the newest timestamp (already stored on entries[last].at).
			entries[len(entries)-1].parts = append(entries[len(entries)-1].parts, text)
			continue
		}
		if len(entries) >= maxEntries {
			break
		}
		entries = append(entries, histEntry{
			role:  role,
			at:    item.Time,
			parts: []string{text},
		})
	}
	if len(entries) == 0 {
		return ""
	}

	lines := make([]string, 0, len(entries))
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		var body string
		if len(e.parts) == 1 {
			body = BotCapRunes(e.parts[0], maxRunes)
		} else {
			// Reverse parts to chronological order, prioritizing the newest
			// trailing messages (final conclusion) if the combined burst
			// exceeds maxRunes.
			var kept []string
			used := 0
			for j := 0; j < len(e.parts); j++ {
				part := e.parts[j]
				partLen := utf8.RuneCountInString(part)
				sep := 0
				if len(kept) > 0 {
					sep = 1
				}
				if used+sep+partLen > maxRunes {
					if len(kept) == 0 {
						kept = append(kept, BotCapRunes(part, maxRunes))
					}
					break
				}
				kept = append(kept, part)
				used += sep + partLen
			}
			for a, b := 0, len(kept)-1; a < b; a, b = a+1, b-1 {
				kept[a], kept[b] = kept[b], kept[a]
			}
			body = strings.Join(kept, "\n")
		}
		label := e.role
		if !e.at.IsZero() {
			label = fmt.Sprintf("[%s %s]", e.role, e.at.Local().Format("15:04"))
		}
		lines = append(lines, label+": "+body)
	}
	return strings.Join(lines, "\n\n")
}

// botCapRunes cuts text at a rune count and marks the cut.
func BotCapRunes(text string, max int) string {
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	return string(runes[:max]) + "…"
}

// promptParts is the snapshot's own view of one batch's prompt parts. It is
// the form tests and one-shot callers use; the runtime passes the same value
// to botSystemPrompt.
func (snap BotRunSnapshot) PromptParts(req bot.RunRequest) BotPromptScene {
	return BotPromptPartsFor(snap, req)
}

// MultiProject reports whether the bot works in projects other than the one
// its chat lives in, so the scene must name them.
func (snap BotRunSnapshot) MultiProject() bool {
	return snap.BotHome || len(snap.WorkProjects) > 1
}

// botSceneProjects lists each project the bot works in with the chats it owns
// there. Unlike the board, an unstarted chat is listed: a freshly opened work
// chat is how the bot knows it already delegated.
func botSceneProjects(b *strings.Builder, snap BotRunSnapshot) {
	b.WriteString("\nProjects you work in (pass project_id to tools that target a project):\n")
	if len(snap.WorkProjects) == 0 {
		b.WriteString("- none yet; a person assigns projects to you\n")
		return
	}
	ownerID := botSceneOwnerID(snap)
	for _, project := range snap.WorkProjects {
		name := strings.TrimSpace(project.Name)
		if name == "" {
			name = project.ID
		}
		fmt.Fprintf(b, "- %s (project_id %s, path %s)\n", name, project.ID, project.Path)
		shown := 0
		for _, chat := range snap.Chats {
			if strings.TrimSpace(chat.ProjectID) != project.ID || NormalizeChatRef(chat.BotID) != ownerID ||
				NormalizeChatRole(chat.Role) == ChatRoleBot {
				continue
			}
			if shown == botSceneChatLimit {
				break
			}
			fmt.Fprintf(b, "  - %s (chat %s, %s)\n", chat.Title, chat.ID, botSceneChatStatus(chat))
			shown++
		}
	}
}
