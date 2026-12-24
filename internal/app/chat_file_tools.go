package app

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui/editor"

	"jijm/internal/core"
)

func chatFileTool(name string) string {
	return core.ClassifyFileTool(name)
}

func chatToolFiles(name string, input json.RawMessage) []chatFileRef {
	return core.ParseToolFileRefs(name, input)
}

func chatApplyPatchFiles(patch string) []chatFileRef {
	return core.ParseApplyPatchFiles(patch)
}

func updateChatToolFiles(item *ChatItem, content, result json.RawMessage) {
	kind := chatFileTool(item.ToolName)
	if kind == "" || kind == "read" || !item.ToolOK {
		return
	}
	if refs, staged, matched := core.ParseStructuredToolResult(item.ToolName, content, result); matched {
		if staged {
			for i := range item.Files {
				item.Files[i].Counted, item.Files[i].Patch = false, ""
			}
			return
		}

		item.Files = refs
		return
	}
	if kind != "patch" || len(content) > chatFileTextLimit {
		return
	}
	text := contentText(content)
	if !strings.HasPrefix(text, "diff --git ") && !strings.HasPrefix(text, "--- ") {
		return
	}
	patches, err := editor.ParsePatch(text)
	if err != nil || len(patches) == 0 || len(patches) > chatFileLimit {
		return
	}
	var refs []chatFileRef
	for _, p := range patches {
		path := p.NewName
		if path == "" {
			path = p.OldName
		}
		if !chatFilePath(path) {
			return
		}
		var hunks []core.StructuredHunk
		for _, h := range p.Hunks {
			hunks = append(hunks, core.StructuredHunk{
				OldStart: h.OldStart, OldLines: h.OldLines,
				NewStart: h.NewStart, NewLines: h.NewLines,
				Lines: h.Lines,
			})
		}
		ref, _ := core.BuildStructuredPatch(path, hunks)
		refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
	}
	item.Files = refs
}
