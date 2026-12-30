package hostcore

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode"

	"jijm/internal/core"
	"jijm/internal/fileutil"
)

func (r *ChatRuntime) promptWithAttachments(c *runtimeSession, text string, attachments []core.ChatAttachment) (string, error) {
	if len(attachments) == 0 {
		return text, nil
	}
	if r == nil || r.cfg.Docs == nil || c == nil {
		return "", fmt.Errorf("附件存储不可用")
	}
	_, cwd := r.prompt(c.meta)
	if strings.TrimSpace(cwd) == "" {
		cwd = strings.TrimSpace(r.cfg.Cwd)
	}
	if strings.TrimSpace(cwd) == "" {
		return "", fmt.Errorf("无法确定附件保存目录")
	}
	if r.cfg.StageAttachment != nil {
		var stagedPrompt strings.Builder
		stagedPrompt.WriteString(text)
		if strings.TrimSpace(text) != "" {
			stagedPrompt.WriteString("\n\n")
		}
		stagedPrompt.WriteString("以下附件已保存在本机，请直接使用文件工具读取：\n")
		allHandled := true
		for _, attachment := range attachments {
			if attachment.BlobID == "" {
				return "", fmt.Errorf("附件 %s 缺少存储地址", attachment.Name)
			}
			name := sanitizeAttachmentName(attachment.Name)
			tmpDir, err := os.MkdirTemp("", "jijm-stage-")
			if err != nil {
				return "", fmt.Errorf("准备附件 %s 失败：%w", name, err)
			}
			tmpPath := filepath.Join(tmpDir, name)
			matErr := r.cfg.Docs.MaterializeBlob(attachment.BlobID, tmpPath)
			var data []byte
			if matErr == nil {
				data, matErr = os.ReadFile(tmpPath)
			}
			_ = os.RemoveAll(tmpDir)
			if matErr != nil {
				return "", fmt.Errorf("读取附件 %s 失败：%w", name, matErr)
			}
			dest, handled, err := r.cfg.StageAttachment(r.ctx, cwd, attachment.BlobID, name, data)
			if !handled {
				allHandled = false
				break
			}
			if err != nil {
				return "", fmt.Errorf("保存附件 %s 失败：%w", name, err)
			}
			mediaType := strings.TrimSpace(attachment.MediaType)
			if mediaType == "" {
				mediaType = "application/octet-stream"
			}
			fmt.Fprintf(&stagedPrompt, "- %s (%s, %d bytes)\n", dest, mediaType, attachment.Size)
		}
		if allHandled {
			return stagedPrompt.String(), nil
		}
	}
	root, err := filepath.Abs(cwd)
	if err != nil {
		return "", fmt.Errorf("无法确定附件保存目录：%w", err)
	}
	dir, err := fileutil.PrepareAttachmentDirectory(root, safeAttachmentSegment(c.meta.ID))
	if err != nil {
		return "", fmt.Errorf("无法创建附件目录：%w", err)
	}
	var prompt strings.Builder
	prompt.WriteString(text)
	if strings.TrimSpace(text) != "" {
		prompt.WriteString("\n\n")
	}
	prompt.WriteString("以下附件已保存在本机，请直接使用文件工具读取：\n")
	for _, attachment := range attachments {
		if attachment.BlobID == "" {
			return "", fmt.Errorf("附件 %s 缺少存储地址", attachment.Name)
		}
		name := sanitizeAttachmentName(attachment.Name)
		dest := filepath.Join(dir, attachmentBlobPrefix(attachment.BlobID)+"-"+name)
		if err := r.cfg.Docs.MaterializeBlob(attachment.BlobID, dest); err != nil {
			return "", fmt.Errorf("保存附件 %s 失败：%w", name, err)
		}
		mediaType := strings.TrimSpace(attachment.MediaType)
		if mediaType == "" {
			mediaType = "application/octet-stream"
		}
		fmt.Fprintf(&prompt, "- %s (%s, %d bytes)\n", dest, mediaType, attachment.Size)
	}
	return prompt.String(), nil
}

func safeAttachmentSegment(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "chat"
	}
	var b strings.Builder
	for _, r := range raw {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" {
		return "chat"
	}
	return out
}

func attachmentBlobPrefix(id string) string {
	if len(id) >= 12 {
		return id[:12]
	}
	return "blob"
}

func sanitizeAttachmentName(raw string) string {
	raw = strings.ReplaceAll(raw, "\\", "/")
	name := filepath.Base(raw)
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '/' || r == '\\' {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	name = strings.Trim(name, ".")
	if name == "" {
		return "attachment"
	}
	runes := []rune(name)
	if len(runes) > 80 {
		ext := filepath.Ext(name)
		extRunes := []rune(ext)
		if len(extRunes) >= len(runes) || len(extRunes) > 16 {
			extRunes = nil
		}
		keep := 80 - len(extRunes)
		if keep < 1 {
			keep = 80
			extRunes = nil
		}
		name = string(runes[:keep]) + string(extRunes)
	}
	return name
}
