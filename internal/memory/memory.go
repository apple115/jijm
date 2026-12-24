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

const CoreLimit = 8 * 1024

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

var (
	ErrNotFound = errors.New("memory: not found")

	ErrMissingSource = errors.New("memory: entry source is required")

	ErrTombstoned = errors.New("memory: entry is tombstoned")

	ErrInactive = errors.New("memory: entry is already inactive")
)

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

type Store struct {
	root string
	now  func() time.Time
	sink Sink
	rows map[string]Row
}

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

func (s *Store) Root() string { return s.root }

func (s *Store) clock() time.Time { return s.now().UTC() }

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

	if _, err := s.RebuildIndex(ScopeGlobal, "", ""); err != nil {
		return err
	}
	return nil
}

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

func normalizeBotID(projectID, botID string) string {
	botID = strings.TrimSpace(botID)
	if botID == "" || botID == strings.TrimSpace(projectID) {
		return ""
	}
	return botID
}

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

func (s *Store) projectDir(projectID, botID string) string {
	dir := filepath.Join(s.projectsDir(), projectID)
	if botID = normalizeBotID(projectID, botID); botID != "" {
		dir = filepath.Join(dir, botsDirName, botID)
	}
	return dir
}

func (s *Store) botPrefsDir(projectID, botID string) string {
	return filepath.Join(s.projectsDir(), projectID, prefsDirName, botID)
}

func (s *Store) botPrefsEntriesDir(projectID, botID string) string {
	return filepath.Join(s.botPrefsDir(projectID, botID), entriesDirName)
}

func (s *Store) projectEntriesDir(projectID, botID string) string {
	return filepath.Join(s.projectDir(projectID, botID), entriesDirName)
}

func (s *Store) pendingPath(projectID, botID string) string {
	if botID = normalizeBotID(projectID, botID); botID != "" {
		return filepath.Join(s.root, pendingDirName, projectID, botsDirName, botID+".jsonl")
	}
	return filepath.Join(s.root, pendingDirName, projectID+".jsonl")
}

func (s *Store) tombstonePath(id string) string {
	return filepath.Join(s.tombstonesDir(), id+".json")
}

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

func writeFileAtomic(path string, data []byte) error {
	return fileutil.WriteFileAtomic(path, data, fileutil.AtomicWriteOptions{
		Perm:    0o600,
		DirPerm: 0o700,
	})
}

func ensureFile(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("memory: stat %s: %w", path, err)
	}
	return writeFileAtomic(path, []byte(content))
}

type Candidate struct {
	Kind       Kind       `json:"kind"`
	Body       string     `json:"body"`
	Source     string     `json:"source"`
	Confidence Confidence `json:"confidence,omitempty"`
	Tags       []string   `json:"tags,omitempty"`
	Created    time.Time  `json:"created,omitempty"`
}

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
