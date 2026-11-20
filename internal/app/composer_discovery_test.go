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

	"jijm/internal/claude"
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

func TestComposerDiscoveryLoadingTimeoutRetryAndCache(t *testing.T) {
	a, chat, tt := composerFixture(t)
	session := &composerRefreshSession{refreshed: make(chan struct{}, 4)}
	chat.orch, chat.orchWorking = session, true
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: chat.commands})
	tt.Type("/")
	before, _ := tt.Find("message")
	palette, _ := tt.Find("slash palette")
	if err := tt.Click("retry slash commands"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.refreshed:
	case <-time.After(time.Second):
		t.Fatal("refresh never reached session")
	}
	if !tt.HasText("/compact") || !tt.HasText("4 项缓存，刷新中") || !chat.orchWorking || chat.orch != session {
		t.Fatalf("refresh lost cached commands or changed turn: %q", tt.Texts())
	}
	tt.Advance(composerCommandsTimeout + time.Second)
	if !tt.HasText("4 项缓存；命令加载超时") {
		t.Fatalf("timeout not shown: %q", tt.Texts())
	}
	after, _ := tt.Find("message")
	afterPalette, _ := tt.Find("slash palette")
	if before != after || palette != afterPalette {
		t.Fatalf("loading moved layout: %v/%v, %v/%v", before, after, palette, afterPalette)
	}
	if err := tt.Click("retry slash commands"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-session.refreshed:
	case <-time.After(time.Second):
		t.Fatal("timeout retry never reached session")
	}
	a.onClaudeFor(chat, claude.Message{Type: "error", Scope: "commands", Error: "offline fixture"})
	tt.Frame()
	if !tt.HasText("/review") || !tt.HasText("4 项缓存；offline fixture") || !chat.orchWorking {
		t.Fatalf("failure discarded cache or interrupted turn: %q", tt.Texts())
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyTab)
	if a.draft != "/review " || len(chat.items) != 0 || !tt.Focused("message") {
		t.Fatalf("cached selection: %q", a.draft)
	}
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: []claude.SlashCommand{}})
	a.draft = "/"
	tt.Frame()
	if tt.HasText("/review") || !tt.HasText("/mcp") {
		t.Fatalf("empty success did not replace cache: %q", tt.Texts())
	}
}

func TestComposerDiscoveryColdLoadAndScopedFailure(t *testing.T) {
	a, chat, tt := composerFixture(t)
	chat.commands, chat.commandsLoaded = nil, false
	chat.composer.commands = chatCommandState{}
	chat.orch = &composerRefreshSession{refreshed: make(chan struct{}, 2)}
	tt.Type("/")
	before, _ := tt.Find("slash palette")
	if !tt.HasText("1 项缓存，刷新中") || !tt.HasText("/mcp") || before.H < 120 {
		t.Fatalf("empty spinner palette: %q %+v", tt.Texts(), before)
	}
	tt.Key(0, ui.KeyEnter)
	if a.draft != "/mcp " || len(chat.items) != 0 {
		t.Fatalf("loading Enter sent: %q", a.draft)
	}
	a.draft = "/"
	tt.Frame()
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "skill:review", Description: "审查代码"}}})
	tt.Frame()
	after, _ := tt.Find("slash palette")
	if before != after || !tt.HasText("/skill:review") {
		t.Fatalf("cold load changed palette bounds: %+v %+v", before, after)
	}
	tt.Type("审查")
	if !tt.HasText("/skill:review") {
		t.Fatal("description search missing")
	}
	a.onClaudeFor(chat, claude.Message{Type: "error", Scope: "commands", Error: "SDK lookup failed"})
	tt.Frame()
	if !tt.HasText("1 项缓存；SDK lookup failed") {
		t.Fatalf("scoped error missing: %q", tt.Texts())
	}
}

func TestComposerDiscoveryCacheDoesNotCrossScopeOrChat(t *testing.T) {
	a, chat, tt := composerFixture(t)
	a.projects = []Project{{ID: "one", Path: "/work/one"}, {ID: "two", Machine: "remote", Path: "/work/two"}}
	chat.meta.ProjectID = "one"
	chat.generation++
	a.beginChatCommands(chat)
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "one-skill"}}})
	tt.Type("/")
	chat.generation++
	a.beginChatCommands(chat)
	chat.commands, chat.commandsLoaded = nil, false
	tt.Frame()
	if !tt.HasText("/one-skill") {
		t.Fatal("same scope restart lost real cached commands")
	}
	chat.meta.ProjectID = "two"
	tt.Frame()
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: []claude.SlashCommand{{Name: "late-one-skill"}}})
	tt.Frame()
	if tt.HasText("/one-skill") || tt.HasText("/late-one-skill") {
		t.Fatal("previous project contaminated commands")
	}
	other := newChatState("other", "two")
	other.commandsLoaded = true
	a.chats = append(a.chats, other)
	a.selectChat(other.meta.ID)
	tt.Frame()
	tt.Type("/")
	a.onClaudeFor(chat, claude.Message{Type: "error", Scope: "commands", Error: "old chat"})
	tt.Frame()
	if a.draft != "/" || tt.HasText("old chat") || len(other.commands) != 0 {
		t.Fatalf("inactive chat changed active composer: draft=%q commands=%+v texts=%q", a.draft, other.commands, tt.Texts())
	}
}

func TestComposerDiscoveryRefreshWriteFailureIsGenerationSafe(t *testing.T) {
	a, chat, _ := composerFixture(t)
	posted := make(chan func(), 4)
	a.post = func(fn func()) { posted <- fn }
	s := &composerRefreshSession{refreshed: make(chan struct{}, 4), err: errors.New("broken write")}
	chat.orch = s
	a.onClaudeFor(chat, claude.Message{Type: "commands", Commands: chat.commands})
	a.retryComposerCommands(chat)
	<-s.refreshed
	chat.generation++
	a.beginChatCommands(chat)
	waitCallback(t, posted)
	if chat.composer.commands.err != "" {
		t.Fatal("old write failure changed new generation")
	}
	chat.composer.commands.pending = false
	a.retryComposerCommands(chat)
	<-s.refreshed
	waitCallback(t, posted)
	if chat.composer.commands.err != "broken write" || len(a.composerCommands(chat)) != 4 {
		t.Fatal("write error lost cache or failure")
	}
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

func TestComposerFileRealInputSelectionAndSDKText(t *testing.T) {
	for _, key := range []ui.Key{ui.KeyEnter, ui.KeyTab} {
		t.Run(strconv.Itoa(int(key)), func(t *testing.T) {
			a, chat, tt, fake, posted := composerFilesFixture(t)
			session := &fakeOrch{turns: make(chan string, 2)}
			chat.orch = session
			a.mirrorActive(chat)
			tt.Type("看一下 @")
			spec := waitComposerSearch(t, fake)
			if spec.On != "remote-box" || !strings.Contains(string(spec.Input), "/srv/project space") {
				t.Fatalf("wrong search target %+v", spec)
			}
			tt.Key(0, ui.KeyEnter)
			if a.draft != "看一下 @" || len(chat.items) != 0 {
				t.Fatal("loading sent a turn")
			}
			completeComposerSearch(t, fake, posted, tt)
			tt.Key(0, ui.KeyUp)
			tt.Key(0, ui.KeyDown)
			tt.Key(0, key)
			want := `看一下 @{"machine":"remote-box","path":"/srv/project space/docs/read me.md"} `
			if a.draft != want || !tt.Focused("message") || len(chat.items) != 0 {
				t.Fatalf("reference selection %q focus=%v", a.draft, tt.Focused("message"))
			}
			tt.Type("并解释")
			tt.Key(0, ui.KeyEnter)
			select {
			case text := <-session.turns:
				if text != want+"并解释" {
					t.Fatalf("SDK received %q", text)
				}
			case <-time.After(time.Second):
				t.Fatal("reference did not reach SDK Turn")
			}
			waitCallback(t, posted)
		})
	}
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
	a.applyComposerFiles(chat, oldSeq, gen, target, filesReply{Hits: []filesHit{{Path: target.root + "/old"}}}, nil)
	if len(s.hits) != 0 {
		t.Fatal("old query response polluted current results")
	}
	seq := s.seq
	other := newChatState("other", "project")
	a.chats = append(a.chats, other)
	a.selectChat(other.meta.ID)
	a.applyComposerFiles(chat, seq, gen, target, filesReply{Hits: []filesHit{{Path: target.root + "/old-chat"}}}, nil)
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
	a.applyComposerFiles(chat, seq, gen, target, filesReply{Hits: []filesHit{{Path: target.root + "/old-generation"}}}, nil)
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
	target := filesTarget{key: "project:test", root: root}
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
