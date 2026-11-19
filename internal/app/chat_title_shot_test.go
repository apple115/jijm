package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/claude"
)

// TestChatTitleShots draws the real full window at 1200x800 (scale 2) in
// four title states and saves the frames. It runs only when JIJM_SHOTS=1.
func TestChatTitleShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the chat title screenshots")
	}
	dir := chatTitleShotDir(t)
	names := []string{"1-new-chat.png", "2-derived.png", "3-generated.png", "4-manual.png"}

	t.Run("1 new chat", func(t *testing.T) {
		s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
		s.prepareShot(t)
		s.requireShows(t, "新会话")
		requireNoRawDefaultTitle(t, s.tt)
		saveShot(t, filepath.Join(dir, names[0]), s.tt)
	})

	t.Run("2 derived", func(t *testing.T) {
		s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
		const text = "flaky login test"
		s.app.deriveChatTitle(s.chat, text)
		s.prepareShot(t)
		s.requireShows(t, shortChatTitle(text))
		saveShot(t, filepath.Join(dir, names[1]), s.tt)
	})

	t.Run("3 generated", func(t *testing.T) {
		s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
		s.app.onChatTitle(s.chat, claude.Message{
			Type: "title", Title: "Flaky login test", SessionID: "sess-1", Source: "generated",
		})
		s.prepareShot(t)
		s.requireShows(t, "Flaky login test")
		saveShot(t, filepath.Join(dir, names[2]), s.tt)
	})

	t.Run("4 manual", func(t *testing.T) {
		s := newChatTitleSurface(t, Chat{ID: "aaaaaaaa", Title: "chat 1", AutoTitle: true})
		if !s.app.renameChat(s.chat.meta.ID, "release notes") {
			t.Fatal("the manual rename was refused")
		}
		drainPosts(t, s.posted)
		s.app.onChatTitle(s.chat, claude.Message{
			Type: "title", Title: "Flaky login test", SessionID: "sess-1", Source: "generated",
		})
		s.prepareShot(t)
		s.requireShows(t, "release notes")
		saveShot(t, filepath.Join(dir, names[3]), s.tt)
	})

	copyChatTitleShots(t, dir, names)
}

// prepareShot sets the device scale and runs past an enter transition, so a
// photographed frame is the settled page rather than its first animation.
func (s *chatTitleSurface) prepareShot(t *testing.T) {
	t.Helper()
	s.tt.SetScale(shotScale)
	s.tt.Frame()
	s.tt.Advance(time.Second)
	s.tt.Frame()
}

// chatTitleShotDir is the repository's chat-title artifact directory, next
// to the other html shot sets.
func chatTitleShotDir(t *testing.T) string {
	t.Helper()
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "html", "chat-title-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// copyChatTitleShots copies the frames into the git-ignored build directory
// beside the artifacts, so the review does not depend on .ryugi.
func copyChatTitleShots(t *testing.T, dir string, names []string) {
	t.Helper()
	dst := filepath.Join(shotRepoRoot(t), "build", "chat-title-shots")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		path := filepath.Join(dst, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatalf("write %s: %v", path, err)
		}
		t.Logf("wrote %s", path)
	}
}
