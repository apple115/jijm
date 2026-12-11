package chatengine

import (
	"encoding/json"
	"fmt"
	"strings"

	"jijm/internal/claude"
)

type ClaudeEvents struct {
	parser *claude.StreamParser
}

func (c *ClaudeEvents) Translate(m claude.Message) []Event {
	if c.parser == nil {
		c.parser = &claude.StreamParser{}
	}
	var events []Event
	var structured json.RawMessage
	for _, fact := range c.parser.Parse(m) {
		switch fact.Kind {
		case claude.StreamSessionReady:
			if !fact.EngineSession {
				events = append(events, Event{Kind: SessionReady, SessionID: fact.SessionID})
			}
		case claude.StreamTurnEnd:
			c.parser.ClearCurrent()
			status := Completed
			if fact.IsError {
				status = Failed
			}
			events = append(events, Event{Kind: TurnEnd, Status: status, SessionID: fact.SessionID, Error: strings.Join(fact.Errors, "\n")})
		case claude.StreamTextDelta:
			events = append(events, Event{Kind: TextDelta, ReplyID: claudeReplyID(fact.MessageID, "", fact.Index), Text: fact.Text, Subagent: subagentOf(fact)})
		case claude.StreamTextFlush:
			events = append(events, Event{Kind: TextFlush, ReplyID: claudeReplyID(fact.MessageID, "", fact.Index), Subagent: subagentOf(fact)})
		case claude.StreamTextFinal:
			replyID := claudeReplyID(fact.MessageID, fact.UUID, fact.BlockIndex)
			if fact.Compact {
				replyID = claudeReplyID("", fact.UUID, 0)
			}
			events = append(events, Event{Kind: TextFinal, ReplyID: replyID, Text: fact.Text, Subagent: subagentOf(fact)})
		case claude.StreamToolStart:
			events = append(events, Event{Kind: ToolStart, ToolID: fact.ToolID, ToolName: fact.ToolName, Data: fact.Data, Subagent: subagentOf(fact)})
		case claude.StreamToolEnd:
			status := Completed
			if fact.IsError {
				status = Failed
			}
			structured = fact.Structured
			events = append(events, Event{Kind: ToolEnd, ToolID: fact.ToolID, Data: fact.Data, Status: status})
		}
	}
	if len(events) == 1 && events[0].Kind == ToolEnd {
		events[0].Structured = structured
	}
	return events
}

func subagentOf(fact claude.StreamFact) bool {
	return fact.IsSidechain || fact.Parent != ""
}

func claudeReplyID(messageID, uuid string, index int) string {
	if messageID != "" {
		return fmt.Sprintf("as:%s:b%d", messageID, index)
	}
	return fmt.Sprintf("as:%s:%d", uuid, index)
}
