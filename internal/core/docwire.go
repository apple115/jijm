package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"jijm/internal/model"
)

func ChatFileRefsJSONValue(refs []ChatFileRef) []model.ChatFileRefJSON {
	out := make([]model.ChatFileRefJSON, 0, len(refs))
	for _, ref := range refs {
		out = append(out, model.ChatFileRefJSON{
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
			BeforeText:     ref.BeforeText,
			AfterText:      ref.AfterText,
			Confidence:     ref.Confidence,
			Truncated:      ref.Truncated,
		})
	}
	return out
}

// ChatFilesFieldValue is the persisted value of a files field. An empty list
// is written explicitly so it clears chips a previous value left behind.
func ChatFilesFieldValue(files []ChatFileRef) []model.ChatFileRefJSON {
	if stored := ChatFileRefsJSONValue(files); len(stored) > 0 {
		return stored
	}
	return []model.ChatFileRefJSON{}
}

// chatBlobID is the content address of one attachment. M2 stores no bytes,
// so a placeholder with no data gets an id derived from its identity in the
// message instead of an empty hash that would collapse every picture into
// one ref.
func ChatBlobID(image ChatImage, index int) string {
	if image.BlobID != "" {
		return image.BlobID
	}
	if len(image.Data) > 0 {
		sum := sha256.Sum256(image.Data)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("placeholder\x00%s\x00%s\x00%d",
		image.Name, image.MediaType, index)))
	return hex.EncodeToString(sum[:])
}
