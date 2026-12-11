package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

type composerRefreshSession struct {
	fakeOrch
	refreshed chan struct{}
	err       error
}

func (s *composerRefreshSession) RefreshCapabilities() error {
	s.refreshed <- struct{}{}
	return s.err
}

type composerSearchRPC struct {
	specs   chan hc.ExecSpec
	replies chan composerSearchReply
}

type composerSearchReply struct {
	reply hc.ExecResult
	err   error
}

func (f *composerSearchRPC) FileRead(context.Context, string, string) (string, error) {
	return "", errors.New("composer must not read bodies")
}

func (f *composerSearchRPC) Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	f.specs <- spec
	select {
	case <-ctx.Done():
		return hc.ExecResult{}, ctx.Err()
	case r := <-f.replies:
		return r.reply, r.err
	}
}

func composerFilesFixture(t *testing.T) (*App, *chatState, *ui.Tester, *composerSearchRPC, chan func()) {
	t.Helper()
	a, chat, tt := composerFixture(t)
	a.projects = []Project{{ID: "project", Machine: "remote-box", Path: "/srv/project space"}}
	chat.meta.ProjectID = "project"
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	fake := &composerSearchRPC{specs: make(chan hc.ExecSpec, 16), replies: make(chan composerSearchReply, 16)}
	a.files.rpc = fake
	t.Cleanup(func() { chat.composer.files.stop() })
	tt.Frame()
	return a, chat, tt, fake, posted
}

func waitComposerSearch(t *testing.T, fake *composerSearchRPC) hc.ExecSpec {
	t.Helper()
	select {
	case spec := <-fake.specs:
		return spec
	case <-time.After(2 * time.Second):
		t.Fatal("composer search did not start")
		return hc.ExecSpec{}
	}
}

func completeComposerSearch(t *testing.T, fake *composerSearchRPC, posted <-chan func(), tt *ui.Tester) {
	t.Helper()
	fake.replies <- composerSearchReply{reply: okExec(`{"hits":[{"path":"/srv/project space/docs/read me.md"},{"path":"/srv/project space/main.go"}]}`)}
	waitCallback(t, posted)
	tt.Frame()
}

func TestComposerFileClickMiddleCaretIMEAndEscape(t *testing.T) {
	a, chat, tt, fake, posted := composerFilesFixture(t)
	tt.Type("before @read after")
	for range len(" after") {
		tt.Key(0, ui.KeyLeft)
	}
	waitComposerSearch(t, fake)
	completeComposerSearch(t, fake, posted, tt)
	if err := tt.Click("file reference docs/read me.md"); err != nil {
		t.Fatal(err)
	}
	tt.Type("HERE")
	if !strings.HasPrefix(a.draft, "before @{") || !strings.HasSuffix(a.draft, "HERE after") {
		t.Fatalf("middle insertion lost suffix/caret: %q", a.draft)
	}
	a.draft = "@"
	chat.composer.caretEnd = true
	tt.Frame()
	tt.Compose("wen", 3)
	tt.Key(0, ui.KeyEnter)
	tt.Key(0, ui.KeyDown)
	if a.draft != "@" || len(chat.items) != 0 {
		t.Fatal("IME committed a reference/turn")
	}
	tt.Type("文")
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	requireComposerPopup(t, tt, "file palette", false)
	if a.draft != "@文" || !tt.Focused("message") {
		t.Fatal("Escape lost draft/focus")
	}
	tt.Type("件")
	requireComposerPopup(t, tt, "file palette", true)
}

func TestComposerFileFailureRetryAndStaleResults(t *testing.T) {
	a, chat, tt, fake, posted := composerFilesFixture(t)
	tt.Type("@main")
	waitComposerSearch(t, fake)
	fake.replies <- composerSearchReply{err: errors.New("remote unavailable")}
	waitCallback(t, posted)
	tt.Frame()
	if !tt.HasText("remote unavailable") {
		t.Fatalf("missing search error: %q", tt.Texts())
	}
	if err := tt.Click("retry file search"); err != nil {
		t.Fatal(err)
	}
	waitComposerSearch(t, fake)
	completeComposerSearch(t, fake, posted, tt)
	s := &chat.composer.files
	oldSeq, gen, target := s.seq, chat.generation, s.target
	tt.Type("x")
	a.applyComposerFiles(chat, oldSeq, gen, target, filesReply{Hits: []filesHit{{Path: target.Root + "/old"}}}, nil)
	if len(s.hits) != 0 {
		t.Fatal("old query response polluted current results")
	}
	seq := s.seq
	other := newChatState("other", "project")
	a.chats = append(a.chats, other)
	a.selectChat(other.meta.ID)
	a.applyComposerFiles(chat, seq, gen, target, filesReply{Hits: []filesHit{{Path: target.Root + "/old-chat"}}}, nil)
	tt.Frame()
	if a.draft != "" || s.open || other.composer.files.open {
		t.Fatal("background result affected new chat")
	}
	a.selectChat(chat.meta.ID)
	tt.Frame()
	if a.draft != "@mainx" {
		t.Fatal("chat switch lost draft")
	}
	seq = s.seq
	chat.generation++
	a.applyComposerFiles(chat, seq, gen, target, filesReply{Hits: []filesHit{{Path: target.Root + "/old-generation"}}}, nil)
	if len(s.hits) != 0 {
		t.Fatal("old generation response applied")
	}
}

func TestComposerMentionQuotedAndBoundaries(t *testing.T) {
	for _, tc := range []struct {
		text, query string
		valid       bool
	}{
		{"@", "", true}, {"hello @docs/main", "docs/main", true},
		{`hello @"docs/read me`, "docs/read me", true}, {"@文件", "文件", true},
		{"email@example.org", "", false}, {"@main done", "", false},
		{`@"/absolute/path with space" `, "", false},
		{`@{"machine":"remote","path":"/srv/main.go"} `, "", false},
	} {
		m, ok := composerMentionAt(tc.text, len([]rune(tc.text)), len([]rune(tc.text)))
		if ok != tc.valid || ok && m.query != tc.query {
			t.Errorf("%q => %+v %v", tc.text, m, ok)
		}
	}
	if _, ok := composerMentionAt("@main", 0, 5); ok {
		t.Fatal("selection opened completion")
	}
}

func TestComposerFileSearchPathsOnlyBoundedAndProjectSafe(t *testing.T) {
	root := t.TempDir()
	client := filesTempRPC{root: root}
	target := filesTarget{Key: "project:test", Root: root}
	if err := os.WriteFile(filepath.Join(root, "note ' $().md"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	large, err := os.Create(filepath.Join(root, "huge.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if err := large.Truncate(1 << 30); err != nil {
		t.Fatal(err)
	}
	large.Close()
	outside := t.TempDir()
	os.WriteFile(filepath.Join(outside, "outside.md"), []byte("secret"), 0600)
	os.Symlink(outside, filepath.Join(root, "linked-dir"))
	os.Symlink(filepath.Join(outside, "outside.md"), filepath.Join(root, "linked.md"))
	os.Mkdir(filepath.Join(root, "node_modules"), 0700)
	os.WriteFile(filepath.Join(root, "node_modules", "ignored.md"), nil, 0600)
	reply, err := searchComposerFilePaths(context.Background(), client, target, "")
	if err != nil || len(reply.Hits) != 2 {
		t.Fatalf("bounded path enumeration: %+v %v", reply, err)
	}
	for _, h := range reply.Hits {
		if !filesInside(root, h.Path) || strings.Contains(h.Path, "linked") || strings.Contains(h.Path, "node_modules") {
			t.Fatalf("unsafe path %+v", h)
		}
	}
	for i := range 55 {
		if err := os.WriteFile(filepath.Join(root, "many-"+strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	reply, err = searchComposerFilePaths(context.Background(), client, target, "many-")
	if err != nil || len(reply.Hits) != composerFileLimit || !reply.Limited {
		t.Fatalf("result limit: %d limited=%v err=%v", len(reply.Hits), reply.Limited, err)
	}
}

func TestComposerMentionMissingProject(t *testing.T) {
	a, _, tt := composerFixture(t)
	tt.Type("@")
	if a.draft != "@" || !tt.Focused("message") || !tt.HasText("未选择聊天项目") {
		t.Fatalf("picker entry: draft=%q texts=%q", a.draft, tt.Texts())
	}
	tt.Key(0, ui.KeyEnter)
	if a.draft != "@" {
		t.Fatal("missing project sent draft")
	}
}
