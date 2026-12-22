package core

import (
	"encoding/json"
	"testing"
)

func TestParseToolFileRefsCrossEngine(t *testing.T) {
	t.Run("claude multi edit", func(t *testing.T) {
		in := json.RawMessage(`{"file_path":"a.go","edits":[{"old_string":"old1\n","new_string":"new1\n"},{"old_string":"old2\n","new_string":"new2\n","replace_all":true}]}`)
		refs := ParseToolFileRefs("MultiEdit", in)
		if len(refs) != 1 || refs[0].Path != "a.go" || len(refs[0].Ops) != 2 || !refs[0].Ops[1].ReplaceAll {
			t.Fatalf("MultiEdit refs = %+v", refs)
		}
		if a, d := CountFileEditLines(refs[0].Ops); a != 2 || d != 2 {
			t.Fatalf("counts = +%d -%d", a, d)
		}
	})

	t.Run("agy edit_file single and multi", func(t *testing.T) {
		single := json.RawMessage(`{"Path":"internal/app/view.go","Target":"old","Replacement":"new1\nnew2"}`)
		refs := ParseToolFileRefs("edit_file", single)
		if len(refs) != 1 || len(refs[0].Ops) != 1 || refs[0].Ops[0].OldText != "old" || refs[0].Ops[0].NewText != "new1\nnew2" {
			t.Fatalf("agy single = %+v", refs)
		}
		multi := json.RawMessage(`{"Path":"internal/app/ui.go","Edits":[{"Target":"a","Replacement":"b"},{"Target":"c","Replacement":"d"}]}`)
		refs = ParseToolFileRefs("edit_file", multi)
		if len(refs) != 1 || len(refs[0].Ops) != 2 || refs[0].Ops[1].NewText != "d" {
			t.Fatalf("agy multi = %+v", refs)
		}
	})

	t.Run("agy write_file overwrite", func(t *testing.T) {
		in := json.RawMessage(`{"Path":"main.go","Content":"package main\n","Overwrite":true}`)
		refs := ParseToolFileRefs("write_file", in)
		if len(refs) != 1 || len(refs[0].Ops) != 1 || !refs[0].Ops[0].Overwrite || refs[0].Ops[0].Kind != "write" {
			t.Fatalf("write_file overwrite = %+v", refs)
		}
	})

	t.Run("codex fileChange add update delete move", func(t *testing.T) {
		in := json.RawMessage(`{"type":"fileChange","changes":[
			{"path":"added.md","kind":{"type":"add"},"diff":"# Title\nline2\n"},
			{"path":"old.go","kind":{"type":"update","move_path":"new.go"},"diff":"@@ -1,2 +1,2 @@\n-old\n+new\n keep\n"},
			{"path":"gone.go","kind":"delete","diff":"@@ -1,1 +0,0 @@\n-bye\n"}
		]}`)
		refs := ParseToolFileRefs("Edit", in)
		if len(refs) != 3 {
			t.Fatalf("codex refs len = %d: %+v", len(refs), refs)
		}
		if refs[0].Path != "added.md" || refs[0].Added != 2 || !refs[0].Counted || refs[0].Ops[0].Kind != "write" {
			t.Fatalf("codex add = %+v", refs[0])
		}
		if refs[1].Path != "new.go" || refs[1].Added != 1 || refs[1].Deleted != 1 || !refs[1].Counted {
			t.Fatalf("codex update+move = %+v", refs[1])
		}
		if refs[2].Path != "gone.go" || !refs[2].Ops[0].DeleteFile {
			t.Fatalf("codex delete = %+v", refs[2])
		}
		paths := StructuredToolPaths("Edit", in)
		if len(paths) != 4 {
			t.Fatalf("StructuredToolPaths = %v, want 4 incl move source+dest", paths)
		}
	})

	t.Run("apply_patch add context-hunk and delete", func(t *testing.T) {
		patch := "*** Begin Patch\n*** Add File: a.go\n+package a\n+const x = 1\n*** Update File: b.go\n@@ func f()\n-old\n+new\n*** Delete File: c.go\n*** End Patch\n"
		in, _ := json.Marshal(map[string]string{"patch": patch})
		refs := ParseToolFileRefs("apply_patch", in)
		if len(refs) != 3 {
			t.Fatalf("refs = %+v", refs)
		}
		if a, d := CountFileEditLines(refs[0].Ops); a != 2 || d != 0 {
			t.Fatalf("add op counts = +%d -%d, want +2 -0", a, d)
		}
		if a, d := CountFileEditLines(refs[1].Ops); a != 1 || d != 1 {
			t.Fatalf("update op counts = +%d -%d, want +1 -1", a, d)
		}
		if len(refs[2].Ops) != 1 || !refs[2].Ops[0].DeleteFile || refs[2].Counted {
			t.Fatalf("delete ref = %+v", refs[2])
		}
	})

	t.Run("unwrap tool input", func(t *testing.T) {
		in := json.RawMessage(`{"__unparsedToolInput":{"raw":"{\"file_path\":\"u.go\",\"content\":\"hi\\n\"}"}}`)
		refs := ParseToolFileRefs("Write", in)
		if len(refs) != 1 || refs[0].Path != "u.go" {
			t.Fatalf("unwrapped = %+v", refs)
		}
		bad := json.RawMessage(`{"__unparsedToolInput":{"raw":"{not json"}}`)
		if got := ParseToolFileRefs("Write", bad); len(got) != 0 {
			t.Fatalf("invalid wrapped json returned %+v", got)
		}
	})

	t.Run("structured result", func(t *testing.T) {
		res := json.RawMessage(`{"filePath":"/repo/main.go","structuredPatch":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":2,"lines":["-old","+new","+two"]}]}`)
		refs, staged, matched := ParseStructuredToolResult("Edit", nil, res)
		if !matched || staged || len(refs) != 1 || refs[0].Added != 2 || refs[0].Deleted != 1 {
			t.Fatalf("structured result = refs:%+v staged:%v matched:%v", refs, staged, matched)
		}
	})
}
