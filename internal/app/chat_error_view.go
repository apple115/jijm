package app

import (
	"encoding/json"
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	jui "jijm/internal/ui"

	"jijm/internal/i18n"
)

const errorSummaryCollapseRunes = 140

// parsedErrorNotice separates an error notice into a short scannable headline,
// an optional readable explanation, and the full raw text kept behind a fold
// when the raw payload is verbose or embeds structured JSON.
type parsedErrorNotice struct {
	title   string
	summary string
	detail  string
}

func parseErrorNotice(raw string) parsedErrorNotice {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return parsedErrorNotice{title: i18n.T("Execution error", "执行出错")}
	}

	head, rest, hasRest := splitFirstLine(raw)
	engine, subtype, hasHeader := parseEngineErrorHeader(head)

	body := raw
	if hasHeader {
		body = rest
	}

	statusCode := extractHTTPStatus(body)
	cleanBody, unwrappedJSON := extractJSONErrorMessage(body)
	if unwrappedJSON && statusCode == "" {
		statusCode = extractHTTPStatus(cleanBody)
	}

	prefix := ""
	if engine != "" {
		prefix = engine + " "
	}

	// Short manual/system interruption needs no redundant second line.
	if hasHeader && strings.EqualFold(subtype, "interrupted") && (cleanBody == "" || strings.EqualFold(cleanBody, "interrupted")) {
		return parsedErrorNotice{title: prefix + i18n.T("Interrupted", "已中断")}
	}

	var title, summary string
	if kindTitle := classifyErrorTitle(prefix, subtype, statusCode, cleanBody, body); kindTitle != "" {
		title = kindTitle
		summary = cleanBody
	} else if hasHeader {
		switch {
		case subtype == "" || subtype == "error_during_execution":
			title = prefix + i18n.T("Execution failed", "执行失败")
		default:
			title = head
		}
		summary = cleanBody
	} else if unwrappedJSON {
		if statusCode != "" {
			title = fmt.Sprintf(i18n.T("Request failed (%s)", "请求失败 (%s)"), statusCode)
		} else {
			title = i18n.T("Request failed", "请求失败")
		}
		summary = cleanBody
	} else if hasRest {
		title = head
		summary = rest
	} else {
		title = raw
	}

	// Avoid repeating identical text in both title and summary.
	if strings.EqualFold(strings.TrimSpace(summary), strings.TrimSpace(title)) {
		summary = ""
	}

	detail := ""
	if needsErrorDetail(raw, summary, unwrappedJSON) {
		detail = raw
	}

	return parsedErrorNotice{
		title:   title,
		summary: summary,
		detail:  detail,
	}
}

func splitFirstLine(text string) (head, rest string, hasRest bool) {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return strings.TrimSpace(text[:i]), strings.TrimSpace(text[i+1:]), strings.TrimSpace(text[i+1:]) != ""
	}
	return text, "", false
}

// parseEngineErrorHeader recognizes runtimeErrorText headers such as
// "Pi 错误：error_during_execution", "Claude 错误：interrupted", or "Pi 错误".
func parseEngineErrorHeader(line string) (engine, subtype string, ok bool) {
	const marker = " 错误"
	idx := strings.Index(line, marker)
	if idx <= 0 {
		return "", "", false
	}
	engine = strings.TrimSpace(line[:idx])
	after := strings.TrimSpace(line[idx+len(marker):])
	switch {
	case after == "":
		return engine, "", true
	case strings.HasPrefix(after, "："):
		return engine, strings.TrimSpace(strings.TrimPrefix(after, "：")), true
	case strings.HasPrefix(after, ":"):
		return engine, strings.TrimSpace(strings.TrimPrefix(after, ":")), true
	default:
		return "", "", false
	}
}

func extractJSONErrorMessage(body string) (string, bool) {
	start := strings.IndexByte(body, '{')
	end := strings.LastIndexByte(body, '}')
	if start < 0 || end <= start {
		return body, false
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(body[start:end+1]), &payload); err != nil {
		return body, false
	}
	msg := firstNonEmptyJSONString(payload, "message", "detail")
	if msg == "" {
		if nested, ok := payload["error"].(map[string]any); ok {
			msg = firstNonEmptyJSONString(nested, "message", "detail")
		} else if s, ok := payload["error"].(string); ok {
			msg = strings.TrimSpace(s)
		}
	}
	if msg == "" {
		return body, false
	}
	return msg, true
}

func firstNonEmptyJSONString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok {
			if s := strings.TrimSpace(v); s != "" {
				return s
			}
		}
	}
	return ""
}

func extractHTTPStatus(text string) string {
	for _, code := range []string{"429", "401", "403", "500", "502", "503", "504"} {
		if hasStatusCodeToken(text, code) {
			return code
		}
	}
	return ""
}

func hasStatusCodeToken(text, code string) bool {
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], code)
		if j < 0 {
			return false
		}
		pos := i + j
		beforeOK := pos == 0 || !isASCIIAlphaNum(text[pos-1])
		afterPos := pos + len(code)
		afterOK := afterPos == len(text) || !isASCIIAlphaNum(text[afterPos])
		if beforeOK && afterOK {
			return true
		}
		i = pos + len(code)
	}
	return false
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func classifyErrorTitle(prefix, subtype, statusCode, cleanBody, rawBody string) string {
	lower := strings.ToLower(subtype + "\n" + cleanBody + "\n" + rawBody)
	switch {
	case statusCode == "429" || strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "rate limit") || strings.Contains(lower, "usage limit"):
		if statusCode == "429" {
			return prefix + i18n.T("Rate limited (429)", "请求受限 (429)")
		}
		return prefix + i18n.T("Rate limited", "请求受限")
	case statusCode == "401" || statusCode == "403" || strings.Contains(lower, "unauthorized") || strings.Contains(lower, "invalid_api_key") || strings.Contains(lower, "invalid api key") || strings.Contains(lower, "authentication"):
		if statusCode != "" {
			return fmt.Sprintf(i18n.T("%sAuthentication failed (%s)", "%s认证失败 (%s)"), prefix, statusCode)
		}
		return prefix + i18n.T("Authentication failed", "认证失败")
	case strings.Contains(lower, "unexpected eof") || strings.Contains(lower, "connection lost") || strings.Contains(lower, "connection reset") || strings.Contains(lower, "econnreset") || strings.Contains(lower, "broken pipe"):
		return prefix + i18n.T("Connection lost", "连接中断")
	case strings.Contains(lower, "timed out") || strings.Contains(lower, "timeout") || strings.Contains(lower, "deadline exceeded"):
		return prefix + i18n.T("Request timed out", "请求超时")
	case statusCode == "500" || statusCode == "502" || statusCode == "503" || statusCode == "504" || strings.Contains(lower, "overloaded") || strings.Contains(lower, "service unavailable"):
		if statusCode != "" {
			return fmt.Sprintf(i18n.T("%sService temporarily unavailable (%s)", "%s服务暂时不可用 (%s)"), prefix, statusCode)
		}
		return prefix + i18n.T("Service temporarily unavailable", "服务暂时不可用")
	case strings.EqualFold(subtype, "error_max_turns"):
		return prefix + i18n.T("Maximum turns reached", "已达最大轮次")
	default:
		return ""
	}
}

func needsErrorDetail(raw, summary string, unwrappedJSON bool) bool {
	if unwrappedJSON {
		return true
	}
	if strings.Count(raw, "\n") >= 2 {
		return true
	}
	return len([]rune(summary)) > errorSummaryCollapseRunes
}

// errorNoticeMessage anchors a turn error on the transcript's left reading
// axis behind a quiet crimson vertical rule, matching machineGuide's paper
// aesthetic while keeping verbose or JSON error payloads one click away.
func (a *App) errorNoticeMessage(item ChatItem) {
	c := ui.Current()
	t := c.Theme()
	parsed := parseErrorNotice(item.Text)
	key := item.ID
	if key == "" {
		key = item.Text
	}
	foldKey := "err:" + key
	var open *ui.Signal[bool]
	if parsed.detail != "" {
		open = a.foldSignal(foldKey, toolFoldError)
	}

	ui.Column().Label("error notice "+key).Style(
		s.Width(s.Fill),
		s.Padding(jui.SpaceTight, 0, jui.SpaceTight, jui.ChatGuideInset),
		s.BorderWidth(0, 0, 0, jui.ChatGuideWidth),
		s.BorderColor(jui.ChatErrorGuideColor(t)),
		s.Gap(jui.Space4),
	).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(jui.Space8)).Children(func() {
			ui.Text(parsed.title).Style(
				s.FontSize(textSize(textInterface, 0)),
				s.FontWeight(s.Medium),
				s.TextColor(s.Palette.Danger),
				s.MinWidth(0),
				s.Shrink(1),
			).Selectable()
			if open != nil {
				ui.Spacer()
				toggle := ui.ButtonBase().Key("error-detail:"+foldKey).Label("error detail "+key).Style(
					s.Gap(jui.Space4),
					s.Padding(jui.SpaceTight, jui.Space8),
					s.Radius(jui.RadiusXS),
					s.Align(s.Center),
					s.Cursor(s.CursorPointer),
					s.NoShrink(true),
					s.Hover(s.Background(s.Palette.SurfaceHover)),
				).Tooltip(func() string {
					if open.Get() {
						return i18n.T("Hide raw error", "收起原始错误")
					}
					return i18n.T("View full raw error", "查看完整原始错误")
				})
				toggle.Children(func() {
					ui.Dynamic(func() {
						label := i18n.T("Details", "详情")
						if open.Get() {
							label = i18n.T("Collapse", "收起")
						}
						ui.Text(label).Style(
							s.FontSize(textSize(textInterface, -1)),
							s.TextColor(s.Palette.TextMuted),
							s.SingleLine(true),
						)
					})
					ui.Icon(jui.IconDown).Style(
						s.FontSize(9),
						s.TextColor(jui.InkTertiaryColor(t)),
						s.NoShrink(true),
						s.Rotate(func() float32 { return chatDisclosureAngle(open.Get()) }),
					)
				})
				toggle.OnClick(func() {
					next := !open.Peek()
					open.Set(next)
					a.toolFoldChanged(foldKey, toolFoldError, next)
					if !next {
						a.holdChatList = true
					}
					a.publishUI()
				})
			}
		})

		if parsed.summary != "" {
			attrs := []s.Attr{
				s.Width(s.Fill),
				s.FontSize(textSize(textInterface, -0.5)),
				s.TextColor(s.Palette.TextMuted),
			}
			if open != nil {
				attrs = append(attrs, s.MaxLines(2))
			}
			ui.Text(parsed.summary).Style(attrs...).Selectable()
		}

		if open != nil {
			ui.Dynamic(func() {
				if !open.Get() {
					return
				}
				ui.Column().Label("error raw "+key).Style(
					s.Width(s.Fill),
					s.Margin(4, 0, 0, 0),
					s.Padding(jui.Space8, jui.Space12),
					s.Radius(jui.RadiusSM),
					s.Background(s.Palette.Surface),
					s.BorderWidth(0.5),
					s.BorderColor(s.Palette.Border),
					s.Gap(jui.Space8),
				).Children(func() {
					ui.Text(parsed.detail).Style(
						s.Width(s.Fill),
						s.Font("monospace"),
						s.FontSize(textSize(textCode, -1)),
						s.TextColor(s.Palette.TextMuted),
					).Selectable()
					ui.Row().Style(s.Width(s.Fill), s.Justify(s.End)).Children(func() {
						copyBtn := ui.ButtonBase().Key("error-copy:"+foldKey).Label("copy error "+key).Style(
							s.Gap(jui.Space4),
							s.Padding(jui.SpaceTight, jui.Space8),
							s.Radius(jui.RadiusXS),
							s.Align(s.Center),
							s.Cursor(s.CursorPointer),
							s.Hover(s.Background(s.Palette.SurfaceHover)),
						).Tooltip(i18n.T("Copy full error details", "复制完整错误信息"))
						copyBtn.Children(func() {
							ui.Icon(jui.IconClipboard).Style(s.FontSize(11), s.TextColor(s.Palette.TextMuted), s.NoShrink(true))
							ui.Text(i18n.T("Copy", "复制")).Style(s.FontSize(textSize(textInterface, -1)), s.TextColor(s.Palette.TextMuted), s.SingleLine(true))
						})
						copyBtn.OnClick(func() {
							c.WriteClipboard(item.Text)
						})
					})
				})
			})
		}
	})
}
