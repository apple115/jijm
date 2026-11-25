package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

func benchViewApp(projects, chatsPerProject, itemsPerChat int) (*App, *ui.Tester) {
	a := New("")
	a.projects = nil
	for i := 0; i < projects; i++ {
		id := fmt.Sprintf("%08x", 0x1000+i)
		a.projects = append(a.projects, Project{
			ID:   id,
			Name: fmt.Sprintf("project %02d", i),
			Path: fmt.Sprintf("/Users/someone/Develop/project-%02d", i),
		})
	}
	a.chats = nil
	for i := 0; i < projects*chatsPerProject; i++ {
		project := a.projects[i%len(a.projects)]
		c := newChatState(fmt.Sprintf("conversation %03d about the release checklist", i), project.ID)
		c.meta.ID = fmt.Sprintf("%08x", i+1)
		c.meta.Updated = c.meta.Created*1000 + int64(i)
		for j := 0; j < itemsPerChat; j++ {
			switch j % 4 {
			case 0:
				c.items = append(c.items, ChatItem{
					ID:   fmt.Sprintf("u%04d", j),
					Kind: ChatUser,
					Text: fmt.Sprintf("please look at the failing test in package %d and tell me what changed", j),
				})
			case 1, 2:
				c.items = append(c.items, ChatItem{
					ID:   fmt.Sprintf("a%04d", j),
					Kind: ChatAssistant,
					Text: strings.Repeat("The failure comes from a stale fixture. ", 8) +
						fmt.Sprintf("Step %d rewrites it before the assertion runs.", j),
				})
			case 3:
				c.items = append(c.items, ChatItem{
					ID:          fmt.Sprintf("t%04d", j),
					Kind:        ChatTool,
					ToolName:    "Bash",
					ToolDetail:  "go test ./internal/app -run TestSomething -count=1",
					ToolSummary: strings.Repeat("ok  jijm/internal/app  0.412s\n", 6),
					ToolDone:    true,
					ToolOK:      true,
				})
			}
		}
		a.chats = append(a.chats, c)
	}
	a.activeChatID = a.chats[0].meta.ID
	a.chat = a.chats[0].items
	a.chatList.FollowEnd = true
	tt := ui.NewTester(a.View, 1440, 900)
	tt.Frame()
	return a, tt
}

func BenchmarkMobileSnapshotManyChats(b *testing.B) {
	a, _ := benchViewApp(24, 16, 30)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = a.Snapshot()
	}
}

func BenchmarkMobileChatProjection(b *testing.B) {
	a, _ := benchViewApp(1, 1, 1200)
	id := a.chats[0].meta.ID
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = a.Chat(id)
	}
}

func BenchmarkViewFrameFewChats(b *testing.B) {
	_, tt := benchViewApp(3, 4, 40)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkViewFrameManyChats(b *testing.B) {
	_, tt := benchViewApp(24, 16, 30)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkViewFrameLongHistories(b *testing.B) {
	_, tt := benchViewApp(10, 6, 400)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkViewFrameLongChat(b *testing.B) {
	a, tt := benchViewApp(1, 1, 3000)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
	_ = a
}

func BenchmarkViewFrameLargeChat(b *testing.B) {
	a, tt := benchViewApp(1, 1, 1200)
	c := a.chats[0]
	long := strings.Repeat("The failure comes from a stale fixture that the previous step rewrote. ", 40)
	for i := range c.items {
		if c.items[i].Kind == ChatAssistant {
			c.items[i].Text = long
		}
	}
	c.touchItems()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkViewFrameLargeChatStreaming(b *testing.B) {
	a, tt := benchViewApp(1, 1, 1200)
	c := a.chats[0]
	long := strings.Repeat("The failure comes from a stale fixture that the previous step rewrote. ", 40)
	for i := range c.items {
		if c.items[i].Kind == ChatAssistant {
			c.items[i].Text = long
		}
	}
	last := len(c.items) - 2
	c.stream = &chatStream{live: map[string]bool{c.items[last].ID: true}}
	c.touchItems()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.items[last].Text += " and another token"
		c.touchItems()
		tt.Frame()
	}
}

func BenchmarkViewFrameLargeChatStreamingThrottled(b *testing.B) {
	a, tt := benchViewApp(1, 1, 1200)
	c := a.chats[0]
	long := strings.Repeat("The failure comes from a stale fixture that the previous step rewrote. ", 40)
	for i := range c.items {
		if c.items[i].Kind == ChatAssistant {
			c.items[i].Text = long
		}
	}
	last := len(c.items) - 2
	id := c.items[last].ID
	c.stream = &chatStream{live: map[string]bool{id: true}, shown: map[string]string{id: c.items[last].Text}}
	c.touchItems()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.items[last].Text += " and another token"
		if i%8 == 0 {
			c.stream.shown[id] = c.items[last].Text
		}
		c.touchItems()
		tt.Frame()
	}
}

func BenchmarkViewFrameLongVisibleMessages(b *testing.B) {
	a, tt := benchViewApp(1, 1, 1200)
	c := a.chats[0]
	long := strings.Repeat("The failure comes from a stale fixture. Open `cmd/jijm-host/main.go` and check https://example.com/docs for the details. ", 24)
	for i := range c.items {
		if c.items[i].Kind == ChatAssistant {
			c.items[i].Text = long
		}
	}
	last := len(c.items) - 2
	c.stream = &chatStream{live: map[string]bool{c.items[last].ID: true}}
	c.touchItems()
	tt.Frame()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.items[last].Text += " x"
		c.touchItems()
		tt.Frame()
	}
}

func benchGitPanel(changes, commits int, history bool) (*App, *ui.Tester) {
	a := New("")
	a.git.open = true
	a.git.historyTab = history
	a.git.req = gitRequest{seq: 1, runID: "run", on: "", cwd: "/repo"}
	entries := make([]git.Entry, changes)
	for i := range entries {
		entries[i] = git.Entry{
			X:    " ",
			Y:    "M",
			Path: fmt.Sprintf("internal/package%02d/file_%03d_with_a_longer_name.go", i%20, i),
		}
	}
	gitCommits := make([]git.Commit, commits)
	for i := range gitCommits {
		gitCommits[i] = git.Commit{
			Hash:    fmt.Sprintf("%040d", i),
			Short:   fmt.Sprintf("%07d", i),
			Subject: fmt.Sprintf("commit %d touches the release checklist and the fixture", i),
			Author:  "Ada",
			Time:    1_700_000_000 - int64(i*3600),
		}
	}
	a.git.data = gitData{
		Status: git.Status{Branch: "main", Entries: entries},
		Log:    git.Log{Commits: gitCommits},
	}
	tt := ui.NewTester(a.View, 1600, 900)
	tt.Frame()
	return a, tt
}

func BenchmarkGitChangesFrame500(b *testing.B) {
	_, tt := benchGitPanel(500, 0, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkGitLogFrame200(b *testing.B) {
	_, tt := benchGitPanel(0, 200, true)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tt.Frame()
	}
}

func BenchmarkViewFrameStreaming(b *testing.B) {
	a, tt := benchViewApp(3, 4, 60)
	c := a.chats[0]
	last := len(c.items) - 1
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		c.items[last].Text += " and another token"
		c.touchItems()
		tt.Frame()
	}
}
