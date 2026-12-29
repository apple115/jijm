package claude

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"jijm/internal/core"
	"regexp"
	"strings"
	"time"
)

var ContainsDSML = core.ContainsDSML

var StripDSML = core.StripDSML

var (
	reDSMLMarker     = core.ReDSMLMarker
	reDSMLCallsBlock = core.ReDSMLCallsBlock
	reDSMLInvoke     = core.ReDSMLInvoke
	reDSMLParam      = core.ReDSMLParam
	reDSMLAnyTag     = core.ReDSMLAnyTag
	reDSMLTrailing   = core.ReDSMLTrailing
)

const MaxBotToolRounds = 12

type BotToolCall struct {
	Tool string          `json:"tool"`
	Args json.RawMessage `json:"args,omitempty"`
}

type BotEnvelope struct {
	Calls    []BotToolCall `json:"calls,omitempty"`
	Reply    string        `json:"reply,omitempty"`
	Images   []string      `json:"images,omitempty"`
	Silence  string        `json:"silence,omitempty"`
	HoldNote string        `json:"hold_note,omitempty"`
}

type BotToolCallResult struct {
	Tool    string          `json:"tool"`
	OK      bool            `json:"ok"`
	Payload json.RawMessage `json:"payload,omitempty"`
	Error   string          `json:"error,omitempty"`
}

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
	if env, ok := decodeEmbeddedBotEnvelope(trimmed); ok {
		return env, true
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

func parseDSMLBotEnvelope(raw string) (BotEnvelope, bool) {
	var calls []BotToolCall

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

	if reply != "" {
		if env, ok := decodeBotEnvelope(reply); ok {
			return env, true
		}
		if env, ok := decodeEmbeddedBotEnvelope(reply); ok {
			return env, true
		}
	}
	return BotEnvelope{Reply: reply}, false
}

func parseDSMLInvokeArgs(body string) json.RawMessage {
	params := reDSMLParam.FindAllStringSubmatch(body, -1)
	if len(params) == 0 {
		return json.RawMessage(`{}`)
	}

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

type rawBotEnvelope struct {
	Calls    []rawBotToolCall `json:"calls"`
	Reply    string           `json:"reply"`
	Images   []string         `json:"images"`
	Silence  string           `json:"silence"`
	HoldNote string           `json:"hold_note"`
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
	_, hasSilence := probe["silence"]
	if !hasCalls && !hasReply && !hasImages && !hasSilence {
		return BotEnvelope{}, false
	}

	var raw rawBotEnvelope
	if err := json.Unmarshal([]byte(candidate), &raw); err != nil {
		return BotEnvelope{}, false
	}

	return BotEnvelope{
		Calls:    normalizeRawBotToolCalls(raw.Calls),
		Reply:    raw.Reply,
		Images:   raw.Images,
		Silence:  strings.TrimSpace(raw.Silence),
		HoldNote: strings.TrimSpace(raw.HoldNote),
	}, true
}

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

var (
	reBrokenEnvelopeCalls = regexp.MustCompile(`\{\s*"calls"\s*:\s*\[`)
	reBrokenEnvelopeTool  = regexp.MustCompile(`\{\s*"(?:tool|name|op)"\s*:\s*"[^"]+"\s*,\s*"args"\s*:`)
	reBrokenEnvelopeStart = regexp.MustCompile(`^\{\s*"(?:calls|reply|silence)"\s*:`)
)

func brokenBotEnvelopeStart(trimmed string) int {
	if loc := reBrokenEnvelopeCalls.FindStringIndex(trimmed); loc != nil {
		return loc[0]
	}
	if loc := reBrokenEnvelopeTool.FindStringIndex(trimmed); loc != nil {
		return loc[0]
	}
	if loc := reBrokenEnvelopeStart.FindStringIndex(trimmed); loc != nil {
		return loc[0]
	}
	return -1
}

func LooksLikeBrokenBotEnvelope(raw string) bool {
	trimmed := strings.TrimSpace(StripDSML(raw))
	if unfenced := stripJSONFence(trimmed); unfenced != "" {
		trimmed = unfenced
	}
	trimmed = strings.TrimLeft(trimmed, "< \t\r\n")
	return brokenBotEnvelopeStart(trimmed) >= 0
}

func botEnvelopeParseError(raw string) string {
	trimmed := strings.TrimSpace(StripDSML(raw))
	if unfenced := stripJSONFence(trimmed); unfenced != "" {
		trimmed = unfenced
	}
	trimmed = strings.TrimLeft(trimmed, "< \t\r\n")
	start := brokenBotEnvelopeStart(trimmed)
	if start < 0 {
		return ""
	}
	var reasons []string
	if start > 0 {
		reasons = append(reasons, "prose before JSON")
	}
	candidate := strings.TrimSpace(trimmed[start:])
	if idx := strings.LastIndex(candidate, "```"); idx > 0 {
		candidate = strings.TrimSpace(candidate[:idx])
	}
	candidate = escapeControlCharsInJSONStrings(candidate)
	var env rawBotEnvelope
	if err := json.Unmarshal([]byte(candidate), &env); err != nil {
		reasons = append(reasons, err.Error())
	} else {
		reasons = append(reasons, "unexpected envelope shape")
	}
	return strings.Join(reasons, "; ")
}

func botFormatRetryMessage(raw string) string {
	if LooksLikeBrokenBotEnvelope(raw) {
		reason := botEnvelopeParseError(raw)
		if reason != "" {
			return fmt.Sprintf(
				"Invalid JSON envelope (%s). Return ONLY a single valid JSON object {\"calls\":[...],\"reply\":\"...\"} with NO prose before or after it. Properly escape all double quotes (\\\") and backslashes (\\\\) inside string values; do not paste raw unescaped JSON logs into \"brief\" (chat_new already forwards the user's message verbatim).",
				reason,
			)
		}
		return "Invalid JSON envelope. Return ONLY a single valid JSON object {\"calls\":[...],\"reply\":\"...\"} with NO prose before or after it. Properly escape all double quotes (\\\") and backslashes (\\\\) inside string values."
	}
	return "Invalid output format: do NOT use DSML or XML tool-call tags. Return ONLY a single valid JSON object: {\"calls\":[...],\"reply\":\"...\"}."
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

func decodeEmbeddedBotEnvelope(s string) (BotEnvelope, bool) {
	const maxStarts = 32
	offset := 0
	for attempts := 0; offset < len(s) && attempts < maxStarts; attempts++ {
		rel := strings.IndexByte(s[offset:], '{')
		if rel < 0 {
			return BotEnvelope{}, false
		}
		start := offset + rel
		obj, end, ok := scanJSONObject(s, start)
		if ok {
			if obj != s {
				if env, decoded := decodeBotEnvelope(obj); decoded {
					if ContainsDSML(env.Reply) {
						env.Reply = StripDSML(env.Reply)
					}
					return env, true
				}
			}
			offset = end
			continue
		}
		offset = start + 1
	}
	return BotEnvelope{}, false
}

func scanJSONObject(s string, start int) (string, int, bool) {
	if start < 0 || start >= len(s) || s[start] != '{' {
		return "", start, false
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
				return s[start : i+1], i + 1, true
			}
		}
	}
	return "", start, false
}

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
