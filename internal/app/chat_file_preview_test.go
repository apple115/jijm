package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// Real Tester clicks exercise file, diff and dirty-draft navigation without
// starting an app instance, worker or hc connection.
func TestChatFileLinksNativeNavigation(t *testing.T) {
	for _, theme := range []string{"light", "dark"} {
		t.Run(theme, func(t *testing.T) {
			a, _, posted := chatFileFixture(t, "done")
			a.cfg.Theme = theme
			chat := a.active()
			chat.items = nil
			chat.meta.Title = "文件联动 · native Files"
			text := "package main\n\nfunc greeting() string {\n\treturn \"hello\"\n}\n\nfunc main() {\n\tprintln(greeting())\n}\n"
			a.files.rpc = &fakeFilesRPC{execRes: okExec(`{"text":"package main\n\nfunc greeting() string {\n\treturn \"hello\"\n}\n\nfunc main() {\n\tprintln(greeting())\n}\n","revision":"preview","size":100}`)}
			a.appendUser("将欢迎语抽成函数，保留文件入口与改动明细。")
			ref, ok := chatStructuredPatch("src/greeting.go", []chatStructuredHunk{{1, 5, 1, 9, []string{" package main", " ", "+func greeting() string {", "+\treturn \"hello\"", "+}", "+", " func main() {", "-\tprintln(\"hello\")", "+\tprintln(greeting())", " }"}}})
			if !ok {
				t.Fatal("invalid preview hunk")
			}
			a.appendChatItem(chat, ChatItem{ID: "tool:preview-edit", Kind: ChatTool, ToolName: "Edit", ToolDetail: "src/greeting.go", ToolDone: true, ToolOK: true, Files: []chatFileRef{ref}})
			a.appendAssistant("as:preview", "欢迎语已抽成函数。\n\n[查看文件](src/greeting.go#L3) · [相关说明](<docs/usage notes.md>)")
			tt := ui.NewTester(a.View, 1280, 800)
			tt.Frame()
			if err := tt.Click("查看文件"); err != nil {
				t.Fatal(err)
			}
			nextPost(t, posted)
			tt.Frame()
			if a.files.data.text != text || a.files.req.file != "/srv/project/src/greeting.go" {
				t.Fatal("file click did not load native Files")
			}
			if err := tt.RightClick("chat file src/greeting.go"); err != nil {
				t.Fatal(err)
			}
			if err := tt.ChooseMenuItem("查看本次改动差异"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if a.files.data.diff == nil {
				t.Fatal("diff click failed")
			}
			if err := tt.Click("chat diff open file"); err != nil {
				t.Fatal(err)
			}
			nextPost(t, posted)
			a.inspector.width = 560
			tt.Frame()
			if err := tt.Click("files editor"); err != nil {
				t.Fatal(err)
			}
			tt.Type("// draft\n")
			tt.Frame()
			if err := tt.Click("相关说明"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if a.files.workspace.next == nil || !a.files.workspace.dirty() {
				t.Fatal("draft guard missing")
			}
		})
	}
}
