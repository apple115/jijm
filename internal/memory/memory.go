// Package memory implements jijm's thin curated memory layer.
//
// Curated memory is deliberately small: it holds behavior (how the user wants
// the bot to work) and stable conclusions, and every entry points back to the
// transcript that produced it. Raw history is indexed elsewhere; nothing here
// replaces it, and nothing here is allowed to be a summary of it.
//
// Everything on disk is a local Markdown or JSON file under a root directory
// the caller supplies (typically <settings>/memory):
//
//	<root>/global/instructions.md
//	<root>/global/notes.md
//	<root>/global/index.md
//	<root>/global/entries/<id>.md
//	<root>/projects/<project_id>/facts.md
//	<root>/projects/<project_id>/decisions.md
//	<root>/projects/<project_id>/goals.md
//	<root>/projects/<project_id>/index.md
//	<root>/projects/<project_id>/entries/<id>.md
//	<root>/pending/<project_id>.jsonl
//	<root>/tombstones/<id>.json
//
// entries/<id>.md is the source of truth for one curated entry. index.md is a
// generated one-line-per-entry view. instructions.md, notes.md, facts.md and
// decisions.md are human-facing collection files that the user may edit
// freely. goals.md holds typed Goal records with their plan and progress.
// pending/*.jsonl holds extraction candidates waiting for the user to approve
// them, and tombstones/*.json records deletions so a later tidy-up pass cannot
// resurrect them.
//
// Writes are atomic (temp file in the same directory, fsync, rename) and the
// files are mode 0600. The store assumes a single writer process and takes no
// locks: one bot runs in one GUI process. Reads are forgiving. A hand edit that
// adds unknown frontmatter fields keeps them (they round-trip), drops metadata
// that can be inferred from the path, or removes the frontmatter entirely still
// reads as a usable entry. Values are only validated when they are written, so
// "no source, no entry" is enforced at the write path rather than at read time.
//
// The memory core (Core) is behavior memory only and is capped hard at
// CoreLimit. Facts and decisions are never injected: they are retrieved on
// demand through Search, because a stale conclusion in the prompt is worse than
// one extra query.
package memory

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"jijm/internal/fileutil"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// CoreLimit is the hard byte cap for the rendered memory core. The prompt
// segment built from Core never exceeds it.
const CoreLimit = 8 * 1024

// Directory and file names of the on-disk layout. They are fixed by the
// design; callers only choose the root.
const (
	globalDirName        = "global"
	projectsDirName      = "projects"
	botsDirName          = "bots"
	prefsDirName         = "prefs"
	sharedDirName        = "shared"
	pendingDirName       = "pending"
	tombstonesDirName    = "tombstones"
	entriesDirName       = "entries"
	indexFileName        = "index.md"
	instructionsFileName = "instructions.md"
	notesFileName        = "notes.md"
	factsFileName        = "facts.md"
	decisionsFileName    = "decisions.md"
	goalsFileName        = "goals.md"
)

// Errors reported by the store. Validation failures wrap ErrMissingSource when
// the missing field is source.
var (
	// ErrNotFound means no entry, goal or tombstone with that id exists.
	ErrNotFound = errors.New("memory: not found")
	// ErrMissingSource means an entry had no source pointer and was refused.
	ErrMissingSource = errors.New("memory: entry source is required")
	// ErrTombstoned means the id was deleted and must not be written again.
	ErrTombstoned = errors.New("memory: entry is tombstoned")
	// ErrInactive means the entry is already superseded or expired.
	ErrInactive = errors.New("memory: entry is already inactive")
)

// ValidationError marks a refused write. Field names the offending field and
// Reason is meant for the person or the model, not for logs.
type ValidationError struct {
	Field  string
	Reason string
	Err    error
}

func (e *ValidationError) Error() string {
	msg := "memory: invalid " + e.Field
	if e.Reason != "" {
		msg += ": " + e.Reason
	}
	return msg
}

func (e *ValidationError) Unwrap() error { return e.Err }

// Store is a handle on one memory root. It is not safe for concurrent writers:
// the design keeps a single writer process and relies on atomic file writes
// instead of locks.
type Store struct {
	root string
	now  func() time.Time
	sink Sink
	rows map[string]Row
}

// Open prepares root and returns a store. The root is supplied by the caller;
// tests pass t.TempDir(). Opening is idempotent and never overwrites user files.
func Open(root string) (*Store, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return nil, &ValidationError{Field: "root", Reason: "memory root directory is required"}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("memory: resolve root %q: %w", root, err)
	}
	s := &Store{root: abs, now: time.Now}
	if err := s.bootstrap(); err != nil {
		return nil, err
	}
	return s, nil
}

// Root reports the absolute memory root the store was opened on.
func (s *Store) Root() string { return s.root }

func (s *Store) clock() time.Time { return s.now().UTC() }

// bootstrap creates the global layout and the two shared directories that do
// not belong to a scope. Project directories are created when a project is
// first touched so an unused project leaves no empty tree behind.
func (s *Store) bootstrap() error {
	dirs := []string{
		s.root,
		s.globalDir(),
		s.globalEntriesDir(),
		filepath.Join(s.root, pendingDirName),
		s.tombstonesDir(),
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("memory: create %s: %w", dir, err)
		}
	}
	files := []struct{ path, content string }{
		{filepath.Join(s.globalDir(), instructionsFileName), "# Instructions\n\n<!-- Free-form user instructions. Curated entries live in entries/<id>.md; index.md is generated. -->\n"},
		{filepath.Join(s.globalDir(), notesFileName), "# Notes\n\n<!-- Free-form user notes. Curated entries live in entries/<id>.md; index.md is generated. -->\n"},
	}
	for _, file := range files {
		if err := ensureFile(file.path, file.content); err != nil {
			return err
		}
	}
	// index.md is a generated view, so Open rebuilds it instead of preserving it.
	if _, err := s.RebuildIndex(ScopeGlobal, "", ""); err != nil {
		return err
	}
	return nil
}

// ensureProjectLayout creates the directory of the scope being written, with
// its collection files. It is called by every project-scoped write, never by
// reads, so a bot that has never written leaves no tree behind. The primary
// keeps projects/<id>/; every other bot owns projects/<id>/bots/<bot>/ and
// writing one never touches the other.
func (s *Store) ensureProjectLayout(projectID, botID string) error {
	if err := validateProjectID(projectID); err != nil {
		return err
	}
	botID = normalizeBotID(projectID, botID)
	if err := validateBotID(botID); err != nil {
		return err
	}
	dir := s.projectDir(projectID, botID)
	dirs := []string{dir, s.projectEntriesDir(projectID, botID)}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("memory: create %s: %w", d, err)
		}
	}
	files := []struct{ path, content string }{
		{filepath.Join(dir, factsFileName), "# Project facts\n\n<!-- Facts and conventions for this project. Curated entries live in entries/<id>.md; index.md is generated. -->\n"},
		{filepath.Join(dir, decisionsFileName), "# Decisions\n\n<!-- Settled decisions for this project, superseded rather than edited. -->\n"},
		{filepath.Join(dir, goalsFileName), "# Goals\n\n<!-- Managed by the goal API in jijm/internal/memory. Free text outside goal blocks is ignored. -->\n"},
	}
	for _, file := range files {
		if err := ensureFile(file.path, file.content); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) globalDir() string        { return filepath.Join(s.root, globalDirName) }
func (s *Store) globalEntriesDir() string { return filepath.Join(s.globalDir(), entriesDirName) }
func (s *Store) projectsDir() string      { return filepath.Join(s.root, projectsDirName) }
func (s *Store) tombstonesDir() string    { return filepath.Join(s.root, tombstonesDirName) }

// normalizeBotID collapses "the primary bot" to one representation: an empty
// bot id, or the project's own id (the legacy bot's key), means the primary
// and keeps the pre-multi-bot paths. Every other value names a bot directory.
func normalizeBotID(projectID, botID string) string {
	botID = strings.TrimSpace(botID)
	if botID == "" || botID == strings.TrimSpace(projectID) {
		return ""
	}
	return botID
}

// validateBotID keeps a bot id safe as one path element. An empty id is the
// primary and valid by definition.
func validateBotID(botID string) error {
	botID = strings.TrimSpace(botID)
	if botID == "" {
		return nil
	}
	if botID == "." || botID == ".." {
		return &ValidationError{Field: "bot_id", Reason: "invalid bot id"}
	}
	if strings.ContainsAny(botID, `/\`) || strings.ContainsRune(botID, 0) {
		return &ValidationError{Field: "bot_id", Reason: "bot id must not contain path separators"}
	}
	if len(botID) > 128 {
		return &ValidationError{Field: "bot_id", Reason: "bot id is too long"}
	}
	return nil
}

func (s *Store) projectSharedDir(projectID string) string {
	return filepath.Join(s.projectsDir(), projectID, sharedDirName)
}

func (s *Store) projectSharedEntriesDir(projectID string) string {
	return filepath.Join(s.projectSharedDir(projectID), entriesDirName)
}

func (s *Store) ensureProjectSharedLayout(projectID string) error {
	if err := validateProjectID(projectID); err != nil {
		return err
	}
	dir := s.projectSharedDir(projectID)
	for _, d := range []string{dir, s.projectSharedEntriesDir(projectID)} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("memory: create %s: %w", d, err)
		}
	}
	return nil
}

// projectDir resolves one (project, bot) scope. The primary keeps the legacy
// projects/<project_id> directory; a new bot lives under its bots/ subtree.
func (s *Store) projectDir(projectID, botID string) string {
	dir := filepath.Join(s.projectsDir(), projectID)
	if botID = normalizeBotID(projectID, botID); botID != "" {
		dir = filepath.Join(dir, botsDirName, botID)
	}
	return dir
}

// botPrefsDir holds one bot's preferences under its home project. The
// directory is named for the bot even when it is the home's primary, so bot
// preferences never mix with the home project's own memory.
func (s *Store) botPrefsDir(projectID, botID string) string {
	return filepath.Join(s.projectsDir(), projectID, prefsDirName, botID)
}

func (s *Store) botPrefsEntriesDir(projectID, botID string) string {
	return filepath.Join(s.botPrefsDir(projectID, botID), entriesDirName)
}

func (s *Store) projectEntriesDir(projectID, botID string) string {
	return filepath.Join(s.projectDir(projectID, botID), entriesDirName)
}

// pendingPath resolves the pending-candidate file. The primary keeps
// pending/<project_id>.jsonl; a new bot uses
// pending/<project_id>/bots/<bot_id>.jsonl.
func (s *Store) pendingPath(projectID, botID string) string {
	if botID = normalizeBotID(projectID, botID); botID != "" {
		return filepath.Join(s.root, pendingDirName, projectID, botsDirName, botID+".jsonl")
	}
	return filepath.Join(s.root, pendingDirName, projectID+".jsonl")
}

func (s *Store) tombstonePath(id string) string {
	return filepath.Join(s.tombstonesDir(), id+".json")
}

// entriesDir resolves the entries directory for a scope.
func (s *Store) entriesDir(scope Scope, projectID, botID string) (string, error) {
	switch scope {
	case ScopeGlobal:
		return s.globalEntriesDir(), nil
	case ScopeProject:
		if err := validateProjectID(projectID); err != nil {
			return "", err
		}
		botID = normalizeBotID(projectID, botID)
		if err := validateBotID(botID); err != nil {
			return "", err
		}
		return s.projectEntriesDir(projectID, botID), nil
	case ScopeProjectShared:
		if err := validateProjectID(projectID); err != nil {
			return "", err
		}
		return s.projectSharedEntriesDir(projectID), nil
	case ScopeBot:
		if err := validateBotPrefs(projectID, botID); err != nil {
			return "", err
		}
		return s.botPrefsEntriesDir(projectID, strings.TrimSpace(botID)), nil
	default:
		return "", &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", scope)}
	}
}

// indexPath resolves index.md for a scope.
func (s *Store) indexPath(scope Scope, projectID, botID string) (string, error) {
	switch scope {
	case ScopeGlobal:
		return filepath.Join(s.globalDir(), indexFileName), nil
	case ScopeProject:
		if err := validateProjectID(projectID); err != nil {
			return "", err
		}
		botID = normalizeBotID(projectID, botID)
		if err := validateBotID(botID); err != nil {
			return "", err
		}
		return filepath.Join(s.projectDir(projectID, botID), indexFileName), nil
	case ScopeProjectShared:
		if err := validateProjectID(projectID); err != nil {
			return "", err
		}
		return filepath.Join(s.projectSharedDir(projectID), indexFileName), nil
	case ScopeBot:
		if err := validateBotPrefs(projectID, botID); err != nil {
			return "", err
		}
		return filepath.Join(s.botPrefsDir(projectID, strings.TrimSpace(botID)), indexFileName), nil
	default:
		return "", &ValidationError{Field: "scope", Reason: fmt.Sprintf("unsupported scope %q", scope)}
	}
}

// writeFileAtomic writes data to path through a temp file in the same
// directory and renames it into place, so a reader never sees a half-written
// entry. Files end up mode 0600.
func writeFileAtomic(path string, data []byte) error {
	return fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o700,
	})
}

// ensureFile creates path with content only when it does not exist yet, so a
// user edit is never overwritten by a later Open.
func ensureFile(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory: stat %s: %w", path, err)
	}
	return writeFileAtomic(path, []byte(content))
}

// Candidate is one extraction candidate waiting in pending/<project_id>.jsonl
// for the user to approve. v1 only writes through Remember; the pending path
// exists so the v1.1 extraction pass has a landing zone that cannot reach
// memory without consent.
type Candidate struct {
	Kind       Kind       `json:"kind"`
	Body       string     `json:"body"`
	Source     string     `json:"source"`
	Confidence Confidence `json:"confidence,omitempty"`
	Tags       []string   `json:"tags,omitempty"`
	Created    time.Time  `json:"created,omitempty"`
}

// AppendPending appends one candidate to the bot's pending JSONL file. The
// file is append-only; a torn last line is ignored by Pending. Candidate has
// no bot id: the path already names the owner.
func (s *Store) AppendPending(projectID, botID string, c Candidate) error {
	if err := validateProjectID(projectID); err != nil {
		return err
	}
	botID = normalizeBotID(projectID, botID)
	if err := validateBotID(botID); err != nil {
		return err
	}
	if strings.TrimSpace(c.Source) == "" {
		return &ValidationError{Field: "source", Reason: "pending candidates must point back to their source", Err: ErrMissingSource}
	}
	path := s.pendingPath(projectID, botID)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("memory: create %s: %w", filepath.Dir(path), err)
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("memory: open %s: %w", path, err)
	}
	defer file.Close()
	if c.Created.IsZero() {
		c.Created = s.clock()
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("memory: encode candidate: %w", err)
	}
	if _, err := file.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("memory: append %s: %w", path, err)
	}
	return nil
}

// Pending reads the bot's pending candidates. Malformed or torn lines are
// dropped: a crash mid-append must not make the file unreadable.
func (s *Store) Pending(projectID, botID string) ([]Candidate, error) {
	if err := validateProjectID(projectID); err != nil {
		return nil, err
	}
	botID = normalizeBotID(projectID, botID)
	if err := validateBotID(botID); err != nil {
		return nil, err
	}
	file, err := os.Open(s.pendingPath(projectID, botID))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("memory: open pending: %w", err)
	}
	defer file.Close()
	var out []Candidate
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c Candidate
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			continue
		}
		if strings.TrimSpace(c.Body) == "" || strings.TrimSpace(c.Source) == "" {
			continue
		}
		out = append(out, c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("memory: read pending: %w", err)
	}
	return out, nil
}

func validateBotPrefs(projectID, botID string) error {
	if err := validateProjectID(projectID); err != nil {
		return err
	}
	if strings.TrimSpace(botID) == "" {
		return &ValidationError{Field: "bot_id", Reason: "bot entries name their bot"}
	}
	return validateBotID(botID)
}
