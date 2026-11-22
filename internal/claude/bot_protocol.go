package claude

import (
	"encoding/json"
	"fmt"
	"strings"
)

// MaxBotToolRounds caps how many consecutive tool-call rounds one bot turn may
// run before the model is forced to produce a final reply.
const MaxBotToolRounds = 12

// BotToolCall is one tool invocation requested by the bot inside its JSON
// envelope: {"tool": "project_board", "args": {...}}.
type BotToolCall struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

// BotEnvelope is the structured JSON response emitted by an isolated bot
// process (modeled after brain.ts: {"calls":[...],"reply":"..."}).
type BotEnvelope struct {
	Calls  []BotToolCall `json:"calls,omitempty"`
	Reply  string        `json:"reply,omitempty"`
	Images []string      `json:"images,omitempty"`
}

// BotToolCallResult is the host's answer to one BotToolCall, fed back to the
// bot process as the next user message in the tool loop.
type BotToolCallResult struct {
	Tool    string          `json:"tool"`
	OK      bool            `json:"ok"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

// ParseBotEnvelope parses the model's JSON response {"calls":[...],"reply":"..."}.
// It strips optional markdown code fences and falls back to extracting the
// outermost JSON object when the model wraps JSON in brief prose. If no valid
// envelope can be parsed, ok is false and Reply contains the trimmed raw text
// so a plain-text answer still reaches the user cleanly.
func ParseBotEnvelope(raw string) (BotEnvelope, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return BotEnvelope{}, false
	}

	candidates := []string{trimmed}
	if unfenced := stripJSONFence(trimmed); unfenced != "" && unfenced != trimmed {
		candidates = append(candidates, unfenced)
	}
	if obj := extractOutermostJSONObject(trimmed); obj != "" && obj != trimmed {
		candidates = append(candidates, obj)
	}

	for _, candidate := range candidates {
		if env, ok := decodeBotEnvelope(candidate); ok {
			return env, true
		}
	}
	return BotEnvelope{Reply: trimmed}, false
}

func decodeBotEnvelope(candidate string) (BotEnvelope, bool) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(candidate), &probe); err != nil {
		return BotEnvelope{}, false
	}
	_, hasCalls := probe["calls"]
	_, hasReply := probe["reply"]
	if !hasCalls && !hasReply {
		return BotEnvelope{}, false
	}

	var raw struct {
		Calls []struct {
			Tool string          `json:"tool"`
			Name string          `json:"name"`
			Op   string          `json:"op"`
			Args json.RawMessage `json:"args"`
		} `json:"calls"`
		Reply  string   `json:"reply"`
		Images []string `json:"images"`
	}
	if err := json.Unmarshal([]byte(candidate), &raw); err != nil {
		return BotEnvelope{}, false
	}

	env := BotEnvelope{Reply: raw.Reply, Images: raw.Images}
	for _, c := range raw.Calls {
		name := strings.TrimSpace(c.Tool)
		if name == "" {
			name = strings.TrimSpace(c.Name)
		}
		if name == "" {
			name = strings.TrimSpace(c.Op)
		}
		if name == "" {
			continue
		}
		args := c.Args
		if len(bytesTrimSpace(args)) == 0 || string(bytesTrimSpace(args)) == "null" {
			args = json.RawMessage(`{}`)
		}
		env.Calls = append(env.Calls, BotToolCall{Tool: name, Args: args})
	}
	return env, true
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

func stripJSONFence(s string) string {
	start := strings.Index(s, "```")
	if start < 0 {
		return ""
	}
	rest := s[start+3:]
	nl := strings.IndexByte(rest, '\n')
	if nl < 0 {
		return ""
	}
	body := rest[nl+1:]
	end := strings.LastIndex(body, "```")
	if end < 0 {
		return ""
	}
	return strings.TrimSpace(body[:end])
}

func extractOutermostJSONObject(s string) string {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return ""
	}
	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inString = false
			}
			continue
		}
		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1]
			}
		}
	}
	return ""
}

// FormatBotToolResults formats one round's tool outputs as the next user
// message fed back into the isolated bot CLI process.
func FormatBotToolResults(results []BotToolCallResult, finalRound bool) string {
	raw, err := json.Marshal(results)
	if err != nil {
		raw = []byte(fmt.Sprintf(`[{"ok":false,"error":%q}]`, err.Error()))
	}
	var b strings.Builder
	b.WriteString("Tool results (JSON):\n")
	b.Write(raw)
	if finalRound {
		b.WriteString("\n\nMaximum tool rounds reached. Do not issue more calls; respond now with {\"calls\":[],\"reply\":\"...\"}.")
	} else {
		b.WriteString("\n\nContinue with the JSON protocol: return {\"calls\":[...],\"reply\":\"...\"}.")
	}
	return b.String()
}

// SynthesizeAssistantEvent builds a standard Claude stream-json assistant
// message event carrying plain markdown text, so the app layer renders bot
// replies through the exact same pipeline as chat messages.
func SynthesizeAssistantEvent(text, model string, images []string) json.RawMessage {
	payload := struct {
		Type       string   `json:"type"`
		JijmImages []string `json:"jijm_images,omitempty"`
		Message    struct {
			Role    string `json:"role"`
			Model   string `json:"model,omitempty"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}{Type: "assistant", JijmImages: images}
	payload.Message.Role = "assistant"
	payload.Message.Model = model
	payload.Message.Content = []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{{Type: "text", Text: text}}
	raw, _ := json.Marshal(payload)
	return raw
}
