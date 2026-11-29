package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSidebarChatStatusSlotLeadsTheRow(t *testing.T) {
	cases := []struct {
		name  string
		apply func(a *App, chat *chatState)
		label string
		quiet bool
		tile  bool
	}{
		{"question", func(a *App, chat *chatState) {
			chat.items = []ChatItem{{ID: "q", Kind: ChatPermission, PermissionState: permissionPending,
				Questions: []ChatQuestion{{Header: "范围", Question: "改哪里？"}}}}
			chat.touchItems()
		}, "", false, true},
		{"approval", func(a *App, chat *chatState) {
			chat.items = []ChatItem{{ID: "p", Kind: ChatPermission, PermissionState: permissionPending}}
			chat.touchItems()
		}, "", false, true},
		{"error", func(a *App, chat *chatState) {
			chat.orchErr = "sidecar failed"
		}, "chat error beta", false, false},
		{"blocked", func(a *App, chat *chatState) {
			a.runs = append(a.runs, Run{ID: "blocked-run", ChatID: chat.meta.ID, Terminal: "t8",
				State: "live", Status: "blocked", StatusMsg: "needs approval"})
		}, "chat blocked beta", false, false},
		{"working", func(a *App, chat *chatState) {
			a.runs = append(a.runs, Run{ID: "working-run", ChatID: chat.meta.ID, Terminal: "t9",
				State: "live", Status: "working"})
		}, "chat working beta", false, false},
		{"idle", func(a *App, chat *chatState) {}, "", true, false},
		// A restored conversation has history but no sidecar yet: the
		// orchestrator starts on the next message, so the row stays quiet
		// instead of reporting every older chat as failed after a restart.
		{"history at rest", func(a *App, chat *chatState) {
			chat.items = []ChatItem{{ID: "u", Kind: ChatUser, Text: "hello"}}
			chat.touchItems()
		}, "", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, tt, _, beta := sidebarUXFixture(t)
			switchSidebarProject(t, tt, "p2")
			tc.apply(a, beta)
			tt.Frame()
			row := requireSidebarRect(t, tt, "chat row beta")
			if tc.tile {
				tile, ok := tt.Find("activity tile " + beta.meta.ID)
				if !ok {
					t.Fatalf("%s activity tile missing: %q", tc.name, tt.Texts())
				}
				if tile.W != 26 || tile.H != 26 {
					t.Fatalf("%s tile = %vx%v, want 26x26", tc.name, tile.W, tile.H)
				}
				if tile.X < row.X || tile.X+tile.W > row.X+row.W {
					t.Fatalf("%s tile %+v is outside the row %+v", tc.name, tile, row)
				}
				return
			}
			label := tc.label
			if tc.quiet {
				label = "chat status " + beta.meta.ID
			}
			if !tc.quiet {
				status, ok := tt.Find(label)
				if !ok {
					t.Fatalf("%s status missing: %q", tc.name, tt.Texts())
				}
				if status.W != sidebarIconCell || status.H != sidebarIconCell {
					t.Fatalf("%s status = %vx%v, want %vx%v", tc.name, status.W, status.H,
						sidebarIconCell, sidebarIconCell)
				}
				if status.X < row.X || status.X+status.W > row.X+row.W {
					t.Fatalf("%s status %+v is outside the row %+v", tc.name, status, row)
				}
			}
			if _, ok := tt.Find("chat icon " + beta.meta.ID); ok {
				t.Fatal("the chat row still leads with its conversation glyph")
			}
			if _, ok := tt.Find("close chat beta"); ok {
				t.Fatal("the chat row still carries a close button")
			}
		})
	}
}

func TestSidebarChatRowShowsRealLastActivity(t *testing.T) {
	_, tt, _, beta := sidebarUXFixture(t)
	switchSidebarProject(t, tt, "p2")
	now := time.Now()
	beta.meta.Updated = now.Add(-2 * time.Hour).UnixMilli()
	tt.Frame()
	timeRect, ok := tt.Find("chat time " + beta.meta.ID)
	if !ok {
		t.Fatalf("chat age missing: %q", tt.Texts())
	}
	if !tt.HasText("2h") {
		t.Fatalf("a two-hour-old chat does not read 2h: %q", tt.Texts())
	}
	row := requireSidebarRect(t, tt, "chat row beta")
	if timeRect.X < row.X+row.W/2 {
		t.Fatalf("the age %+v is not at the right end of %+v", timeRect, row)
	}

	beta.meta.Updated, beta.meta.Created = 0, 0
	tt.Frame()
	if _, ok := tt.Find("chat time " + beta.meta.ID); ok {
		t.Fatal("a chat with no recorded time still shows one")
	}

	// A transcript restored before the metadata carried a stamp still has
	// the last row's own time.
	beta.items = []ChatItem{{ID: "u", Kind: ChatUser, Text: "hello",
		Time: now.Add(-30 * time.Minute)}}
	beta.touchItems()
	tt.Frame()
	if !tt.HasText("30m") {
		t.Fatalf("the last row's own timestamp is not used: %q", tt.Texts())
	}
	if got := sidebarChatAgeTip(beta); got == "" {
		t.Fatal("the relative age has no absolute-time tooltip")
	}
}

func TestSidebarFilterClearIsAWord(t *testing.T) {
	a, tt, _, _ := sidebarUXFixture(t)
	a.sidebarFilter = "a"
	a.openSidebarSearch()
	tt.Frame()
	if !tt.HasText("清空") {
		t.Fatalf("filter clear is not a word button: %q", tt.Texts())
	}
	if err := tt.Click("clear filter"); err != nil {
		t.Fatal(err)
	}
	if a.sidebarFilter != "" {
		t.Fatalf("clear left filter %q", a.sidebarFilter)
	}
}

func TestSidebarIconsStayInOneDrawingLanguage(t *testing.T) {
	frames := map[string]sidebarIconFrames{
		"section runs":     sbSectionRuns,
		"section chats":    sbSectionChats,
		"section projects": sbSectionProjects,
		"section bots":     sbSectionBots,
		"new":              sbNew,
		"working":          sbWorking,
		"question":         sbQuestion,
		"approval":         sbApproval,
		"error":            sbError,
		"blocked":          sbBlocked,
		"done":             sbDone,
		"idle":             sbIdle,
		"plug":             sbPlugIcon,
		"plug off":         sbPlugOffIcon,
		"search":           sbSearch,
	}
	banned := map[string]string{
		"plus":     "M5 12h14",
		"check":    "M20 6 9 17l-5-5",
		"close":    "M18 6 6 18",
		"chevron":  "m6 9 6 6 6-6",
		"folder":   "M20 20a2 2 0 0 0 2-2V8",
		"triangle": "m21.73 18-8-14",
	}
	for name, f := range frames {
		if f.rest == nil || f.hover == nil {
			t.Fatalf("%s has no rest/hover frames", name)
		}
		w, h := f.rest.Size()
		if w != 24 || h != 24 {
			t.Fatalf("%s rest is %vx%v, want a 24 grid", name, w, h)
		}
		for _, src := range []string{f.restSource, f.hoverSource} {
			if !strings.Contains(src, `stroke="currentColor"`) {
				t.Fatalf("%s has a stroke that does not follow the text color: %s", name, src)
			}
			if strings.Contains(src, "#") {
				t.Fatalf("%s hardcodes a color: %s", name, src)
			}
			for glyph, path := range banned {
				if strings.Contains(src, path) {
					t.Fatalf("%s uses the banned %s glyph: %s", name, glyph, src)
				}
			}
		}
		if name != "working" && name != "plug off" && f.restSource == f.hoverSource {
			t.Fatalf("%s has no hover pose", name)
		}
	}
}

func TestRunStatusGlyphsMapToSidebarSet(t *testing.T) {
	for _, sample := range []struct {
		status string
		want   *ui.SVG
	}{
		{"working", sbWorking.rest},
		{"blocked", sbBlocked.rest},
		{"done", sbDone.rest},
		{"error", sbError.rest},
		{"lost", sbError.rest},
		{"removed", sbError.rest},
		{"idle", sbIdle.rest},
		{"unknown", sbIdle.rest},
	} {
		r := Run{Status: sample.status}
		if got := statusIcon(r); got != sample.want {
			t.Fatalf("statusIcon(%q) is not the sidebar glyph", sample.status)
		}
		if got := sidebarRunStatusIcon(r).rest; got != sample.want {
			t.Fatalf("sidebarRunStatusIcon(%q) is not the sidebar glyph", sample.status)
		}
	}
	if !strings.Contains(sbError.restSource, sbCrack) {
		t.Fatal("the error glyph lost its crack")
	}
	if !strings.Contains(sbBlocked.restSource, "M6.8 15.8") {
		t.Fatal("the blocked glyph lost its roadblock")
	}
}
