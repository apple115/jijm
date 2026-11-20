package app

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/host"
	"jijm/internal/remote"
)

var paritySearchRecorder struct {
	mu        sync.Mutex
	calls     []paritySearchCall
	paths     []string
	truncated bool
}

type paritySearchCall struct {
	ProjectID string
	Query     string
	Limit     int
}

func resetParitySearch(paths []string, truncated bool) {
	paritySearchRecorder.mu.Lock()
	paritySearchRecorder.calls = nil
	paritySearchRecorder.paths = append([]string(nil), paths...)
	paritySearchRecorder.truncated = truncated
	paritySearchRecorder.mu.Unlock()
}

func paritySearchCalls() []paritySearchCall {
	paritySearchRecorder.mu.Lock()
	defer paritySearchRecorder.mu.Unlock()
	return append([]paritySearchCall(nil), paritySearchRecorder.calls...)
}

func (h remoteGitFilesHost) CanSearch() bool { return true }

func (h remoteGitFilesHost) SearchFiles(_ context.Context, project host.ProjectRef, query string, limit int) (host.FilesSearchResult, error) {
	paritySearchRecorder.mu.Lock()
	paritySearchRecorder.calls = append(paritySearchRecorder.calls, paritySearchCall{
		ProjectID: project.ProjectID, Query: query, Limit: limit,
	})
	paths := append([]string(nil), paritySearchRecorder.paths...)
	truncated := paritySearchRecorder.truncated
	paritySearchRecorder.mu.Unlock()
	return host.FilesSearchResult{Paths: paths, Truncated: truncated}, nil
}

func TestParityAppRemoteComposerSearchCallsHostFilesSearch(t *testing.T) {
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	resetParitySearch([]string{"src/main.go", "docs/guide.md"}, true)
	f.online()
	waitRemoteHostContract(t, f)
	f.ui.do(t, func() {
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
		f.app.draft = "@main"
	})

	var target filesTarget
	f.ui.do(t, func() {
		chat := f.app.active()
		var ok bool
		target, ok = f.app.composerFileTarget(chat)
		if !ok || !isRemoteFilesTarget(target) {
			t.Fatalf("remote composer target = %+v, %v; want the host's remote root", target, ok)
		}
		f.app.refreshComposerFiles(chat, "@main", 5, 5, true)
	})
	f.waitFiles("the host @ search answer", func(a *App) bool {
		s := &a.active().composer.files
		return s.loaded && !s.loading
	})

	calls := paritySearchCalls()
	if len(calls) != 1 {
		t.Fatalf("files.search calls = %+v, want one", calls)
	}
	if calls[0].ProjectID != remoteGitFilesProjectID || calls[0].Query != "main" || calls[0].Limit != composerFileLimit {
		t.Fatalf("files.search params = %+v", calls[0])
	}
	var hits []filesHit
	var limited bool
	f.ui.do(t, func() {
		s := &f.app.active().composer.files
		hits, limited = append([]filesHit(nil), s.hits...), s.limited
	})
	if !limited || len(hits) != 2 {
		t.Fatalf("hits = %+v limited=%v", hits, limited)
	}
	if hits[0].Name != "src/main.go" || hits[0].Path != "项目/src/main.go" {
		t.Fatalf("first hit = %+v", hits[0])
	}

	f.ui.do(t, func() {
		f.app.chooseComposerFile(f.app.active(), hits[0])
	})
	if f.app.draft != `@"src/main.go" ` {
		t.Fatalf("draft = %q, want the host-relative reference", f.app.draft)
	}
}

func TestParityAppLocalComposerSearchStaysLocal(t *testing.T) {
	a := New("")
	a.projects = []Project{{ID: "p1", Name: "Local", Path: "/srv/local"}}
	c := &chatState{meta: Chat{ID: "c1", ProjectID: "p1"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"
	a.chat = c.items
	target, ok := a.composerFileTarget(c)
	if !ok || isRemoteFilesTarget(target) {
		t.Fatalf("local composer target = %+v, %v", target, ok)
	}
	if target.root != "/srv/local" || target.on != "" {
		t.Fatalf("local composer target = %+v", target)
	}
}

func TestParityAppBotInterruptRemoteReachesHost(t *testing.T) {
	f := newRemoteChatTestFixture(t, "127.0.0.1:0")
	f.backend.setChatSnapshot(remote.ChatSnapshot{
		Version: 1,
		Items: []remote.ChatItem{
			{ID: "1111111111111111", Kind: "user", Text: "run it", ExecState: "running"},
		},
	})
	f.ui.do(t, func() {
		c := f.app.active()
		c.meta.Role = ChatRoleWork
		c.meta.BotID = "bot-parity"
		f.app.runs = []Run{{ID: "run-parity", ChatID: f.chatID, State: "live"}}
		f.app.syncRemoteChatLink()
	})
	link := f.waitOnline()
	waitFor(t, "the host chat projection", 10*time.Second, func() bool {
		var projected bool
		f.ui.do(t, func() { projected = link.projected() })
		return projected
	})

	scope := botToolScope{BotID: "bot-parity"}
	raw := []byte(`{"chat_id":"` + f.chatID + `"}`)
	var result botToolChatInterruptResult
	var err error
	f.ui.do(t, func() {
		out, callErr := f.app.botToolChatInterrupt(scope, raw)
		err = callErr
		if callErr == nil {
			result = out.(botToolChatInterruptResult)
		}
	})
	if err != nil {
		t.Fatalf("remote bot interrupt = %v, want a host RPC", err)
	}
	if !result.Interrupted || result.ChatID != f.chatID {
		t.Fatalf("result = %+v", result)
	}
	waitFor(t, "chat.interrupt on the host", 10*time.Second, func() bool {
		return len(f.backend.chatInterruptCalls()) == 1
	})
	if got := f.backend.chatInterruptCalls()[0]; got != f.chatID {
		t.Fatalf("chat.interrupt = %q, want %q", got, f.chatID)
	}
}

func TestParityAppBotInterruptRemoteOfflineSaysWhy(t *testing.T) {
	a := New("")
	c := &chatState{meta: Chat{ID: "c1", HostID: "remote-host", Role: ChatRoleWork, BotID: "bot-parity"}}
	a.chats = []*chatState{c}
	a.activeChatID = "c1"
	a.chat = c.items
	a.runs = []Run{{ID: "run-1", ChatID: "c1", State: "live"}}
	_, err := a.botToolChatInterrupt(botToolScope{BotID: "bot-parity"}, []byte(`{"chat_id":"c1"}`))
	if err == nil || !strings.Contains(err.Error(), "host 未连接") {
		t.Fatalf("offline remote interrupt error = %v", err)
	}
}

func remoteChatFileFixture(t *testing.T) (*remoteGitFilesTestFixture, chatFileOrigin) {
	t.Helper()
	f := newRemoteGitFilesTestFixture(t, "127.0.0.1:0")
	f.online()
	f.ui.do(t, func() {
		f.app.projects = []Project{{
			ID: remoteGitFilesProjectID, Name: "Work",
			HostID: f.hostSvc.DeviceID(), Path: "/host/work",
		}}
		f.app.projectsLoaded = true
		f.app.files.rpc = &forbiddenFilesRPC{t: t}
	})
	var origin chatFileOrigin
	f.ui.do(t, func() { origin = f.app.chatFileOriginFor(f.app.active()) })
	if origin.err != "" || !isRemoteFilesTarget(origin.target) {
		t.Fatalf("origin = %+v", origin)
	}
	return f, origin
}

func TestParityAppRemoteToolPatchDiffOpens(t *testing.T) {
	f, origin := remoteChatFileFixture(t)
	f.ui.do(t, func() {
		f.app.openChatFile(origin, chatFileRef{path: "README.md"}, &chatFileDiffRequest{
			patch: "@@ -1 +1 @@\n-a\n+b\n", added: 1, deleted: 1,
		})
	})
	f.waitFiles("the tool patch diff", func(a *App) bool {
		return a.files.data.diff != nil && !a.files.loading
	})
	data := f.filesData()
	if data.err != "" || data.diff == nil || data.diff.patch.Work.Text == "" {
		t.Fatalf("diff data = %+v", data)
	}
	if data.diff.added != 1 || data.diff.deleted != 1 || !data.diff.counted {
		t.Fatalf("diff counts = %+v", data.diff)
	}
	if hasNotice(f.app, "远端暂不支持 diff 预览") {
		t.Fatalf("notices = %+v, want no remote refusal", f.app.notices)
	}
	if reads := f.backend.readRequests(); len(reads) != 0 {
		t.Fatalf("files.read calls = %+v, want none for a tool patch", reads)
	}
	if diffs := f.backend.diffRequests(); len(diffs) != 0 {
		t.Fatalf("git.diff calls = %+v, want none for a tool patch", diffs)
	}
}

func TestParityAppRemoteWorkspaceDiffReadsHostGit(t *testing.T) {
	f, origin := remoteChatFileFixture(t)
	f.backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "src/main.go", X: "M", Y: " "}},
	})
	f.backend.setGitDiff("src/main.go", remote.GitFileDiffResult{
		Path: "src/main.go",
		Work: remote.GitText{Text: "@@ -1 +1 @@\n-a\n+b\n"},
	})
	f.ui.do(t, func() {
		f.app.openChatFile(origin, chatFileRef{path: "src/main.go"}, &chatFileDiffRequest{workspace: true})
	})
	f.waitFiles("the host workspace diff", func(a *App) bool {
		return a.files.data.diff != nil && !a.files.loading
	})
	data := f.filesData()
	if data.err != "" || data.diff == nil {
		t.Fatalf("diff data = %+v", data)
	}
	if got := data.diff.patch.Work.Text; !strings.Contains(got, "+b") {
		t.Fatalf("patch work = %q", got)
	}
	if data.diff.added != 1 || data.diff.deleted != 1 || !data.diff.counted {
		t.Fatalf("diff counts = %+v", data.diff)
	}
	status := f.backend.statusRequests()
	if len(status) != 1 || status[0].ProjectID != remoteGitFilesProjectID {
		t.Fatalf("git.status calls = %+v", status)
	}
	diffs := f.backend.diffRequests()
	if len(diffs) != 1 || diffs[0].Entry.Path != "src/main.go" || diffs[0].ProjectID != remoteGitFilesProjectID {
		t.Fatalf("git.diff calls = %+v", diffs)
	}
	f.ui.do(t, func() {
		if f.app.files.req.target.root != remoteFilesRoot || f.app.files.req.file != "项目/src/main.go" {
			t.Fatalf("files request = %+v", f.app.files.req)
		}
	})
}

func TestParityAppRemoteWorkspaceDiffNoChange(t *testing.T) {
	f, origin := remoteChatFileFixture(t)
	f.backend.setGitStatus(remote.GitStatusResult{
		Entries: []remote.GitEntry{{Path: "other.go", X: "M", Y: " "}},
	})
	f.ui.do(t, func() {
		f.app.openChatFile(origin, chatFileRef{path: "README.md"}, &chatFileDiffRequest{workspace: true})
	})
	f.waitFiles("the no-change diff note", func(a *App) bool {
		return a.files.data.diff != nil && !a.files.loading
	})
	data := f.filesData()
	if data.diff == nil || data.diff.patch.Work.Note != "no workspace diff" || data.diff.counted {
		t.Fatalf("diff data = %+v", data)
	}
	if diffs := f.backend.diffRequests(); len(diffs) != 0 {
		t.Fatalf("git.diff calls = %+v, want none for an unchanged file", diffs)
	}
}

func waitRemoteHostContract(t *testing.T, f *remoteGitFilesTestFixture) {
	t.Helper()
	waitFor(t, "the host contract", 10*time.Second, func() bool {
		var hello bool
		f.ui.do(t, func() { hello = f.app.remoteChatLink().HelloSeen() })
		return hello
	})
}
