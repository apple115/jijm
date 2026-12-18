package app

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui/editor"
)

func chatFileTool(name string) string {
	name = strings.TrimPrefix(name, "functions.")
	switch strings.ToLower(name) {
	case "read", "read_file", "readfile", "view_file", "viewfile":
		return "read"
	case "edit", "multiedit", "edit_file", "editfile", "replace_file_content", "str_replace":
		return "edit"
	case "write", "write_file", "writefile", "write_to_file", "writetofile", "create_file":
		return "write"
	case "apply_patch", "applypatch", "patch":
		return "patch"
	}
	return ""
}

func chatToolFiles(name string, input json.RawMessage) []chatFileRef {
	kind := chatFileTool(name)
	if kind == "" || len(input) > chatFileTextLimit {
		return nil
	}
	var in struct {
		FilePath string `json:"file_path"`
		Path     string `json:"path"`
		Patch    string `json:"patch"`
		Input    string `json:"input"`
		Offset   int    `json:"offset"`
	}
	if json.Unmarshal(input, &in) != nil {
		return nil
	}
	if kind == "patch" {
		if in.Patch == "" {
			in.Patch = in.Input
		}
		return chatApplyPatchFiles(in.Patch)
	}
	path := in.FilePath
	if path == "" {
		path = in.Path
	}
	if !chatFilePath(path) {
		return nil
	}
	ref := chatFileRef{Path: path, Tool: kind != "read"}
	if kind == "read" && in.Offset > 0 {
		ref.Line = in.Offset
	}
	if kind != "read" {
		// The edit itself rides along for the Agent changes panel, which
		// replays it against the file's current text. Counts stay with the
		// result's structured patch; the input alone never invents stats.
		ref.Ops = chatToolEdits(kind, input)
	}
	return []chatFileRef{ref}
}

// chatToolInputField reads one string field of a tool input, matching keys
// case-insensitively: Claude writes old_string, pi writes oldText and agy
// writes OldText, while the JSON tags above only know the first spelling.
func chatToolInputField(input json.RawMessage, keys ...string) (string, bool) {
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return "", false
	}
	for _, key := range keys {
		for name, raw := range object {
			if !strings.EqualFold(name, key) {
				continue
			}
			var value string
			if json.Unmarshal(raw, &value) == nil {
				return value, true
			}
		}
	}
	return "", false
}

func chatToolInputBool(input json.RawMessage, keys ...string) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal(input, &object) != nil {
		return false
	}
	for _, key := range keys {
		for name, raw := range object {
			if !strings.EqualFold(name, key) {
				continue
			}
			var value bool
			if json.Unmarshal(raw, &value) == nil && value {
				return true
			}
		}
	}
	return false
}

// chatToolEdits reads one writing tool call's own edits from its input, so
// the Agent changes panel can rebuild the file before this chat's edits.
// A write carries only the new whole text; an edit carries its replaced
// spans. Anything missing or oversized is skipped rather than guessed.
func chatToolEdits(kind string, input json.RawMessage) []chatFileEdit {
	if len(input) > chatFileTextLimit {
		return nil
	}
	switch kind {
	case "write":
		content, ok := chatToolInputField(input, "content", "file_text", "filetext", "text")
		if !ok {
			return nil
		}
		return []chatFileEdit{{Kind: "write", NewText: content}}
	case "edit":
		// One replaced span, spelled old_string/new_string by Claude and
		// oldText/newText by pi and agy.
		if oldText, ok := chatToolInputField(input, "old_string", "oldstring", "old_source", "oldsource", "old_text", "oldtext"); ok {
			newText, _ := chatToolInputField(input, "new_string", "newstring", "new_source", "newsource", "new_text", "newtext")
			if oldText != "" || newText != "" {
				return []chatFileEdit{{
					Kind: "replace", OldText: oldText, NewText: newText,
					ReplaceAll: chatToolInputBool(input, "replace_all", "replaceall"),
				}}
			}
			return nil
		}
		var in struct {
			Edits []struct {
				OldText string `json:"oldText"`
				NewText string `json:"newText"`
			} `json:"edits"`
		}
		if json.Unmarshal(input, &in) != nil {
			return nil
		}
		var ops []chatFileEdit
		for _, e := range in.Edits {
			if e.OldText == "" && e.NewText == "" {
				continue
			}
			ops = append(ops, chatFileEdit{Kind: "replace", OldText: e.OldText, NewText: e.NewText})
		}
		return ops
	}
	return nil
}

// apply_patch's explicit file directives are not a prose filename scanner.
// Only complete add/update bodies carry counts; deleting a file without its
// old contents cannot tell us how many lines disappeared.
func chatApplyPatchFiles(patch string) []chatFileRef {
	if len(patch) > chatFileTextLimit {
		return nil
	}
	lines := strings.Split(strings.TrimSuffix(patch, "\n"), "\n")
	if len(lines) < 3 || lines[0] != "*** Begin Patch" || lines[len(lines)-1] != "*** End Patch" {
		return nil
	}
	var refs []chatFileRef
	for i := 1; i < len(lines)-1; {
		start := i
		kind, path, ok := strings.Cut(lines[i], ": ")
		if !ok || (kind != "*** Add File" && kind != "*** Update File" && kind != "*** Delete File") || !chatFilePath(path) {
			return nil
		}
		ref := chatFileRef{Path: path, Tool: true}
		i++
		valid := kind != "*** Delete File"
		for i < len(lines)-1 && !strings.HasPrefix(lines[i], "*** Add File: ") && !strings.HasPrefix(lines[i], "*** Update File: ") && !strings.HasPrefix(lines[i], "*** Delete File: ") {
			line := lines[i]
			switch {
			case strings.HasPrefix(line, "*** Move to: "):
				ref.Path = strings.TrimPrefix(line, "*** Move to: ")
				if !chatFilePath(ref.Path) {
					return nil
				}
			case strings.HasPrefix(line, "+"):
				ref.Added++
			case strings.HasPrefix(line, "-") && kind == "*** Update File":
				ref.Deleted++
			case (line == "@@" || strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, " ") || line == "*** End of File") && kind == "*** Update File":
			default:
				valid = false
			}
			i++
		}
		if valid && ref.Added+ref.Deleted > 0 {
			ref.Counted = true
			ref.Patch = "*** Begin Patch\n" + strings.Join(lines[start:i], "\n") + "\n*** End Patch\n"
		}
		// The body itself is the edit, kept for the Agent changes panel even
		// when it carries no counted line (a pure context touch).
		if valid {
			body := strings.Join(lines[start:i], "\n") + "\n"
			switch kind {
			case "*** Add File":
				ref.Ops = []chatFileEdit{{Kind: "patch", Patch: body, AddFile: true}}
			case "*** Update File":
				ref.Ops = []chatFileEdit{{Kind: "patch", Patch: body}}
			case "*** Delete File":
				ref.Ops = []chatFileEdit{{Kind: "patch", Patch: body, DeleteFile: true}}
			}
		}
		refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
		if len(refs) >= chatFileLimit {
			break
		}
	}
	return refs
}

type chatStructuredHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

func chatStructuredPatch(path string, hunks []chatStructuredHunk) (chatFileRef, bool) {
	ref := chatFileRef{Path: path, Tool: true}
	if len(hunks) == 0 || len(hunks) > 512 {
		return ref, false
	}
	var patch strings.Builder
	fmt.Fprintf(&patch, "--- %s\n+++ %s\n", path, path)
	for _, h := range hunks {
		if min(h.OldStart, h.NewStart, h.OldLines, h.NewLines) < 0 || len(h.Lines) > 4000 {
			return ref, false
		}
		old, fresh := 0, 0
		fmt.Fprintf(&patch, "@@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldLines, h.NewStart, h.NewLines)
		for _, line := range h.Lines {
			if strings.ContainsAny(line, "\x00\n") || line == "" {
				return ref, false
			}
			switch line[0] {
			case '+':
				fresh++
				ref.Added++
			case '-':
				old++
				ref.Deleted++
			case ' ':
				old++
				fresh++
			case '\\':
				if line != `\ No newline at end of file` {
					return ref, false
				}
			default:
				return ref, false
			}
			patch.WriteString(line)
			patch.WriteByte('\n')
		}
		if old != h.OldLines || fresh != h.NewLines || patch.Len() > chatFileTextLimit {
			return ref, false
		}
		if ref.Line == 0 {
			ref.Line = max(1, h.NewStart)
		}
	}
	ref.Patch, ref.Counted = patch.String(), true
	ref.Ops = []chatFileEdit{{Kind: "patch", Patch: ref.Patch}}
	return ref, true
}

// SDK-owned structured data is joined to a single tool_use_id. Do not use
// gitDiff.additions here: that field describes the workspace, not this edit.
func updateChatToolFiles(item *ChatItem, content, result json.RawMessage) {
	kind := chatFileTool(item.ToolName)
	if kind == "" || kind == "read" || !item.ToolOK {
		return
	}
	if len(result) == 0 && len(content) <= chatFileTextLimit {
		// Some transports put the object (or its JSON text) in content.
		result = content
		var text string
		if json.Unmarshal(content, &text) == nil {
			result = json.RawMessage(text)
		}
	}
	if len(result) > chatFileTextLimit {
		return
	}
	var out struct {
		FilePath        string               `json:"filePath"`
		StructuredPatch []chatStructuredHunk `json:"structuredPatch"`
		Staged          bool                 `json:"staged"`
	}
	if json.Unmarshal(result, &out) == nil {
		if out.Staged {
			for i := range item.Files {
				item.Files[i].Counted, item.Files[i].Patch = false, ""
			}
			return
		}
		if chatFilePath(out.FilePath) {
			ref, _ := chatStructuredPatch(out.FilePath, out.StructuredPatch)
			// The actual result is authoritative even when approval changed
			// the proposed input or when no reliable patch is available.
			item.Files = []chatFileRef{ref}
			return
		}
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
		var hunks []chatStructuredHunk
		for _, h := range p.Hunks {
			hunks = append(hunks, chatStructuredHunk{h.OldStart, h.OldLines, h.NewStart, h.NewLines, h.Lines})
		}
		ref, _ := chatStructuredPatch(path, hunks)
		refs = mergeChatFileRefs(refs, []chatFileRef{ref}, "")
	}
	item.Files = refs
}
