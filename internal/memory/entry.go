package memory

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Scope says which memory a curated entry belongs to. Global memory is the
// user's and travels across projects; project memory belongs to exactly one
// project and is never promoted to global.
type Scope string

const (
	ScopeGlobal        Scope = "global"
	ScopeProject       Scope = "project"
	ScopeProjectShared Scope = "project_shared"
	// ScopeBot is one bot's own preferences. It lives with the bot's home
	// project and follows the bot into every project it works on, so it is
	// kept apart from that home project's memory.
	ScopeBot Scope = "bot"
)

// ParseScope parses a scope name.
func ParseScope(raw string) (Scope, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(ScopeGlobal):
		return ScopeGlobal, nil
	case string(ScopeProject):
		return ScopeProject, nil
	case string(ScopeBot):
		return ScopeBot, nil
	case string(ScopeProjectShared), "shared":
		return ScopeProjectShared, nil
	default:
		return "", &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", raw)}
	}
}

// Kind is the type of a curated entry.
type Kind string

const (
	// KindInstruction is behavior: how the user wants the bot to work.
	KindInstruction Kind = "instruction"
	// KindNote is a user note: a preference, or a fact when tagged TagFact.
	KindNote Kind = "note"
	// KindDecision is a settled decision. Decisions are retrieved, never
	// injected into the core.
	KindDecision Kind = "decision"
	// KindGoal is an active goal or an open commitment.
	KindGoal Kind = "goal"
)

// ParseKind parses an entry kind.
func ParseKind(raw string) (Kind, error) {
	switch Kind(strings.ToLower(strings.TrimSpace(raw))) {
	case KindInstruction:
		return KindInstruction, nil
	case KindNote:
		return KindNote, nil
	case KindDecision:
		return KindDecision, nil
	case KindGoal:
		return KindGoal, nil
	default:
		return "", &ValidationError{Field: "kind", Reason: fmt.Sprintf("unsupported kind %q", raw)}
	}
}

// Confidence says how an entry was recorded.
type Confidence string

const (
	// ConfidenceExplicit means the user said it and it was written directly.
	ConfidenceExplicit Confidence = "explicit"
	// ConfidenceExtracted means it came out of an extraction pass.
	ConfidenceExtracted Confidence = "extracted"
)

// TagFact marks a note as a stable fact instead of a preference. Facts stay
// searchable but are never part of the memory core.
const TagFact = "fact"

// Entry is one curated memory with its frontmatter.
type Entry struct {
	ID        string
	Scope     Scope
	ProjectID string
	// BotID says which bot of the project owns the entry. Empty means the
	// primary bot (and is what a record written before per-bot memory reads
	// as); a new bot stores its explicit id.
	BotID        string
	Kind         Kind
	Created      time.Time
	Updated      time.Time
	ValidTo      *time.Time
	SupersededBy string
	Source       string
	Confidence   Confidence
	Tags         []string
	Body         string
	// Extra keeps frontmatter fields this package does not know about, so a
	// hand edit survives a rewrite. Keys are lowercased.
	Extra map[string]string
}

// Active reports whether the entry belongs to the current view: it was not
// superseded and has not expired.
func (e Entry) Active() bool {
	return e.SupersededBy == "" && (e.ValidTo == nil || e.ValidTo.IsZero())
}

// IsFact reports whether the entry is data rather than behavior. Facts are
// stable conclusions (project facts carry TagFact) and decisions are always
// data; neither is ever injected into the core.
func (e Entry) IsFact() bool {
	if e.Kind == KindDecision {
		return true
	}
	return e.Kind == KindNote && e.HasTag(TagFact)
}

// IsBehavior reports whether the entry is behavior memory: instructions,
// preferences, goals and open commitments. Facts and decisions are excluded by
// construction, not by a caller-supplied filter.
func (e Entry) IsBehavior() bool {
	switch e.Kind {
	case KindInstruction, KindGoal:
		return true
	case KindNote:
		return !e.HasTag(TagFact)
	default:
		return false
	}
}

// HasTag reports whether the entry carries tag (case-insensitive).
func (e Entry) HasTag(tag string) bool {
	tag = strings.ToLower(strings.TrimSpace(tag))
	for _, t := range e.Tags {
		if strings.ToLower(t) == tag {
			return true
		}
	}
	return false
}

// Summary returns the first line of the body, whitespace collapsed and cut to
// limit runes. It is what index.md shows.
func (e Entry) Summary(limit int) string {
	line := strings.TrimSpace(e.Body)
	if idx := strings.IndexByte(line, '\n'); idx >= 0 {
		line = line[:idx]
	}
	line = strings.Join(strings.Fields(line), " ")
	return truncateRunes(line, limit)
}

// Validate refuses an entry that must not be written. source is mandatory: a
// curated conclusion that cannot be traced back to the transcript is just the
// model's opinion at that moment, not a project fact.
func (e Entry) Validate() error {
	if e.Scope != ScopeGlobal && e.Scope != ScopeProject && e.Scope != ScopeProjectShared && e.Scope != ScopeBot {
		return &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", e.Scope)}
	}
	switch e.Scope {
	case ScopeBot:
		if err := validateProjectID(e.ProjectID); err != nil {
			return err
		}
		if strings.TrimSpace(e.BotID) == "" {
			return &ValidationError{Field: "bot_id", Reason: "bot entries name their bot"}
		}
		if err := validateBotID(e.BotID); err != nil {
			return err
		}
	case ScopeProject:
		if err := validateProjectID(e.ProjectID); err != nil {
			return err
		}
		if err := validateBotID(normalizeBotID(e.ProjectID, e.BotID)); err != nil {
			return err
		}
	case ScopeProjectShared:
		if err := validateProjectID(e.ProjectID); err != nil {
			return err
		}
	case ScopeGlobal:
		if e.ProjectID != "" {
			return &ValidationError{Field: "project_id", Reason: "global entries carry no project id"}
		}
	}
	switch e.Kind {
	case KindInstruction, KindNote, KindDecision, KindGoal:
	default:
		return &ValidationError{Field: "kind", Reason: fmt.Sprintf("unsupported kind %q", e.Kind)}
	}
	if strings.TrimSpace(e.Source) == "" {
		return &ValidationError{
			Field:  "source",
			Reason: "every curated entry must point back to the chat, turn or message it came from",
			Err:    ErrMissingSource,
		}
	}
	if e.Confidence != ConfidenceExplicit && e.Confidence != ConfidenceExtracted {
		return &ValidationError{Field: "confidence", Reason: fmt.Sprintf("unsupported confidence %q", e.Confidence)}
	}
	if strings.TrimSpace(e.Body) == "" {
		return &ValidationError{Field: "body", Reason: "curated entries cannot be empty"}
	}
	if e.ID != "" {
		if err := validateID("id", e.ID); err != nil {
			return err
		}
	}
	return nil
}

// normalize fills defaults from the entry itself. It runs before Validate on
// every write so callers only have to supply the fields they care about.
func (e *Entry) normalize(now time.Time) {
	e.Scope = Scope(strings.ToLower(strings.TrimSpace(string(e.Scope))))
	if e.Scope == "" {
		e.Scope = ScopeGlobal
	}
	switch e.Scope {
	case ScopeGlobal:
		e.ProjectID = ""
		e.BotID = ""
	case ScopeProjectShared:
		e.ProjectID = strings.TrimSpace(e.ProjectID)
		e.BotID = ""
	case ScopeBot:
		e.ProjectID = strings.TrimSpace(e.ProjectID)
		e.BotID = strings.TrimSpace(e.BotID)
	default:
		e.ProjectID = strings.TrimSpace(e.ProjectID)
		e.BotID = normalizeBotID(e.ProjectID, e.BotID)
	}
	e.Kind = Kind(strings.ToLower(strings.TrimSpace(string(e.Kind))))
	if e.Kind == "" {
		e.Kind = KindNote
	}
	e.Confidence = Confidence(strings.ToLower(strings.TrimSpace(string(e.Confidence))))
	if e.Confidence == "" {
		e.Confidence = ConfidenceExplicit
	}
	e.ID = strings.TrimSpace(e.ID)
	e.Source = strings.TrimSpace(e.Source)
	e.SupersededBy = strings.TrimSpace(e.SupersededBy)
	e.Body = normalizeBody(e.Body)
	e.Tags = normalizeTags(e.Tags)
	if !e.Created.IsZero() {
		e.Created = e.Created.UTC()
	}
	if !e.Updated.IsZero() {
		e.Updated = e.Updated.UTC()
	}
	if e.ValidTo != nil {
		if e.ValidTo.IsZero() {
			e.ValidTo = nil
		} else {
			utc := e.ValidTo.UTC()
			e.ValidTo = &utc
		}
	}
	if e.Created.IsZero() {
		e.Created = now
	}
	if e.Updated.IsZero() || e.Updated.Before(e.Created) {
		e.Updated = now
		if e.Updated.Before(e.Created) {
			e.Updated = e.Created
		}
	}
}

func normalizeBody(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")
	return strings.Trim(body, "\n")
}

func normalizeTags(tags []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" {
			continue
		}
		key := strings.ToLower(tag)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, tag)
	}
	return out
}

func mergeTags(a, b []string) []string {
	return normalizeTags(append(append([]string{}, a...), b...))
}

func mergeExtra(a, b map[string]string) map[string]string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	out := make(map[string]string, len(a)+len(b))
	for k, v := range a {
		out[k] = v
	}
	for k, v := range b {
		out[k] = v
	}
	return out
}

// validateProjectID rejects values that would escape the projects directory or
// make an unreadable path.
func validateProjectID(projectID string) error {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return &ValidationError{Field: "project_id", Reason: "project scope requires a project id"}
	}
	if projectID == "." || projectID == ".." {
		return &ValidationError{Field: "project_id", Reason: "invalid project id"}
	}
	if strings.ContainsAny(projectID, `/\\`) || strings.ContainsRune(projectID, 0) {
		return &ValidationError{Field: "project_id", Reason: "project id must not contain path separators"}
	}
	if len(projectID) > 128 {
		return &ValidationError{Field: "project_id", Reason: "project id is too long"}
	}
	return nil
}

// validateID keeps ids safe to use as file names.
func validateID(field, id string) error {
	if id == "" {
		return &ValidationError{Field: field, Reason: "id is required"}
	}
	if id == "." || id == ".." {
		return &ValidationError{Field: field, Reason: fmt.Sprintf("invalid id %q", id)}
	}
	if len(id) > 128 {
		return &ValidationError{Field: field, Reason: "id is too long"}
	}
	if strings.ContainsAny(id, `/\\`) || strings.ContainsRune(id, 0) {
		return &ValidationError{Field: field, Reason: fmt.Sprintf("id %q must not contain path separators", id)}
	}
	for _, r := range id {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return &ValidationError{Field: field, Reason: fmt.Sprintf("id %q must not contain spaces or control characters", id)}
		}
	}
	return nil
}

// validExistingID reports whether an id read from disk is usable as a file
// name. Ids from disk are only used to build paths inside the memory root.
func validExistingID(id string) bool { return validateID("id", id) == nil }

// newID builds the next free id for a directory using the documented shape
// m-2026-11-16-01 (or g-... for goals). taken reports ids that must not be
// reused, such as tombstoned ones.
func newID(prefix string, at time.Time, dir string, taken func(string) (bool, error)) (string, error) {
	base := fmt.Sprintf("%s-%s", prefix, at.UTC().Format("2006-01-02"))
	for n := 1; n <= 999; n++ {
		id := fmt.Sprintf("%s-%02d", base, n)
		if taken != nil {
			used, err := taken(id)
			if err != nil {
				return "", err
			}
			if used {
				continue
			}
		}
		if _, err := statFile(filepath.Join(dir, id+".md")); err == nil {
			continue
		} else if !isNotExist(err) {
			return "", err
		}
		return id, nil
	}
	return "", fmt.Errorf("memory: exhausted ids for %s", base)
}

// --- frontmatter -----------------------------------------------------------

// document is a parsed Markdown file: the frontmatter fields plus the body.
type document struct {
	fields  map[string]string
	unknown map[string]string
	body    string
}

// parseDocument understands exactly the frontmatter schema this package writes
// and nothing more: "key: scalar" lines, optional list values, null, quoted
// strings and indented continuations. Anything else is kept verbatim under
// unknown so a rewrite does not lose a hand-added field. If the file has no
// frontmatter, or the closing delimiter is missing, the whole file is the body:
// a broken edit must not make the entry unreadable.
func parseDocument(data []byte) document {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	doc := document{fields: map[string]string{}, unknown: map[string]string{}}
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		doc.body = text
		return doc
	}
	end := -1
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			end = i
			break
		}
	}
	if end < 0 {
		doc.body = text
		return doc
	}
	lastKey := ""
	for _, line := range lines[1:end] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) && lastKey != "" {
			doc.fields[lastKey] = strings.TrimSpace(doc.fields[lastKey] + " " + trimmed)
			continue
		}
		key, value, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		if key == "" {
			continue
		}
		doc.fields[key] = strings.TrimSpace(value)
		lastKey = key
	}
	if end+1 < len(lines) {
		doc.body = strings.Join(lines[end+1:], "\n")
	}
	for key, value := range doc.fields {
		switch key {
		case "id", "scope", "project_id", "kind", "created", "updated", "valid_to", "superseded_by", "source", "confidence", "tags":
		default:
			doc.unknown[key] = value
			delete(doc.fields, key)
		}
	}
	return doc
}

func (d document) unknownMap() map[string]string {
	if len(d.unknown) == 0 {
		return nil
	}
	return d.unknown
}

// renderEntry writes an entry back out in exactly the documented shape.
func renderEntry(e Entry) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	writeField(&b, "id", encodeValue(e.ID))
	writeField(&b, "scope", encodeValue(string(e.Scope)))
	projectID := ""
	if e.Scope == ScopeProject || e.Scope == ScopeProjectShared || e.Scope == ScopeBot {
		projectID = e.ProjectID
	}
	writeField(&b, "project_id", encodeValue(projectID))
	botID := ""
	switch e.Scope {
	case ScopeProject:
		botID = normalizeBotID(e.ProjectID, e.BotID)
	case ScopeBot:
		botID = e.BotID
	}
	writeField(&b, "bot_id", encodeValue(botID))
	writeField(&b, "kind", encodeValue(string(e.Kind)))
	writeField(&b, "created", formatTime(e.Created))
	writeField(&b, "updated", formatTime(e.Updated))
	if e.ValidTo != nil && !e.ValidTo.IsZero() {
		writeField(&b, "valid_to", formatTime(*e.ValidTo))
	} else {
		writeField(&b, "valid_to", "null")
	}
	writeField(&b, "superseded_by", encodeValue(e.SupersededBy))
	writeField(&b, "source", encodeValue(e.Source))
	writeField(&b, "confidence", encodeValue(string(e.Confidence)))
	writeField(&b, "tags", encodeList(e.Tags))
	for _, key := range sortedKeys(e.Extra) {
		writeField(&b, key, encodeValue(e.Extra[key]))
	}
	b.WriteString("---\n\n")
	body := strings.TrimRight(e.Body, "\n")
	if body != "" {
		b.WriteString(body)
		b.WriteString("\n")
	}
	return []byte(b.String())
}

func writeField(b *strings.Builder, key, encoded string) {
	b.WriteString(key)
	b.WriteString(": ")
	b.WriteString(encoded)
	b.WriteString("\n")
}

func sortedKeys(m map[string]string) []string {
	if len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// encodeValue writes a scalar. Empty means null, and anything that would be
// ambiguous to the parser (leading indicators, ": ", trailing colon, quotes)
// is quoted. The parser understands quoted scalars.
func encodeValue(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "null"
	}
	lower := strings.ToLower(v)
	if lower == "null" || lower == "~" {
		return strconv.Quote(v)
	}
	if needsQuote(v) {
		return strconv.Quote(v)
	}
	return v
}

func needsQuote(v string) bool {
	if strings.TrimSpace(v) != v || v == "" {
		return true
	}
	if strings.ContainsAny(v, "\n\t") {
		return true
	}
	switch v[0] {
	case '-', '?', ':', ',', '[', ']', '{', '}', '#', '&', '*', '!', '|', '>',
		'\'', '"', '%', '@', '`':
		return true
	}
	return strings.Contains(v, ": ") || strings.HasSuffix(v, ":") || strings.Contains(v, " #")
}

// decodeValue reverses encodeValue, tolerating whatever a human typed.
func decodeValue(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	lower := strings.ToLower(raw)
	if lower == "null" || lower == "~" {
		return ""
	}
	if len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"' {
		if unquoted, err := strconv.Unquote(raw); err == nil {
			return unquoted
		}
		return strings.Trim(raw, `"`)
	}
	if len(raw) >= 2 && raw[0] == '\'' && raw[len(raw)-1] == '\'' {
		return strings.Trim(raw, "'")
	}
	return raw
}

// encodeList writes a inline list. An empty list is written as [] so the field
// is visibly present in the file.
func encodeList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(values))
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if needsQuote(v) || strings.Contains(v, ",") {
			parts = append(parts, strconv.Quote(v))
		} else {
			parts = append(parts, v)
		}
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// decodeList parses an inline list, a bare scalar, or the empty/null forms.
func decodeList(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	if raw[0] != '[' {
		value := decodeValue(raw)
		if value == "" {
			return nil
		}
		return []string{value}
	}
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	var out []string
	var current strings.Builder
	inQuote := rune(0)
	for _, r := range raw {
		switch {
		case inQuote != 0:
			current.WriteRune(r)
			if r == inQuote {
				inQuote = 0
			}
		case r == '"' || r == '\'':
			inQuote = r
			current.WriteRune(r)
		case r == ',':
			if v := decodeValue(current.String()); v != "" {
				out = append(out, v)
			}
			current.Reset()
		default:
			current.WriteRune(r)
		}
	}
	if v := decodeValue(current.String()); v != "" {
		out = append(out, v)
	}
	return normalizeTags(out)
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return "null"
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// parseTime accepts the shapes a person or another tool might write and
// returns the zero time for null/empty/unparseable values.
func parseTime(raw string) time.Time {
	value := decodeValue(raw)
	if value == "" {
		return time.Time{}
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, value); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// --- reading one file ------------------------------------------------------

// entryFromFile reads one entry file. scope and projectID come from the
// directory the file was found in, so a hand edit that drops those fields still
// yields a usable entry.
func entryFromFile(path string, scope Scope, projectID, botID string) (Entry, error) {
	data, err := readFile(path)
	if err != nil {
		return Entry{}, err
	}
	doc := parseDocument(data)
	e := Entry{
		ID:        decodeValue(doc.fields["id"]),
		Scope:     scope,
		ProjectID: projectID,
		// The directory is authoritative: a hand edit that drops bot_id
		// cannot move the entry to another bot.
		BotID:        entryBotID(scope, projectID, botID),
		Kind:         Kind(strings.ToLower(decodeValue(doc.fields["kind"]))),
		Created:      parseTime(doc.fields["created"]),
		Updated:      parseTime(doc.fields["updated"]),
		SupersededBy: decodeValue(doc.fields["superseded_by"]),
		Source:       decodeValue(doc.fields["source"]),
		Confidence:   Confidence(strings.ToLower(decodeValue(doc.fields["confidence"]))),
		Tags:         decodeList(doc.fields["tags"]),
		Body:         normalizeBody(doc.body),
		Extra:        doc.unknownMap(),
	}
	if e.ID == "" {
		e.ID = strings.TrimSuffix(filepath.Base(path), ".md")
	}
	if valid := parseTime(doc.fields["valid_to"]); !valid.IsZero() {
		e.ValidTo = &valid
	}
	if e.Kind == "" {
		e.Kind = KindNote
	}
	if e.Confidence != ConfidenceExtracted {
		e.Confidence = ConfidenceExplicit
	}
	return e, nil
}

// --- text helpers ----------------------------------------------------------

func truncateRunes(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:limit])) + "…"
}

// truncateBytes cuts s to at most limit bytes on a rune boundary.
func truncateBytes(s string, limit int) string {
	if limit <= 0 {
		return ""
	}
	if len(s) <= limit {
		return s
	}
	cut := s[:limit]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}

// collapse flattens multi-line text into one line for index and core output.
func collapse(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			parts = append(parts, line)
		}
	}
	return strings.Join(parts, " ")
}

// entryBotID is the bot an entry read from a directory belongs to. Project
// scope collapses the primary to empty; bot scope always names its bot.
func entryBotID(scope Scope, projectID, botID string) string {
	if scope == ScopeBot {
		return strings.TrimSpace(botID)
	}
	return normalizeBotID(projectID, botID)
}
