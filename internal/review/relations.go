package review

import (
	"fmt"
	"go/parser"
	"go/token"
	"path"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxRelationFiles       = 128
	MaxRelationNodes       = 256
	MaxRelations           = 512
	MaxRelationEvidence    = 512
	MaxRelationFileBytes   = 256 << 10
	MaxRelationTextBytes   = 2 << 20
	MaxRelationTokens      = 32768
	MaxRelationImports     = 1024
	MaxRelationLabelBytes  = 512
	MaxRelationLimitations = 256
)

// Graph describes declarations in captured source, not resolved dependencies or
// calls. Old and new file nodes are separate even when their paths are identical.
type Graph struct {
	SnapshotID  string               `json:"snapshotID"`
	Nodes       []RelationNode       `json:"nodes"`
	Relations   []Relation           `json:"relations"`
	Evidence    []EvidenceRef        `json:"evidence"`
	Limitations []RelationLimitation `json:"limitations"`
}

type RelationNode struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	FileID string `json:"fileID,omitempty"`
	Kind   string `json:"kind"` // file / module; module labels are literal specifiers
	Side   Side   `json:"side,omitempty"`
}

type Relation struct {
	ID          string   `json:"id"`
	From        string   `json:"from"`
	To          string   `json:"to"`
	Kind        string   `json:"kind"`  // imports; never calls or AI inference
	Basis       string   `json:"basis"` // static-import / static-export-from
	EvidenceIDs []string `json:"evidenceIDs"`
}

type RelationLimitation struct {
	FileID string `json:"fileID,omitempty"`
	Side   Side   `json:"side,omitempty"`
	Reason string `json:"reason"`
}

type relationImport struct {
	module     string
	basis      string
	start, end int
}

type relationBuilder struct {
	graph      Graph
	snapshot   *ReviewSnapshot
	nodes      map[string]bool
	relations  map[string]int
	evidence   map[string]bool
	textBytes  int
	unreported int
}

// ExtractRelations never reads the filesystem. Only complete, hash-checked
// versions can produce edges; incomplete or unsupported versions keep file nodes.
// Parsing limits are independent of PatchComplete: full captured source may be
// available even when the display patch was truncated.
func ExtractRelations(snapshot *ReviewSnapshot) Graph {
	b := relationBuilder{
		snapshot: snapshot,
		graph:    Graph{Nodes: []RelationNode{}, Relations: []Relation{}, Evidence: []EvidenceRef{}, Limitations: []RelationLimitation{}},
		nodes:    make(map[string]bool), relations: make(map[string]int), evidence: make(map[string]bool),
	}
	b.limit("", "", "Only direct import declarations in frozen snapshot text are shown. Module nodes are literal names, not resolved files; imports do not prove calls, execution, or AI inferences. No files outside the snapshot are read.")
	if snapshot == nil || snapshot.ID == "" {
		b.limit("", "", "A snapshot identity is required; no relationships were extracted.")
		return b.graph
	}
	b.graph.SnapshotID = snapshot.ID
	if !snapshot.Coverage.Complete {
		b.limit("", "", "Snapshot coverage is incomplete; this graph does not describe the whole repository.")
	}
	for _, omission := range snapshot.Coverage.Omitted {
		b.limit(omission.FileID, "", "Snapshot omission: "+omission.Reason)
	}
	files := snapshot.Files
	if len(files) > MaxRelationFiles {
		b.limit("", "", fmt.Sprintf("File limit %d: %d later files were not represented or parsed.", MaxRelationFiles, len(files)-MaxRelationFiles))
		files = files[:MaxRelationFiles]
	}
	counts := make(map[string]int, len(files))
	for _, file := range files {
		counts[file.ID]++
	}
	// Duplicate IDs beyond the display limit must not alias a represented file.
	for _, file := range snapshot.Files[len(files):] {
		if _, ok := counts[file.ID]; ok {
			counts[file.ID]++
		}
	}
	for _, file := range files {
		if file.ID == "" || counts[file.ID] != 1 {
			b.limit(file.ID, "", "Missing or duplicate file identity; no nodes or relationships were extracted.")
			continue
		}
		if file.Old.Path == "" && file.New.Path == "" {
			b.limit(file.ID, "", "Neither captured version has a path.")
		}
		b.version(file, Old, file.Old)
		b.version(file, New, file.New)
	}
	if b.unreported > 0 {
		b.graph.Limitations = append(b.graph.Limitations, RelationLimitation{Reason: fmt.Sprintf("Limitation display limit: %d additional omissions or restrictions were not listed.", b.unreported)})
	}
	return b.graph
}

func (b *relationBuilder) limit(fileID string, side Side, reason string) {
	if len(b.graph.Limitations) >= MaxRelationLimitations-1 {
		b.unreported++
		return
	}
	b.graph.Limitations = append(b.graph.Limitations, RelationLimitation{FileID: fileID, Side: side, Reason: relationLabel(reason)})
}

func relationLabel(text string) string {
	if len(text) <= MaxRelationLabelBytes {
		return text
	}
	end := MaxRelationLabelBytes - len("…")
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end] + "…"
}

func (b *relationBuilder) version(file File, side Side, v Version) {
	if v.Path == "" { // Absent side of an addition/deletion, not an omitted version.
		return
	}
	from := "file:" + Hash(b.graph.SnapshotID+"\x00"+file.ID+"\x00"+string(side))
	if len(b.graph.Nodes) >= MaxRelationNodes {
		b.limit(file.ID, side, "Node limit reached; this version was not represented or parsed.")
		return
	}
	b.graph.Nodes = append(b.graph.Nodes, RelationNode{ID: from, Label: relationLabel(v.Path), FileID: file.ID, Kind: "file", Side: side})
	b.nodes[from] = true
	if len(v.Path) > MaxRelationLabelBytes {
		b.limit(file.ID, side, "File node label shortened; FileID and Side retain its snapshot identity.")
	}
	reason := ""
	switch {
	case file.Omission != "":
		reason = "File omitted: " + file.Omission
	case v.Omission != "":
		reason = "Version omitted: " + v.Omission
	case v.Binary:
		reason = "Binary version; no text relationships were extracted."
	case !v.Complete:
		reason = "Version was omitted or truncated; complete captured text is required."
	case v.Mode != "" && v.Mode != "100644" && v.Mode != "100755":
		reason = "Special file mode is unsupported; symlinks and submodules are not followed."
	case len(v.Content) > MaxRelationFileBytes:
		reason = fmt.Sprintf("Text exceeds the per-version limit of %d bytes; no relationships were extracted.", MaxRelationFileBytes)
	case b.textBytes+len(v.Content) > MaxRelationTextBytes:
		reason = fmt.Sprintf("Total text limit of %d bytes reached; this version was not parsed.", MaxRelationTextBytes)
	case !utf8.ValidString(v.Content) || strings.ContainsRune(v.Content, 0):
		reason = "Non-UTF-8 or NUL-containing text is unsupported."
	case v.Hash == "" || v.Hash != Hash(v.Content):
		reason = "Version content hash is missing or inconsistent; no relationships were extracted."
	}
	if reason != "" {
		b.limit(file.ID, side, reason)
		return
	}
	b.textBytes += len(v.Content)
	language := ""
	var imports []relationImport
	var restrictions []string
	var err error
	switch strings.ToLower(path.Ext(v.Path)) {
	case ".go":
		language = "go"
		imports, err = relationGoImports(v)
	case ".js", ".mjs", ".cjs", ".ts", ".mts", ".cts":
		language = "javascript"
		imports, restrictions, err = relationJSImports(v.Content)
	case ".py", ".pyi":
		language = "python"
		imports, restrictions, err = relationPythonImports(v.Content)
	default:
		b.limit(file.ID, side, "Unsupported language; the file node is shown without inferred dependencies.")
		return
	}
	if err != nil {
		b.limit(file.ID, side, "Static import parsing skipped this version: "+err.Error())
		return
	}
	for _, restriction := range restrictions {
		b.limit(file.ID, side, restriction)
	}
	if len(imports) > MaxRelationImports {
		b.limit(file.ID, side, fmt.Sprintf("Declaration limit %d: remaining imports in this version were not processed.", MaxRelationImports))
		imports = imports[:MaxRelationImports]
	}
	for _, item := range imports {
		if err := b.addImport(file.ID, side, from, language, item); err != nil {
			b.limit(file.ID, side, err.Error())
			break
		}
	}
}

func (b *relationBuilder) addImport(fileID string, side Side, from, language string, item relationImport) error {
	if item.module == "" || len(item.module) > MaxRelationLabelBytes || strings.ContainsFunc(item.module, unicode.IsControl) {
		return fmt.Errorf("Empty, control-containing, or oversized module label; remaining imports in this version were omitted")
	}
	key := language + "\x00" + item.module
	if strings.HasPrefix(item.module, ".") {
		key += "\x00" + from // Relative names in different files/versions are not resolved to the same target.
	}
	to := "module:" + Hash(b.graph.SnapshotID+"\x00"+key)
	id := "import:" + Hash(from+"\x00"+to+"\x00"+item.basis)
	index, existing := b.relations[id]
	if !existing && len(b.graph.Relations) >= MaxRelations {
		return fmt.Errorf("Relationship limit %d reached; remaining imports in this version were omitted", MaxRelations)
	}
	if !b.nodes[to] && len(b.graph.Nodes) >= MaxRelationNodes {
		return fmt.Errorf("Node limit %d reached; remaining imports in this version were omitted", MaxRelationNodes)
	}
	evidence, err := b.snapshot.Evidence(fileID, side, item.start, item.end)
	if err == nil {
		err = b.snapshot.ValidateEvidence(evidence)
	}
	if err != nil {
		return fmt.Errorf("Import evidence could not be validated; remaining imports in this version were omitted: %v", err)
	}
	if !b.evidence[evidence.ID] && len(b.graph.Evidence) >= MaxRelationEvidence {
		return fmt.Errorf("Evidence limit %d reached; remaining imports in this version were omitted", MaxRelationEvidence)
	}
	if !b.nodes[to] {
		b.nodes[to] = true
		b.graph.Nodes = append(b.graph.Nodes, RelationNode{ID: to, Label: item.module, Kind: "module"})
	}
	if !b.evidence[evidence.ID] {
		b.evidence[evidence.ID] = true
		b.graph.Evidence = append(b.graph.Evidence, evidence)
	}
	if !existing {
		index = len(b.graph.Relations)
		b.relations[id] = index
		b.graph.Relations = append(b.graph.Relations, Relation{ID: id, From: from, To: to, Kind: "imports", Basis: item.basis, EvidenceIDs: []string{}})
	}
	for _, prior := range b.graph.Relations[index].EvidenceIDs {
		if prior == evidence.ID {
			return nil
		}
	}
	b.graph.Relations[index].EvidenceIDs = append(b.graph.Relations[index].EvidenceIDs, evidence.ID)
	return nil
}

func relationGoImports(v Version) ([]relationImport, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, v.Path, v.Content, parser.ImportsOnly|parser.AllErrors)
	if err != nil {
		return nil, fmt.Errorf("Go import declarations are malformed")
	}
	imports := make([]relationImport, 0, len(parsed.Imports))
	for _, spec := range parsed.Imports {
		module, err := strconv.Unquote(spec.Path.Value)
		if err != nil || strings.ContainsFunc(module, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune("!\"#$%&'()*,:;<=>?[\\]^`{|}", r)
		}) {
			return nil, fmt.Errorf("Go import path contains unsupported characters")
		}
		// Ignore //line directives: evidence must reference physical snapshot lines.
		imports = append(imports, relationImport{module: module, basis: "static-import", start: fset.PositionFor(spec.Pos(), false).Line, end: fset.PositionFor(spec.End()-1, false).Line})
	}
	return imports, nil
}
