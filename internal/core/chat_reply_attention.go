package core

import "strings"

const ChatReplyAttentionPrompt = `
Use a plain first line in your final reply when the user has something to do now:
- 待验收：<what you delivered and what to validate>
- 需要你处理：<what stopped and the specific thing you need from the user>
Keep the line concise and suitable for a desktop notification. Omit credentials and sensitive paths. Skip the line for ordinary answers, progress, work still in flight, and questions or approvals already shown as an interactive card. Use the existing reply; do not send a separate message for the notification.
`

const (
	ChatReplyReview  = "review"
	ChatReplyBlocked = "blocked"
)

type ChatReplyAttention struct {
	Kind    string
	Summary string
}

func ParseChatReplyAttention(reply string) ChatReplyAttention {
	first, _, _ := strings.Cut(strings.TrimSpace(reply), "\n")
	for _, marker := range []struct{ prefix, kind string }{
		{"待验收：", ChatReplyReview}, {"待验收:", ChatReplyReview}, {"Ready for review:", ChatReplyReview},
		{"需要你处理：", ChatReplyBlocked}, {"需要你处理:", ChatReplyBlocked}, {"Needs your action:", ChatReplyBlocked},
	} {
		if text, ok := strings.CutPrefix(first, marker.prefix); ok && strings.TrimSpace(text) != "" {
			return ChatReplyAttention{Kind: marker.kind, Summary: TruncateRunes(strings.Join(strings.Fields(text), " "), 112)}
		}
	}
	return ChatReplyAttention{}
}
