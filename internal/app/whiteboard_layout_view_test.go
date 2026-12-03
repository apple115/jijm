package app

import (
	"math"
	"testing"

	"github.com/egoist/mygo/ui"
)

func whiteboardTestContent() whiteboardContent {
	return whiteboardTestContentLong(false)
}

func whiteboardTestContentLong(long bool) whiteboardContent {
	return whiteboardContent{
		Leading: func(c *ui.Context) {
			ui.Text(c, "项目").Label("whiteboard test project").SingleLine()
		},
		Composer: func(c *ui.Context) {
			ui.Box(c).Fill().Label("whiteboard test composer")
		},
		Sync: func(c *ui.Context) {
			ui.Text(c, "已同步").Label("whiteboard test sync").SingleLine()
		},
		Chat: func(c *ui.Context, chatID string, fill bool, available float32) {
			if chatID == "" {
				if long {
					ui.Scroll(c).FillWidth().Height(available).Label("whiteboard test long feed").
						Children(func() {
							for i := 0; i < 80; i++ {
								ui.Text(c, "长消息").Height(24).Label("whiteboard test long row")
							}
						})
					return
				}
				ui.Column(c).FillWidth().Padding(8, 20).Gap(8).Children(func() {
					ui.Text(c, "主群消息").Label("whiteboard test main body")
					ui.Text(c, "第二条").Label("whiteboard test second body")
				})
				return
			}
			ui.Text(c, "任务 "+chatID).Label("whiteboard test visit body " + chatID)
		},
		Tool: func(c *ui.Context, tool whiteboardTool) {
			ui.Text(c, "工具内容 "+tool.Target).Label("whiteboard test tool body " + tool.key())
		},
	}
}

func whiteboardFrame(t *testing.T, layout *whiteboardLayout, content whiteboardContent, width, height int) *ui.Tester {
	t.Helper()
	tt := ui.NewTester(func(c *ui.Context) {
		whiteboardView(c, layout, content)
	}, width, height)
	tt.Frame()
	return tt
}

func whiteboardRect(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("%s missing: %q", label, tt.Texts())
	}
	return r
}

func whiteboardNoRect(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	if r, ok := tt.Find(label); ok && r.W > 0 {
		t.Fatalf("%s present at %+v: %q", label, r, tt.Texts())
	}
}

func whiteboardNear(t *testing.T, name string, got, want float32) {
	t.Helper()
	if math.Abs(float64(got-want)) > 1.5 {
		t.Fatalf("%s = %.2f, want %.2f", name, got, want)
	}
}

func TestWhiteboardTopComposerStaysCentered(t *testing.T) {
	for _, width := range []int{1200, 1000, 900} {
		var layout whiteboardLayout
		tt := whiteboardFrame(t, &layout, whiteboardTestContent(), width, 800)
		bar := whiteboardRect(t, tt, "whiteboard top bar")
		whiteboardNear(t, "top bar height", bar.H, whiteboardTopBarHeight)
		slot := whiteboardRect(t, tt, "whiteboard composer slot")
		whiteboardNear(t, "composer centre", slot.X+slot.W/2, float32(width)/2)
		whiteboardNear(t, "composer width", slot.W, whiteboardComposerWidth(float32(width)))
		if slot.Y < bar.Y || slot.Y+slot.H > bar.Y+bar.H {
			t.Fatalf("width %d: composer %+v is outside the top bar %+v", width, slot, bar)
		}
		project := whiteboardRect(t, tt, "whiteboard test project")
		if project.X >= slot.X {
			t.Fatalf("width %d: project %+v is not left of the composer %+v", width, project, slot)
		}
		sync := whiteboardRect(t, tt, "whiteboard test sync")
		if sync.X+sync.W <= slot.X+slot.W {
			t.Fatalf("width %d: sync %+v is not right of composer %+v", width, sync, slot)
		}
		chat := whiteboardRect(t, tt, "whiteboard chat card")
		if chat.Y < bar.Y+bar.H {
			t.Fatalf("width %d: chat card %+v starts inside the top bar %+v", width, chat, bar)
		}
		whiteboardNear(t, "chat centre", chat.X+chat.W/2, float32(width)/2)
		whiteboardNear(t, "chat width", chat.W, whiteboardChatCardWidth)

		layout.openTool(whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm"})
		tt.Frame()
		slot = whiteboardRect(t, tt, "whiteboard composer slot")
		whiteboardNear(t, "composer centre with git", slot.X+slot.W/2, float32(width)/2)
	}
}

func TestWhiteboardWideGitSitsBesideTheGroup(t *testing.T) {
	var layout whiteboardLayout
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "zsh"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go", Title: "a.go"}
	git := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm", Title: "jijm"}
	layout.openTool(terminal)
	layout.openTool(files)
	layout.openTool(git)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)

	chat := whiteboardRect(t, tt, "whiteboard chat card")
	gitCard := whiteboardRect(t, tt, "whiteboard tool card "+git.key())
	whiteboardNear(t, "git chat width", chat.W, whiteboardGitChatWidth)
	whiteboardNear(t, "chat inset", chat.X, whiteboardBodySideInset)
	whiteboardNear(t, "git gap", gitCard.X-(chat.X+chat.W), whiteboardCardGap)
	whiteboardNear(t, "git right inset", 1200-(gitCard.X+gitCard.W), whiteboardBodySideInset)
	whiteboardNear(t, "git top", gitCard.Y, chat.Y)
	whiteboardNear(t, "git bottom", gitCard.Y+gitCard.H, chat.Y+chat.H)
	whiteboardNoRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+files.key())

	layout.closeTool(git)
	tt.Frame()
	whiteboardRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardRect(t, tt, "whiteboard tool card "+files.key())
	chat = whiteboardRect(t, tt, "whiteboard chat card")
	whiteboardNear(t, "restored chat width", chat.W, whiteboardReferenceChatWidth)
}

func TestWhiteboardWideLightToolsAlignTops(t *testing.T) {
	var layout whiteboardLayout
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "zsh"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go", Title: "a.go"}
	layout.openTool(terminal)
	layout.openTool(files)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)

	chat := whiteboardRect(t, tt, "whiteboard chat card")
	terminalCard := whiteboardRect(t, tt, "whiteboard tool card "+terminal.key())
	filesCard := whiteboardRect(t, tt, "whiteboard tool card "+files.key())
	whiteboardNear(t, "chat width", chat.W, whiteboardReferenceChatWidth)
	whiteboardNear(t, "tool width", terminalCard.W, whiteboardToolColumnWidth)
	whiteboardNear(t, "stacked widths", filesCard.W, terminalCard.W)
	whiteboardNear(t, "stacked left", terminalCard.X, filesCard.X)
	whiteboardNear(t, "pair centre", (chat.X+filesCard.X+filesCard.W)/2, 600)
	whiteboardNear(t, "stack gap", filesCard.Y-(terminalCard.Y+terminalCard.H), whiteboardCardGap)
	whiteboardNear(t, "chat top", terminalCard.Y, chat.Y)
	whiteboardNear(t, "tool min height", terminalCard.H, whiteboardToolMinHeight)
}

func TestWhiteboardLightToolsFitAtWideThreshold(t *testing.T) {
	var layout whiteboardLayout
	tool := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	layout.openTool(tool)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1000, 800)
	chat := whiteboardRect(t, tt, "whiteboard chat card")
	card := whiteboardRect(t, tt, "whiteboard tool card "+tool.key())
	whiteboardNear(t, "chat width at threshold", chat.W, 480)
	whiteboardNear(t, "chat inset at threshold", chat.X, whiteboardBodySideInset)
	whiteboardNear(t, "tool gap at threshold", card.X-(chat.X+chat.W), whiteboardCardGap)
	whiteboardNear(t, "tool right inset at threshold", 1000-(card.X+card.W), whiteboardBodySideInset)
	whiteboardNear(t, "tops align at threshold", card.Y, chat.Y)
}

func TestWhiteboardNewestLightLayerCoversGit(t *testing.T) {
	var layout whiteboardLayout
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	git := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"}
	layout.openTool(terminal)
	layout.openTool(git)
	layout.openTool(files)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)

	filesCard := whiteboardRect(t, tt, "whiteboard tool card "+files.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+git.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardNear(t, "file layer width", filesCard.W, whiteboardToolColumnWidth)

	layout.escape()
	tt.Frame()
	gitCard := whiteboardRect(t, tt, "whiteboard tool card "+git.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+files.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardNear(t, "git layer width", gitCard.W,
		1200-whiteboardGitChatWidth-2*whiteboardBodySideInset-whiteboardCardGap)

	layout.escape()
	tt.Frame()
	whiteboardRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+git.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+files.key())
}

func TestWhiteboardToolHeadersUseCompactCommandLabels(t *testing.T) {
	var layout whiteboardLayout
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go"}
	layout.openTool(terminal)
	layout.openTool(files)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)
	for _, want := range []string{"/term", "pty-1", "/files", "/code/a.go"} {
		if !tt.HasText(want) {
			t.Fatalf("missing compact label %q: %q", want, tt.Texts())
		}
	}

	var gitLayout whiteboardLayout
	gitLayout.openTool(whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm"})
	gitTT := whiteboardFrame(t, &gitLayout, whiteboardTestContent(), 1200, 800)
	for _, want := range []string{"/git-history", "repo-jijm"} {
		if !gitTT.HasText(want) {
			t.Fatalf("missing compact label %q: %q", want, gitTT.Texts())
		}
	}
}

func TestWhiteboardNarrowShowsOneSurfaceAtATime(t *testing.T) {
	var layout whiteboardLayout
	terminal := whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1", Title: "zsh"}
	files := whiteboardTool{Kind: whiteboardToolFiles, Target: "/code/a.go", Title: "a.go"}
	layout.openTool(terminal)
	layout.openTool(files)
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 900, 700)

	whiteboardNoRect(t, tt, "whiteboard chat card")
	whiteboardNoRect(t, tt, "whiteboard tool card "+terminal.key())
	filesCard := whiteboardRect(t, tt, "whiteboard tool card "+files.key())
	whiteboardNear(t, "narrow tool width", filesCard.W, 900-2*whiteboardNarrowInset)
	whiteboardNear(t, "narrow tool inset", filesCard.X, whiteboardNarrowInset)
	whiteboardRect(t, tt, "whiteboard back")

	if got := layout.escape(); got != whiteboardEscapeTool {
		t.Fatalf("escape = %v, want tool", got)
	}
	tt.Frame()
	whiteboardRect(t, tt, "whiteboard tool card "+terminal.key())
	whiteboardNoRect(t, tt, "whiteboard tool card "+files.key())
	whiteboardNoRect(t, tt, "whiteboard chat card")
	whiteboardRect(t, tt, "whiteboard back")

	layout.escape()
	tt.Frame()
	chat := whiteboardRect(t, tt, "whiteboard chat card")
	whiteboardNear(t, "narrow chat width", chat.W, whiteboardChatCardWidth)
	whiteboardNear(t, "narrow chat centre", chat.X+chat.W/2, 450)
	whiteboardNoRect(t, tt, "whiteboard back")
}

func TestWhiteboardVisitShowsBackAndKeepsChatIdentity(t *testing.T) {
	var layout whiteboardLayout
	layout.openVisit("chat-7")
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)
	whiteboardRect(t, tt, "whiteboard test visit body chat-7")
	whiteboardRect(t, tt, "whiteboard back")

	layout.openTool(whiteboardTool{Kind: whiteboardToolTerminal, Target: "pty-1"})
	tt.Frame()
	whiteboardRect(t, tt, "whiteboard test visit body chat-7")
	whiteboardRect(t, tt, "whiteboard back")
	if layout.chatID() != "chat-7" {
		t.Fatalf("chat identity = %q, want chat-7", layout.chatID())
	}

	layout.escape()
	layout.escape()
	tt.Frame()
	whiteboardNoRect(t, tt, "whiteboard test visit body chat-7")
	whiteboardNoRect(t, tt, "whiteboard back")
	whiteboardRect(t, tt, "whiteboard test main body")
}

func TestWhiteboardHeadersAreCompact(t *testing.T) {
	var layout whiteboardLayout
	tt := whiteboardFrame(t, &layout, whiteboardTestContent(), 1200, 800)
	chat := whiteboardRect(t, tt, "whiteboard chat card")
	header := whiteboardRect(t, tt, "whiteboard chat header")
	whiteboardNear(t, "chat header height", header.H, whiteboardCardHeaderHeight)
	whiteboardNear(t, "chat header top", header.Y, chat.Y)
	body := whiteboardRect(t, tt, "whiteboard test main body")
	if body.Y < header.Y+header.H-1 {
		t.Fatalf("body %+v starts inside the header %+v", body, header)
	}

	layout.openVisit("chat-1")
	tt.Frame()
	header = whiteboardRect(t, tt, "whiteboard chat header")
	whiteboardNear(t, "visit header height", header.H, whiteboardCardHeaderHeight)

	tool := whiteboardTool{Kind: whiteboardToolGit, Target: "repo-jijm", Title: "jijm"}
	layout.openTool(tool)
	tt.Frame()
	toolCard := whiteboardRect(t, tt, "whiteboard tool card "+tool.key())
	toolHeader := whiteboardRect(t, tt, "whiteboard tool header "+tool.key())
	whiteboardNear(t, "tool header height", toolHeader.H, whiteboardCardHeaderHeight)
	whiteboardNear(t, "tool header top", toolHeader.Y, toolCard.Y)

	tt.SetDark(true)
	tt.Frame()
	toolHeader = whiteboardRect(t, tt, "whiteboard tool header "+tool.key())
	whiteboardNear(t, "dark tool header height", toolHeader.H, whiteboardCardHeaderHeight)
}

func TestWhiteboardMainGroupCardFollowsContent(t *testing.T) {
	var shortLayout, longLayout whiteboardLayout
	short := whiteboardFrame(t, &shortLayout, whiteboardTestContentLong(false), 1200, 800)
	shortCard := whiteboardRect(t, short, "whiteboard chat card")
	if shortCard.H >= 800-whiteboardTopBarHeight {
		t.Fatalf("short card fills the board: %+v", shortCard)
	}
	body := whiteboardRect(t, short, "whiteboard test second body")
	if body.Y+body.H > shortCard.Y+shortCard.H {
		t.Fatalf("short body %+v overflows card %+v", body, shortCard)
	}

	long := whiteboardFrame(t, &longLayout, whiteboardTestContentLong(true), 1200, 800)
	longCard := whiteboardRect(t, long, "whiteboard chat card")
	if longCard.H <= shortCard.H {
		t.Fatalf("long card %+v is not taller than short %+v", longCard, shortCard)
	}
	if longCard.H > 800-whiteboardTopBarHeight {
		t.Fatalf("long card %+v exceeds the board", longCard)
	}
	if longCard.Y < whiteboardTopBarHeight {
		t.Fatalf("long card %+v starts inside the top bar", longCard)
	}
}
