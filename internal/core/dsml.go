package core

import (
	"regexp"
	"strings"
)

// Pipe runs are one or more: DeepSeek-family models emit both <｜DSML｜...> and
// the doubled <｜｜DSML｜｜...> form; the doubled form must not slip past
// detection into the chat as raw reply text.
var (
	ReDSMLMarker     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+`)
	ReDSMLCallsBlock = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:function_)?calls\b[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:(?:function_)?calls\s*)?>`)
	ReDSMLInvoke     = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s+name\s*=\s*"([^"]+)"[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s*>`)
	ReDSMLParam      = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s+name\s*=\s*"([^"]+)"([^>]*)>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s*>`)
	ReDSMLAnyTag     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+[^>]*>`)
	ReDSMLTrailing   = regexp.MustCompile(`(?is)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+.*$`)
)

// ContainsDSML reports whether s contains DeepSeek DSML tool-call markup
// (e.g. <｜DSML｜calls> or < | DSML | invoke ...>).
func ContainsDSML(s string) bool {
	return ReDSMLMarker.MatchString(s)
}

// StripDSML removes DSML tool-call blocks and any stray or truncated DSML tags
// so raw model markup never reaches the chat UI or recent-history context.
func StripDSML(s string) string {
	if !ContainsDSML(s) {
		return strings.TrimSpace(s)
	}
	out := ReDSMLCallsBlock.ReplaceAllString(s, "")
	out = ReDSMLInvoke.ReplaceAllString(out, "")
	out = ReDSMLAnyTag.ReplaceAllString(out, "")
	out = ReDSMLTrailing.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}
