package claude

import "testing"

func TestParseChatTitleSuggestion(t *testing.T) {
	title, changed, err := ParseChatTitleSuggestion([]byte(`{"title":"侧边栏标题更新","changed":true}`))
	if err != nil || !changed || title != "侧边栏标题更新" {
		t.Fatalf("got title=%q changed=%v err=%v", title, changed, err)
	}
	if _, changed, err := ParseChatTitleSuggestion([]byte(`{"title":"ignored","changed":false}`)); err != nil || changed {
		t.Fatalf("unchanged reply = changed %v err %v", changed, err)
	}
	title, changed, err = ParseChatTitleSuggestion([]byte("```json\n{\"title\":\"\\\"新标题\\\"\",\"changed\":true}\n```"))
	if err != nil || !changed || title != "新标题" {
		t.Fatalf("fenced reply got title=%q changed=%v err=%v", title, changed, err)
	}
	if _, _, err := ParseChatTitleSuggestion([]byte("not json")); err == nil {
		t.Fatal("invalid JSON should error")
	}
}
