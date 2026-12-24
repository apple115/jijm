package core

import (
	"regexp"
	"strings"
)

var (
	ReDSMLMarker     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+`)
	ReDSMLCallsBlock = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:function_)?calls\b[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*(?:(?:function_)?calls\s*)?>`)
	ReDSMLInvoke     = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s+name\s*=\s*"([^"]+)"[^>]*>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*invoke\s*>`)
	ReDSMLParam      = regexp.MustCompile(`(?is)<\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s+name\s*=\s*"([^"]+)"([^>]*)>(.*?)<\s*/\s*[|｜]+\s*DSML\s*[|｜]+\s*parameter\s*>`)
	ReDSMLAnyTag     = regexp.MustCompile(`(?i)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+[^>]*>`)
	ReDSMLTrailing   = regexp.MustCompile(`(?is)<\s*/?\s*[|｜]+\s*DSML\s*[|｜]+.*$`)
)

func ContainsDSML(s string) bool {
	return ReDSMLMarker.MatchString(s)
}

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
