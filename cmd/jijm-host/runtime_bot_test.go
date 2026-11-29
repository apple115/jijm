package main

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/mobilehost"
)

func TestHostRuntimeWiresBotToolsAndPrompt(t *testing.T) {
	_, mobile := tempHostPaths(t)
	writeMobileFile(t, mobile, false, 0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt, _, err := startHostRuntime(ctx, io.Discard)
	if err != nil {
		t.Fatalf("startHostRuntime: %v", err)
	}
	defer rt.stop()

	project := core.Project{ID: "91dd6eaf", Name: "Demo", Path: t.TempDir()}
	if err := rt.docs.UpsertProject(project); err != nil {
		t.Fatalf("UpsertProject: %v", err)
	}
	botChat := core.Chat{
		ID:        mobilehost.BotChatID(project.ID, project.ID),
		Title:     "Bot",
		ProjectID: project.ID,
		Role:      core.ChatRoleBot,
		BotID:     core.NormalizeChatRef(project.ID),
		Mode:      "auto",
		Created:   time.Now().Unix(),
		Updated:   time.Now().UnixMilli(),
	}
	if err := rt.docs.CreateChatRow(botChat); err != nil {
		t.Fatalf("CreateChatRow: %v", err)
	}

	prompt, cwd := rt.bot.Prompt(botChat)
	if cwd != project.Path {
		t.Fatalf("bot prompt cwd = %q, want %q", cwd, project.Path)
	}
	if !strings.Contains(prompt, "Demo") {
		t.Fatalf("bot prompt missing project name %q", project.Name)
	}

	if _, err := rt.botTools.Handle(ctx, botChat.ID, "project_board", nil); err != nil {
		t.Fatalf("project_board: %v", err)
	}
	if _, err := rt.botTools.Handle(ctx, botChat.ID, "wait", json.RawMessage(`{"in_minutes":10,"reason":"check the build"}`)); err != nil {
		t.Fatalf("wait: %v", err)
	}

	createdRaw, err := rt.botTools.Handle(ctx, botChat.ID, "chat_new", json.RawMessage(`{"title":"Work","message":"hello"}`))
	if err != nil {
		t.Fatalf("chat_new: %v", err)
	}
	encoded, err := json.Marshal(createdRaw)
	if err != nil {
		t.Fatalf("marshal chat_new result: %v", err)
	}
	var created struct {
		ChatID string `json:"chat_id"`
	}
	if err := json.Unmarshal(encoded, &created); err != nil || created.ChatID == "" {
		t.Fatalf("unexpected chat_new result %s (err=%v)", string(encoded), err)
	}
	if _, err := rt.botTools.Handle(ctx, botChat.ID, "chat_send", json.RawMessage(`{"chat_id":"`+created.ChatID+`","message":"follow up"}`)); err != nil {
		t.Fatalf("chat_send: %v", err)
	}

	meta, ok := rt.docs.ChatMeta(created.ChatID)
	if !ok || meta.ProjectID != project.ID || core.ChatRoleOf(meta) != core.ChatRoleWork {
		t.Fatalf("created work chat = %+v (ok=%v)", meta, ok)
	}
}

func TestHostRuntimeStopCancelsAndWaitsForBotTools(t *testing.T) {
	_, mobile := tempHostPaths(t)
	writeMobileFile(t, mobile, false, 0)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rt, _, err := startHostRuntime(ctx, io.Discard)
	if err != nil {
		t.Fatalf("startHostRuntime: %v", err)
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		rt.stop()
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("hostRuntime.stop hung")
	}
}
