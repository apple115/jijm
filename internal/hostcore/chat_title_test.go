package hostcore

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/core"
)

func TestAutoTitleUpdatesAfterTopicChange(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-title1")
	loop := newSessionLoop()
	defer loop.stop()
	var calls atomic.Int32
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
		SuggestTitle: func(ctx context.Context, in core.ChatTitleInput) (string, bool, error) {
			calls.Add(1)
			if in.Current == "" || in.FirstUser == "" || len(in.Recent) == 0 {
				t.Errorf("empty title input %+v", in)
			}
			return "侧边栏标题更新", true, nil
		},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		r.appendUser(c, "这个侧边栏标题不会更新", nil, nil)
		r.appendAssistant(c, "", "我们把标题改成主题摘要", false)
		r.queueAutoTitle(c)
	})
	waitRuntime(t, loop, "title update", func() bool {
		got, _ := svc.ChatMeta(meta.ID)
		return got.Title == "侧边栏标题更新"
	})
	if got, _ := svc.ChatMeta(meta.ID); !got.TitleLocked {
		t.Fatal("generated title should lock the row against later rewrites")
	}
	loop.do(t, func() {
		r.queueAutoTitle(r.chat(meta.ID))
	})
	if calls.Load() != 1 {
		t.Fatalf("suggest calls = %d, want exactly one generation", calls.Load())
	}
}

func TestAutoTitleSkipsLockedAndDropsStaleResult(t *testing.T) {
	svc := openRuntimeService(t)
	meta := createRuntimeChat(t, svc, "c-title2")
	loop := newSessionLoop()
	defer loop.stop()
	release := make(chan struct{})
	var calls atomic.Int32
	r := NewChatRuntime(SessionConfig{
		Docs: svc, Context: context.Background(), Post: loop.post,
		Cwd: t.TempDir(), Settings: filepath.Join(t.TempDir(), "settings.json"),
		Notice: func(string, bool) {},
		SuggestTitle: func(ctx context.Context, in core.ChatTitleInput) (string, bool, error) {
			calls.Add(1)
			if in.Current == "手动名字" {
				return "不该出现", true, nil
			}
			select {
			case <-release:
			case <-ctx.Done():
				return "", false, ctx.Err()
			}
			return "过期的自动标题", true, nil
		},
	})
	loop.do(t, r.Start)
	defer loop.do(t, r.Stop)

	loop.do(t, func() {
		c := r.chat(meta.ID)
		// A manual rename locks the row and the updater never even calls the model.
		c.meta.Title = "手动名字"
		c.meta.TitleLocked = true
		c.meta.AutoTitle = false
		if err := svc.UpdateChatFields(c.meta); err != nil {
			t.Fatalf("rename: %v", err)
		}
		if !c.meta.TitleLocked {
			t.Fatal("manual rename did not lock the title")
		}
		r.appendUser(c, "继续聊", nil, nil)
		r.appendAssistant(c, "", "好的", false)
		r.queueAutoTitle(c)
	})
	if calls.Load() != 0 {
		t.Fatalf("locked chat called title model %d times", calls.Load())
	}

	// A rename while the model is in flight drops the stale answer.
	meta2 := createRuntimeChat(t, svc, "c-title3")
	loop.do(t, func() {
		c := r.chat(meta2.ID)
		r.appendUser(c, "第一句", nil, nil)
		r.appendAssistant(c, "", "回答", false)
		r.queueAutoTitle(c)
	})
	waitRuntime(t, loop, "title call", func() bool { return calls.Load() == 1 })
	loop.do(t, func() {
		c := r.chat(meta2.ID)
		c.meta.Title = "新的手动名字"
		c.meta.TitleLocked = true
		c.meta.AutoTitle = false
		if err := svc.UpdateChatFields(c.meta); err != nil {
			t.Fatalf("rename in flight: %v", err)
		}
	})
	close(release)
	time.Sleep(30 * time.Millisecond)
	loop.do(t, func() {})
	if got, _ := svc.ChatMeta(meta2.ID); got.Title != "新的手动名字" {
		t.Fatalf("stale auto title overwrote manual rename: %q", got.Title)
	}
	if got, _ := svc.ChatMeta(meta.ID); got.Title != "手动名字" || !got.TitleLocked {
		t.Fatalf("locked title = %+v", got)
	}
}
