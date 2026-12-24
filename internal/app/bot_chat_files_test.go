package app

import (
	"strings"
)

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
