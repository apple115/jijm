package app

import (
	"strings"
)

// botFileText is the shape that used to grow a file list under a bot bubble:
// inline code naming a branch, a version and an app bundle. None of the three
// is a document the person can open, so a bot row draws no file lines for it.
const botFileText = "分支 `origin/master`，版本 `v0.1.1-preview.2`，路径 `/Applications/jijm.app`。"

func fileRowLabels(texts []string) []string {
	var out []string
	for _, text := range texts {
		if strings.HasPrefix(text, "chat file ") {
			out = append(out, text)
		}
	}
	return out
}
