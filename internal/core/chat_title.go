package core

import "strings"

type ChatTitleInput struct {
	Current      string             `json:"current_title"`
	FirstUser    string             `json:"first_user_message"`
	Recent       []ChatTitleMessage `json:"recent_messages"`
	HasMoreTurns bool               `json:"has_more_turns,omitempty"`
}

type ChatTitleMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

const (
	chatTitleMessageRunes = 600
	chatTitleRecentCount  = 8
)

func BuildChatTitleInput(current string, items []ChatItem) (ChatTitleInput, bool) {
	input := ChatTitleInput{Current: strings.TrimSpace(current)}
	var recent []ChatTitleMessage
	for _, item := range items {
		if item.Subagent {
			continue
		}
		var role string
		switch item.Kind {
		case ChatUser:
			role = "user"
		case ChatAssistant:
			role = "assistant"
		default:
			continue
		}
		text := strings.Join(strings.Fields(item.Text), " ")
		if text == "" {
			continue
		}
		if len([]rune(text)) > chatTitleMessageRunes {
			text = string([]rune(text)[:chatTitleMessageRunes])
		}
		if role == "user" && input.FirstUser == "" {
			input.FirstUser = text
		}
		recent = append(recent, ChatTitleMessage{Role: role, Text: text})
	}
	if input.FirstUser == "" {
		return ChatTitleInput{}, false
	}
	if len(recent) > chatTitleRecentCount {
		input.HasMoreTurns = true
		recent = recent[len(recent)-chatTitleRecentCount:]
	}
	input.Recent = recent
	return input, true
}

func CleanAutoChatTitle(raw string) string {
	title := strings.Join(strings.Fields(raw), " ")
	title = strings.TrimSpace(title)
	title = strings.Trim(title, "`\"'“”‘’「」《》【】[]")
	title = strings.TrimSpace(title)
	if title == "" || IsDefaultChatTitle(title) {
		return ""
	}
	r := []rune(title)
	if len(r) > ChatTitleRunes {
		title = strings.TrimSpace(string(r[:ChatTitleRunes]))
	}
	if title == "" || IsDefaultChatTitle(title) {
		return ""
	}
	return title
}

func SameAutoTitle(a, b string) bool {
	return strings.EqualFold(CleanAutoChatTitle(a), CleanAutoChatTitle(b))
}
