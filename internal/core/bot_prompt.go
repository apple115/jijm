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

type BotPromptScene struct {
	Instructions  string
	Scene         string
	Events        string
	MemoryCore    string
	RecentHistory string
}

func BotPromptPartsFor(snap BotRunSnapshot, req bot.RunRequest) BotPromptScene {
	return BotPromptScene{
		Instructions: snap.Bot.Instructions,
		Scene:        botSceneText(snap),
		Events:       BotEventsText(snap, req),
		MemoryCore:   snap.MemoryCore,
	}
}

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
	botSceneChatLimit = 20

	botSceneGoalLimit = 10

	botEventPayloadRunes = 600
)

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

	if userChats := botSceneRecentUserChats(snap); len(userChats) > 0 {
		b.WriteString("\nRecent user chats in your project(s) (read-only context; call chat_read if relevant):\n")
		for _, chat := range userChats {
			line := fmt.Sprintf("- %s (chat %s, %s turns, %s",
				chat.Title, chat.ID, botSceneCount(chat.Turns), botSceneChatStatus(chat))
			if at := botSceneMillis(chat.UpdatedMS); at != "" {
				line += ", last activity " + at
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

const botSceneUserChatLimit = 5

func botSceneRecentUserChats(snap BotRunSnapshot) []BoardChat {
	allowed := map[string]bool{}
	if id := strings.TrimSpace(snap.ProjectID); id != "" && !snap.BotHome {
		allowed[id] = true
	}
	for _, p := range snap.WorkProjects {
		if id := strings.TrimSpace(p.ID); id != "" {
			allowed[id] = true
		}
	}
	if len(allowed) == 0 {
		return nil
	}
	out := make([]BoardChat, 0, botSceneUserChatLimit)
	for _, chat := range snap.Chats {
		if !allowed[strings.TrimSpace(chat.ProjectID)] {
			continue
		}
		if NormalizeChatRole(chat.Role) != ChatRoleUser {
			continue
		}
		if chat.Turns == 0 && !chat.Running && !chat.Waiting && chat.Error == "" {
			continue
		}
		out = append(out, chat)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].UpdatedMS != out[j].UpdatedMS {
			return out[i].UpdatedMS > out[j].UpdatedMS
		}
		return out[i].ID < out[j].ID
	})
	if len(out) > botSceneUserChatLimit {
		out = out[:botSceneUserChatLimit]
	}
	return out
}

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

func botSceneMillis(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format(time.RFC3339)
}

func botSceneCount(n int) string {
	if n <= 0 {
		return "0"
	}
	return fmt.Sprintf("%d", n)
}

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
	if presenceLine := botPresenceLine(snap, now); presenceLine != "" {
		b.WriteString(presenceLine)
		b.WriteString("\n")
	}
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

type UserPresence string

const (
	PresenceActive UserPresence = "active"
	PresenceNormal UserPresence = "normal"
	PresenceAway   UserPresence = "away"
)

func ClassifyUserPresence(lastUserAt, now time.Time) UserPresence {
	if lastUserAt.IsZero() {
		return PresenceAway
	}
	if now.IsZero() {
		now = time.Now()
	}
	elapsed := now.Sub(lastUserAt)
	if elapsed < 0 {
		elapsed = 0
	}
	switch {
	case elapsed <= BotPresenceActiveWindow:
		return PresenceActive
	case elapsed >= BotPresenceAwayWindow:
		return PresenceAway
	default:
		return PresenceNormal
	}
}

func LatestUserMessageTime(items []ChatItem) time.Time {
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Subagent || item.Kind != ChatUser {
			continue
		}
		if strings.TrimSpace(item.Text) == "" && len(item.Images) == 0 && len(item.Attachments) == 0 {
			continue
		}
		if !item.Time.IsZero() {
			return item.Time
		}
	}
	return time.Time{}
}

func botPresenceLine(snap BotRunSnapshot, now time.Time) string {
	presence := snap.UserPresence
	if presence == "" && !snap.LastUserAt.IsZero() {
		presence = ClassifyUserPresence(snap.LastUserAt, now)
	}
	if presence == "" {
		return ""
	}
	switch presence {
	case PresenceActive:
		return "User presence: active (person just spoke in this chat — avoid interrupting with non-urgent updates; use silence=\"holding_updates\" unless blocked/urgent)"
	case PresenceAway:
		return "User presence: away (person has been inactive for >30m — prefer silence=\"holding_updates\" for routine completions so they get one catch-up summary on return; use notify only if urgent)"
	default:
		return "User presence: normal"
	}
}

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

func botChatByID(chats []BoardChat, chatID string) (BoardChat, bool) {
	for _, chat := range chats {
		if chat.ID == chatID {
			return chat, true
		}
	}
	return BoardChat{}, false
}

func FormatBotRecentHistory(items []ChatItem, cleanAssistant func(string) string) string {
	if len(items) == 0 {
		return ""
	}
	const maxEntries = 20
	const maxRunes = 800

	type histEntry struct {
		role  string
		at    time.Time
		parts []string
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

func BotCapRunes(text string, max int) string {
	if max <= 0 || utf8.RuneCountInString(text) <= max {
		return text
	}
	runes := []rune(text)
	return string(runes[:max]) + "…"
}

func (snap BotRunSnapshot) PromptParts(req bot.RunRequest) BotPromptScene {
	return BotPromptPartsFor(snap, req)
}

func (snap BotRunSnapshot) MultiProject() bool {
	return snap.BotHome || len(snap.WorkProjects) > 1
}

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
