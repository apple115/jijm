package claude

import "encoding/json"

const ContextUsageRequestPrefix = "jijm-context-"

type ContextUsage struct {
	UsedTokens       int                      `json:"totalTokens"`
	MaxTokens        int                      `json:"maxTokens"`
	Categories       []ContextCategory        `json:"categories"`
	MessageBreakdown *ContextMessageBreakdown `json:"messageBreakdown,omitempty"`
	APIUsage         *ContextAPIUsage         `json:"apiUsage,omitempty"`
}

type ContextCategory struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Tokens int    `json:"tokens"`
}

type ContextMessageBreakdown struct {
	ToolResults int `json:"toolResultTokens"`
	Attachments int `json:"attachmentTokens"`
}

type ContextAPIUsage struct {
	Input         int `json:"input_tokens"`
	CacheRead     int `json:"cache_read_input_tokens"`
	CacheCreation int `json:"cache_creation_input_tokens"`
}

type contextUsageResponse struct {
	RequestID string          `json:"request_id"`
	Subtype   string          `json:"subtype"`
	Payload   json.RawMessage `json:"response"`
}

func DecodeContextUsage(raw json.RawMessage) (string, *ContextUsage) {
	var frame struct {
		Response contextUsageResponse `json:"response"`
	}
	if json.Unmarshal(raw, &frame) != nil {
		return "", nil
	}
	var usage *ContextUsage
	if frame.Response.Subtype == "success" {
		_ = json.Unmarshal(frame.Response.Payload, &usage)
	}
	return frame.Response.RequestID, usage
}

func (s *ClaudeModel) requestContextUsage(id string) error {
	frame, err := json.Marshal(map[string]any{
		"type": "control_request", "request_id": id,
		"request": map[string]string{"subtype": "get_context_usage"},
	})
	if err != nil {
		return err
	}
	return s.writeStreamFrame(frame)
}
