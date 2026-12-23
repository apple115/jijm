package claude

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Pipe runs are one or more: DeepSeek-family models emit both <｜DSML｜...> and
// the doubled <｜｜DSML｜｜...> form; the doubled form must not slip past
// detection into the chat as raw reply text.
var (
	reDSMLMarker     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+`)
	reDSMLCallsBlock = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:function_)?calls\b[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:(?:function_)?calls\s*)?>`)
	reDSMLInvoke     = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s+name\s*=\s*"([^"]+)"[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s*>`)
	reDSMLParam      = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s+name\s*=\s*"([^"]+)"([^>]*)>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s*>`)
	reDSMLAnyTag     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+[^>]*>`)
	reDSMLTrailing   = regexp.MustCompile(`(?is)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+.*$`)
)

// ContainsDSML reports whether s contains DeepSeek DSML tool-call markup
// (e.g. <｜DSML｜calls> or < | DSML | invoke ...>).
func ContainsDSML(s string) bool {
	return reDSMLMarker.MatchString(s)
}

// StripDSML removes DSML tool-call blocks and any stray or truncated DSML tags
// so raw model markup never reaches the chat UI or recent-history context.
func StripDSML(s string) string {
	if !ContainsDSML(s) {
		return strings.TrimSpace(s)
	}
	out := reDSMLCallsBlock.ReplaceAllString(s, "")
	out = reDSMLInvoke.ReplaceAllString(out, "")
	out = reDSMLAnyTag.ReplaceAllString(out, "")
	out = reDSMLTrailing.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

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
	for _, candidate := range candidates {
		if env, ok := decodeBotEnvelope(candidate); ok {
			if ContainsDSML(env.Reply) {
				env.Reply = StripDSML(env.Reply)
			}
			return env, true
		}
	}
	if ContainsDSML(trimmed) {
		return parseDSMLBotEnvelope(trimmed)
	}
	if obj := extractOutermostJSONObject(trimmed); obj != "" && obj != trimmed {
		if env, ok := decodeBotEnvelope(obj); ok {
			return env, true
		}
	}
	return BotEnvelope{Reply: trimmed}, false
}

type rawBotToolCall struct {
	Tool string          `json:"tool"`
	Name string          `json:"name"`
	Op   string          `json:"op"`
	Args json.RawMessage `json:"args"`
}

func normalizeRawBotToolCalls(rawCalls []rawBotToolCall) []BotToolCall {
	var calls []BotToolCall
	for _, c := range rawCalls {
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
		calls = append(calls, BotToolCall{Tool: name, Args: args})
	}
	return calls
}

func decodeBotToolCallArray(candidate string) ([]BotToolCall, bool) {
	trimmed := strings.TrimSpace(candidate)
	if !strings.HasPrefix(trimmed, "[") {
		return nil, false
	}
	var rawCalls []rawBotToolCall
	if err := json.Unmarshal([]byte(trimmed), &rawCalls); err != nil {
		return nil, false
	}
	calls := normalizeRawBotToolCalls(rawCalls)
	if len(calls) == 0 {
		return nil, false
	}
	return calls, true
}

func decodeSingleBotToolCall(candidate string) (BotToolCall, bool) {
	trimmed := strings.TrimSpace(candidate)
	if !strings.HasPrefix(trimmed, "{") {
		return BotToolCall{}, false
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(trimmed), &probe); err != nil {
		return BotToolCall{}, false
	}
	_, hasTool := probe["tool"]
	_, hasArgs := probe["args"]
	if !hasTool || !hasArgs {
		return BotToolCall{}, false
	}
	var rawCall rawBotToolCall
	if err := json.Unmarshal([]byte(trimmed), &rawCall); err != nil {
		return BotToolCall{}, false
	}
	calls := normalizeRawBotToolCalls([]rawBotToolCall{rawCall})
	if len(calls) == 0 {
		return BotToolCall{}, false
	}
	return calls[0], true
}

// parseDSMLBotEnvelope recovers tool calls when a model (e.g. DeepSeek) emits
// DSML markup instead of the strict JSON envelope, and always strips DSML
// markup from Reply so it never leaks to the user.
func parseDSMLBotEnvelope(raw string) (BotEnvelope, bool) {
	var calls []BotToolCall

	// 1. XML-style DSML: <｜DSML｜invoke name="..."><｜DSML｜parameter ...>...</｜DSML｜parameter></｜DSML｜invoke>
	for _, m := range reDSMLInvoke.FindAllStringSubmatch(raw, -1) {
		toolName := strings.TrimSpace(m[1])
		if toolName == "" {
			continue
		}
		calls = append(calls, BotToolCall{
			Tool: toolName,
			Args: parseDSMLInvokeArgs(m[2]),
		})
	}

	// 2. Hybrid DSML wrapping JSON array/object: <｜DSML｜calls> [{"tool":...}] </｜DSML｜>
	if len(calls) == 0 {
		for _, m := range reDSMLCallsBlock.FindAllStringSubmatch(raw, -1) {
			inner := strings.TrimSpace(m[1])
			if inner == "" {
				continue
			}
			if env, ok := decodeBotEnvelope(inner); ok && len(env.Calls) > 0 {
				calls = append(calls, env.Calls...)
				continue
			}
			if arr, ok := decodeBotToolCallArray(inner); ok {
				calls = append(calls, arr...)
				continue
			}
			if single, ok := decodeSingleBotToolCall(inner); ok {
				calls = append(calls, single)
			}
		}
	}

	reply := StripDSML(raw)
	if len(calls) > 0 {
		return BotEnvelope{Calls: calls, Reply: reply}, true
	}
	// 3. JSON envelope sitting alongside stray DSML tags (e.g. `<{"calls":[...]}<｜DSML｜...>`).
	if reply != "" {
		if env, ok := decodeBotEnvelope(reply); ok {
			return env, true
		}
		if obj := extractOutermostJSONObject(reply); obj != "" && obj != reply {
			if env, ok := decodeBotEnvelope(obj); ok {
				return env, true
			}
		}
	}
	return BotEnvelope{Reply: reply}, false
}

func parseDSMLInvokeArgs(body string) json.RawMessage {
	params := reDSMLParam.FindAllStringSubmatch(body, -1)
	if len(params) == 0 {
		return json.RawMessage(`{}`)
	}
	// Single "args" parameter carrying a JSON object directly.
	if len(params) == 1 && strings.TrimSpace(params[0][1]) == "args" {
		val := strings.TrimSpace(params[0][3])
		if strings.HasPrefix(val, "{") && json.Valid([]byte(val)) {
			return json.RawMessage(val)
		}
	}
	argsMap := make(map[string]any, len(params))
	for _, p := range params {
		name := strings.TrimSpace(p[1])
		if name == "" {
			continue
		}
		attrs := strings.ToLower(p[2])
		val := strings.TrimSpace(p[3])
		isExplicitString := strings.Contains(attrs, `string="true"`)
		if !isExplicitString && val != "" && json.Valid([]byte(val)) {
			var decoded any
			if err := json.Unmarshal([]byte(val), &decoded); err == nil {
				argsMap[name] = decoded
				continue
			}
		}
		argsMap[name] = val
	}
	if len(argsMap) == 0 {
		return json.RawMessage(`{}`)
	}
	raw, err := json.Marshal(argsMap)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func decodeBotEnvelope(candidate string) (BotEnvelope, bool) {
	if env, ok := decodeBotEnvelopeStrict(candidate); ok {
		return env, true
	}
	if repaired := escapeControlCharsInJSONStrings(candidate); repaired != candidate {
		return decodeBotEnvelopeStrict(repaired)
	}
	return BotEnvelope{}, false
}

func decodeBotEnvelopeStrict(candidate string) (BotEnvelope, bool) {
	if arr, ok := decodeBotToolCallArray(candidate); ok {
		return BotEnvelope{Calls: arr}, true
	}
	if single, ok := decodeSingleBotToolCall(candidate); ok {
		return BotEnvelope{Calls: []BotToolCall{single}}, true
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal([]byte(candidate), &probe); err != nil {
		return BotEnvelope{}, false
	}
	_, hasCalls := probe["calls"]
	_, hasReply := probe["reply"]
	_, hasImages := probe["images"]
	if !hasCalls && !hasReply && !hasImages {
		return BotEnvelope{}, false
	}

	var raw struct {
		Calls  []rawBotToolCall `json:"calls"`
		Reply  string           `json:"reply"`
		Images []string         `json:"images"`
	}
	if err := json.Unmarshal([]byte(candidate), &raw); err != nil {
		return BotEnvelope{}, false
	}

	return BotEnvelope{
		Calls:  normalizeRawBotToolCalls(raw.Calls),
		Reply:  raw.Reply,
		Images: raw.Images,
	}, true
}

// escapeControlCharsInJSONStrings escapes raw newline/carriage-return/tab bytes
// that appear inside JSON string literals, recovering envelopes where a model
// emitted literal line breaks inside a brief or reply string.
func escapeControlCharsInJSONStrings(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escaped := false
	changed := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if inString {
			if escaped {
				escaped = false
				b.WriteByte(ch)
				continue
			}
			switch ch {
			case '\\':
				escaped = true
				b.WriteByte(ch)
			case '"':
				inString = false
				b.WriteByte(ch)
			case '\n':
				b.WriteString(`\n`)
				changed = true
			case '\r':
				b.WriteString(`\r`)
				changed = true
			case '\t':
				b.WriteString(`\t`)
				changed = true
			default:
				b.WriteByte(ch)
			}
			continue
		}
		if ch == '"' {
			inString = true
		}
		b.WriteByte(ch)
	}
	if !changed {
		return s
	}
	return b.String()
}

// LooksLikeBrokenBotEnvelope reports whether raw looks like a malformed or
// truncated bot JSON envelope (e.g. `<{"calls":[{"tool":"chat_new",...`),
// so the turn loop can ask the model to retry instead of leaking raw JSON to
// the chat UI.
func LooksLikeBrokenBotEnvelope(raw string) bool {
	trimmed := strings.TrimSpace(StripDSML(raw))
	if unfenced := stripJSONFence(trimmed); unfenced != "" {
		trimmed = unfenced
	}
	trimmed = strings.TrimLeft(trimmed, "< \t\r\n")
	return strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, `"calls"`)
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
		b.WriteString("\n\nMaximum tool rounds reached. Do not issue more calls; respond now with {\"calls\":[],\"reply\":\"...\"} giving one complete final reply.")
	} else {
		b.WriteString("\n\nTool results received (the user cannot see tool calls or these results). If you need more tool calls, return {\"calls\":[...],\"reply\":\"\"} with an empty reply so you do not send extra fragmented bubbles; only fill \"reply\" when you have an important mid-run update or are ready to finish with {\"calls\":[],\"reply\":\"...\"}.")
	}
	return b.String()
}

// SynthesizeAssistantEvent builds a standard Claude stream-json assistant
// message event carrying plain markdown text, so the app layer renders bot
// replies through the exact same pipeline as chat messages.
func SynthesizeAssistantEvent(text, model string, images []string) json.RawMessage {
	payload := struct {
		Type       string   `json:"type"`
		UUID       string   `json:"uuid"`
		JijmImages []string `json:"jijm_images,omitempty"`
		Message    struct {
			ID      string `json:"id"`
			Role    string `json:"role"`
			Model   string `json:"model,omitempty"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}{Type: "assistant", JijmImages: images}
	payload.UUID = syntheticAssistantID()
	payload.Message.ID = payload.UUID
	payload.Message.Role = "assistant"
	payload.Message.Model = model
	payload.Message.Content = []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}{{Type: "text", Text: text}}
	raw, _ := json.Marshal(payload)
	return raw
}

func syntheticAssistantID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("bot-%d", time.Now().UnixNano())
	}
	return "bot-" + hex.EncodeToString(b[:])
}
