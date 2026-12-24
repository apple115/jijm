package memory

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

func readFile(path string) ([]byte, error) { return os.ReadFile(path) }

func statFile(path string) (os.FileInfo, error) { return os.Stat(path) }

func isNotExist(err error) bool { return errors.Is(err, os.ErrNotExist) }

type entryDir struct {
	dir       string
	scope     Scope
	projectID string

	botID string
}

func (s *Store) entriesDirs() ([]entryDir, error) {
	dirs := []entryDir{{dir: s.globalEntriesDir(), scope: ScopeGlobal}}
	projects, err := os.ReadDir(s.projectsDir())
	if err != nil {
		if isNotExist(err) {
			return dirs, nil
		}
		return nil, fmt.Errorf("memory: read projects: %w", err)
	}
	for _, project := range projects {
		if !project.IsDir() || strings.HasPrefix(project.Name(), ".") {
			continue
		}
		if !validExistingID(project.Name()) {
			continue
		}
		projectID := project.Name()
		dirs = append(dirs, entryDir{
			dir:       s.projectEntriesDir(projectID, ""),
			scope:     ScopeProject,
			projectID: projectID,
		}, entryDir{
			dir:       s.projectSharedEntriesDir(projectID),
			scope:     ScopeProjectShared,
			projectID: projectID,
		})
		prefs, err := os.ReadDir(filepath.Join(s.projectsDir(), projectID, prefsDirName))
		if err != nil && !isNotExist(err) {
			return nil, fmt.Errorf("memory: read preferences of %s: %w", projectID, err)
		}
		for _, pref := range prefs {
			if !pref.IsDir() || strings.HasPrefix(pref.Name(), ".") || !validExistingID(pref.Name()) {
				continue
			}
			dirs = append(dirs, entryDir{
				dir:       s.botPrefsEntriesDir(projectID, pref.Name()),
				scope:     ScopeBot,
				projectID: projectID,
				botID:     pref.Name(),
			})
		}

		bots, err := os.ReadDir(s.projectDir(projectID, ""))
		if err != nil {
			if isNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("memory: read projects/%s: %w", projectID, err)
		}
		for _, bot := range bots {
			if bot.Name() != botsDirName || !bot.IsDir() {
				continue
			}
			botDirs, err := os.ReadDir(filepath.Join(s.projectDir(projectID, ""), botsDirName))
			if err != nil {
				if isNotExist(err) {
					continue
				}
				return nil, fmt.Errorf("memory: read bots of %s: %w", projectID, err)
			}
			for _, botDir := range botDirs {
				if !botDir.IsDir() || strings.HasPrefix(botDir.Name(), ".") {
					continue
				}
				botID := normalizeBotID(projectID, botDir.Name())
				if botID == "" || !validExistingID(botID) {
					continue
				}
				dirs = append(dirs, entryDir{
					dir:       s.projectEntriesDir(projectID, botID),
					scope:     ScopeProject,
					projectID: projectID,
					botID:     botID,
				})
			}
		}
	}
	return dirs, nil
}

func readEntriesDir(dir entryDir) ([]Entry, error) {
	items, err := os.ReadDir(dir.dir)
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("memory: read %s: %w", dir.dir, err)
	}
	var out []Entry
	for _, item := range items {
		name := item.Name()
		if item.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".md") {
			continue
		}
		path := filepath.Join(dir.dir, name)
		e, err := entryFromFile(path, dir.scope, dir.projectID, dir.botID)
		if err != nil {
			return nil, fmt.Errorf("memory: read entry %s: %w", path, err)
		}
		if !validExistingID(e.ID) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

func sortEntries(entries []Entry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if !entries[i].Created.Equal(entries[j].Created) {
			return entries[i].Created.Before(entries[j].Created)
		}
		return entries[i].ID < entries[j].ID
	})
}

func (s *Store) loadEntries(scope Scope, projectID, botID string) ([]Entry, error) {
	if s.rows != nil && scope != ScopeGlobal {
		return s.workspaceEntries(scope, projectID, botID)
	}
	switch scope {
	case ScopeGlobal:
		return readEntriesDir(entryDir{dir: s.globalEntriesDir(), scope: ScopeGlobal})
	case ScopeProject:
		if err := validateProjectID(projectID); err != nil {
			return nil, err
		}
		botID = normalizeBotID(projectID, botID)
		if err := validateBotID(botID); err != nil {
			return nil, err
		}
		return readEntriesDir(entryDir{dir: s.projectEntriesDir(projectID, botID), scope: ScopeProject, projectID: projectID, botID: botID})
	case ScopeProjectShared:
		if err := validateProjectID(projectID); err != nil {
			return nil, err
		}
		return readEntriesDir(entryDir{dir: s.projectSharedEntriesDir(projectID), scope: ScopeProjectShared, projectID: projectID})
	case ScopeBot:
		if err := validateBotPrefs(projectID, botID); err != nil {
			return nil, err
		}
		botID = strings.TrimSpace(botID)
		return readEntriesDir(entryDir{dir: s.botPrefsEntriesDir(projectID, botID), scope: ScopeBot, projectID: projectID, botID: botID})
	case "":
		dirs, err := s.entriesDirs()
		if err != nil {
			return nil, err
		}
		var out []Entry
		for _, dir := range dirs {
			entries, err := readEntriesDir(dir)
			if err != nil {
				return nil, err
			}
			out = append(out, entries...)
		}
		return out, nil
	default:
		return nil, &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", scope)}
	}
}

func (s *Store) ListEntries(scope Scope, projectID, botID string) ([]Entry, error) {
	entries, err := s.loadEntries(scope, projectID, botID)
	if err != nil {
		return nil, err
	}
	sortEntries(entries)
	return entries, nil
}

func (s *Store) Current(scope Scope, projectID, botID string) ([]Entry, error) {
	entries, err := s.ListEntries(scope, projectID, botID)
	if err != nil {
		return nil, err
	}
	out := entries[:0]
	for _, e := range entries {
		if e.Active() {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Store) findEntry(id string) (Entry, string, error) {
	if err := validateID("id", id); err != nil {
		return Entry{}, "", err
	}
	if s.rows != nil {
		if row := s.rows[id]; row.Entry != nil {
			return *row.Entry, "", nil
		}
		entries, err := s.ListEntries(ScopeGlobal, "", "")
		if err != nil {
			return Entry{}, "", err
		}
		for _, e := range entries {
			if e.ID == id {
				return e, filepath.Join(s.globalEntriesDir(), id+".md"), nil
			}
		}
		return Entry{}, "", fmt.Errorf("memory: entry %q: %w", id, ErrNotFound)
	}
	dirs, err := s.entriesDirs()
	if err != nil {
		return Entry{}, "", err
	}
	for _, dir := range dirs {
		path := filepath.Join(dir.dir, id+".md")
		if _, statErr := statFile(path); statErr != nil {
			if isNotExist(statErr) {
				continue
			}
			return Entry{}, "", fmt.Errorf("memory: stat %s: %w", path, statErr)
		}
		e, err := entryFromFile(path, dir.scope, dir.projectID, dir.botID)
		if err != nil {
			return Entry{}, "", err
		}
		return e, path, nil
	}
	return Entry{}, "", fmt.Errorf("memory: entry %q: %w", id, ErrNotFound)
}

func (s *Store) GetEntry(id string) (Entry, error) {
	e, _, err := s.findEntry(id)
	return e, err
}

func (s *Store) WriteEntry(e Entry) (Entry, error) {
	now := s.clock()
	e.normalize(now)
	if err := e.Validate(); err != nil {
		return Entry{}, err
	}
	synced := s.rows != nil && e.Scope != ScopeGlobal
	dir, err := s.entriesDir(e.Scope, e.ProjectID, e.BotID)
	if err != nil {
		return Entry{}, err
	}
	if e.ID == "" {
		if synced {
			e.ID = workspaceID("m")
		} else {
			e.ID, err = newID("m", now, dir, s.idTaken)
			if err != nil {
				return Entry{}, err
			}
		}
	}
	if exists, err := s.tombstoneExists(e.ID); err != nil {
		return Entry{}, err
	} else if exists {
		return Entry{}, fmt.Errorf("memory: entry %q: %w", e.ID, ErrTombstoned)
	}
	if existing, _, err := s.findEntry(e.ID); err == nil {
		if existing.Scope != e.Scope || existing.ProjectID != e.ProjectID ||
			normalizeBotID(existing.ProjectID, existing.BotID) != normalizeBotID(e.ProjectID, e.BotID) {
			return Entry{}, &ValidationError{
				Field:  "id",
				Reason: fmt.Sprintf("id %q already belongs to %s memory", e.ID, describeScope(existing.Scope, existing.ProjectID, existing.BotID)),
			}
		}
	} else if !errors.Is(err, ErrNotFound) {
		return Entry{}, err
	}
	if synced {
		if err := s.persistRow(e.ID, Row{Type: "entry", Scope: e.Scope, ProjectID: e.ProjectID, BotID: e.BotID, Entry: &e}); err != nil {
			return Entry{}, err
		}
		return e, nil
	}
	switch e.Scope {
	case ScopeProject:
		err = s.ensureProjectLayout(e.ProjectID, e.BotID)
	case ScopeProjectShared:
		err = s.ensureProjectSharedLayout(e.ProjectID)
	case ScopeBot:
		err = os.MkdirAll(dir, 0700)
	}
	if err != nil {
		return Entry{}, err
	}
	if err := writeFileAtomic(filepath.Join(dir, e.ID+".md"), renderEntry(e)); err != nil {
		return Entry{}, err
	}
	if err := s.syncIndex(e.Scope, e.ProjectID, e.BotID); err != nil {
		return Entry{}, err
	}
	return e, nil
}

func (s *Store) idTaken(id string) (bool, error) {
	exists, err := s.tombstoneExists(id)
	if err != nil || exists {
		return exists, err
	}
	if _, _, err := s.findEntry(id); err == nil {
		return true, nil
	} else if !errors.Is(err, ErrNotFound) {
		return false, err
	}
	return false, nil
}

func describeScope(scope Scope, projectID, botID string) string {
	switch scope {
	case ScopeProject:
		if botID = normalizeBotID(projectID, botID); botID != "" {
			return "project " + projectID + " bot " + botID
		}
		return "project " + projectID
	case ScopeProjectShared:
		return "project " + projectID + " shared"
	case ScopeBot:
		return "project " + projectID + " bot " + botID + " preferences"
	default:
		return "global"
	}
}

func (s *Store) Remember(e Entry) (RememberResult, error) {
	now := s.clock()
	e.normalize(now)
	if err := e.Validate(); err != nil {
		return RememberResult{}, err
	}
	existing, err := s.Current(e.Scope, e.ProjectID, e.BotID)
	if err != nil {
		return RememberResult{}, err
	}
	text := comparableText(e)
	var best *Entry
	bestScore := 0.0
	for i := range existing {
		candidate := existing[i]
		if candidate.Kind != e.Kind {
			continue
		}
		score := similarity(text, comparableText(candidate))
		if score > bestScore {
			bestScore = score
			best = &existing[i]
		}
	}
	if best != nil && bestScore >= dedupeThreshold {
		updated := *best
		updated.Body = e.Body
		updated.Source = e.Source
		updated.Confidence = e.Confidence
		updated.Tags = mergeTags(updated.Tags, e.Tags)
		updated.Extra = mergeExtra(updated.Extra, e.Extra)
		updated.Updated = now
		if updated.Updated.Before(updated.Created) {
			updated.Updated = updated.Created
		}
		updated, err := s.WriteEntry(updated)
		if err != nil {
			return RememberResult{}, err
		}
		return RememberResult{Entry: updated, Created: false}, nil
	}
	written, err := s.WriteEntry(e)
	if err != nil {
		return RememberResult{}, err
	}
	return RememberResult{Entry: written, Created: true}, nil
}

type RememberResult struct {
	Entry   Entry
	Created bool
}

const dedupeThreshold = 0.6

func (s *Store) Supersede(oldID, newID string) error {
	oldID = strings.TrimSpace(oldID)
	newID = strings.TrimSpace(newID)
	if oldID == newID {
		return &ValidationError{Field: "new_id", Reason: "an entry cannot supersede itself"}
	}
	old, err := s.GetEntry(oldID)
	if err != nil {
		return err
	}
	replacement, _, err := s.findEntry(newID)
	if err != nil {
		return err
	}
	if old.Scope != replacement.Scope || old.ProjectID != replacement.ProjectID ||
		normalizeBotID(old.ProjectID, old.BotID) != normalizeBotID(replacement.ProjectID, replacement.BotID) {
		return &ValidationError{
			Field:  "new_id",
			Reason: "a supersede chain cannot cross scopes, projects or bots",
		}
	}
	if !old.Active() {
		return fmt.Errorf("memory: entry %q: %w", oldID, ErrInactive)
	}
	if !replacement.Active() {
		return &ValidationError{Field: "new_id", Reason: "the replacement entry must be current"}
	}
	now := s.clock()
	old.ValidTo = &now
	old.SupersededBy = newID
	old.Updated = now
	if old.Updated.Before(old.Created) {
		old.Updated = old.Created
	}
	_, err = s.WriteEntry(old)
	return err
}

func (s *Store) Delete(id string) error {
	return s.deleteEntry(id, "")
}

func (s *Store) DeleteWithReason(id, reason string) error {
	return s.deleteEntry(id, reason)
}

func (s *Store) deleteEntry(id, reason string) error {
	e, path, err := s.findEntry(id)
	if err != nil {
		return err
	}
	tomb := Tombstone{
		ID:        e.ID,
		Scope:     e.Scope,
		ProjectID: e.ProjectID,
		BotID:     entryBotID(e.Scope, e.ProjectID, e.BotID),
		Kind:      e.Kind,
		Source:    e.Source,
		DeletedAt: s.clock(),
		Reason:    strings.TrimSpace(reason),
	}
	if s.rows != nil && e.Scope != ScopeGlobal {
		return s.persistRow(id, Row{Type: "entry", Tombstone: &tomb})
	}
	if err := s.writeTombstone(tomb); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !isNotExist(err) {
		return fmt.Errorf("memory: remove %s: %w", path, err)
	}
	if err := s.syncIndex(e.Scope, e.ProjectID, e.BotID); err != nil {
		return err
	}

	return nil
}

type Tombstone struct {
	ID        string `json:"id"`
	Scope     Scope  `json:"scope,omitempty"`
	ProjectID string `json:"project_id,omitempty"`

	BotID     string    `json:"bot_id,omitempty"`
	Kind      Kind      `json:"kind,omitempty"`
	Source    string    `json:"source,omitempty"`
	DeletedAt time.Time `json:"deleted_at"`
	Reason    string    `json:"reason,omitempty"`
}

func (s *Store) tombstoneExists(id string) (bool, error) {
	if s.rows != nil {
		return s.rows[id].Tombstone != nil, nil
	}
	_, err := statFile(s.tombstonePath(id))
	if err == nil {
		return true, nil
	}
	if isNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("memory: stat tombstone for %s: %w", id, err)
}

func (s *Store) IsTombstoned(id string) (bool, error) {
	if err := validateID("id", id); err != nil {
		return false, err
	}
	return s.tombstoneExists(id)
}

func (s *Store) Tombstones() ([]Tombstone, error) {
	if s.rows != nil {
		var out []Tombstone
		for _, row := range s.rows {
			if row.Tombstone != nil {
				out = append(out, *row.Tombstone)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
		return out, nil
	}
	items, err := os.ReadDir(s.tombstonesDir())
	if err != nil {
		if isNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("memory: read tombstones: %w", err)
	}
	var out []Tombstone
	for _, item := range items {
		if item.IsDir() || strings.HasPrefix(item.Name(), ".") || !strings.HasSuffix(item.Name(), ".json") {
			continue
		}
		data, err := readFile(filepath.Join(s.tombstonesDir(), item.Name()))
		if err != nil {
			return nil, fmt.Errorf("memory: read tombstone %s: %w", item.Name(), err)
		}
		var tomb Tombstone
		if err := json.Unmarshal(data, &tomb); err != nil {
			continue
		}
		if tomb.ID == "" {
			tomb.ID = strings.TrimSuffix(item.Name(), ".json")
		}
		out = append(out, tomb)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	return out, nil
}

func (s *Store) History(id string) ([]Entry, error) {
	if _, err := s.GetEntry(id); err != nil {
		return nil, err
	}
	all, err := s.ListEntries("", "", "")
	if err != nil {
		return nil, err
	}
	byID := make(map[string]Entry, len(all))
	for _, e := range all {
		byID[e.ID] = e
	}

	oldest := id
	backSeen := map[string]bool{id: true}
	for {
		pred := ""
		for _, e := range all {
			if e.SupersededBy == oldest && !backSeen[e.ID] {
				if pred == "" || e.Created.Before(byID[pred].Created) {
					pred = e.ID
				}
			}
		}
		if pred == "" {
			break
		}
		backSeen[pred] = true
		oldest = pred
	}

	var chain []Entry
	forwardSeen := map[string]bool{}
	for current := oldest; current != "" && !forwardSeen[current]; {
		e, ok := byID[current]
		if !ok {
			break
		}
		forwardSeen[current] = true
		chain = append(chain, e)
		current = e.SupersededBy
	}
	sortEntries(chain)
	return chain, nil
}

type SearchOptions struct {
	Scope Scope

	ProjectID string

	BotID string

	Query string

	Kinds []Kind

	Limit int

	IncludeInactive bool
}

const defaultSearchLimit = 20

func (s *Store) Search(opts SearchOptions) ([]Entry, error) {
	scope := opts.Scope
	if scope != "" && scope != ScopeGlobal && scope != ScopeProject && scope != ScopeProjectShared && scope != ScopeBot {
		return nil, &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", scope)}
	}
	entries, err := s.loadEntries(scope, opts.ProjectID, opts.BotID)
	if err != nil {
		return nil, err
	}
	kindFilter := map[Kind]bool{}
	for _, kind := range opts.Kinds {
		kindFilter[kind] = true
	}
	tokens := Tokenize(opts.Query)
	limit := opts.Limit
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	type hit struct {
		entry Entry
		score int
	}
	var hits []hit
	for _, e := range entries {
		if !opts.IncludeInactive && !e.Active() {
			continue
		}
		if len(kindFilter) > 0 && !kindFilter[e.Kind] {
			continue
		}
		score := 0
		if len(tokens) > 0 {
			haystack := Tokenize(strings.Join([]string{e.ID, e.Body, e.Source, string(e.Kind), strings.Join(e.Tags, " ")}, "\n"))
			matched := 0
			for token := range tokens {
				if haystack[token] {
					matched++
				}
			}
			if matched != len(tokens) {
				continue
			}
			score = matched
		}
		hits = append(hits, hit{entry: e, score: score})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score > hits[j].score
		}
		if !hits[i].entry.Updated.Equal(hits[j].entry.Updated) {
			return hits[i].entry.Updated.After(hits[j].entry.Updated)
		}
		return hits[i].entry.ID < hits[j].entry.ID
	})
	if len(hits) > limit {
		hits = hits[:limit]
	}
	out := make([]Entry, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.entry)
	}
	return out, nil
}

func (s *Store) syncIndex(scope Scope, projectID, botID string) error {
	_, err := s.RebuildIndex(scope, projectID, botID)
	return err
}

func (s *Store) RebuildIndex(scope Scope, projectID, botID string) (string, error) {
	entries, err := s.ListEntries(scope, projectID, botID)
	if err != nil {
		return "", err
	}
	path, err := s.indexPath(scope, projectID, botID)
	if err != nil {
		return "", err
	}
	content := renderIndex(scope, projectID, botID, entries)
	if err := writeFileAtomic(path, []byte(content)); err != nil {
		return "", err
	}
	return content, nil
}

func renderIndex(scope Scope, projectID, botID string, entries []Entry) string {
	var b strings.Builder
	b.WriteString("# Memory index\n\n")
	switch scope {
	case ScopeProject:
		if botID = normalizeBotID(projectID, botID); botID != "" {
			fmt.Fprintf(&b, "Project: %s · bot: %s\n\n", projectID, botID)
		} else {
			fmt.Fprintf(&b, "Project: %s\n\n", projectID)
		}
	case ScopeProjectShared:
		fmt.Fprintf(&b, "Project: %s (shared)\n\n", projectID)
	case ScopeBot:
		fmt.Fprintf(&b, "Project: %s · bot preferences: %s\n\n", projectID, botID)
	default:
		b.WriteString("Global memory.\n\n")
	}
	b.WriteString("<!-- Generated by jijm/internal/memory: one line per entry. entries/<id>.md is the source; edit there. -->\n\n")
	for _, e := range entries {
		fmt.Fprintf(&b, "- %s · %s · %s · updated %s", e.ID, e.Kind, e.Summary(120), formatTime(e.Updated))
		if e.SupersededBy != "" {
			fmt.Fprintf(&b, " · superseded by %s", e.SupersededBy)
		}
		if e.ValidTo != nil && !e.ValidTo.IsZero() {
			fmt.Fprintf(&b, " · valid until %s", formatTime(*e.ValidTo))
		}
		if e.Source != "" {
			fmt.Fprintf(&b, " · source %s", collapse(e.Source))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func comparableText(e Entry) string {
	return strings.Join(append([]string{e.Body}, e.Tags...), "\n")
}

func Tokenize(text string) map[string]bool {
	out := map[string]bool{}
	var word []rune
	flush := func() {
		if len(word) > 0 {
			if len(word) > 1 {
				out[string(word)] = true
			}
			word = word[:0]
		}
	}
	var cjk []rune
	flushCJK := func() {
		if len(cjk) == 0 {
			return
		}
		for i, r := range cjk {
			out[string(r)] = true
			if i+1 < len(cjk) {
				out[string(cjk[i:i+2])] = true
			}
		}
		cjk = cjk[:0]
	}
	for _, r := range strings.ToLower(text) {
		switch {
		case IsCJK(r):
			flush()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_':
			flushCJK()
			word = append(word, r)
		default:
			flush()
			flushCJK()
		}
	}
	flush()
	flushCJK()
	return out
}

func IsCJK(r rune) bool {
	switch {
	case r >= 0x3400 && r <= 0x4DBF:
		return true
	case r >= 0x4E00 && r <= 0x9FFF:
		return true
	case r >= 0xF900 && r <= 0xFAFF:
		return true
	case r >= 0x3040 && r <= 0x30FF:
		return true
	case r >= 0xAC00 && r <= 0xD7AF:
		return true
	}
	return false
}

func similarity(a, b string) float64 {
	setA := Tokenize(a)
	setB := Tokenize(b)
	if len(setA) == 0 || len(setB) == 0 {
		return 0
	}
	inter := 0
	for token := range setA {
		if setB[token] {
			inter++
		}
	}
	union := len(setA) + len(setB) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
