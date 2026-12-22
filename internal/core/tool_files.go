package core

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
)

// ChatFileLimit and ChatFileTextLimit bound per-row file references and parsed
// diff/input sizes.
const (
	ChatFileLimit     = 64
	ChatFileTextLimit = 128 * 1024
)

var (
	toolPathKeys = []string{
		"file_path", "filepath", "path", "target_file", "targetfile",
		"absolute_path", "absolutepath", "notebook_path", "notebookpath",
	}
	toolWriteContentKeys = []string{
		"content", "file_text", "filetext", "text",
		"code_content", "codecontent", "new_source", "newsource",
	}
	toolEditOldKeys = []string{
		"old_string", "oldstring", "old_source", "oldsource",
		"old_text", "oldtext", "target", "target_content", "targetcontent",
	}
	toolEditNewKeys = []string{
		"new_string", "newstring", "new_source", "newsource",
		"new_text", "newtext", "replacement", "replacement_content", "replacementcontent",
	}
	toolEditAllKeys = []string{
		"replace_all", "replaceall", "allow_multiple", "allowmultiple",
	}
	toolEditArrayKeys = []string{
		"edits", "replacement_chunks", "replacementchunks",
	}
)

func normalizeToolName(name string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "functions."))
}

// ClassifyFileTool returns "read", "edit", "write", "patch", or "" for a tool
// name across Claude, Codex, Pi, and Agy.
func ClassifyFileTool(name string) string {
	switch normalizeToolName(name) {
	case "read", "read_file", "readfile", "view_file", "viewfile":
		return "read"
	case "edit", "multiedit", "multi_edit", "edit_file", "editfile",
		"replace_file_content", "multi_replace_file_content",
		"str_replace", "str_replace_editor", "filechange",
		"notebookedit", "notebook_edit":
		return "edit"
	case "write", "write_file", "writefile", "write_to_file", "writetofile",
		"create_file", "createfile":
		return "write"
	case "apply_patch", "applypatch", "patch":
		return "patch"
	}
	return ""
}

// IsShellTool reports whether name belongs to the shell/command tool family
// across engines.
func IsShellTool(name string) bool {
	switch normalizeToolName(name) {
	case "bash", "shell", "exec", "run_command", "codemode", "terminal",
		"execute_command", "command":
		return true
	}
	return false
}

// UnwrapToolInput extracts the inner JSON payload when a transport wrapped a
// tool input under {"__unparsedToolInput": {"raw": "<json>"}}.
func UnwrapToolInput(input json.RawMessage) json.RawMessage {
	if len(input) == 0 {
		return input
	}
	var wrap struct {
		Unparsed struct {
			Raw string `json:"raw"`
		} `json:"__unparsedToolInput"`
	}
	if json.Unmarshal(input, &wrap) == nil && wrap.Unparsed.Raw != "" && json.Valid([]byte(wrap.Unparsed.Raw)) {
		return json.RawMessage(wrap.Unparsed.Raw)
	}
	return input
}

// ChatFilePathValid reports whether path is a safe filesystem reference shape.
func ChatFilePathValid(path string) bool {
	return path != "" && path != "." && path != ".." && len(path) <= 4096 &&
		!strings.ContainsAny(path, "\x00\r\n\t") && !strings.Contains(path, "://") &&
		(!strings.HasPrefix(path, "~") || (strings.HasPrefix(path, "~/") && len(path) > 2)) &&
		!strings.HasPrefix(path, "//")
}

// ParseToolFileRefs extracts file references and edit ops from one tool call's
// name and raw JSON input across Claude, Codex, Pi, and Agy.
func ParseToolFileRefs(name string, input json.RawMessage) []ChatFileRef {
	kind := ClassifyFileTool(name)
	if kind == "" {
		return nil
	}
	input = UnwrapToolInput(input)
	if len(input) > ChatFileTextLimit {
		return nil
	}
	obj := unmarshalObject(input)
	if obj == nil {
		return nil
	}
	if kind == "patch" {
		patch, _ := objectString(obj, "patch", "input")
		return ParseApplyPatchFiles(patch)
	}
	if kind == "edit" {
		if rawChanges, ok := objectRaw(obj, "changes"); ok {
			if refs, handled := parseCodexFileChanges(rawChanges); handled {
				return refs
			}
		}
	}
	path, _ := objectString(obj, toolPathKeys...)
	if !ChatFilePathValid(path) {
		return nil
	}
	ref := ChatFileRef{Path: path, Tool: kind != "read"}
	if kind == "read" {
		if offset, ok := objectInt(obj, "offset"); ok && offset > 0 {
			ref.Line = offset
		}
		return []ChatFileRef{ref}
	}
	ref.Ops = parseToolEdits(kind, obj)
	return []ChatFileRef{ref}
}

// StructuredToolPaths returns all file paths named by a structured file-writing
// tool call (including both source and destination on move/rename directives).
func StructuredToolPaths(name string, input json.RawMessage) []string {
	kind := ClassifyFileTool(name)
	if kind != "edit" && kind != "write" && kind != "patch" {
		return nil
	}
	input = UnwrapToolInput(input)
	if len(input) > ChatFileTextLimit {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if !ChatFilePathValid(p) || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	if obj := unmarshalObject(input); obj != nil {
		if kind == "patch" {
			patch, _ := objectString(obj, "patch", "input")
			for _, line := range strings.Split(strings.ReplaceAll(patch, "\r\n", "\n"), "\n") {
				for _, prefix := range []string{"*** Add File: ", "*** Update File: ", "*** Delete File: ", "*** Move to: "} {
					if rest, ok := strings.CutPrefix(line, prefix); ok {
						add(rest)
					}
				}
			}
			return out
		}
		if kind == "edit" {
			if rawChanges, ok := objectRaw(obj, "changes"); ok {
				var changes []struct {
					Path string          `json:"path"`
					Kind json.RawMessage `json:"kind"`
				}
				if json.Unmarshal(rawChanges, &changes) == nil {
					for _, ch := range changes {
						add(ch.Path)
						_, movePath := parseCodexChangeKind(ch.Kind)
						if movePath != "" {
							add(movePath)
						}
					}
					if len(out) > 0 {
						return out
					}
				}
			}
		}
		if p, ok := objectString(obj, toolPathKeys...); ok {
			add(p)
		}
	}
	return out
}

func parseCodexChangeKind(raw json.RawMessage) (kindType, movePath string) {
	if len(raw) == 0 {
		return "update", ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.ToLower(strings.TrimSpace(s)), ""
	}
	var obj struct {
		Type     string `json:"type"`
		MovePath string `json:"move_path"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		t := strings.ToLower(strings.TrimSpace(obj.Type))
		if t == "" {
			t = "update"
		}
		return t, strings.TrimSpace(obj.MovePath)
	}
	return "update", ""
}

func parseCodexFileChanges(raw json.RawMessage) ([]ChatFileRef, bool) {
	var changes []struct {
		Path string          `json:"path"`
		Kind json.RawMessage `json:"kind"`
		Diff string          `json:"diff"`
	}
	if json.Unmarshal(raw, &changes) != nil {
		return nil, false
	}
	var refs []ChatFileRef
	for _, ch := range changes {
		kindType, movePath := parseCodexChangeKind(ch.Kind)
		target := ch.Path
		if movePath != "" {
			target = movePath
		}
		if !ChatFilePathValid(target) {
			continue
		}
		ref := ChatFileRef{Path: target, Tool: true}
		switch kindType {
		case "add":
			ref.Ops = []ChatFileEdit{{Kind: "write", NewText: ch.Diff}}
			if ch.Diff != "" {
				ref.Added = len(SplitLines(ch.Diff))
				ref.Counted = true
			}
		case "delete":
			ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: ch.Diff, DeleteFile: true}}
			if ch.Diff != "" {
				_, deleted := CountPatchLines(ch.Diff)
				ref.Deleted = deleted
			}
		default:
			ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: ch.Diff}}
			if ch.Diff != "" {
				ref.Patch = ch.Diff
				ref.Added, ref.Deleted = CountPatchLines(ch.Diff)
				ref.Counted = ref.Added+ref.Deleted > 0
				if hunks := ParsePatchHunks(ch.Diff); len(hunks) > 0 && hunks[0].NewStart > 0 {
					ref.Line = hunks[0].NewStart
				}
			}
		}
		refs = mergeParsedFileRefs(refs, ref)
		if len(refs) >= ChatFileLimit {
			break
		}
	}
	return refs, true
}

func parseToolEdits(kind string, obj map[string]json.RawMessage) []ChatFileEdit {
	switch kind {
	case "write":
		content, ok := objectString(obj, toolWriteContentKeys...)
		if !ok {
			return nil
		}
		return []ChatFileEdit{{
			Kind:      "write",
			NewText:   content,
			Overwrite: objectBool(obj, "overwrite", "append"),
		}}
	case "edit":
		if oldText, ok := objectString(obj, toolEditOldKeys...); ok {
			newText, _ := objectString(obj, toolEditNewKeys...)
			if oldText != "" || newText != "" {
				return []ChatFileEdit{{
					Kind:       "replace",
					OldText:    oldText,
					NewText:    newText,
					ReplaceAll: objectBool(obj, toolEditAllKeys...),
				}}
			}
			return nil
		}
		rawArr, ok := objectRaw(obj, toolEditArrayKeys...)
		if !ok {
			return nil
		}
		var edits []map[string]json.RawMessage
		if json.Unmarshal(rawArr, &edits) != nil {
			return nil
		}
		var ops []ChatFileEdit
		for _, e := range edits {
			if e == nil {
				continue
			}
			oldText, _ := objectString(e, toolEditOldKeys...)
			newText, _ := objectString(e, toolEditNewKeys...)
			if oldText == "" && newText == "" {
				continue
			}
			ops = append(ops, ChatFileEdit{
				Kind:       "replace",
				OldText:    oldText,
				NewText:    newText,
				ReplaceAll: objectBool(e, toolEditAllKeys...),
			})
		}
		return ops
	}
	return nil
}

// ParseApplyPatchFiles parses explicit apply_patch file directives without
// scanning prose. Add/Update bodies produce counts; Delete File keeps its op
// with Counted=false because deleted line count is unknown.
func ParseApplyPatchFiles(patch string) []ChatFileRef {
	if len(patch) > ChatFileTextLimit {
		return nil
	}
	normalized := strings.ReplaceAll(patch, "\r\n", "\n")
	lines := strings.Split(strings.Trim(normalized, "\n"), "\n")
	if len(lines) < 3 || lines[0] != "*** Begin Patch" || lines[len(lines)-1] != "*** End Patch" {
		return nil
	}
	var refs []ChatFileRef
	for i := 1; i < len(lines)-1; {
		start := i
		kind, path, ok := strings.Cut(lines[i], ": ")
		if !ok || (kind != "*** Add File" && kind != "*** Update File" && kind != "*** Delete File") || !ChatFilePathValid(path) {
			return nil
		}
		ref := ChatFileRef{Path: path, Tool: true}
		i++
		valid := true
		canCount := kind != "*** Delete File"
		for i < len(lines)-1 &&
			!strings.HasPrefix(lines[i], "*** Add File: ") &&
			!strings.HasPrefix(lines[i], "*** Update File: ") &&
			!strings.HasPrefix(lines[i], "*** Delete File: ") {
			line := lines[i]
			switch {
			case strings.HasPrefix(line, "*** Move to: "):
				ref.Path = strings.TrimPrefix(line, "*** Move to: ")
				if !ChatFilePathValid(ref.Path) {
					return nil
				}
			case strings.HasPrefix(line, "+") && canCount:
				ref.Added++
			case strings.HasPrefix(line, "-") && kind == "*** Update File":
				ref.Deleted++
			case (line == "@@" || strings.HasPrefix(line, "@@ ") || strings.HasPrefix(line, " ") || line == "*** End of File") && kind == "*** Update File":
			default:
				valid = false
			}
			i++
		}
		if valid && canCount && ref.Added+ref.Deleted > 0 {
			ref.Counted = true
			ref.Patch = "*** Begin Patch\n" + strings.Join(lines[start:i], "\n") + "\n*** End Patch\n"
		}
		if valid {
			body := strings.Join(lines[start:i], "\n") + "\n"
			switch kind {
			case "*** Add File":
				ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: body, AddFile: true}}
			case "*** Update File":
				ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: body}}
			case "*** Delete File":
				ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: body, DeleteFile: true}}
			}
		}
		refs = mergeParsedFileRefs(refs, ref)
		if len(refs) >= ChatFileLimit {
			break
		}
	}
	return refs
}

// StructuredHunk mirrors the Claude SDK structuredPatch hunk shape.
type StructuredHunk struct {
	OldStart int      `json:"oldStart"`
	OldLines int      `json:"oldLines"`
	NewStart int      `json:"newStart"`
	NewLines int      `json:"newLines"`
	Lines    []string `json:"lines"`
}

// BuildStructuredPatch validates and builds a ChatFileRef from structured
// hunks.
func BuildStructuredPatch(path string, hunks []StructuredHunk) (ChatFileRef, bool) {
	ref := ChatFileRef{Path: path, Tool: true}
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
		if old != h.OldLines || fresh != h.NewLines || patch.Len() > ChatFileTextLimit {
			return ref, false
		}
		if ref.Line == 0 {
			ref.Line = max(1, h.NewStart)
		}
	}
	ref.Patch, ref.Counted = patch.String(), true
	ref.Ops = []ChatFileEdit{{Kind: "patch", Patch: ref.Patch}}
	return ref, true
}

// ParseStructuredToolResult parses SDK-owned structured tool_use_result data
// (`{"filePath": ..., "structuredPatch": [...], "staged": ...}`).
func ParseStructuredToolResult(name string, content, result json.RawMessage) (refs []ChatFileRef, staged bool, matched bool) {
	kind := ClassifyFileTool(name)
	if kind == "" || kind == "read" {
		return nil, false, false
	}
	if len(result) == 0 && len(content) <= ChatFileTextLimit {
		result = content
		var text string
		if json.Unmarshal(content, &text) == nil {
			result = json.RawMessage(text)
		}
	}
	if len(result) == 0 || len(result) > ChatFileTextLimit {
		return nil, false, false
	}
	var out struct {
		FilePath        string           `json:"filePath"`
		StructuredPatch []StructuredHunk `json:"structuredPatch"`
		Staged          bool             `json:"staged"`
	}
	if json.Unmarshal(result, &out) != nil {
		return nil, false, false
	}
	if out.Staged {
		return nil, true, true
	}
	if ChatFilePathValid(out.FilePath) {
		ref, _ := BuildStructuredPatch(out.FilePath, out.StructuredPatch)
		return []ChatFileRef{ref}, false, true
	}
	return nil, false, false
}

func mergeParsedFileRefs(dst []ChatFileRef, ref ChatFileRef) []ChatFileRef {
	cleanRef := filepath.Clean(ref.Path)
	for i := range dst {
		if filepath.Clean(dst[i].Path) != cleanRef {
			continue
		}
		old := &dst[i]
		old.Dir = old.Dir || ref.Dir
		if old.Line == 0 {
			old.Line = ref.Line
		}
		if !ref.Tool {
			return dst
		}
		if !old.Tool {
			*old = ref
			return dst
		}
		old.Counted = old.Counted && ref.Counted
		old.Added += ref.Added
		old.Deleted += ref.Deleted
		old.Ops = append(old.Ops, ref.Ops...)
		if old.Truncated || len(old.Patch)+len(ref.Patch) > ChatFileTextLimit {
			old.Patch, old.Counted, old.Truncated = "", false, true
		} else {
			old.Patch += ref.Patch
		}
		return dst
	}
	if len(dst) < ChatFileLimit {
		dst = append(dst, ref)
	}
	return dst
}

func unmarshalObject(input json.RawMessage) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(input, &obj) != nil {
		return nil
	}
	return obj
}

func objectRaw(obj map[string]json.RawMessage, keys ...string) (json.RawMessage, bool) {
	for _, key := range keys {
		for name, raw := range obj {
			if strings.EqualFold(name, key) {
				return raw, true
			}
		}
	}
	return nil, false
}

func objectString(obj map[string]json.RawMessage, keys ...string) (string, bool) {
	for _, key := range keys {
		for name, raw := range obj {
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

func objectBool(obj map[string]json.RawMessage, keys ...string) bool {
	for _, key := range keys {
		for name, raw := range obj {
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

func objectInt(obj map[string]json.RawMessage, keys ...string) (int, bool) {
	for _, key := range keys {
		for name, raw := range obj {
			if !strings.EqualFold(name, key) {
				continue
			}
			var value int
			if json.Unmarshal(raw, &value) == nil {
				return value, true
			}
		}
	}
	return 0, false
}
