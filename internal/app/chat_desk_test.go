package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/git"
)

func TestChatDesk(t *testing.T) {
	a, tt, chat := composerChatFixture(t)
	chat.meta.Title = "登录接口的重试策略"
	a.appendChatItem(chat, ChatItem{ID: "followup", Kind: ChatUser, Text: "进度如何？", Time: time.Now()})
	other := newChatState("检查移动端布局", "p2")
	a.projects = append(a.projects, Project{ID: "p2", Name: "jijm-ios"})
	a.chats = append(a.chats, other)
	a.publishUI()
	tt.Resize(1280, 800)
	frame := func() { tt.Frame(); tt.Advance(time.Second); tt.Frame() }
	frame()
	shot := func(name string) {
		if dir := os.Getenv("JIJM_DESK_SHOTS"); dir != "" {
			saveShot(t, filepath.Join(dir, name+".png"), tt)
		}
	}
	find := func(label string) ui.Rect {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("missing %s: %q", label, tt.Texts())
		}
		return r
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		frame()
	}
	check := func() {
		t.Helper()
		pane, messages, composer, git := find("chat pane"), find("chat messages"), find("composer"), find("chat git toggle")
		reply := find("看板在左边，修登录还在跑。")
		if messages.X != pane.X || messages.W != pane.W || reply.X != composer.X || reply.X+reply.W > composer.X+composer.W {
			t.Fatalf("pane %+v messages %+v reply %+v composer %+v", pane, messages, reply, composer)
		}
		if composer.W > 660 || composer.W < 340 || composer.X != git.X || git.Y+git.H+8 != composer.Y || composer.X*2+composer.W != pane.X*2+pane.W {
			t.Fatalf("pane %+v messages %+v composer %+v git %+v", pane, messages, composer, git)
		}
	}
	shot("chat")
	check()
	if r := find("composer"); r.W != 660 {
		t.Fatalf("wide composer %+v", r)
	}
	find("history icon")
	find("history project p2")
	click("chat row " + other.meta.ID)
	if a.active() != other || a.selectedProjectID != "p2" {
		t.Fatal("cross-project history did not follow selection")
	}
	click("chat row " + chat.meta.ID)
	click("chat git toggle")
	find("chat tools")
	check()
	a.git.req, _ = a.gitTarget()
	a.git.loading = false
	a.git.data = gitData{Status: git.Status{Branch: "master", Entries: []git.Entry{{Path: "internal/app/view.go", Y: "M"}, {Path: "internal/ui/style.go", Y: "M"}}}, Stat: git.Diff{Text: "2 files changed, 124 insertions(+), 18 deletions(-)"}}
	a.publishUI()
	frame()
	find("git change list")
	find("+124")
	find("−18")
	shot("git")
	click("chat tool terminal")
	find("new terminal")
	click("chat tool files")
	find("files panel")
	tt.Resize(820, 600)
	frame()
	check()
	shot("narrow")
	click("close chat tools")
	if _, ok := tt.Find("chat tools"); ok {
		t.Fatal("tools stayed open")
	}
	check()
	click("chat row " + other.meta.ID)
	if tt.HasText("+124") {
		t.Fatal("previous project git summary leaked")
	}
	click("history icon")
}
