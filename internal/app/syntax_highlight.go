package app

import (
	"hash/maphash"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo/ui/editor"
	"github.com/ekesti/limn"
	"github.com/ekesti/limn/lang"
)

const (
	limnMaxBytes   = 2 << 20
	limnMaxLines   = 5000
	limnSyncBytes  = 64 << 10
	limnCacheMax   = 8
	limnCacheBytes = 8 << 20
)

var limnKindTable = [...]editor.TokenKind{
	limn.Plain:       editor.TokenText,
	limn.Keyword:     editor.TokenKeyword,
	limn.Type:        editor.TokenType,
	limn.Constant:    editor.TokenConstant,
	limn.Number:      editor.TokenNumber,
	limn.String:      editor.TokenString,
	limn.Escape:      editor.TokenEscape,
	limn.Comment:     editor.TokenComment,
	limn.Func:        editor.TokenFunction,
	limn.Variable:    editor.TokenVariable,
	limn.Property:    editor.TokenProperty,
	limn.Operator:    editor.TokenOperator,
	limn.Punctuation: editor.TokenPunctuation,
	limn.Section:     editor.TokenMeta,
	limn.Inserted:    editor.TokenInserted,
	limn.Deleted:     editor.TokenDeleted,
	limn.Error:       editor.TokenInvalid,
}

var limnFilenames = map[string]string{
	"makefile":         "make",
	"gnumakefile":      "make",
	"justfile":         "make",
	"dockerfile":       "docker",
	"containerfile":    "docker",
	"cmakelists.txt":   "cmake",
	"go.mod":           "go",
	"go.work":          "go",
	"go.sum":           "",
	"nginx.conf":       "nginx",
	"jenkinsfile":      "groovy",
	"gemfile":          "rb",
	"rakefile":         "rb",
	"vagrantfile":      "rb",
	"brewfile":         "rb",
	"fastfile":         "rb",
	"package.json":     "json",
	"tsconfig.json":    "json",
	"cargo.toml":       "toml",
	"pyproject.toml":   "toml",
	".gitignore":       "ini",
	".gitattributes":   "ini",
	".dockerignore":    "ini",
	".npmignore":       "ini",
	".eslintignore":    "ini",
	".editorconfig":    "ini",
	".bashrc":          "bash",
	".bash_profile":    "bash",
	".zshrc":           "bash",
	".zprofile":        "bash",
	".profile":         "bash",
	".clang-format":    "yaml",
	".clang-tidy":      "yaml",
	".prettierrc":      "json",
	".eslintrc":        "json",
	".babelrc":         "json",
	".npmrc":           "ini",
	".prettierignore":  "ini",
	".stylelintignore": "ini",
}

var limnExtensions = map[string]string{
	".ada": "ada", ".adb": "ada", ".ads": "ada",
	".g4":    "antlr",
	".asm":   "asm",
	".s":     "asm",
	".astro": "astro",
	".awk":   "awk",
	".sh":    "bash", ".bash": "bash", ".zsh": "bash", ".fish": "bash", ".ksh": "bash",
	".bat": "bat", ".cmd": "bat",
	".c": "c", ".h": "c",
	".clj": "clojure", ".cljs": "clojure", ".cljc": "clojure", ".edn": "clojure",
	".cmake": "cmake",
	".cc":    "cpp", ".cpp": "cpp", ".cxx": "cpp", ".hpp": "cpp", ".hxx": "cpp", ".hh": "cpp", ".mm": "cpp",
	".cs": "cs", ".csx": "cs",
	".css":  "css",
	".dart": "dart",
	".diff": "diff", ".patch": "diff",
	".ex": "elixir", ".exs": "elixir",
	".elm": "elm",
	".erl": "erlang", ".hrl": "erlang",
	".f": "fortran", ".for": "fortran", ".f90": "fortran", ".f95": "fortran", ".f03": "fortran", ".f08": "fortran",
	".fs": "fsharp", ".fsi": "fsharp", ".fsx": "fsharp",
	".gleam": "gleam",
	".glsl":  "glsl", ".vert": "glsl", ".frag": "glsl", ".geom": "glsl", ".comp": "glsl",
	".go":      "go",
	".graphql": "graphql", ".gql": "graphql", ".graphqls": "graphql",
	".groovy": "groovy", ".gradle": "groovy",
	".hs": "haskell", ".lhs": "haskell",
	".hcl": "hcl", ".tf": "hcl", ".tfvars": "hcl",
	".html": "html", ".htm": "html", ".xhtml": "html",
	".http": "http",
	".ini":  "ini", ".cfg": "ini", ".conf": "ini", ".properties": "ini", ".env": "ini",
	".java": "java",
	".js":   "js", ".mjs": "js", ".cjs": "js",
	".json": "json", ".jsonc": "json", ".json5": "json", ".jsonl": "json", ".ndjson": "json",
	".jsx": "jsx",
	".jl":  "julia",
	".kt":  "kt", ".kts": "kt",
	".lean": "lean",
	".less": "scss", ".sass": "scss",
	".lisp": "lisp", ".lsp": "lisp", ".cl": "lisp", ".el": "lisp",
	".log": "log",
	".lua": "lua",
	".mk":  "make", ".mak": "make",
	".m":  "matlab",
	".md": "md", ".markdown": "md", ".mdx": "md",
	".mermaid": "mermaid", ".mmd": "mermaid",
	".nix": "nix",
	".ml":  "ocaml", ".mli": "ocaml",
	".pas": "pascal", ".pp": "pascal",
	".pl": "perl", ".pm": "perl",
	".php": "php", ".phtml": "php",
	".prisma": "prisma",
	".pro":    "prolog",
	".proto":  "proto",
	".ps1":    "powershell", ".psm1": "powershell", ".psd1": "powershell",
	".py": "py", ".pyw": "py", ".pyi": "py",
	".r":  "r",
	".rb": "rb", ".rake": "rb",
	".regex": "regex",
	".rs":    "rs",
	".rst":   "rst",
	".scala": "scala", ".sc": "scala",
	".scm": "scheme", ".ss": "scheme", ".rkt": "scheme",
	".scss":   "scss",
	".sol":    "solidity",
	".sparql": "sparql", ".rq": "sparql",
	".sql": "sql", ".plsql": "sql", ".psql": "sql",
	".svelte": "svelte",
	".swift":  "swift",
	".tcl":    "tcl",
	".tex":    "tex", ".sty": "tex", ".cls": "tex",
	".thrift": "thrift",
	".toml":   "toml",
	".ts":     "ts", ".mts": "ts", ".cts": "ts",
	".tsx": "tsx",
	".typ": "typst",
	".vb":  "vb", ".vbs": "vb",
	".v": "verilog", ".sv": "verilog", ".svh": "verilog",
	".vhd": "vhdl", ".vhdl": "vhdl",
	".vue":  "vue",
	".wgsl": "wgsl",
	".xml":  "xml", ".svg": "xml", ".plist": "xml", ".xsl": "xml", ".xslt": "xml",
	".xaml": "xml", ".csproj": "xml", ".fsproj": "xml", ".vbproj": "xml", ".props": "xml", ".targets": "xml",
	".yaml": "yaml", ".yml": "yaml",
	".zig": "zig",
}

func limnGrammarFor(path string) *limn.Grammar {
	base := filepath.Base(path)
	if name, ok := limnFilenames[base]; ok {
		return limnGrammar(name)
	}
	if name, ok := limnFilenames[strings.ToLower(base)]; ok {
		return limnGrammar(name)
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return limnGrammar("ini")
	}
	if name, ok := limnExtensions[strings.ToLower(filepath.Ext(base))]; ok {
		return limnGrammar(name)
	}
	return nil
}

func limnGrammar(name string) *limn.Grammar {
	if name == "" {
		return nil
	}
	return lang.All().Lookup(name)
}

func limnEditorKind(k limn.TokenKind) editor.TokenKind {
	if int(k) < len(limnKindTable) {
		return limnKindTable[k]
	}
	return editor.TokenText
}

var limnHashSeed = maphash.MakeSeed()

func limnTokens(src string, g *limn.Grammar) [][]editor.Token {
	if g == nil || src == "" {
		return nil
	}
	if len(src) > limnMaxBytes || filesLineCount(src) > limnMaxLines {
		return nil
	}
	key := limnCacheKey{hash: maphash.String(limnHashSeed, src), lang: g.Name()}
	if lines := limnTokenCache.get(key); lines != nil {
		return lines
	}
	lines := limnSplitLines(src, limn.Tokenize(src, g, lang.All()))
	limnTokenCache.put(key, lines, len(src))
	return lines
}

func limnSplitLines(src string, toks []limn.Token) [][]editor.Token {
	if src == "" {
		return nil
	}
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	perLine := limn.SplitLines(src, toks)
	lines := make([][]editor.Token, len(starts))
	for i := 0; i < len(starts) && i < len(perLine); i++ {
		line := perLine[i]
		if len(line) == 0 {
			continue
		}
		out := make([]editor.Token, 0, len(line))
		for _, tok := range line {
			if tok.Kind == limn.Plain {
				continue
			}
			out = append(out, editor.Token{End: int(tok.End) - starts[i], Kind: limnEditorKind(tok.Kind)})
		}
		if len(out) > 0 {
			lines[i] = out
		}
	}
	return lines
}

type limnCacheKey struct {
	hash uint64
	lang string
}

type limnCacheEntry struct {
	lines [][]editor.Token
	size  int
}

type limnTokenCacheStore struct {
	mu      sync.Mutex
	entries map[limnCacheKey]*limnCacheEntry
	order   []limnCacheKey
	bytes   int
}

var limnTokenCache = &limnTokenCacheStore{entries: map[limnCacheKey]*limnCacheEntry{}}

func (c *limnTokenCacheStore) get(key limnCacheKey) [][]editor.Token {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e := c.entries[key]; e != nil {
		return e.lines
	}
	return nil
}

func (c *limnTokenCacheStore) put(key limnCacheKey, lines [][]editor.Token, size int) {
	if lines == nil || size > limnCacheBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		return
	}
	for len(c.order) >= limnCacheMax || c.bytes+size > limnCacheBytes {
		if len(c.order) == 0 {
			return
		}
		old := c.order[0]
		c.order = c.order[1:]
		if e := c.entries[old]; e != nil {
			c.bytes -= e.size
			delete(c.entries, old)
		}
	}
	c.entries[key] = &limnCacheEntry{lines: lines, size: size}
	c.order = append(c.order, key)
	c.bytes += size
}

var limnLanguageCache sync.Map

func limnEditorLanguage(path string) *editor.Language {
	if v, ok := limnLanguageCache.Load(path); ok {
		return v.(*editor.Language)
	}
	g := limnGrammarFor(path)
	if g == nil {
		return editor.LanguageFor(path)
	}
	base := editor.LanguageFor(path)
	if base == nil {
		base = limnBaseLanguage(g.Name())
	}
	var l editor.Language
	if base != nil {
		l = *base
	} else {
		l = editor.Language{Name: g.Name(), TabSize: 4}
	}
	l.Tokenizer = editor.HighlighterFunc(func(snap editor.Snapshot, invalidate func()) editor.Highlighter {
		return newLimnHighlighter(g, snap, invalidate)
	})
	out := &l
	limnLanguageCache.Store(path, out)
	return out
}

func limnBaseLanguage(name string) *editor.Language {
	switch name {
	case "go":
		return editor.LanguageFor("x.go")
	case "bash":
		return editor.LanguageFor("x.sh")
	case "make":
		return editor.LanguageFor("Makefile")
	case "docker":
		return editor.LanguageFor("Dockerfile")
	case "toml":
		return editor.LanguageFor("x.toml")
	case "json":
		return editor.LanguageFor("x.json")
	case "yaml":
		return editor.LanguageFor("x.yaml")
	case "rb":
		return editor.LanguageFor("x.rb")
	case "groovy":
		return editor.LanguageFor("x.groovy")
	}
	return nil
}

type limnHighlightSet struct {
	lines [][]editor.Token
	ready bool
}

type limnHighlighter struct {
	grammar    *limn.Grammar
	invalidate func()
	gen        atomic.Uint64
	set        atomic.Pointer[limnHighlightSet]
}

func newLimnHighlighter(g *limn.Grammar, snap editor.Snapshot, invalidate func()) *limnHighlighter {
	h := &limnHighlighter{grammar: g, invalidate: invalidate}
	h.setText(snap.String())
	return h
}

func (h *limnHighlighter) setText(src string) {
	gen := h.gen.Add(1)
	if len(src) > limnMaxBytes || filesLineCount(src) > limnMaxLines {
		h.set.Store(&limnHighlightSet{ready: true})
		return
	}
	if len(src) <= limnSyncBytes {
		h.set.Store(&limnHighlightSet{lines: limnTokens(src, h.grammar), ready: true})
		return
	}
	h.set.Store(&limnHighlightSet{})
	go func() {
		lines := limnTokens(src, h.grammar)
		if h.gen.Load() != gen {
			return
		}
		h.set.Store(&limnHighlightSet{lines: lines, ready: true})
		if h.invalidate != nil {
			h.invalidate()
		}
	}()
}

func (h *limnHighlighter) Edit(old, new editor.Snapshot, changes []editor.Change) {
	h.setText(new.String())
}

func (h *limnHighlighter) Highlight(last int, budget time.Duration) bool {
	set := h.set.Load()
	return set != nil && set.ready
}

func (h *limnHighlighter) Tokens(i int, text string, dst []editor.Token) ([]editor.Token, bool) {
	set := h.set.Load()
	if set == nil || !set.ready {
		return dst[:0], false
	}
	if i < 0 || i >= len(set.lines) {
		return dst[:0], true
	}
	return append(dst, set.lines[i]...), true
}
