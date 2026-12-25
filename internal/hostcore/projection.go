package hostcore

import (
	"bytes"
	"encoding/json"
	"maps"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

const (
	ChatItemLimit    = 200
	chatTextLimit    = 16 << 10
	toolSummaryLimit = 2 << 10
)

type assistantImageSource struct {
	index int
	root  string
	text  string
}

func CaptureChat(version uint64, items []core.ChatItem, fallbackOrigin func() core.ChatFileOrigin) (model.ChatSnapshot, func([]model.ChatItem)) {
	start := max(0, len(items)-ChatItemLimit)
	snapshot := model.ChatSnapshot{
		Version:   version,
		Items:     make([]model.ChatItem, 0, len(items)-start),
		Truncated: start > 0,
	}
	var images []assistantImageSource
	for i, item := range items[start:] {
		snapshot.Items = append(snapshot.Items, projectChatItem(item))
		if item.Kind != core.ChatAssistant || (!strings.Contains(item.Text, "![") && !strings.Contains(item.Text, "/")) {
			continue
		}
		origin := item.FileOrigin
		if origin.ChatID == "" && origin.Err == "" && fallbackOrigin != nil {
			origin = fallbackOrigin()
		}
		if origin.Err == "" && origin.Target.On == "" {
			images = append(images, assistantImageSource{index: i, root: origin.Target.Root, text: item.Text})
		}
	}
	if len(images) == 0 {
		return snapshot, nil
	}
	return snapshot, func(rows []model.ChatItem) {
		for _, source := range images {
			rows[source.index].Images = assistantImageRefs(source.text, source.root)
		}
	}
}

func projectToolInput(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	return append(json.RawMessage(nil), trimmed...)
}

func projectToolFiles(files []core.ChatFileRef) []model.ChatFileRef {
	var out []model.ChatFileRef
	for _, ref := range files {
		if !ref.Tool || ref.Dir || (!ref.Counted && ref.Patch == "" && ref.BeforeSnapshot == "" && ref.AfterSnapshot == "") {
			continue
		}
		beforeText, afterText := ref.BeforeText, ref.AfterText
		if ref.BeforeSnapshot != "" && ref.AfterSnapshot != "" {
			beforeText, afterText = "", ""
		}
		out = append(out, model.ChatFileRef{
			Path:           ref.Path,
			Dir:            ref.Dir,
			Line:           ref.Line,
			Tool:           ref.Tool,
			Counted:        ref.Counted,
			Added:          ref.Added,
			Deleted:        ref.Deleted,
			Patch:          ref.Patch,
			BeforeSnapshot: ref.BeforeSnapshot,
			AfterSnapshot:  ref.AfterSnapshot,
			BeforeText:     beforeText,
			AfterText:      afterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

func projectChatItem(item core.ChatItem) model.ChatItem {
	id := item.DocID
	if id == "" {
		id = item.ID
	}
	out := model.ChatItem{
		ID:              id,
		ReplyTo:         item.ReplyTo,
		Kind:            string(item.Kind),
		Text:            TruncateUTF8(item.Text, chatTextLimit),
		RunID:           item.RunID,
		ToolName:        item.ToolName,
		ToolDetail:      TruncateUTF8(item.ToolDetail, toolSummaryLimit),
		ToolSummary:     TruncateUTF8(item.ToolSummary, toolSummaryLimit),
		ToolInput:       projectToolInput(item.ToolInput),
		Files:           projectToolFiles(item.Files),
		ToolDone:        item.ToolDone,
		ToolOK:          item.ToolOK,
		ToolUnknown:     item.ToolUnknown,
		PermissionID:    item.PermissionID,
		PermissionState: item.PermissionState,
		PermissionNote:  TruncateUTF8(item.PermissionNote, toolSummaryLimit),
		PermissionError: TruncateUTF8(item.PermissionError, toolSummaryLimit),
		Questions:       projectQuestions(item.Questions),
		QuestionAnswers: maps.Clone(item.QuestionAnswers),
		HasImages:       len(item.Images) > 0,
		HasAttachments:  len(item.Attachments) > 0,
		IsErr:           item.IsErr,
		ExecState:       item.ExecState,
		ExecAttempt:     item.ExecAttempt,
		ExecError:       TruncateUTF8(item.ExecError, toolSummaryLimit),
	}
	if !item.Time.IsZero() {
		out.CreatedMS = item.Time.UnixMilli()
	}
	if item.Kind == core.ChatUser {
		for index, image := range item.Images {
			if (len(image.Data) > 0 || image.BlobID != "") && image.MediaType != "" {
				out.Images = append(out.Images, model.ChatImageRef{
					Index: index, Name: image.Name, MediaType: image.MediaType,
				})
			}
		}
		for index, attachment := range item.Attachments {
			if attachment.BlobID == "" {
				continue
			}
			out.Attachments = append(out.Attachments, model.ChatAttachmentRef{
				Index: index, BlobID: attachment.BlobID, Name: attachment.Name,
				MediaType: attachment.MediaType, Size: attachment.Size,
			})
		}
	}
	return out
}

func projectQuestions(questions []core.ChatQuestion) []model.ChatQuestion {
	if len(questions) == 0 {
		return nil
	}
	out := make([]model.ChatQuestion, 0, len(questions))
	for _, question := range questions {
		options := make([]model.ChatQuestionOption, 0, len(question.Options))
		for _, option := range question.Options {
			options = append(options, model.ChatQuestionOption{Label: option.Label, Description: option.Description})
		}
		out = append(out, model.ChatQuestion{
			Header: question.Header, Question: question.Question, MultiSelect: question.MultiSelect, Options: options,
		})
	}
	return out
}

func assistantImageRefs(text, root string) []model.ChatImageRef {
	var refs []model.ChatImageRef
	for index, dest := range core.MarkdownImageDestinations(text) {
		path, ok := fileutil.ResolveImagePath(dest, []string{root})
		if !ok {
			continue
		}
		mime, ok := core.ImageMIME(path)
		if ok {
			refs = append(refs, model.ChatImageRef{Index: index, Name: filepath.Base(path), MediaType: mime})
		}
	}
	return refs
}

func TruncateUTF8(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
