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
	case "read":
		return "read"
	case "edit", "multiedit":
		return "edit"
	case "write":
		return "write"
	case "apply_patch", "applypatch":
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
	ref := chatFileRef{path: path, tool: kind != "read"}
	if kind == "read" && in.Offset > 0 {
		ref.line = in.Offset
	}
	return []chatFileRef{ref}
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
		ref := chatFileRef{path: path, tool: true}
		i++
		valid := kind != "*** Delete File"
		for i < len(lines)-1 && !strings.HasPrefix(lines[i], "*** Add File: ") && !strings.HasPrefix(lines[i], "*** Update File: ") && !strings.HasPrefix(lines[i], "*** Delete File: ") {
			line := lines[i]
			switch {
			case strings.HasPrefix(line, "*** Move to: "):
				ref.path = strings.TrimPrefix(line, "*** Move to: ")
				if !chatFilePath(ref.path) {
					return nil
				}
			case strings.HasPrefix(line, "+"):
				ref.added++
			case strings.HasPrefix(line, "-") && kind == "*** Update File":
				ref.deleted++
			case (line == "@@" || strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, " ") || line == "*** End of File") && kind == "*** Update File":
			default:
				valid = false
			}
			i++
		}
		if valid && ref.added+ref.deleted > 0 {
			ref.counted = true
			ref.patch = "*** Begin Patch\n" + strings.Join(lines[start:i], "\n") + "\n*** End Patch\n"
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
	ref := chatFileRef{path: path, tool: true}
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
				ref.added++
			case '-':
				old++
				ref.deleted++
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
		if ref.line == 0 {
			ref.line = max(1, h.NewStart)
		}
	}
	ref.patch, ref.counted = patch.String(), true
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
				item.Files[i].counted, item.Files[i].patch = false, ""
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
