package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"jijm/internal/fileutil"
	"jijm/internal/model"
)

// EngineEnvPath returns this host's engine credential store. It lives next
// to settings.json (or at $JIJM_ENGINE_ENV), so every machine carries its
// own: a desktop managed by other means never creates the file and the
// feature is a no-op there, a headless host opts in by creating it.
func EngineEnvPath() string {
	if p := strings.TrimSpace(os.Getenv("JIJM_ENGINE_ENV")); p != "" {
		return p
	}
	settings := SettingsPath()
	if settings == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(settings), "engine-env.json")
}

// EngineEnvEntry is one structured credential for engine subprocesses.
type EngineEnvEntry struct {
	Key     string   `json:"key"`
	Value   string   `json:"value"`
	Enabled bool     `json:"enabled"`
	Engines []string `json:"engines,omitempty"` // empty = all engines
}

type engineEnvFile struct {
	Entries []EngineEnvEntry `json:"entries"`
}

var ErrInvalidEngineEnvKey = errors.New("core: invalid engine env key (want [A-Za-z_][A-Za-z0-9_]*)")

func ValidEngineEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		switch {
		case r == '_':
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// LoadEngineEnvStore reads the structured store. A missing file is not an
// error: it means this host has not opted in.
func LoadEngineEnvStore(path string) ([]EngineEnvEntry, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil, nil
	}
	var file engineEnvFile
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	return file.Entries, nil
}

// SaveEngineEnvStore persists entries sorted by key, atomically at 0600.
// An empty store removes the file (absent means not opted in).
func SaveEngineEnvStore(path string, entries []EngineEnvEntry) error {
	if path == "" {
		return errors.New("core: engine env path is empty")
	}
	for _, e := range entries {
		if !ValidEngineEnvKey(e.Key) {
			return ErrInvalidEngineEnvKey
		}
	}
	if len(entries) == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	sorted := append([]EngineEnvEntry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Key < sorted[j].Key })
	raw, err := json.MarshalIndent(engineEnvFile{Entries: sorted}, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	return fileutil.WriteFileAtomic(path, raw, fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o755,
		NoSync:  true,
	})
}

func FindEngineEnvEntry(entries []EngineEnvEntry, key string) (EngineEnvEntry, bool) {
	for _, e := range entries {
		if e.Key == key {
			return e, true
		}
	}
	return EngineEnvEntry{}, false
}

// UpsertEngineEnvEntry inserts or replaces by key, preserving list order of
// the remaining entries.
func UpsertEngineEnvEntry(entries []EngineEnvEntry, entry EngineEnvEntry) []EngineEnvEntry {
	for i, e := range entries {
		if e.Key == entry.Key {
			entries[i] = entry
			return entries
		}
	}
	return append(entries, entry)
}

func RemoveEngineEnvEntry(entries []EngineEnvEntry, key string) []EngineEnvEntry {
	out := entries[:0]
	for _, e := range entries {
		if e.Key != key {
			out = append(out, e)
		}
	}
	return out
}

// EngineEnvViews projects entries for display: no values, plus the host's
// applicability judgment supplied by applicable().
func EngineEnvViews(entries []EngineEnvEntry, applicable func(engines []string) bool) []model.EngineEnvEntryView {
	views := make([]model.EngineEnvEntryView, 0, len(entries))
	for _, e := range entries {
		views = append(views, model.EngineEnvEntryView{
			Key:     e.Key,
			Enabled: e.Enabled,
			Engines: e.Engines,
			Applied: e.Enabled && applicable(e.Engines),
		})
	}
	sort.Slice(views, func(i, j int) bool { return views[i].Key < views[j].Key })
	return views
}

// EngineEnvMap returns the values to inject: enabled entries that are
// applicable on this host.
func EngineEnvMap(entries []EngineEnvEntry, applicable func(engines []string) bool) map[string]string {
	env := map[string]string{}
	for _, e := range entries {
		if e.Enabled && applicable(e.Engines) {
			env[e.Key] = e.Value
		}
	}
	return env
}

// SortedEngineEnvKeys lists entry keys (never values).
func SortedEngineEnvKeys(entries []EngineEnvEntry) []string {
	keys := make([]string, 0, len(entries))
	for _, e := range entries {
		keys = append(keys, e.Key)
	}
	sort.Strings(keys)
	return keys
}

// RenderEngineEnvText renders entries as an editable export-style file:
// one `export KEY=value` per line, `#` prefixes disabled entries, and
// [engine] section headers group entries by their engine restriction
// ([all] when unrestricted). ParseEngineEnvText is its inverse.
func RenderEngineEnvText(entries []EngineEnvEntry) string {
	if len(entries) == 0 {
		return "# engine-env: no entries yet. Add lines like:\n# export OPENCODE_API_KEY=...\n"
	}
	groups := map[string][]EngineEnvEntry{}
	var groupOrder []string
	for _, e := range entries {
		name := "all"
		if len(e.Engines) > 0 {
			name = strings.Join(e.Engines, ",")
		}
		if _, ok := groups[name]; !ok {
			groupOrder = append(groupOrder, name)
		}
		groups[name] = append(groups[name], e)
	}
	sort.Slice(groupOrder, func(i, j int) bool {
		rank := func(name string) int {
			switch name {
			case "all":
				return 0
			case "claude":
				return 1
			case "pi":
				return 2
			case "codex":
				return 3
			case "agy":
				return 4
			}
			return 5
		}
		if rank(groupOrder[i]) != rank(groupOrder[j]) {
			return rank(groupOrder[i]) < rank(groupOrder[j])
		}
		return groupOrder[i] < groupOrder[j]
	})
	var b strings.Builder
	b.WriteString("# engine-env: one export per line; '#' disables a line.\n")
	for gi, name := range groupOrder {
		if gi > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("[" + name + "]\n")
		group := groups[name]
		sort.Slice(group, func(i, j int) bool { return group[i].Key < group[j].Key })
		for _, e := range group {
			if !e.Enabled {
				b.WriteByte('#')
			}
			b.WriteString("export " + e.Key + "=" + quoteEngineEnvValue(e.Value) + "\n")
		}
	}
	return b.String()
}

func quoteEngineEnvValue(value string) string {
	if value == "" || strings.ContainsAny(value, " \t#\"'\\") {
		escaped := strings.ReplaceAll(value, "\\", "\\\\")
		escaped = strings.ReplaceAll(escaped, "\"", "\\\"")
		return "\"" + escaped + "\""
	}
	return value
}

func unquoteEngineEnvValue(value string) string {
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		inner := value[1 : len(value)-1]
		inner = strings.ReplaceAll(inner, "\\\"", "\"")
		inner = strings.ReplaceAll(inner, "\\\\", "\\")
		return inner
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return value[1 : len(value)-1]
	}
	return value
}

// ParseEngineEnvText parses the editable export format. Sections are
// [all] or a comma list of engine names; a commented-out export line is a
// disabled entry for the current section.
func ParseEngineEnvText(text string) ([]EngineEnvEntry, error) {
	var entries []EngineEnvEntry
	var engines []string
	for i, rawLine := range strings.Split(text, "\n") {
		lineNo := i + 1
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			head := strings.TrimSpace(line[1 : len(line)-1])
			engines = nil
			if head != "" && head != "all" && head != "*" {
				for _, name := range strings.Split(head, ",") {
					if name = strings.TrimSpace(name); name != "" {
						engines = append(engines, name)
					}
				}
			}
			continue
		}
		enabled := true
		if strings.HasPrefix(line, "#") {
			rest := strings.TrimSpace(line[1:])
			if !strings.HasPrefix(rest, "export ") && !strings.Contains(rest, "=") {
				continue // plain comment
			}
			line = rest
			enabled = false
		}
		if rest, ok := strings.CutPrefix(line, "export "); ok {
			line = strings.TrimSpace(rest)
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, errors.New("engine env line " + itoa(lineNo) + ": want KEY=value or export KEY=value")
		}
		key = strings.TrimSpace(key)
		if !ValidEngineEnvKey(key) {
			return nil, errors.New("engine env line " + itoa(lineNo) + ": invalid key \"" + key + "\"")
		}
		entry := EngineEnvEntry{
			Key:     key,
			Value:   unquoteEngineEnvValue(strings.TrimSpace(value)),
			Enabled: enabled,
			Engines: append([]string(nil), engines...),
		}
		entries = UpsertEngineEnvEntry(entries, entry)
	}
	return entries, nil
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}
