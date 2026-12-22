package hostcore

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// workspaceWriteScope is the set of files a shell command is actually
// writing. Targets are repo-relative slash paths; a target ending in "/"
// names a directory tree. unknown is set only when a recognized write call
// exists but its target cannot be resolved statically; such a claim may only
// be used as the sole-writer fallback, never as an exact target.
type workspaceWriteScope struct {
	targets []string
	unknown bool
}

type workspaceShellState struct {
	cwd      string // repo-relative, "." for root
	cwdKnown bool
	vars     map[string]string
	scope    workspaceWriteScope
}

var (
	reHereDoc             = regexp.MustCompile(`<<-?\s*['"]?([A-Za-z_][A-Za-z0-9_]*)['"]?`)
	rePyAssignPath        = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(?:pathlib\.)?Path\(\s*['"]([^'"]+)['"]\s*\)`)
	rePyAssignPathVar     = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(?:pathlib\.)?Path\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)\s*(?:\.resolve\(\)\s*)?(?:#.*)?$`)
	rePyMaskAssignPathVar = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*\s*=\s*(?:pathlib\.)?Path\(\s*[A-Za-z_][A-Za-z0-9_]*\s*\)\s*(?:\.resolve\(\)\s*)?(?:#.*)?$`)
	rePyAssignStr         = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*['"]([^'"]+)['"]\s*(?:#.*)?$`)
	rePyAlias             = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*([A-Za-z_][A-Za-z0-9_]*)\s*(?:#.*)?$`)
	rePyForList           = regexp.MustCompile(`^\s*for\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\s+\[`)
	rePyForVar            = regexp.MustCompile(`^\s*for\s+([A-Za-z_][A-Za-z0-9_]*)\s+in\s+([A-Za-z_][A-Za-z0-9_]*)\s*:`)
	rePyAssignList        = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*\[`)
	rePyOpenCall          = regexp.MustCompile(`\bopen\s*\(([^()\n]*(?:\([^()\n]*\)[^()\n]*)*)\)`)
	rePyWriteMeth         = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*|Path\s*\([^()\n]*\)|'[^'\n]*'|"[^"\n]*")\.(write_text|write_bytes|unlink)\s*\(`)
	rePyOpenMeth          = regexp.MustCompile(`\b([A-Za-z_][A-Za-z0-9_]*|Path\s*\([^()\n]*\))\.open\s*\(`)
	rePyShutil            = regexp.MustCompile(`\bshutil\.(copy2?|copyfile|move|rmtree)\s*\(([^)]*)\)`)
	rePyReplace           = regexp.MustCompile(`\bos\.(?:replace|rename)\s*\(([^)]*)\)`)
	rePyRemove            = regexp.MustCompile(`\bos\.(?:remove|unlink)\s*\(([^)]*)\)`)
	rePyHandleAs          = regexp.MustCompile(`\bas\s+([A-Za-z_][A-Za-z0-9_]*)\s*:`)
	rePyHandleEq          = regexp.MustCompile(`^\s*([A-Za-z_][A-Za-z0-9_]*)\s*=\s*open\s*\(`)
	rePyMaskAssignPath    = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*\s*=\s*(?:pathlib\.)?Path\(\s*['"]`)
	rePyMaskAssignStr     = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*\s*=\s*['"][^'"]*['"]\s*(?:#.*)?$`)
	rePyMaskAlias         = regexp.MustCompile(`^\s*[A-Za-z_][A-Za-z0-9_]*\s*=\s*[A-Za-z_][A-Za-z0-9_]*\s*(?:#.*)?$`)
	reJSAssign            = regexp.MustCompile(`^\s*(?:const|let|var)?\s*([A-Za-z_$][A-Za-z0-9_$]*)\s*=\s*['"]([^'"]+)['"]\s*;?\s*$`)
	reJSWrite             = regexp.MustCompile(`\b(?:fs(?:\.promises)?|require\(['"]fs['"]\))\.(writeFileSync|writeFile|appendFileSync|appendFile|unlinkSync|unlink|rmSync|rm|renameSync|rename|copyFileSync|copyFile)\s*\(([^)]*)\)`)

	reQuotedPath = regexp.MustCompile(`['"]([^'"\n]+)['"]`)
	reShellVar   = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)
)

// workspaceShellWriteScope extracts the files a shell command writes. It is
// deliberately conservative: read-only inspection commands (sed -n, rg,
// grep, git diff, cat without redirect, test runs) produce no targets, and
// heredoc payloads are only parsed for Python/Node interpreters with string
// literals masked so fixture paths inside test source cannot become claims.
func workspaceShellWriteScope(command, root string) workspaceWriteScope {
	return workspaceShellWriteScopeInCwd(command, root, "")
}

func workspaceShellWriteScopeInCwd(command, root, cwd string) workspaceWriteScope {
	root = workspaceCanonicalPath(root)
	st := &workspaceShellState{cwd: ".", cwdKnown: true, vars: map[string]string{"PWD": root, "HOME": os.Getenv("HOME")}}
	if cwd = strings.TrimSpace(cwd); cwd != "" {
		st.changeDir(cwd, root)
		if !st.cwdKnown {
			return st.scope
		}
	}
	processShellScript(command, st, root, 0)
	return st.scope
}

func processShellScript(command string, st *workspaceShellState, root string, depth int) {
	if depth > 3 {
		return
	}
	if inner, ok := unwrapShellInvocation(command); ok {
		processShellScript(inner, st, root, depth+1)
		return
	}
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		loc := reHereDoc.FindStringSubmatch(line)
		if loc != nil {
			delim := loc[1]
			script := workspaceScriptKind(line)
			processShellLine(line, st, root, depth)
			var body []string
			for i+1 < len(lines) && strings.TrimRight(lines[i+1], "\r") != delim {
				i++
				body = append(body, lines[i])
			}
			if i+1 < len(lines) {
				i++
			}
			if st.cwdKnown {
				text := strings.Join(body, "\n")
				switch script {
				case "python":
					workspaceScanPythonScript(text, st, root)
				case "node":
					workspaceScanJSScript(text, st, root)
				}
			}
			continue
		}
		processShellLine(line, st, root, depth)
	}
}

// unwrapShellInvocation unwraps a top-level `bash -c ...`, `sh -c ...`, or
// `/bin/zsh -lc "..."` wrapper whose quoted command body may span multiple
// lines (including adjacent quoted segments like `"..."'...'`).
func unwrapShellInvocation(command string) (string, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(command, "\r\n", "\n"))
	if s == "" {
		return "", false
	}
	pos := 0
	readWord := func() (word string, ok bool) {
		for pos < len(s) && (s[pos] == ' ' || s[pos] == '\t') {
			pos++
		}
		if pos >= len(s) || s[pos] == '\n' {
			return "", false
		}
		var b strings.Builder
		var quote byte
		started := false
		for pos < len(s) {
			c := s[pos]
			if quote != 0 {
				if quote == '\'' {
					if c == '\'' {
						quote = 0
						pos++
						continue
					}
					b.WriteByte(c)
					pos++
					continue
				}
				// double quote
				if c == '\\' && pos+1 < len(s) {
					next := s[pos+1]
					if next == '"' || next == '\\' || next == '$' || next == '`' || next == '\n' {
						if next != '\n' {
							b.WriteByte(next)
						}
						pos += 2
						continue
					}
				}
				if c == '"' {
					quote = 0
					pos++
					continue
				}
				b.WriteByte(c)
				pos++
				continue
			}
			if c == ' ' || c == '\t' || c == '\n' {
				break
			}
			if c == '\'' || c == '"' {
				quote = c
				started = true
				pos++
				continue
			}
			if c == '\\' && pos+1 < len(s) {
				b.WriteByte(s[pos+1])
				started = true
				pos += 2
				continue
			}
			b.WriteByte(c)
			started = true
			pos++
		}
		return b.String(), started || b.Len() > 0
	}
	var cmd string
	for {
		w, ok := readWord()
		if !ok {
			return "", false
		}
		if isEnvAssignment(w) {
			continue
		}
		base := strings.ToLower(filepath.Base(w))
		if base == "env" || base == "command" || base == "time" || base == "nohup" || base == "sudo" {
			continue
		}
		cmd = base
		break
	}
	if cmd != "bash" && cmd != "sh" && cmd != "zsh" {
		return "", false
	}
	for {
		flag, ok := readWord()
		if !ok || !strings.HasPrefix(flag, "-") || flag == "--" {
			return "", false
		}
		if !strings.HasPrefix(flag, "--") && strings.ContainsRune(flag[1:], 'c') {
			body, ok := readWord()
			if !ok {
				return "", false
			}
			if strings.TrimSpace(s[pos:]) != "" {
				return "", false
			}
			return body, true
		}
	}
}

func workspaceScriptKind(header string) string {
	for _, seg := range workspaceShellSegments(header) {
		words := workspaceShellWords(seg)
		if len(words) == 0 || !strings.Contains(seg, "<<") {
			continue
		}
		for len(words) > 0 && isEnvAssignment(words[0]) {
			words = words[1:]
		}
		for len(words) > 1 {
			w := strings.ToLower(filepath.Base(stripQuotes(words[0])))
			if w == "sudo" || w == "env" || w == "command" || w == "time" || w == "nohup" {
				words = words[1:]
				for len(words) > 0 && (strings.HasPrefix(words[0], "-") || isEnvAssignment(words[0])) {
					words = words[1:]
				}
				continue
			}
			break
		}
		if len(words) == 0 {
			continue
		}
		cmd := strings.ToLower(filepath.Base(stripQuotes(words[0])))
		if strings.HasPrefix(cmd, "python") {
			return "python"
		}
		if cmd == "node" || cmd == "nodejs" {
			return "node"
		}
	}
	return ""
}

func stripQuotes(s string) string {
	return strings.Trim(s, "'\"")
}

func processShellLine(line string, st *workspaceShellState, root string, depth int) {
	for _, segment := range workspaceShellSegments(line) {
		processShellSegment(segment, st, root, depth)
	}
}

func gitWorktreeFiles(args []string) ([]string, bool) {
	// git checkout -- paths / git restore [--worktree] paths.
	// Branch checkout without paths changes the whole worktree.
	afterDash := false
	var files []string
	hasStaged := false
	hasWorktree := false
	for _, a := range args {
		if a == "--" {
			afterDash = true
			continue
		}
		if afterDash {
			files = append(files, a)
			continue
		}
		if a == "--staged" {
			hasStaged = true
			continue
		}
		if a == "--worktree" {
			hasWorktree = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		files = append(files, a)
	}
	if hasStaged && !hasWorktree && len(files) > 0 {
		return nil, false
	}
	if len(files) == 0 {
		return nil, true
	}
	if !afterDash && len(files) == 1 {
		return nil, true
	}
	return files, false
}

func processShellSegment(segment string, st *workspaceShellState, root string, depth int) {
	words := workspaceShellWords(segment)
	if len(words) == 0 {
		return
	}
	// Pull redirection targets out and remove them from command arguments.
	// Targets are only added once cwd is known to be inside the workspace.
	var args []string
	var redirects []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		switch w {
		case ">", ">>", ">|":
			if i+1 < len(words) {
				i++
				target := words[i]
				if !strings.HasPrefix(target, "&") && !strings.HasPrefix(target, "/dev/") {
					redirects = append(redirects, target)
				}
			}
			continue
		case "<":
			if i+1 < len(words) {
				i++
			}
			continue
		}
		if strings.HasPrefix(w, "<<") || strings.HasPrefix(w, "<<<") {
			continue
		}
		args = append(args, w)
	}
	if len(args) == 0 {
		return
	}
	// Leading environment assignments, and export VAR=...
	for len(args) > 0 && isEnvAssignment(args[0]) {
		key, val, _ := strings.Cut(args[0], "=")
		st.vars[key] = st.expand(val)
		args = args[1:]
	}
	if len(args) == 0 {
		return
	}
	cmd := strings.ToLower(filepath.Base(stripQuotes(args[0])))
	if cmd == "export" {
		for _, a := range args[1:] {
			if isEnvAssignment(a) {
				key, val, _ := strings.Cut(a, "=")
				st.vars[key] = st.expand(val)
			}
		}
		return
	}
	if cmd == "cd" {
		if len(args) < 2 {
			st.cwdKnown = false
			return
		}
		st.changeDir(args[1], root)
		return
	}
	if !st.cwdKnown {
		// A script that changed into /tmp or an unknown directory is outside
		// the monitored workspace until an absolute in-workspace cd returns.
		return
	}
	for _, target := range redirects {
		if strings.ContainsAny(target, "$`") {
			expanded := st.expand(target)
			if strings.ContainsAny(expanded, "$`") && !isTempOutsidePath(expanded) {
				st.scope.unknown = true
				continue
			}
		}
		st.addTarget(target, false, root)
	}
	base := args[0]
	// Ignore wrappers like sudo/env/command/time before the real command.
	for _, wrapper := range []string{"sudo", "env", "command", "time", "nohup"} {
		if cmd == wrapper && len(args) > 1 {
			args = args[1:]
			for len(args) > 0 && (strings.HasPrefix(args[0], "-") || isEnvAssignment(args[0])) {
				args = args[1:]
			}
			if len(args) == 0 {
				return
			}
			base = args[0]
			cmd = strings.ToLower(filepath.Base(stripQuotes(base)))
			break
		}
	}
	rest := args[1:]

	switch cmd {
	case "tee":
		for _, a := range rest {
			if !strings.HasPrefix(a, "-") {
				st.addTarget(a, false, root)
			}
		}
	case "sed":
		if hasInPlace(rest) {
			for _, a := range sedFileArgs(rest) {
				st.addTarget(a, false, root)
			}
		}
	case "perl":
		if hasPerlInPlace(rest) {
			for _, a := range perlFileArgs(rest) {
				st.addTarget(a, false, root)
			}
		}
	case "gofmt", "goimports":
		if hasWordFlag(rest, "-w") {
			for _, a := range nonFlagArgs(rest) {
				st.addTarget(a, st.pathIsDir(a, root), root)
			}
		}
	case "rustfmt", "swiftformat", "black":
		files := nonFlagArgs(rest)
		if len(files) == 0 {
			st.scope.unknown = true
		} else {
			for _, a := range files {
				st.addTarget(a, st.pathIsDir(a, root), root)
			}
		}
	case "clang-format":
		if hasWordFlag(rest, "-i") {
			for _, a := range nonFlagArgs(rest) {
				st.addTarget(a, st.pathIsDir(a, root), root)
			}
		}
	case "prettier":
		if hasWordFlag(rest, "-w") || hasWordFlag(rest, "--write") {
			files := nonFlagArgs(rest)
			if len(files) == 0 {
				st.scope.unknown = true
			} else {
				for _, a := range files {
					st.addTarget(a, st.pathIsDir(a, root), root)
				}
			}
		}
	case "eslint":
		if hasWordFlag(rest, "--fix") {
			files := nonFlagArgs(rest)
			if len(files) == 0 {
				st.scope.unknown = true
			} else {
				for _, a := range files {
					st.addTarget(a, st.pathIsDir(a, root), root)
				}
			}
		}
	case "ruff":
		if len(rest) > 0 && (rest[0] == "format" || (rest[0] == "check" && hasWordFlag(rest[1:], "--fix"))) {
			files := nonFlagArgs(rest[1:])
			if len(files) == 0 {
				st.scope.unknown = true
			} else {
				for _, a := range files {
					st.addTarget(a, st.pathIsDir(a, root), root)
				}
			}
		}
	case "cargo":
		if len(rest) > 0 && rest[0] == "fmt" {
			st.scope.unknown = true
		}
	case "xcodegen":
		st.scope.unknown = true
	case "pod":
		if len(rest) > 0 && rest[0] == "install" {
			st.scope.unknown = true
		}
	case "bash", "sh", "zsh":
		for i, a := range rest {
			if a == "--" {
				break
			}
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && strings.ContainsRune(a[1:], 'c') && i+1 < len(rest) {
				processShellScript(rest[i+1], st, root, depth+1)
				break
			}
		}
	case "git":
		if len(rest) > 0 {
			switch rest[0] {
			case "checkout", "restore":
				files, unknown := gitWorktreeFiles(rest[1:])
				for _, f := range files {
					st.addTarget(f, st.pathIsDir(f, root), root)
				}
				if unknown {
					st.scope.unknown = true
				}
			case "apply":
				if !hasAnyFlag(rest[1:], "--check", "--stat", "--numstat", "--summary") {
					st.scope.unknown = true
				}
			case "cherry-pick", "rebase", "merge", "pull":
				st.scope.unknown = true
			case "reset":
				for _, a := range rest[1:] {
					if a == "--hard" || a == "--merge" || a == "--keep" {
						st.scope.unknown = true
					}
				}
			}
		}
	case "patch":
		st.scope.unknown = true
	case "go":
		if len(rest) > 0 {
			switch rest[0] {
			case "fmt":
				for _, a := range nonFlagArgs(rest[1:]) {
					pkg := strings.TrimSuffix(a, "/...")
					if pkg == "" || pkg == "." || pkg == "./..." {
						st.addTarget(".", true, root)
					} else if strings.HasPrefix(pkg, "./") || !filepath.IsAbs(pkg) {
						st.addTarget(pkg, true, root)
					}
				}
			case "mod":
				if len(rest) > 1 && rest[1] == "tidy" {
					st.addTarget("go.mod", false, root)
					st.addTarget("go.sum", false, root)
				}
			case "get":
				st.addTarget("go.mod", false, root)
				st.addTarget("go.sum", false, root)
			case "generate":
				st.scope.unknown = true
			}
		}
	case "touch", "truncate":
		for _, a := range nonFlagArgs(rest) {
			st.addTarget(a, false, root)
		}
	case "rm":
		recursive := false
		for _, a := range rest {
			if strings.HasPrefix(a, "-") && !strings.HasPrefix(a, "--") && (strings.Contains(a, "r") || strings.Contains(a, "R")) {
				recursive = true
			}
			if a == "--recursive" {
				recursive = true
			}
		}
		for _, a := range nonFlagArgs(rest) {
			st.addTarget(a, recursive || st.pathIsDir(a, root), root)
		}
	case "mv":
		files := nonFlagArgs(rest)
		for i, a := range files {
			dir := st.pathIsDir(a, root)
			if i == len(files)-1 && len(files) > 2 {
				dir = true
			}
			st.addTarget(a, dir, root)
		}
	case "cp", "ditto":
		files := nonFlagArgs(rest)
		if len(files) >= 2 {
			dest := files[len(files)-1]
			st.addTarget(dest, st.pathIsDir(dest, root) || len(files) > 2, root)
		}
	case "install":
		files := nonFlagArgs(rest)
		if len(files) >= 2 {
			dest := files[len(files)-1]
			st.addTarget(dest, st.pathIsDir(dest, root) || len(files) > 2, root)
		}
	case "python", "python3", "python3.11", "python3.12", "python3.13", "python3.14", "python3.9":
		if i := indexOf(rest, "-c"); i >= 0 && i+1 < len(rest) {
			workspaceScanPythonScript(rest[i+1], st, root)
		}
	case "node", "nodejs":
		if i := firstIndex(rest, "-e", "--eval"); i >= 0 && i+1 < len(rest) {
			workspaceScanJSScript(rest[i+1], st, root)
		}
	}
}

func isEnvAssignment(s string) bool {
	i := strings.IndexByte(s, '=')
	if i <= 0 {
		return false
	}
	for j := 0; j < i; j++ {
		c := s[j]
		if j == 0 && !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')) {
			return false
		}
		if !(c == '_' || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')) {
			return false
		}
	}
	return true
}

func (st *workspaceShellState) expand(raw string) string {
	if !strings.Contains(raw, "$") {
		return raw
	}
	out := raw
	for pass := 0; pass < 4 && strings.Contains(out, "$"); pass++ {
		next := reShellVar.ReplaceAllStringFunc(out, func(m string) string {
			name := reShellVar.FindStringSubmatch(m)[1]
			if v, ok := st.vars[name]; ok {
				return v
			}
			if v := os.Getenv(name); v != "" {
				return v
			}
			return m
		})
		if next == out {
			break
		}
		out = next
	}
	return out
}

func (st *workspaceShellState) absolute(raw, root string) (string, bool) {
	raw = stripQuotes(strings.TrimSpace(raw))
	if raw == "" || strings.HasPrefix(raw, "-") {
		return "", false
	}
	raw = st.expand(raw)
	if strings.ContainsAny(raw, "$`") {
		return "", false
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		raw = filepath.Join(os.Getenv("HOME"), strings.TrimPrefix(raw, "~"))
	}
	if !filepath.IsAbs(raw) {
		base := root
		if st.cwd != "." && st.cwd != "" {
			base = filepath.Join(root, filepath.FromSlash(st.cwd))
		}
		raw = filepath.Join(base, raw)
	}
	return workspaceCanonicalPath(filepath.Clean(raw)), true
}

func (st *workspaceShellState) changeDir(raw, root string) {
	abs, ok := st.absolute(raw, root)
	if !ok {
		st.cwdKnown = false
		return
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		st.cwdKnown = false
		return
	}
	if rel == "" || rel == "." {
		st.cwd = "."
	} else {
		st.cwd = filepath.ToSlash(rel)
	}
	st.cwdKnown = true
	st.vars["PWD"] = abs
}

func (st *workspaceShellState) relTarget(raw, root string) (string, bool) {
	abs, ok := st.absolute(raw, root)
	if !ok {
		return "", false
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	if rel == "" || rel == "." {
		return ".", true
	}
	return filepath.ToSlash(rel), true
}

func (st *workspaceShellState) addTarget(raw string, dir bool, root string) {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "/dev/null" || strings.HasPrefix(raw, "&") || workspaceBackupTarget(raw) {
		return
	}
	dir = dir || strings.HasSuffix(raw, "/")
	// Preserve wildcard tokens as a glob claim instead of cleaning them.
	if strings.ContainsAny(raw, "*?[") {
		abs, ok := st.absolute(filepath.Dir(raw), root)
		if !ok {
			return
		}
		rel, err := filepath.Rel(root, abs)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return
		}
		pattern := filepath.ToSlash(filepath.Join(rel, filepath.Base(raw)))
		pattern = strings.TrimPrefix(pattern, "./")
		st.scope.targets = append(st.scope.targets, pattern)
		return
	}
	rel, inside := st.relTarget(raw, root)
	if !inside {
		return
	}
	if dir {
		if rel == "." {
			st.scope.targets = append(st.scope.targets, "./")
		} else {
			st.scope.targets = append(st.scope.targets, rel+"/")
		}
		return
	}
	st.scope.targets = append(st.scope.targets, rel)
}

func (st *workspaceShellState) pathIsDir(raw, root string) bool {
	abs, ok := st.absolute(raw, root)
	if !ok {
		return false
	}
	info, err := os.Stat(abs)
	return err == nil && info.IsDir()
}

func hasInPlace(args []string) bool {
	for _, a := range args {
		if a == "-i" || strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return true
		}
	}
	return false
}

func hasPerlInPlace(args []string) bool {
	for _, a := range args {
		if strings.HasPrefix(a, "-i") || a == "--in-place" || strings.HasPrefix(a, "--in-place=") {
			return true
		}
		if a == "--" {
			break
		}
	}
	return false
}

func sedFileArgs(args []string) []string {
	var files []string
	hasScriptExpr := false
	afterDash := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if afterDash {
			files = append(files, a)
			continue
		}
		if a == "--" {
			afterDash = true
			continue
		}
		if a == "-e" || a == "--expression" {
			hasScriptExpr = true
			i++
			continue
		}
		if a == "-f" || a == "--file" {
			hasScriptExpr = true
			i++
			continue
		}
		if a == "-i" {
			if i+1 < len(args) && (args[i+1] == "" || ((strings.HasPrefix(args[i+1], ".") || strings.HasSuffix(args[i+1], "~")) && len(nonFlagArgs(args[i+2:])) >= 2)) {
				i++
			}
			continue
		}
		if strings.HasPrefix(a, "-") {
			// -i may carry the backup suffix inline: -i.bak.
			continue
		}
		if a == "" {
			// BSD sed spells "no backup suffix" as an empty argument after -i.
			continue
		}
		if !hasScriptExpr && len(files) == 0 {
			// First positional is the sed script expression.
			hasScriptExpr = true
			continue
		}
		files = append(files, a)
	}
	return files
}

func perlFileArgs(args []string) []string {
	var files []string
	skipNext := false
	hasCode := false
	for i := 0; i < len(args); i++ {
		a := args[i]
		if skipNext {
			skipNext = false
			continue
		}
		if a == "-e" || a == "-E" {
			hasCode = true
			skipNext = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if hasCode {
			files = append(files, a)
		}
	}
	return files
}

func hasAnyFlag(args []string, flags ...string) bool {
	for _, a := range args {
		if a == "--" {
			break
		}
		for _, f := range flags {
			if a == f {
				return true
			}
		}
	}
	return false
}

func isTempOutsidePath(p string) bool {
	p = strings.TrimSpace(p)
	for _, prefix := range []string{"/tmp/", "/private/tmp/", "/var/folders/", "/private/var/folders/", "/dev/"} {
		if strings.HasPrefix(p, prefix) || p == strings.TrimSuffix(prefix, "/") {
			return true
		}
	}
	return false
}

func isOutsideWorkspaceExpr(expr string) bool {
	expr = strings.TrimSpace(expr)
	if m := reQuotedPath.FindStringSubmatch(expr); m != nil {
		if strings.HasPrefix(expr, "'") || strings.HasPrefix(expr, `"`) ||
			strings.HasPrefix(expr, "f'") || strings.HasPrefix(expr, `f"`) ||
			strings.HasPrefix(expr, "r'") || strings.HasPrefix(expr, `r"`) ||
			strings.HasPrefix(expr, "Path(") || strings.HasPrefix(expr, "pathlib.Path(") {
			return isTempOutsidePath(m[1])
		}
	}
	return false
}

func hasWordFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || (strings.HasPrefix(a, flag) && len(a) > len(flag) && !strings.HasPrefix(a, "--")) {
			return true
		}
	}
	return false
}

func nonFlagArgs(args []string) []string {
	var out []string
	afterDash := false
	for _, a := range args {
		if afterDash {
			out = append(out, a)
			continue
		}
		if a == "--" {
			afterDash = true
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if a == "" {
			continue
		}
		out = append(out, a)
	}
	return out
}

func indexOf(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

func firstIndex(args []string, wants ...string) int {
	for i, a := range args {
		for _, w := range wants {
			if a == w {
				return i
			}
		}
	}
	return -1
}

// workspaceShellSegments splits one shell line on ; | && || and background &
// while respecting quotes. Redirection forms like >&2 and &>file stay in the
// same segment.
func workspaceShellSegments(line string) []string {
	var out []string
	start := 0
	var quote byte
	escaped := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' || c == '`' {
			quote = c
			continue
		}
		if c == ';' || c == '|' || c == '&' {
			if c == '&' {
				if i+1 < len(line) && line[i+1] == '&' {
					out = append(out, line[start:i])
					i++
					start = i + 1
					continue
				}
				// Keep redirections (>&2, 2>&1, &>file) in the segment.
				if i+1 < len(line) && (line[i+1] == '>' || (line[i+1] >= '0' && line[i+1] <= '9')) {
					continue
				}
				if i > 0 && line[i-1] == '>' {
					continue
				}
				if i+1 < len(line) && line[i+1] != ' ' && line[i+1] != '\t' && line[i+1] != ';' && line[i+1] != '|' {
					continue
				}
			}
			out = append(out, line[start:i])
			if c == '|' && i+1 < len(line) && line[i+1] == '|' {
				i++
			}
			start = i + 1
		}
	}
	out = append(out, line[start:])
	return out
}

// workspaceShellWords tokenizes a shell segment, removing quotes and turning
// output redirections into standalone ">" / ">>" / ">|" tokens. Heredoc
// introducers (<<EOF) are skipped; the heredoc body is handled separately.
func workspaceShellWords(s string) []string {
	var out []string
	var cur strings.Builder
	inWord := false
	flush := func() {
		if inWord {
			out = append(out, cur.String())
			cur.Reset()
			inWord = false
		}
	}
	var quote byte
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if escaped {
			cur.WriteByte(c)
			inWord = true
			escaped = false
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			} else {
				cur.WriteByte(c)
				inWord = true
			}
			continue
		}
		if c == '\\' {
			escaped = true
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			inWord = true
			continue
		}
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			flush()
			continue
		}
		if c == '>' {
			if cur.Len() > 0 && allDigits(cur.String()) {
				cur.Reset()
				inWord = false
			}
			flush()
			if i+1 < len(s) && s[i+1] == '>' {
				out = append(out, ">>")
				i++
			} else if i+1 < len(s) && s[i+1] == '|' {
				out = append(out, ">|")
				i++
			} else {
				out = append(out, ">")
			}
			continue
		}
		if c == '<' {
			if i+1 < len(s) && s[i+1] == '<' {
				flush()
				i += 2
				if i < len(s) && s[i] == '-' {
					i++
				}
				for i < len(s) && s[i] == ' ' {
					i++
				}
				// Skip the delimiter word.
				for i < len(s) && s[i] != ' ' && s[i] != '\t' && s[i] != ';' && s[i] != '|' {
					i++
				}
				i--
				continue
			}
			flush()
			out = append(out, "<")
			continue
		}
		cur.WriteByte(c)
		inWord = true
	}
	flush()
	return out
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// workspaceMaskStrings replaces Python string contents and comments with
// spaces while preserving length and the quote delimiters, so call positions
// can be found in the masked text and their arguments read from the original.
func workspaceMaskPython(script string) string {
	b := []byte(script)
	out := make([]byte, len(b))
	copy(out, b)
	var quote byte
	triple := false
	inComment := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		if inComment {
			if c == '\n' {
				inComment = false
			} else {
				out[i] = ' '
			}
			continue
		}
		if quote != 0 {
			if triple {
				if i+2 < len(b) && b[i] == quote && b[i+1] == quote && b[i+2] == quote {
					out[i], out[i+1], out[i+2] = ' ', ' ', ' '
					i += 2
					quote = 0
					triple = false
					continue
				}
				if c != '\n' {
					out[i] = ' '
				}
				continue
			}
			if c == '\\' && i+1 < len(b) {
				out[i], out[i+1] = ' ', ' '
				i++
				continue
			}
			if c == quote {
				quote = 0
				continue
			}
			if c != '\n' {
				out[i] = ' '
			}
			continue
		}
		if c == '#' {
			inComment = true
			out[i] = ' '
			continue
		}
		if c == '\'' || c == '"' {
			if i+2 < len(b) && b[i+1] == c && b[i+2] == c {
				quote, triple = c, true
				out[i], out[i+1], out[i+2] = ' ', ' ', ' '
				i += 2
				continue
			}
			quote = c
			triple = false
			continue
		}
	}
	return string(out)
}

func workspaceSplitArgs(args string) []string {
	var out []string
	start := 0
	var quote byte
	depth := 0
	escaped := false
	for i := 0; i < len(args); i++ {
		c := args[i]
		if escaped {
			escaped = false
			continue
		}
		if c == '\\' && quote != '\'' {
			escaped = true
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == '(' || c == '[' || c == '{' {
			depth++
		} else if c == ')' || c == ']' || c == '}' {
			if depth > 0 {
				depth--
			}
		} else if c == ',' && depth == 0 {
			out = append(out, strings.TrimSpace(args[start:i]))
			start = i + 1
		}
	}
	if strings.TrimSpace(args[start:]) != "" {
		out = append(out, strings.TrimSpace(args[start:]))
	}
	return out
}

func workspacePyModeWrite(arg string) (write bool, known bool) {
	arg = strings.TrimSpace(arg)
	arg = strings.TrimPrefix(arg, "mode=")
	arg = strings.TrimSpace(arg)
	if len(arg) >= 2 && (arg[0] == '\'' || arg[0] == '"') {
		s := stripQuotes(arg)
		if strings.ContainsAny(s, "wax+") {
			return true, true
		}
		return false, true
	}
	return false, false
}

func workspaceCodeStatements(orig, mask string) [][2]string {
	var out [][2]string
	start := 0
	limit := len(mask)
	if len(orig) < limit {
		limit = len(orig)
	}
	for i := 0; i < limit; i++ {
		if mask[i] == ';' {
			out = append(out, [2]string{orig[start:i], mask[start:i]})
			start = i + 1
		}
	}
	out = append(out, [2]string{orig[start:limit], mask[start:limit]})
	return out
}

func workspaceIsIdentByte(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func workspaceOpenArgs(args []string) (fileExpr string, write, known bool) {
	modeArg := ""
	for _, raw := range args {
		a := strings.TrimSpace(raw)
		if a == "" {
			continue
		}
		if strings.HasPrefix(a, "mode=") {
			modeArg = strings.TrimSpace(strings.TrimPrefix(a, "mode="))
			continue
		}
		if strings.Contains(a, "=") && !strings.HasPrefix(a, "'") && !strings.HasPrefix(a, `"`) {
			continue
		}
		if fileExpr == "" {
			fileExpr = a
			continue
		}
		if modeArg == "" {
			modeArg = a
		}
	}
	if fileExpr == "" {
		return "", false, false
	}
	if modeArg == "" {
		return fileExpr, false, true
	}
	w, ok := workspacePyModeWrite(modeArg)
	return fileExpr, w, ok
}

func collectPyListPaths(origLines, maskLines []string, startLine, bracketCol int) []string {
	var ps []string
	depth := 1
	const maxListLines = 200
	for j := startLine; j < len(maskLines) && j-startLine < maxListLines; j++ {
		ml := maskLines[j]
		ol := ""
		if j < len(origLines) {
			ol = origLines[j]
		}
		col := 0
		if j == startLine {
			col = bracketCol + 1
		}
		end := len(ml)
		for k := col; k < len(ml); k++ {
			if ml[k] == '[' {
				depth++
			} else if ml[k] == ']' {
				depth--
				if depth == 0 {
					end = k
					break
				}
			}
		}
		if col < len(ol) {
			origEnd := end
			if origEnd > len(ol) {
				origEnd = len(ol)
			}
			for _, idx := range reQuotedPath.FindAllStringSubmatchIndex(ol[col:origEnd], -1) {
				qStart := col + idx[0]
				if qStart < len(ml) && (ml[qStart] == '\'' || ml[qStart] == '"') {
					ps = append(ps, ol[col+idx[2]:col+idx[3]])
				}
			}
		}
		if depth == 0 {
			break
		}
	}
	return ps
}

func workspaceScanPythonScript(script string, st *workspaceShellState, root string) {
	masked := workspaceMaskPython(script)
	origLines := strings.Split(script, "\n")
	maskLines := strings.Split(masked, "\n")
	varPaths := map[string][]string{}
	handles := map[string]bool{}
	resolve := func(expr string) ([]string, bool) {
		expr = strings.TrimSpace(expr)
		if expr == "" {
			return nil, false
		}
		if strings.Contains(expr, "Path(") {
			if strings.Contains(expr, "/") {
				parts := strings.Split(expr, "/")
				var segs []string
				okAll := true
				for _, part := range parts {
					part = strings.TrimSpace(part)
					if q := reQuotedPath.FindStringSubmatch(part); q != nil && (strings.HasPrefix(part, "Path(") || strings.HasPrefix(part, "pathlib.Path(") || strings.HasPrefix(part, "'") || strings.HasPrefix(part, `"`)) {
						segs = append(segs, q[1])
						continue
					}
					if m := regexp.MustCompile(`^(?:pathlib\.)?Path\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)$`).FindStringSubmatch(part); m != nil {
						if ps, ok := varPaths[m[1]]; ok && len(ps) == 1 {
							segs = append(segs, ps[0])
							continue
						}
					}
					if ps, ok := varPaths[part]; ok && len(ps) == 1 {
						segs = append(segs, ps[0])
						continue
					}
					okAll = false
					break
				}
				if okAll && len(segs) > 0 {
					return []string{filepath.ToSlash(filepath.Join(segs...))}, false
				}
			}
			if q := reQuotedPath.FindStringSubmatch(expr); q != nil {
				return []string{q[1]}, false
			}
			if m := regexp.MustCompile(`Path\(\s*([A-Za-z_][A-Za-z0-9_]*)\s*\)`).FindStringSubmatch(expr); m != nil {
				if ps, ok := varPaths[m[1]]; ok {
					return ps, false
				}
			}
			return nil, true
		}
		if len(expr) >= 2 && (expr[0] == '\'' || expr[0] == '"') {
			return []string{stripQuotes(expr)}, false
		}
		if ps, ok := varPaths[expr]; ok {
			return ps, false
		}
		return nil, true
	}
	writeTarget := func(expr string, dir bool) {
		if isOutsideWorkspaceExpr(expr) {
			return
		}
		ps, unresolved := resolve(expr)
		if unresolved {
			st.scope.unknown = true
			return
		}
		for _, p := range ps {
			st.addTarget(p, dir, root)
		}
	}
	for i, mlLine := range maskLines {
		olLine := ""
		if i < len(origLines) {
			olLine = origLines[i]
		}
		for _, stmt := range workspaceCodeStatements(olLine, mlLine) {
			ol, ml := stmt[0], stmt[1]
			// Ordered variable tracking: a script may edit several files by
			// reassigning p before each open(p, 'w').
			handledAssign := false
			if m := rePyForList.FindStringSubmatch(ml); m != nil {
				if idx := strings.Index(ml, "["); idx >= 0 {
					offset := 0
					if pos := strings.Index(mlLine, ml); pos >= 0 {
						offset = pos
					}
					if ps := collectPyListPaths(origLines, maskLines, i, offset+idx); len(ps) > 0 {
						varPaths[m[1]] = ps
					}
				}
			} else if m := rePyForVar.FindStringSubmatch(ml); m != nil {
				if ps, ok := varPaths[m[2]]; ok {
					varPaths[m[1]] = append([]string(nil), ps...)
				}
			} else if m := rePyAssignList.FindStringSubmatch(ml); m != nil {
				if idx := strings.Index(ml, "["); idx >= 0 {
					offset := 0
					if pos := strings.Index(mlLine, ml); pos >= 0 {
						offset = pos
					}
					if ps := collectPyListPaths(origLines, maskLines, i, offset+idx); len(ps) > 0 {
						varPaths[m[1]] = ps
					}
					handledAssign = true
				}
			} else if rePyMaskAssignPath.MatchString(ml) {
				if m := rePyAssignPath.FindStringSubmatch(ol); m != nil {
					varPaths[m[1]] = []string{m[2]}
					handledAssign = true
				}
			} else if rePyMaskAssignPathVar.MatchString(ml) {
				if m := rePyAssignPathVar.FindStringSubmatch(ol); m != nil {
					if ps, ok := varPaths[m[2]]; ok {
						varPaths[m[1]] = append([]string(nil), ps...)
					}
					handledAssign = true
				}
			} else if rePyMaskAssignStr.MatchString(ml) {
				if m := rePyAssignStr.FindStringSubmatch(ol); m != nil {
					varPaths[m[1]] = []string{m[2]}
					handledAssign = true
				}
			} else if rePyMaskAlias.MatchString(ml) {
				if m := rePyAlias.FindStringSubmatch(ol); m != nil {
					if ps, ok := varPaths[m[2]]; ok {
						varPaths[m[1]] = append([]string(nil), ps...)
					}
				}
			}
			if m := rePyHandleEq.FindStringSubmatch(ol); m != nil {
				handles[m[1]] = true
			}
			if loc := rePyOpenCall.FindStringIndex(ml); loc != nil && loc[1] <= len(ol) {
				rest := ol[loc[1]:]
				if colon := strings.IndexByte(rest, ':'); colon >= 0 {
					rest = rest[:colon]
				}
				if m := rePyHandleAs.FindStringSubmatch(rest); m != nil {
					handles[m[1]] = true
				}
			}
			// open(...) calls. Skip receiver methods like Image.open.
			for _, loc := range rePyOpenCall.FindAllStringIndex(ml, -1) {
				if loc[0] > 0 {
					prev := loc[0] - 1
					if ml[prev] == '.' {
						end := prev
						start := end
						for start > 0 && workspaceIsIdentByte(ml[start-1]) {
							start--
						}
						recv := ml[start:end]
						if recv != "io" && recv != "codecs" {
							continue
						}
					} else if workspaceIsIdentByte(ml[prev]) {
						continue
					}
				}
				call := ol[loc[0]:loc[1]]
				openIdx := strings.Index(call, "open")
				if openIdx < 0 {
					continue
				}
				inner := call[openIdx+len("open"):]
				inner = strings.TrimSpace(inner)
				inner = strings.TrimPrefix(inner, "(")
				inner = strings.TrimSuffix(inner, ")")
				args := workspaceSplitArgs(inner)
				if len(args) == 0 {
					continue
				}
				fileExpr, w, known := workspaceOpenArgs(args)
				if !known {
					st.scope.unknown = true
					continue
				}
				if w && fileExpr != "" {
					writeTarget(fileExpr, false)
				}
				if handledAssign {
					// open(p, 'w') alone has no file receiver; the handle is
					// captured by the assignment check above when present.
				}
			}
			for _, loc := range rePyWriteMeth.FindAllStringSubmatchIndex(ml, -1) {
				if len(loc) < 6 {
					continue
				}
				recv := ol[loc[2]:loc[3]]
				if handles[recv] || recv == "os" {
					continue
				}
				writeTarget(recv, false)
			}
			for _, loc := range rePyOpenMeth.FindAllStringIndex(ml, -1) {
				recvOrig := ol[loc[0]:loc[1]]
				if dot := strings.Index(recvOrig, ".open"); dot >= 0 {
					recvOrig = recvOrig[:dot]
				}
				recvName := strings.TrimSpace(recvOrig)
				if _, ok := varPaths[recvName]; !ok && !strings.HasPrefix(recvName, "Path(") {
					continue
				}
				openAt := strings.Index(ol[loc[0]:], ".open")
				if openAt < 0 {
					continue
				}
				pos := loc[0] + openAt + len(".open")
				for pos < len(ol) && ol[pos] != '(' {
					pos++
				}
				if pos >= len(ol) {
					continue
				}
				end := strings.IndexByte(ol[pos:], ')')
				if end < 0 {
					continue
				}
				inner := ol[pos+1 : pos+end]
				args := workspaceSplitArgs(inner)
				if len(args) == 0 {
					continue
				}
				_, w, known := workspaceOpenArgs(append([]string{"x"}, args...))
				if !known {
					st.scope.unknown = true
					continue
				}
				if w {
					writeTarget(recvName, false)
				}
			}
			for _, m := range rePyShutil.FindAllStringSubmatch(ol, -1) {
				args := workspaceSplitArgs(m[2])
				if len(args) < 1 {
					continue
				}
				if m[1] == "rmtree" {
					writeTarget(args[0], true)
					continue
				}
				writeTarget(args[len(args)-1], false)
				if m[1] == "move" && len(args) >= 2 {
					writeTarget(args[0], false)
				}
			}
			for _, m := range rePyReplace.FindAllStringSubmatch(ol, -1) {
				args := workspaceSplitArgs(m[1])
				for _, a := range args {
					writeTarget(a, false)
				}
			}
			for _, m := range rePyRemove.FindAllStringSubmatch(ol, -1) {
				args := workspaceSplitArgs(m[1])
				if len(args) > 0 {
					writeTarget(args[0], false)
				}
			}
		}
	}
}

func workspaceScanJSScript(script string, st *workspaceShellState, root string) {
	vars := map[string][]string{}
	for _, line := range strings.Split(script, "\n") {
		if m := reJSAssign.FindStringSubmatch(line); m != nil {
			vars[m[1]] = []string{m[2]}
		}
	}
	resolve := func(expr string) ([]string, bool) {
		expr = strings.TrimSpace(expr)
		if len(expr) >= 2 && (expr[0] == '\'' || expr[0] == '"') {
			return []string{stripQuotes(expr)}, false
		}
		if ps, ok := vars[expr]; ok {
			return ps, false
		}
		return nil, true
	}
	writeTarget := func(expr string, dir bool) {
		if isOutsideWorkspaceExpr(expr) {
			return
		}
		ps, unresolved := resolve(expr)
		if unresolved {
			st.scope.unknown = true
			return
		}
		for _, p := range ps {
			st.addTarget(p, dir, root)
		}
	}
	for _, m := range reJSWrite.FindAllStringSubmatch(script, -1) {
		args := workspaceSplitArgs(m[2])
		if len(args) < 1 {
			continue
		}
		switch m[1] {
		case "writeFileSync", "writeFile", "appendFileSync", "appendFile":
			writeTarget(args[0], false)
		case "unlinkSync", "unlink", "rmSync", "rm":
			writeTarget(args[0], false)
		case "renameSync", "rename", "copyFileSync", "copyFile":
			writeTarget(args[len(args)-1], false)
		}
	}
}
