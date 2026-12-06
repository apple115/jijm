package app

import (
	"fmt"

	jui "jijm/internal/ui"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChatReadingWidthShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the reading width screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), ".ryugi", "artifacts", "artboard", "verify-chat-reading-width", "pages", "verify")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	a, tt := workbenchFixture(t)
	tt.SetScale(shotScale)
	chat := a.active()
	now := time.Now()
	chat.items = []ChatItem{
		{ID: "rw-user", Kind: ChatUser, Time: now.Add(-6 * time.Minute),
			Text: "这个 chat 的阅读栏有点窄，长回复读起来很累，能放宽一点吗？"},
		{ID: "rw-tool", Kind: ChatTool, ToolName: "Bash",
			ToolDetail: "rg -n chatContentWidth internal/app", ToolDone: true, ToolOK: true,
			Time: now.Add(-5 * time.Minute)},
		{ID: "rw-assistant", Kind: ChatAssistant, Time: now.Add(-4 * time.Minute),
			Text: "看了代码，现在左下角是个 SwiftUI Menu（ios/JijmMobile/Views/ChatView.swift:1180）——轻点和长按打开的都是同一个菜单（照片 / 文件 / 粘贴截图 / 对话配置 / 最近输入），所以你觉得长短按一样是对的。\n\n" +
				"我理解的改法是：\n\n" +
				"- 轻点「+」→ 直接出照片，跳过菜单\n" +
				"- 长按「+」→ 原来的菜单（文件、粘贴截图、对话配置、最近输入），照片仍保留在菜单里\n" +
				"- 手势用 Menu(primaryAction:) 原生实现，不加自定义手势代码\n\n" +
				"我的默认选择：点选的照片先进入输入框上方的附件条、不直接发送，可以连续选多张；合集顶部留一个「全部照片」入口，需要翻相册或搜索时进系统选择器。\n\n" +
				"唯一要你定的是照片以什么形式出现：\n\n" +
				"- A. iMessage 式内嵌：输入框下方展开最近照片网格，点一张加一张。最接近你给的截图，但网格要自绘，第一次使用会弹一次「访问相册」权限。\n" +
				"- B. 系统相册选择器：从底部弹出系统相册（就是现在菜单里「照片」打开的那个），原生、零权限，但它是整页面板，不是内嵌在输入框下面。\n\n" +
				"我倾向 A——你要的就是这个效果，只是提前说清那次权限弹窗。选 A 还是 B？"},
	}
	chat.touchItems()
	a.loadActiveMirror(chat)
	tt.Frame()
	tt.Advance(time.Second)
	tt.Frame()
	saveShot(t, filepath.Join(dir, fmt.Sprintf("reading-%d.png", int(jui.ChatContentWidth))), tt)
}
