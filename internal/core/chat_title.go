package core

import "strings"

// ChatTitleInput is what the host hands the small title model after a turn:
// the title the sidebar shows now, the chat's first person message, and the
// most recent user/assistant lines. It is a pure snapshot so the model call
// can run off the runtime loop without touching live chat state.
type ChatTitleInput struct {
	Current      string             `json:"current_title"`
	FirstUser    string             `json:"first_user_message"`
	Recent       []ChatTitleMessage `json:"recent_messages"`
	HasMoreTurns bool               `json:"has_more_turns,omitempty"`
}

// ChatTitleMessage is one plain-text line of a conversation handed to the
// title model. Tool rows, notices and subagent output are left out.
type ChatTitleMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

const (
	chatTitleMessageRunes = 600
	chatTitleRecentCount  = 8
)

// BuildChatTitleInput collects the first user message and the latest
// substantive user/assistant rows. It returns false when the chat has no
// usable user text yet.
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

// CleanAutoChatTitle normalizes one model-proposed title. It is one line,
// has no wrapping quotes, is never a "chat N" placeholder, and fits the same
// rune budget as the first-message fallback. Empty means unusable.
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

// SameAutoTitle reports whether a proposed title says the same thing as the
// current one, ignoring surrounding quotes and whitespace. It keeps the
// updater from writing a title the row already shows.
func SameAutoTitle(a, b string) bool {
	return strings.EqualFold(CleanAutoChatTitle(a), CleanAutoChatTitle(b))
}
