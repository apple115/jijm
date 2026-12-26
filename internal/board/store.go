package board

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"jijm/internal/fileutil"
)

const (
	maxCachedRenders = 64
)

type ChangeFunc func(chatID string, revision uint64, applied []BoardOp)

type Store struct {
	mu       sync.Mutex
	dir      string
	cacheDir string
	onChange ChangeFunc
	now      func() time.Time
}

func OpenStore(baseDir string, cacheDir string) *Store {
	if strings.TrimSpace(cacheDir) == "" {
		cacheDir = filepath.Join(baseDir, "cache")
	}
	return &Store{
		dir:      filepath.Join(baseDir, "boards"),
		cacheDir: filepath.Join(cacheDir, "board-renders"),
		now:      time.Now,
	}
}

func (s *Store) Dir() string      { return s.dir }
func (s *Store) CacheDir() string { return s.cacheDir }

func (s *Store) SetOnChange(fn ChangeFunc) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

func (s *Store) deckPath(chatID string) string {
	return filepath.Join(s.dir, chatID+".json")
}

func (s *Store) bakPath(chatID string) string {
	return filepath.Join(s.dir, chatID+".json.bak")
}

func (s *Store) loadLocked(chatID string) (Deck, error) {
	if !ValidChatID(chatID) {
		return Deck{}, fmt.Errorf("%w: invalid chat_id %q", ErrInvalid, chatID)
	}
	primary := s.deckPath(chatID)
	deck, err := readDeckFile(primary, chatID)
	if err == nil {
		return deck, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return NewDeck(chatID), nil
	}
	// Primary exists but failed to parse; try .bak fallback before surfacing corruption.
	if bak, bakErr := readDeckFile(s.bakPath(chatID), chatID); bakErr == nil {
		return bak, nil
	}
	return Deck{}, err
}

func readDeckFile(path, chatID string) (Deck, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Deck{}, err
	}
	var deck Deck
	if err := json.Unmarshal(raw, &deck); err != nil {
		return Deck{}, fmt.Errorf("board: decode %s: %w", path, err)
	}
	if deck.Schema == 0 {
		deck.Schema = SchemaVersion
	}
	if deck.ChatID == "" {
		deck.ChatID = chatID
	}
	if deck.Pages == nil {
		deck.Pages = []Page{}
	}
	return deck, nil
}

func (s *Store) saveLocked(chatID string, deck Deck) error {
	raw, err := json.MarshalIndent(deck, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	primary := s.deckPath(chatID)
	bak := s.bakPath(chatID)
	if old, err := os.ReadFile(primary); err == nil && len(old) > 0 {
		_ = fileutil.WriteFileAtomic(bak, old, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700})
	}
	return fileutil.WriteFileAtomic(primary, raw, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700})
}

func (s *Store) Get(chatID string, sinceRevision uint64) (GetResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	deck, err := s.loadLocked(chatID)
	if err != nil {
		return GetResult{}, err
	}
	if sinceRevision > 0 && deck.Revision == sinceRevision {
		return GetResult{ChatID: chatID, Revision: deck.Revision, Unchanged: true}, nil
	}
	return GetResult{ChatID: chatID, Revision: deck.Revision, Deck: &deck}, nil
}

func (s *Store) List(chatID string) ([]PageSummary, uint64, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	deck, err := s.loadLocked(chatID)
	if err != nil {
		return nil, 0, "", err
	}
	return SummarizePages(deck), deck.Revision, deck.ActivePageID, nil
}

func (s *Store) Apply(chatID string, actor Actor, ops []BoardOp) (ApplyResult, error) {
	s.mu.Lock()
	deck, err := s.loadLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return ApplyResult{}, err
	}
	res, err := Apply(&deck, actor, ops, s.now().UnixMilli())
	if err != nil {
		s.mu.Unlock()
		return ApplyResult{}, err
	}
	if len(res.AppliedOps) > 0 {
		if err := s.saveLocked(chatID, deck); err != nil {
			s.mu.Unlock()
			return ApplyResult{}, err
		}
	}
	cb := s.onChange
	s.mu.Unlock()
	if len(res.AppliedOps) > 0 && cb != nil {
		cb(chatID, res.Revision, res.AppliedOps)
	}
	return res, nil
}

func (s *Store) Delete(chatID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !ValidChatID(chatID) {
		return fmt.Errorf("%w: invalid chat_id %q", ErrInvalid, chatID)
	}
	err1 := os.Remove(s.deckPath(chatID))
	if errors.Is(err1, os.ErrNotExist) {
		err1 = nil
	}
	err2 := os.Remove(s.bakPath(chatID))
	if errors.Is(err2, os.ErrNotExist) {
		err2 = nil
	}
	err3 := os.RemoveAll(filepath.Join(s.cacheDir, chatID))
	return errors.Join(err1, err2, err3)
}

func (s *Store) Render(chatID, pageID string) (RenderResult, error) {
	s.mu.Lock()
	deck, err := s.loadLocked(chatID)
	if err != nil {
		s.mu.Unlock()
		return RenderResult{}, err
	}
	s.mu.Unlock()

	if pageID == "" {
		pageID = deck.ActivePageID
	}
	if pageID == "" && len(deck.Pages) > 0 {
		pageID = deck.Pages[0].ID
	}
	_, page := findPage(&deck, pageID)
	if page == nil {
		return RenderResult{}, fmt.Errorf("%w: page %s", ErrNotFound, pageID)
	}

	outDir := filepath.Join(s.cacheDir, chatID)
	outPath := filepath.Join(outDir, fmt.Sprintf("%s-r%d.png", page.ID, deck.Revision))
	pngBytes, w, h, err := RenderPagePNG(page)
	if err != nil {
		return RenderResult{}, err
	}
	if err := fileutil.WriteFileAtomic(outPath, pngBytes, fileutil.AtomicWriteOptions{Perm: 0o600, DirPerm: 0o700}); err != nil {
		return RenderResult{}, err
	}
	pruneRenders(s.cacheDir, maxCachedRenders)
	return RenderResult{
		ChatID:   chatID,
		PageID:   page.ID,
		Revision: deck.Revision,
		Path:     outPath,
		Width:    w,
		Height:   h,
	}, nil
}

func pruneRenders(root string, keep int) {
	type item struct {
		path string
		mod  time.Time
	}
	var items []item
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".png") {
			return nil
		}
		if info, err := d.Info(); err == nil {
			items = append(items, item{path: p, mod: info.ModTime()})
		}
		return nil
	})
	if len(items) <= keep {
		return
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].mod.Before(items[j].mod)
	})
	for _, it := range items[:len(items)-keep] {
		_ = os.Remove(it.path)
	}
}
