package review

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func relationTestVersion(path, text string) Version {
	return Version{Path: path, Mode: "100644", Content: text, Hash: Hash(text), Size: int64(len(text)), Complete: true}
}

func relationTestSnapshot(files ...File) *ReviewSnapshot {
	return &ReviewSnapshot{ID: "frozen-relations", Request: Request{Mode: Workspace}, Files: files, Coverage: Coverage{Complete: true}}
}

func relationTestGraph(t *testing.T, snapshot *ReviewSnapshot) Graph {
	t.Helper()
	before, err := json.Marshal(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	graph := ExtractRelations(snapshot)
	after, _ := json.Marshal(snapshot)
	if string(before) != string(after) {
		t.Fatal("extraction changed the frozen input")
	}
	if !reflect.DeepEqual(graph, ExtractRelations(snapshot)) {
		t.Fatal("identical snapshot produced unstable graph identities/order")
	}
	if len(graph.Nodes) > MaxRelationNodes || len(graph.Relations) > MaxRelations || len(graph.Evidence) > MaxRelationEvidence || len(graph.Limitations) > MaxRelationLimitations {
		t.Fatal("graph exceeded its declared bounds")
	}
	nodes := map[string]RelationNode{}
	for _, node := range graph.Nodes {
		if node.ID == "" || nodes[node.ID].ID != "" || len(node.Label) > MaxRelationLabelBytes {
			t.Fatalf("invalid node: %+v", node)
		}
		if node.Kind == "module" && (node.FileID != "" || node.Side != "") {
			t.Fatalf("literal module pretends to be a resolved file: %+v", node)
		}
		nodes[node.ID] = node
	}
	refs := map[string]EvidenceRef{}
	for _, ref := range graph.Evidence {
		if err := snapshot.ValidateEvidence(ref); err != nil {
			t.Fatalf("invalid generated evidence: %v", err)
		}
		if refs[ref.ID].ID != "" {
			t.Fatal("duplicate evidence ID")
		}
		refs[ref.ID] = ref
	}
	seen := map[string]bool{}
	for _, edge := range graph.Relations {
		from, to := nodes[edge.From], nodes[edge.To]
		if edge.ID == "" || seen[edge.ID] || from.Kind != "file" || to.Kind != "module" || edge.Kind != "imports" || len(edge.EvidenceIDs) == 0 {
			t.Fatalf("invalid import edge: %+v", edge)
		}
		if edge.Basis != "static-import" && edge.Basis != "static-export-from" {
			t.Fatalf("unproven relation basis: %s", edge.Basis)
		}
		seen[edge.ID] = true
		for _, id := range edge.EvidenceIDs {
			ref := refs[id]
			if ref.ID == "" || ref.FileID != from.FileID || ref.Side != from.Side {
				t.Fatal("edge evidence belongs to another file/version")
			}
		}
	}
	return graph
}

func relationTestModules(graph Graph) []string {
	modules := []string{}
	for _, node := range graph.Nodes {
		if node.Kind == "module" {
			modules = append(modules, node.Label)
		}
	}
	sort.Strings(modules)
	return modules
}

func relationTestLimitation(graph Graph, fragment string) bool {
	for _, limit := range graph.Limitations {
		if strings.Contains(strings.ToLower(limit.Reason), strings.ToLower(fragment)) {
			return true
		}
	}
	return false
}

func TestRelationsGoPhysicalEvidenceAndVersions(t *testing.T) {
	old := "package p\n// import \"fake\"\n//line unrelated.go:900\nimport (\n alias \"fmt\"\n _ `net/http`\n)\nvar s = `import \"fake2\"`\n"
	newText := "package p\nimport \"os\"\n"
	snapshot := relationTestSnapshot(
		File{ID: "rename", Status: "R", Old: relationTestVersion("old.go", old), New: relationTestVersion("renamed.go", newText)},
		File{ID: "deleted", Status: "D", Old: relationTestVersion("gone.go", "package p\nimport \"io\"\n")},
		File{ID: "added", Status: "A", New: relationTestVersion("added.go", "package p\nimport \"bytes\"\n")},
	)
	graph := relationTestGraph(t, snapshot)
	if got, want := relationTestModules(graph), []string{"bytes", "fmt", "io", "net/http", "os"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	for _, ref := range graph.Evidence {
		if ref.FileID == "rename" && ref.Side == Old && ref.StartLine != 5 && ref.StartLine != 6 {
			t.Fatalf("//line changed physical evidence: %+v", ref)
		}
		if ref.FileID == "deleted" && ref.Side != Old || ref.FileID == "added" && ref.Side != New {
			t.Fatalf("absent version acquired evidence: %+v", ref)
		}
	}
	paths := map[string]bool{}
	for _, node := range graph.Nodes {
		if node.Kind == "file" {
			paths[string(node.Side)+":"+node.Label] = true
		}
	}
	if len(paths) != 4 || !paths["old:old.go"] || !paths["new:renamed.go"] || !paths["old:gone.go"] {
		t.Fatalf("wrong version paths: %v", paths)
	}
}

func TestRelationsJavaScriptDeclarations(t *testing.T) {
	text := "#!/usr/bin/env node\n\"use client\";\n/* import 'fake'; */\nimport 'side-effect';\nimport defaultName, { alpha as beta, type Thing } from './local';\nimport type { Shape } from 'types';\nimport * as ns from 'pkg';\nexport { thing as other } from 'reexport';\nexport * as group from 'namespace';\nconst ignored = `import 'fake-template'`;\nimport 'later';\n"
	snapshot := relationTestSnapshot(File{ID: "js", New: relationTestVersion("src/main.ts", text)})
	graph := relationTestGraph(t, snapshot)
	want := []string{"./local", "namespace", "pkg", "reexport", "side-effect", "types"}
	if got := relationTestModules(graph); !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	for _, ref := range graph.Evidence {
		if ref.StartLine < 4 || ref.EndLine > 9 {
			t.Fatalf("wrong evidence: %+v", ref)
		}
	}
	count := 0
	for _, edge := range graph.Relations {
		if edge.Basis == "static-export-from" {
			count++
		}
	}
	if count != 2 || !relationTestLimitation(graph, "initial static") {
		t.Fatal("missing export classification or partial-language limitation")
	}
}

func TestRelationsPythonDeclarations(t *testing.T) {
	text := "# import fake\n\"\"\"\nimport fake_doc\n\"\"\"\nimport os, xml.etree as etree\nfrom ..pkg import (\n    value as alias, # not a module\n    other,\n)\nfrom . import sibling\nif flag:\n    import conditional\ntext = 'import fake_string'\nfrom pkg import *\nimport first; import second\nimport third, \\\n    fourth\n"
	snapshot := relationTestSnapshot(File{ID: "py", New: relationTestVersion("pkg/main.py", text)})
	graph := relationTestGraph(t, snapshot)
	want := []string{".", "..pkg", "conditional", "first", "fourth", "os", "pkg", "second", "third", "xml.etree"}
	if got := relationTestModules(graph); !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	found := false
	for _, ref := range graph.Evidence {
		if ref.StartLine == 6 {
			found = ref.EndLine == 9
		}
	}
	if !found || !relationTestLimitation(graph, "conditional") {
		t.Fatal("multiline from evidence or execution limitation missing")
	}
}

func TestRelationsRejectsPseudoImportsAndAmbiguity(t *testing.T) {
	cases := []struct {
		name, path, text, limitation string
	}{
		{"go-comment-string", "x.go", "package p\n/* import \"fake\" */\nvar s = `import \"fake\"`\n", ""},
		{"go-malformed", "x.go", "package p\nimport (\n\"fmt\"\n", "malformed"},
		{"go-invalid-path", "x.go", "package p\nimport \"bad path\"\n", "unsupported characters"},
		{"js-comment-string", "x.js", "// import 'fake'\nconst s = \"import 'fake'\";", "initial static"},
		{"js-template", "x.js", "const s = `\nimport 'fake';\n`;", "initial static"},
		{"js-regex", "x.js", "import 'real';\nconst re = /import 'fake'/;", "slash"},
		{"js-template-interpolation", "x.js", "import 'real';\nconst s = `${`import 'fake'`}`;", "interpolation"},
		{"js-jsx", "x.tsx", "import 'real';\nconst e = <p>import 'fake'</p>;", "unsupported language"},
		{"js-dynamic", "x.js", "import('runtime');\nimport 'later';", "unsupported"},
		{"js-commonjs", "x.cjs", "const x = require('runtime');", "CommonJS"},
		{"js-escaped-specifier", "x.js", `import 'escaped\x61';`, "unsupported"},
		{"js-attributes", "x.js", "import data from './data.json' with { type: 'json' };", "suffix"},
		{"js-newline-attributes", "x.js", "import data from './data.json'\nwith { type: 'json' };", "suffix"},
		{"js-malformed-binding", "x.js", "import { a b } from 'fake';", "malformed"},
		{"js-unclosed-comment", "x.js", "import 'real'; /* unfinished", "unterminated"},
		{"py-triple-raw", "x.py", "r'''\nimport fake\n'''\ns = \"from fake import x\"\n", "literal"},
		{"py-prefixed-string", "x.py", "f'''\nimport fake\n'''\nb'import fake'\n", "interpolated"},
		{"py-nested-interpolation", "x.py", "import real\ns = f\"\"\"{\"\"\"\nimport fake\n\"\"\"}\"\"\"\n", "interpolated"},
		{"py-keyword-module", "x.py", "import while\nfrom pkg import await\n", "malformed"},
		{"py-dynamic-inline", "x.py", "__import__('runtime')\nif x: import inline\n", "Inline suites"},
		{"py-malformed", "x.py", "from pkg import thing.other\nimport os + bad\n", "malformed"},
		{"py-unclosed-string", "x.py", "import real\n'''\nimport fake\n", "unterminated"},
		{"py-unbalanced", "x.py", "import real\nx = (\nimport fake\n", "unbalanced"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			snapshot := relationTestSnapshot(File{ID: tc.name, New: relationTestVersion(tc.path, tc.text)})
			graph := relationTestGraph(t, snapshot)
			if len(graph.Relations) != 0 || len(graph.Evidence) != 0 {
				t.Fatalf("false imports: %+v", graph.Relations)
			}
			if tc.limitation != "" && !relationTestLimitation(graph, tc.limitation) {
				t.Fatalf("missing %q limitation: %+v", tc.limitation, graph.Limitations)
			}
		})
	}
}

func TestRelationsUnavailableVersions(t *testing.T) {
	cases := []struct {
		name, limitation string
		change           func(*File)
	}{
		{"binary", "Binary", func(f *File) { f.New.Binary = true }},
		{"truncated", "truncated", func(f *File) { f.New.Complete = false }},
		{"omitted-version", "not captured", func(f *File) { f.New.Omission = "not captured" }},
		{"omitted-file", "conflict", func(f *File) { f.Omission = "conflict" }},
		{"hash-mismatch", "hash", func(f *File) { f.New.Hash = Hash("other") }},
		{"missing-hash", "hash", func(f *File) { f.New.Hash = "" }},
		{"symlink", "Special file", func(f *File) { f.New.Mode = "120000" }},
		{"submodule", "Special file", func(f *File) { f.New.Mode = "160000" }},
		{"unsupported", "Unsupported language", func(f *File) { f.New.Path = "x.rb" }},
		{"invalid-utf8", "UTF-8", func(f *File) { f.New.Content += "\xff" }},
		{"nul", "NUL", func(f *File) { f.New.Content += "\x00" }},
		{"text-limit", "per-version", func(f *File) { f.New.Content = strings.Repeat(" ", MaxRelationFileBytes+1) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := File{ID: tc.name, New: relationTestVersion("x.go", "package p\nimport \"fmt\"\n")}
			tc.change(&file)
			graph := relationTestGraph(t, relationTestSnapshot(file))
			if len(graph.Relations) != 0 || len(graph.Nodes) != 1 || !relationTestLimitation(graph, tc.limitation) {
				t.Fatalf("unavailable version misrepresented: %+v", graph)
			}
		})
	}
}

func TestRelationsSnapshotScopeAndIdentity(t *testing.T) {
	t.Run("patch-truncated-source-complete", func(t *testing.T) {
		snapshot := relationTestSnapshot(File{ID: "f", New: relationTestVersion("nonexistent/f.go", "package p\nimport \"fmt\"\n"), PatchComplete: false})
		graph := relationTestGraph(t, snapshot)
		if len(graph.Relations) != 1 {
			t.Fatal("complete frozen source was discarded because patch is incomplete")
		}
		ref := graph.Evidence[0]
		snapshot.ID = "different-snapshot"
		if snapshot.ValidateEvidence(ref) == nil {
			t.Fatal("old evidence accepted by a different snapshot")
		}
	})
	t.Run("relative-module-scope", func(t *testing.T) {
		snapshot := relationTestSnapshot(
			File{ID: "a", Old: relationTestVersion("old/a.js", "import './local';"), New: relationTestVersion("new/a.js", "import './local';")},
			File{ID: "b", New: relationTestVersion("other/b.js", "import './local';")},
		)
		graph := relationTestGraph(t, snapshot)
		if len(relationTestModules(graph)) != 3 {
			t.Fatal("relative module names from different origins were conflated")
		}
	})
	t.Run("duplicate-id", func(t *testing.T) {
		file := File{ID: "duplicate", New: relationTestVersion("x.go", "package p\nimport \"fmt\"\n")}
		graph := relationTestGraph(t, relationTestSnapshot(file, file))
		if len(graph.Nodes) != 0 || !relationTestLimitation(graph, "duplicate") {
			t.Fatal("ambiguous file identity produced relationships")
		}
	})
	t.Run("coverage-omissions", func(t *testing.T) {
		snapshot := relationTestSnapshot()
		snapshot.Coverage = Coverage{Omitted: []Omission{{FileID: "large", Reason: "size budget"}}}
		graph := relationTestGraph(t, snapshot)
		if !relationTestLimitation(graph, "incomplete") || !relationTestLimitation(graph, "size budget") {
			t.Fatal("snapshot coverage was lost")
		}
	})
	t.Run("nil", func(t *testing.T) {
		graph := relationTestGraph(t, nil)
		if len(graph.Nodes) != 0 || !relationTestLimitation(graph, "identity") {
			t.Fatal("missing input was treated as reviewed")
		}
	})
}

func TestRelationsBudgets(t *testing.T) {
	t.Run("nodes", func(t *testing.T) {
		var source strings.Builder
		source.WriteString("package p\nimport (\n")
		for i := 0; i < MaxRelationNodes+5; i++ {
			fmt.Fprintf(&source, "\"example/p%d\"\n", i)
		}
		source.WriteString(")\n")
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "f", New: relationTestVersion("x.go", source.String())}))
		if len(graph.Nodes) != MaxRelationNodes || !relationTestLimitation(graph, "Node limit") {
			t.Fatal("node cap was not reported")
		}
	})
	t.Run("evidence", func(t *testing.T) {
		text := "package p\nimport (\n" + strings.Repeat("\"fmt\"\n", MaxRelationEvidence+5) + ")\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "f", New: relationTestVersion("x.go", text)}))
		if len(graph.Evidence) != MaxRelationEvidence || len(graph.Relations) != 1 || !relationTestLimitation(graph, "Evidence limit") {
			t.Fatal("evidence cap or deduplication failed")
		}
	})
	t.Run("relationships", func(t *testing.T) {
		files := []File{}
		var source strings.Builder
		source.WriteString("package p; import (")
		for i := 0; i < 8; i++ {
			fmt.Fprintf(&source, "\"p%d\";", i)
		}
		source.WriteString(")")
		for i := 0; i < MaxRelations/8+1; i++ {
			files = append(files, File{ID: fmt.Sprint(i), New: relationTestVersion("x.go", source.String())})
		}
		graph := relationTestGraph(t, relationTestSnapshot(files...))
		if len(graph.Relations) != MaxRelations || !relationTestLimitation(graph, "Relationship limit") {
			t.Fatal("relationship cap was not explicit")
		}
	})
	t.Run("repeated-declarations", func(t *testing.T) {
		text := "package p; import (" + strings.Repeat("\"fmt\";", MaxRelationImports+5) + ")"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "f", New: relationTestVersion("x.go", text)}))
		if len(graph.Relations) != 1 || len(graph.Evidence) != 1 || !relationTestLimitation(graph, "Declaration limit") {
			t.Fatal("repeated declarations escaped the processing budget")
		}
	})
	t.Run("files-and-limitations", func(t *testing.T) {
		files := make([]File, MaxRelationFiles+5)
		for i := range files {
			files[i] = File{ID: fmt.Sprint(i), Old: relationTestVersion("old.rb", ""), New: relationTestVersion("new.rb", "")}
		}
		graph := relationTestGraph(t, relationTestSnapshot(files...))
		if len(graph.Nodes) != MaxRelationNodes || len(graph.Limitations) != MaxRelationLimitations || !relationTestLimitation(graph, "File limit") || !relationTestLimitation(graph, "additional omissions") {
			t.Fatal("file/limitation cap was not explicit")
		}
	})
	t.Run("total-text", func(t *testing.T) {
		files := []File{}
		for i := 0; i < MaxRelationTextBytes/MaxRelationFileBytes+1; i++ {
			text := "package p\nimport \"fmt\"\n//" + strings.Repeat("x", MaxRelationFileBytes-25)
			files = append(files, File{ID: fmt.Sprint(i), New: relationTestVersion("x.go", text)})
		}
		graph := relationTestGraph(t, relationTestSnapshot(files...))
		if !relationTestLimitation(graph, "Total text limit") {
			t.Fatal("missing total text budget limitation")
		}
	})
	t.Run("tokens", func(t *testing.T) {
		text := "import 'real';\n" + strings.Repeat("x;", MaxRelationTokens)
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "f", New: relationTestVersion("x.js", text)}))
		if len(graph.Relations) != 0 || !relationTestLimitation(graph, "token limit") {
			t.Fatal("token budget was not enforced")
		}
	})
	t.Run("module-label", func(t *testing.T) {
		text := "package p\nimport \"" + strings.Repeat("a", MaxRelationLabelBytes+1) + "\"\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "f", New: relationTestVersion("x.go", text)}))
		if len(graph.Relations) != 0 || !relationTestLimitation(graph, "oversized") {
			t.Fatal("module label cap was not explicit")
		}
	})
}

func TestRelationsJavaScriptBindingNames(t *testing.T) {
	defaults := "import assert from 'node:assert';\n" +
		"import async from 'async';\n" +
		"import as from 'as';\n" +
		"import from from 'from';\n" +
		"import del from 'del';\n" +
		"import and from 'and';\n" +
		"import or from 'or';\n" +
		"import not from 'not';\n" +
		"import None from 'none';\n" +
		"import True from 'true-mod';\n" +
		"import False from 'false-mod';\n"
	// Separate files keep every fixture a valid module (no duplicate bindings).
	graph := relationTestGraph(t, relationTestSnapshot(
		File{ID: "js-defaults", New: relationTestVersion("src/defaults.js", defaults)},
		File{ID: "js-namespace", New: relationTestVersion("src/namespace.js", "import * as assert from 'node:assert/strict';\n")},
		File{ID: "js-alias", New: relationTestVersion("src/alias.js", "import { strict as assert } from 'node:assert';\nimport { assert as plain } from 'node:assert';\n")},
	))
	want := []string{"and", "as", "async", "del", "false-mod", "from", "node:assert", "node:assert/strict", "none", "not", "or", "true-mod"}
	if got := relationTestModules(graph); !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	if relationTestLimitation(graph, "malformed") {
		t.Fatalf("valid binding names reported as malformed: %+v", graph.Limitations)
	}
	// Import aliases bind locally, so a reserved word there is still invalid.
	invalid := relationTestSnapshot(File{ID: "js-invalid-alias", New: relationTestVersion("src/invalid.js", "import { x as default } from 'bad';\n")})
	if bad := relationTestGraph(t, invalid); len(bad.Relations) != 0 || !relationTestLimitation(bad, "malformed") {
		t.Fatal("reserved import alias was accepted")
	}
}

func TestRelationsJavaScriptExportNames(t *testing.T) {
	// Separate files keep every fixture a valid module (one default export each).
	graph := relationTestGraph(t, relationTestSnapshot(
		File{ID: "js-export-named", New: relationTestVersion("src/named.js", "export { Foo as default } from './foo';\n")},
		File{ID: "js-export-control", New: relationTestVersion("src/control.js", "export { default as Bar } from './bar';\n")},
		File{ID: "js-export-star", New: relationTestVersion("src/star.js", "export * as default from './baz';\n")},
		File{ID: "js-export-reserved", New: relationTestVersion("src/reserved.js", "export { thing as if } from './reserved';\n")},
	))
	want := []string{"./bar", "./baz", "./foo", "./reserved"}
	if got := relationTestModules(graph); !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	if len(graph.Relations) != len(want) {
		t.Fatalf("relations %d, want %d", len(graph.Relations), len(want))
	}
	for _, edge := range graph.Relations {
		if edge.Basis != "static-export-from" {
			t.Fatalf("unexpected basis %s", edge.Basis)
		}
	}
	if relationTestLimitation(graph, "malformed") {
		t.Fatalf("valid export names reported as malformed: %+v", graph.Limitations)
	}
}

func TestRelationsPythonNonKeywords(t *testing.T) {
	text := "import default\nfrom export import x\nimport package as match\n"
	graph := relationTestGraph(t, relationTestSnapshot(File{ID: "py-names", New: relationTestVersion("pkg/names.py", text)}))
	if got, want := relationTestModules(graph), []string{"default", "export", "package"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("modules %v, want %v", got, want)
	}
	if relationTestLimitation(graph, "malformed") {
		t.Fatalf("valid module names reported as malformed: %+v", graph.Limitations)
	}
}

func TestRelationsUTF8BOM(t *testing.T) {
	bom := string(rune(0xFEFF))
	t.Run("javascript", func(t *testing.T) {
		text := bom + "import 'a';\nimport 'b';\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "js-bom", New: relationTestVersion("src/bom.js", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("modules %v", got)
		}
		if len(graph.Evidence) != 2 || graph.Evidence[0].StartLine != 1 || graph.Evidence[1].StartLine != 2 {
			t.Fatalf("BOM changed evidence lines: %+v", graph.Evidence)
		}
	})
	t.Run("python", func(t *testing.T) {
		text := bom + "import os\nimport sys\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "py-bom", New: relationTestVersion("pkg/bom.py", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"os", "sys"}) {
			t.Fatalf("modules %v", got)
		}
		if len(graph.Evidence) != 2 || graph.Evidence[0].StartLine != 1 || graph.Evidence[1].StartLine != 2 {
			t.Fatalf("BOM changed evidence lines: %+v", graph.Evidence)
		}
	})
	t.Run("go", func(t *testing.T) {
		text := bom + "package p\nimport \"fmt\"\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "go-bom", New: relationTestVersion("bom.go", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"fmt"}) {
			t.Fatalf("modules %v", got)
		}
		if len(graph.Evidence) != 1 || graph.Evidence[0].StartLine != 2 {
			t.Fatalf("BOM changed Go evidence: %+v", graph.Evidence)
		}
	})
}

func TestRelationsCRLFLineContinuation(t *testing.T) {
	t.Run("javascript", func(t *testing.T) {
		text := "import 'a';\r\nconst s = 'x\\\r\ny';\r\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "js-crlf", New: relationTestVersion("src/crlf.js", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"a"}) {
			t.Fatalf("modules %v", got)
		}
		if relationTestLimitation(graph, "unterminated") {
			t.Fatalf("CRLF continuation misread: %+v", graph.Limitations)
		}
	})
	t.Run("python", func(t *testing.T) {
		text := "import os\r\ns = 'x\\\r\ny'\r\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "py-crlf", New: relationTestVersion("pkg/crlf.py", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"os"}) {
			t.Fatalf("modules %v", got)
		}
		if relationTestLimitation(graph, "unterminated") {
			t.Fatalf("CRLF continuation misread: %+v", graph.Limitations)
		}
	})
	t.Run("declarations", func(t *testing.T) {
		text := "import 'a';\r\nimport 'b';\r\n"
		graph := relationTestGraph(t, relationTestSnapshot(File{ID: "js-crlf-lines", New: relationTestVersion("src/lines.js", text)}))
		if got := relationTestModules(graph); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("modules %v", got)
		}
		if len(graph.Evidence) != 2 || graph.Evidence[0].StartLine != 1 || graph.Evidence[1].StartLine != 2 {
			t.Fatalf("CRLF changed evidence lines: %+v", graph.Evidence)
		}
	})
}

// This fixture is also a minimal UI integration example: resolve edge evidence
// IDs through Graph.Evidence, then use FileID + Side to open the frozen version.
func ExampleExtractRelations() {
	oldText := "package old\nimport \"fmt\"\n"
	newText := "package next\nimport \"io\"\n"
	snapshot := ReviewSnapshot{
		ID: "example", Request: Request{Mode: Staged}, Coverage: Coverage{Complete: true},
		Files: []File{{ID: "rename", Status: "R", Old: relationTestVersion("old.go", oldText), New: relationTestVersion("new.go", newText)}},
	}
	graph := ExtractRelations(&snapshot)
	for _, edge := range graph.Relations {
		for _, ref := range graph.Evidence {
			if ref.ID == edge.EvidenceIDs[0] {
				fmt.Println(edge.Kind, edge.Basis, ref.FileID, ref.Side, ref.StartLine, snapshot.ValidateEvidence(ref))
			}
		}
	}
	// Output:
	// imports static-import rename old 2 <nil>
	// imports static-import rename new 2 <nil>
}
