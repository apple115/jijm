package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"jijm/internal/claude"
	"jijm/internal/core/bottools"
)

func botReplyImageTextForMessage(m claude.Message) string {
	if m.Type != "event" || len(m.Event) == 0 || !bytes.Contains(m.Event, []byte(`"jijm_images"`)) {
		return ""
	}
	var payload struct {
		JijmImages []string `json:"jijm_images"`
	}
	if err := json.Unmarshal(m.Event, &payload); err != nil || len(payload.JijmImages) == 0 {
		return ""
	}
	return botReplyImageText(payload.JijmImages)
}

func botReplyImageText(raw []string) string {
	paths, err := normalizeBotImagePaths(raw)
	if err != nil {
		reason := strings.TrimPrefix(err.Error(), bottools.ErrPolicy.Error()+": ")
		return "\n\n（图片未能附加：" + reason + "）"
	}
	var out strings.Builder
	var rejected []string
	total := 0
	for i, path := range paths {
		img, reason := botImageFile(path)
		if reason == "" && total+len(img.Data) > maxImagesBytes {
			reason = fmt.Sprintf("over the %d MB total limit", maxImagesBytes>>20)
		}
		if reason != "" {
			rejected = append(rejected, fmt.Sprintf("images[%d] %s: %s", i, path, reason))
			continue
		}
		total += len(img.Data)
		out.WriteString("\n\n![")
		out.WriteString(botReplyImageAlt(path))
		out.WriteString("](<")
		out.WriteString(path)
		out.WriteString(">)")
	}
	if len(rejected) > 0 {
		fmt.Fprintf(&out, "\n\n（%d 张图片未能附加：%s）", len(rejected), strings.Join(rejected, "；"))
	}
	return out.String()
}

func botReplyImageAlt(path string) string {
	alt := filepath.Base(path)
	alt = strings.NewReplacer("[", "_", "]", "_", "(", "_", ")", "_", "\n", " ").Replace(alt)
	if strings.TrimSpace(alt) == "" {
		return "image"
	}
	return alt
}
