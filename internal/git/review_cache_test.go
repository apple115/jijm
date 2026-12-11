package git

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/review"
)

func cacheSnapshot(t *testing.T, owner review.Owner, content string) *review.ReviewSnapshot {
	t.Helper()
	s := &review.ReviewSnapshot{Request: review.Request{Owner: owner, Mode: review.Workspace}, BaseSHA: "base", Fingerprint: review.Hash(content),
		Files: []review.File{{ID: "file", Old: review.Version{Hash: review.Hash(""), Complete: true}, New: review.Version{Path: "file", Content: content, Complete: true, Hash: review.Hash(content)}, PatchComplete: true}}, Coverage: review.Coverage{Complete: true}}
	var err error
	s.ID, err = ReviewSnapshotID(*s)
	if err != nil {
		t.Fatal(err)
	}
	s.CapturedAt = time.Now()
	return s
}

// TestReviewSnapshotIDHashesZeroedContents pins the hash input: identity and
// capture time are cleared, so a cache hit and a fresh capture of the same
// bytes name the same snapshot.
func TestReviewSnapshotIDHashesZeroedContents(t *testing.T) {
	s := review.ReviewSnapshot{
		Request:   review.Request{Owner: review.Owner{Machine: "box", Worktree: "/work"}, Mode: review.Workspace},
		BaseSHA:   "base",
		TargetSHA: "worktree",
		Files:     []review.File{{ID: "file", New: review.Version{Path: "a", Content: "one\n", Hash: review.Hash("one\n"), Complete: true}}},
		Coverage:  review.Coverage{Complete: true},
	}
	id, err := ReviewSnapshotID(s)
	if err != nil {
		t.Fatal(err)
	}
	zeroed := s
	zeroed.ID, zeroed.CapturedAt = "", time.Time{}
	data, err := json.Marshal(zeroed)
	if err != nil {
		t.Fatal(err)
	}
	if want := review.Hash("review-v1\x00" + string(data)); id != want || len(id) != 64 {
		t.Fatalf("id = %q, want the hash of the zeroed snapshot %q", id, want)
	}
	s.ID, s.CapturedAt = "other", time.Unix(1700000000, 0)
	if again, err := ReviewSnapshotID(s); err != nil || again != id {
		t.Fatalf("identity or capture time changed the id: %q %v", again, err)
	}
	s.Files[0].New = review.Version{Path: "a", Content: "two\n", Hash: review.Hash("two\n"), Complete: true}
	if changed, err := ReviewSnapshotID(s); err != nil || changed == id {
		t.Fatalf("different contents reused the id: %q %v", changed, err)
	}
}

func TestReviewCacheIsolationImmutabilityAndBounds(t *testing.T) {
	dir := t.TempDir()
	owner := review.Owner{ProjectID: "p", ChatID: "c", Machine: "remote", Repo: "/repo/.git", Worktree: "/repo"}
	var snapshots []*review.ReviewSnapshot
	for _, text := range []string{"one", "two", "three", "four"} {
		s := cacheSnapshot(t, owner, text)
		path, err := SaveReviewSnapshot(dir, s)
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("cache permissions: %v %v", info, err)
		}
		snapshots = append(snapshots, s)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 3 {
		t.Fatalf("per-owner retention: %d %v", len(entries), err)
	}
	latest := snapshots[3]
	loaded, err := LoadReviewSnapshot(dir, owner, latest.ID)
	if err != nil || loaded.Files[0].New.Content != "four" {
		t.Fatalf("frozen cache contents: %v %v", loaded, err)
	}
	other := owner
	other.Machine = "other"
	if _, err := LoadReviewSnapshot(dir, other, latest.ID); err == nil {
		t.Fatal("another machine loaded this snapshot")
	}
	latest.Files[0].New.Content = "edited"
	if _, err := SaveReviewSnapshot(dir, latest); err == nil {
		t.Fatal("modified snapshot overwrote immutable cache")
	}
	for i := range 10 {
		other.ProjectID = string(rune('a' + i))
		if _, err := SaveReviewSnapshot(dir, cacheSnapshot(t, other, "small")); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ = os.ReadDir(dir)
	if len(entries) > reviewCacheCount {
		t.Fatalf("global retention: %d", len(entries))
	}
}

func TestReviewCacheKeepsHTMLEscapingHeavySnapshot(t *testing.T) {
	dir := t.TempDir()
	owner := review.Owner{ProjectID: "p", ChatID: "c", Machine: "remote", Repo: "/repo/.git", Worktree: "/repo"}
	content := strings.Repeat("<&>\n", 450_000)
	s := cacheSnapshot(t, owner, content)
	escaped, err := json.Marshal(s)
	if err != nil || len(escaped) <= reviewReplyLimit {
		t.Fatalf("fixture is not escaping-heavy: %d %v", len(escaped), err)
	}
	path, err := SaveReviewSnapshot(dir, s)
	if err != nil {
		t.Fatalf("persistable snapshot rejected by cache: %v", err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() > reviewReplyLimit {
		t.Fatalf("cache size: %v %v", info, err)
	}
	loaded, err := LoadReviewSnapshot(dir, owner, s.ID)
	if err != nil || loaded.Files[0].New.Content != content {
		t.Fatalf("cache round trip: %v", err)
	}
}

func TestReviewCacheRejectsCorruptionAndSymlink(t *testing.T) {
	dir := t.TempDir()
	s := cacheSnapshot(t, review.Owner{ProjectID: "p"}, "captured")
	path, err := SaveReviewSnapshot(dir, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"id":"bad"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadReviewSnapshot(dir, s.Request.Owner, s.ID); err == nil {
		t.Fatal("corrupt snapshot loaded")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "unrelated")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveReviewSnapshot(dir, s); err == nil {
		t.Fatal("cache symlink accepted")
	}
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Fatal("cache followed symlink")
	}
}
