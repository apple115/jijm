package claude

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFindClaudeEnvWins(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_CLAUDE", bin)

	got, err := FindClaude("/nonexistent/claude")
	if err != nil {
		t.Fatalf("FindClaude: %v", err)
	}
	if got != bin {
		t.Fatalf("got %q, want %q", got, bin)
	}
}

func TestFindClaudeConfiguredPath(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "claude")
	if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_CLAUDE", "")

	got, err := FindClaude(bin)
	if err != nil {
		t.Fatalf("FindClaude: %v", err)
	}
	if got != bin {
		t.Fatalf("got %q, want %q", got, bin)
	}
}

func TestBuildChatArgsInheritsNativeConfig(t *testing.T) {
	args := buildChatArgs(Options{
		SystemPrompt:   "hello",
		Resume:         "sess-1",
		Model:          "opus",
		Effort:         "max",
		PermissionMode: "auto",
	})
	joined := strings.Join(args, " ")
	for _, forbidden := range []string{"--setting-sources", "--strict-mcp-config", "--disallowedTools", "--mcp-config"} {
		if strings.Contains(joined, forbidden) {
			t.Fatalf("chat args must not contain %s: %v", forbidden, args)
		}
	}
	if !slices.Contains(args, "--permission-mode") || !slices.Contains(args, "auto") {
		t.Fatalf("chat args missing auto permission mode: %v", args)
	}
	if slices.Contains(args, "--allow-dangerously-skip-permissions") {
		t.Fatalf("auto mode must not pass allow-dangerously-skip-permissions: %v", args)
	}

	bypass := buildChatArgs(Options{PermissionMode: "bypassPermissions"})
	if !slices.Contains(bypass, "bypassPermissions") || !slices.Contains(bypass, "--allow-dangerously-skip-permissions") {
		t.Fatalf("bypassPermissions args missing required flags: %v", bypass)
	}

	fallback := buildChatArgs(Options{PermissionMode: "dontAsk"})
	if !slices.Contains(fallback, "auto") {
		t.Fatalf("legacy dontAsk should clamp to auto: %v", fallback)
	}
}

func TestBuildChatArgsForkAndEphemeral(t *testing.T) {
	forked := buildChatArgs(Options{
		Resume:               "sess-main-1",
		ForkSession:          true,
		NoSessionPersistence: true,
	})
	for _, flag := range []string{"--resume", "sess-main-1", "--fork-session", "--no-session-persistence"} {
		if !slices.Contains(forked, flag) {
			t.Fatalf("forked btw args missing %s: %v", flag, forked)
		}
	}

	fresh := buildChatArgs(Options{
		ForkSession:          true,
		NoSessionPersistence: true,
	})
	if slices.Contains(fresh, "--fork-session") {
		t.Fatalf("args without Resume must not include --fork-session: %v", fresh)
	}
	if !slices.Contains(fresh, "--no-session-persistence") {
		t.Fatalf("ephemeral args missing --no-session-persistence: %v", fresh)
	}
}

func TestBuildBotArgsFullyIsolated(t *testing.T) {
	args := buildBotArgs(Options{
		BotChat:      true,
		SystemPrompt: "bot sys",
		Model:        "sonnet",
		Effort:       "high",
	})
	mustHavePairs := [][2]string{
		{"--input-format", "stream-json"},
		{"--output-format", "stream-json"},
		{"--tools", ""},
		{"--setting-sources", ""},
		{"--system-prompt", "bot sys"},
		{"--model", "sonnet"},
		{"--effort", "high"},
	}
	for _, pair := range mustHavePairs {
		found := false
		for i := 0; i+1 < len(args); i++ {
			if args[i] == pair[0] && args[i+1] == pair[1] {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("bot args missing %q %q: %v", pair[0], pair[1], args)
		}
	}
	for _, flag := range []string{"--strict-mcp-config", "--disable-slash-commands", "--no-session-persistence"} {
		if !slices.Contains(args, flag) {
			t.Fatalf("bot args missing %s: %v", flag, args)
		}
	}
}

func TestModelsFromSettingsEnv(t *testing.T) {
	models := modelsFromSettingsEnv(map[string]string{
		"ANTHROPIC_DEFAULT_SONNET_MODEL": "auto/deepseek-v4.1-flash[1m]",
		"CLAUDE_CODE_MODEL_CAPABILITIES": "auto/deepseek-v4.1-flash=effort;codex/gpt-6-sol=effort,max_effort",
	})
	var values []string
	var sonnetResolved string
	for _, m := range models {
		values = append(values, m.Value)
		if m.Value == "sonnet" {
			sonnetResolved = m.ResolvedModel
		}
	}
	if sonnetResolved != "auto/deepseek-v4.1-flash[1m]" {
		t.Fatalf("sonnet resolved = %q", sonnetResolved)
	}
	for _, want := range []string{"sonnet", "opus", "haiku", "auto/deepseek-v4.1-flash[1m]", "auto/deepseek-v4.1-flash", "codex/gpt-6-sol"} {
		if !slices.Contains(values, want) {
			t.Fatalf("missing model %q in %v", want, values)
		}
	}
}

func TestParseBotEnvelope(t *testing.T) {
	cases := []struct {
		name      string
		input     string
		wantOK    bool
		wantCalls int
		wantReply string
	}{
		{
			name:      "plain json with calls",
			input:     `{"calls":[{"tool":"project_board","args":{}}],"reply":"收到，我先查项目板。"}`,
			wantOK:    true,
			wantCalls: 1,
			wantReply: "收到，我先查项目板。",
		},
		{
			name:      "fenced json",
			input:     "```json\n{\"calls\":[],\"reply\":\"完成\"}\n```",
			wantOK:    true,
			wantCalls: 0,
			wantReply: "完成",
		},
		{
			name:      "fallback plain text",
			input:     "直接用纯文本回答",
			wantOK:    false,
			wantCalls: 0,
			wantReply: "直接用纯文本回答",
		},
		{
			name:      "dsml xml invoke with args param",
			input:     `< | DSML | calls> < | DSML | invoke name="chat_archive"> < | DSML | parameter name="args" string="false">{"archived": true, "chat_id": "48029286"}</ | DSML | parameter> </ | DSML | invoke> </ | DSML | calls>`,
			wantOK:    true,
			wantCalls: 1,
			wantReply: "",
		},
		{
			name:      "dsml hybrid json array",
			input:     `< | DSML | calls> [{"tool":"chat_read","args":{"chat_id":"b34b86a3","limit":40}}] </ | DSML | >`,
			wantOK:    true,
			wantCalls: 1,
			wantReply: "",
		},
		{
			name:      "dsml fullwidth with prose and multiple params",
			input:     "收到，我先归档这个会话。\n<｜DSML｜function_calls><｜DSML｜invoke name=\"chat_archive\"><｜DSML｜parameter name=\"chat_id\" string=\"true\">48029286</｜DSML｜parameter><｜DSML｜parameter name=\"archived\" string=\"false\">true</｜DSML｜parameter></｜DSML｜invoke></｜DSML｜function_calls>",
			wantOK:    true,
			wantCalls: 1,
			wantReply: "收到，我先归档这个会话。",
		},
		{
			name:      "broken dsml stripped and never leaked",
			input:     `< | DSML | calls> < | DSML | invoke name="chat_read"`,
			wantOK:    false,
			wantCalls: 0,
			wantReply: "",
		},
		{

			name:      "dsml doubled-pipe invoke with args param",
			input:     "<｜｜DSML｜｜ calls>\n<｜｜DSML｜｜ invoke name=\"project_board\">\n<｜｜DSML｜｜ parameter name=\"args\" string=\"false\">{\"project_id\": \"1862dd32\"}</｜｜DSML｜｜ parameter>\n</｜｜DSML｜｜ invoke>\n<｜｜DSML｜｜ invoke name=\"chat_list\">\n<｜｜DSML｜｜ parameter name=\"args\" string=\"false\">{\"project_id\": \"1862dd32\", \"include_archived\": false, \"limit\": 50}</｜｜DSML｜｜ parameter>\n</｜｜DSML｜｜ invoke>\n</｜｜DSML｜｜ calls>",
			wantOK:    true,
			wantCalls: 2,
			wantReply: "",
		},
		{
			name:      "broken doubled-pipe dsml stripped and never leaked",
			input:     `<｜｜DSML｜｜ calls> <｜｜DSML｜｜ invoke name="chat_read"`,
			wantOK:    false,
			wantCalls: 0,
			wantReply: "",
		},
		{
			name:      "leading angle bracket json with trailing dsml tag",
			input:     `<{"calls":[{"tool":"chat_new","args":{"title":"iOS 选择复制","brief":"目标：支持文本选择"}}],"reply":""}<｜DSML｜function_calls>`,
			wantOK:    true,
			wantCalls: 1,
			wantReply: "",
		},
		{
			name:      "json with literal newline inside string",
			input:     "<{\"calls\":[{\"tool\":\"chat_new\",\"args\":{\"title\":\"iOS 选择复制\",\"brief\":\"第一行\n第二行\"}}],\"reply\":\"\"}",
			wantOK:    true,
			wantCalls: 1,
			wantReply: "",
		},
		{
			name:      "leading prose with earlier json snippet before envelope",
			input:     `我查到日志 {"timestamp":1798510080} 了，现在开一个 Chat。{"calls":[{"tool":"chat_new","args":{"title":"SlotsStatsLogTask 慢调用","brief":"定位 30s 慢调用"}}],"reply":""}`,
			wantOK:    true,
			wantCalls: 1,
			wantReply: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env, ok := ParseBotEnvelope(tc.input)
			if ok != tc.wantOK || len(env.Calls) != tc.wantCalls || env.Reply != tc.wantReply {
				t.Fatalf("got (%+v, %v), want ok=%v calls=%d reply=%q", env, ok, tc.wantOK, tc.wantCalls, tc.wantReply)
			}
		})
	}

	env, ok := ParseBotEnvelope(`< | DSML | calls> < | DSML | invoke name="chat_archive"> < | DSML | parameter name="args" string="false">{"archived": true, "chat_id": "48029286"}</ | DSML | parameter> </ | DSML | invoke> </ | DSML | calls>`)
	if !ok || len(env.Calls) != 1 || env.Calls[0].Tool != "chat_archive" {
		t.Fatalf("unexpected DSML invoke parse: %+v", env)
	}
	var gotArgs struct {
		Archived bool   `json:"archived"`
		ChatID   string `json:"chat_id"`
	}
	if err := json.Unmarshal(env.Calls[0].Args, &gotArgs); err != nil || !gotArgs.Archived || gotArgs.ChatID != "48029286" {
		t.Fatalf("unexpected DSML invoke args %s: err=%v got=%+v", string(env.Calls[0].Args), err, gotArgs)
	}

	env, ok = ParseBotEnvelope("<｜｜DSML｜｜ calls>\n<｜｜DSML｜｜ invoke name=\"project_board\">\n<｜｜DSML｜｜ parameter name=\"args\" string=\"false\">{\"project_id\": \"1862dd32\"}</｜｜DSML｜｜ parameter>\n</｜｜DSML｜｜ invoke>\n<｜｜DSML｜｜ invoke name=\"chat_list\">\n<｜｜DSML｜｜ parameter name=\"args\" string=\"false\">{\"project_id\": \"1862dd32\", \"limit\": 50}</｜｜DSML｜｜ parameter>\n</｜｜DSML｜｜ invoke>\n</｜｜DSML｜｜ calls>")
	if !ok || len(env.Calls) != 2 || env.Calls[0].Tool != "project_board" || env.Calls[1].Tool != "chat_list" {
		t.Fatalf("unexpected doubled-pipe DSML parse: %+v", env)
	}
	var gotBoardArgs struct {
		ProjectID string `json:"project_id"`
	}
	if err := json.Unmarshal(env.Calls[0].Args, &gotBoardArgs); err != nil || gotBoardArgs.ProjectID != "1862dd32" {
		t.Fatalf("unexpected doubled-pipe args %s: err=%v got=%+v", string(env.Calls[0].Args), err, gotBoardArgs)
	}
	if !ContainsDSML("<｜｜DSML｜｜ invoke>") || StripDSML("<｜｜DSML｜｜ invoke name=\"x\">") != "" {
		t.Fatal("doubled-pipe DSML must be detected and stripped")
	}

	if !LooksLikeBrokenBotEnvelope(`<{"calls":[{"tool":"chat_new","args":{"title":"x","brief":"truncated`) {
		t.Fatal("expected LooksLikeBrokenBotEnvelope to detect truncated <{\"calls\":...")
	}
	brokenWithProse := `已确认之前没有这条慢调用的记录，我现在为它开一个单独的工作 Chat 去定位根因并修复。{"calls":[{"tool":"chat_new","args":{"project_id":"6af8fec1","title":"SlotsStatsLogTask","brief":"慢日志原文：\n{"@timestamp":"2026-12-29T10:08:30.001+08"}\n"}}],"reply":""}`
	if !LooksLikeBrokenBotEnvelope(brokenWithProse) {
		t.Fatal("expected LooksLikeBrokenBotEnvelope to detect leading prose + broken JSON envelope")
	}
	if errText := botEnvelopeParseError(brokenWithProse); !strings.Contains(errText, "prose before JSON") || !strings.Contains(errText, "invalid character") {
		t.Fatalf("botEnvelopeParseError = %q, want prose + JSON syntax reason", errText)
	}
	if LooksLikeBrokenBotEnvelope("普通的中文回复") {
		t.Fatal("plain prose should not look like a broken bot envelope")
	}
	if LooksLikeBrokenBotEnvelope(`接口返回的 JSON 是 {"calls": 3}`) {
		t.Fatal("ordinary JSON mentioning numeric calls should not look like a broken bot envelope")
	}
}

func TestParseBotEnvelopeImages(t *testing.T) {
	env, ok := ParseBotEnvelope(`{"calls":[],"reply":"图在下面","images":["/tmp/a.png","/tmp/b.jpg"]}`)
	if !ok || env.Reply != "图在下面" {
		t.Fatalf("envelope = %+v, ok = %v", env, ok)
	}
	if !slices.Equal(env.Images, []string{"/tmp/a.png", "/tmp/b.jpg"}) {
		t.Fatalf("images = %v", env.Images)
	}
	env, ok = ParseBotEnvelope(`{"calls":[],"reply":"没有图"}`)
	if !ok || env.Images != nil {
		t.Fatalf("imageless envelope = %+v, ok = %v", env, ok)
	}
}

func TestParseBotEnvelopeSilence(t *testing.T) {
	env, ok := ParseBotEnvelope(`{"calls":[],"reply":"","silence":"holding_updates","hold_note":"等任务 B 完成"}`)
	if !ok || env.Reply != "" || env.Silence != "holding_updates" || env.HoldNote != "等任务 B 完成" {
		t.Fatalf("silence envelope = %+v, ok = %v", env, ok)
	}
	env, ok = ParseBotEnvelope(`{"silence":"nothing_to_add"}`)
	if !ok || env.Silence != "nothing_to_add" {
		t.Fatalf("silence-only envelope = %+v, ok = %v", env, ok)
	}
}

func TestSynthesizeAssistantEventCarriesReplyImages(t *testing.T) {
	raw := SynthesizeAssistantEvent("图在下面", "sonnet", []string{"/tmp/a.png"})
	var event struct {
		Type       string   `json:"type"`
		JijmImages []string `json:"jijm_images"`
		Message    struct {
			Role    string `json:"role"`
			Model   string `json:"model"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"message"`
	}
	if err := json.Unmarshal(raw, &event); err != nil {
		t.Fatal(err)
	}
	if event.Type != "assistant" || !slices.Equal(event.JijmImages, []string{"/tmp/a.png"}) ||
		len(event.Message.Content) != 1 || event.Message.Content[0].Text != "图在下面" {
		t.Fatalf("event = %s", raw)
	}
	plain := SynthesizeAssistantEvent("只有文字", "sonnet", nil)
	if strings.Contains(string(plain), "jijm_images") {
		t.Fatalf("an imageless reply grew the field: %s", plain)
	}
}

func writeFakeClaude(t *testing.T, script string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "fake-claude")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChatStdoutResultSurvivesScannerRefills(t *testing.T) {
	const result = `{"type":"result","subtype":"error_during_execution","session_id":"session-one","is_error":true,"errors":["first error","second error"]}`
	padding := `{"type":"user","message":{"content":"` + strings.Repeat("x", 12<<10) + `"}}` + "\n"
	s := &ClaudeModel{cmd: new(exec.Cmd), events: make(chan Message, 32), doneCh: make(chan struct{})}
	s.readChatStdout(strings.NewReader(result + "\n" + strings.Repeat(padding, 12)))

	event, end := <-s.events, <-s.events
	if event.Type != "event" || string(event.Event) != result {
		t.Fatalf("first event = %s %q", event.Type, event.Event)
	}
	if end.Type != "turn_end" || end.SessionID != "session-one" || end.Subtype != "error_during_execution" ||
		!end.IsError || !slices.Equal(end.Errors, []string{"first error", "second error"}) {
		t.Fatalf("turn end = %+v", end)
	}
	if got := s.SessionID(); got != "session-one" {
		t.Fatalf("session ID = %q, want session-one", got)
	}
}

func BenchmarkReadChatStdoutMixed(b *testing.B) {
	const delta = `{"type":"stream_event","event":{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}}` + "\n"
	tool := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` +
		strings.Repeat("output ", 3500) + `"}]}}` + "\n"
	const batches, deltas = 24, 12
	const frames = batches * (deltas + 1)
	input := strings.Repeat(strings.Repeat(delta, deltas)+tool, batches)
	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	for b.Loop() {
		s := &ClaudeModel{cmd: new(exec.Cmd), events: make(chan Message, frames+8), doneCh: make(chan struct{})}
		s.readChatStdout(strings.NewReader(input))
		if got := len(s.events); got != frames {
			b.Fatalf("got %d events, want %d", got, frames)
		}
	}
}

func TestClaudeModelChatStream(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	t.Setenv("HC_TERMINAL", "should-be-stripped")
	t.Setenv("CLAUDECODE", "1")

	envDump := filepath.Join(t.TempDir(), "env.txt")
	argsDump := filepath.Join(t.TempDir(), "args.txt")
	fake := writeFakeClaude(t, `
printf '%s\n' "$@" > "`+argsDump+`"
env > "`+envDump+`"
while IFS= read -r line; do
  printf '{"type":"system","subtype":"init","session_id":"sess-42","model":"sonnet","slash_commands":["compact","review"]}\n'
  printf '{"type":"assistant","message":{"role":"assistant","model":"sonnet","content":[{"type":"text","text":"pong"}]}}\n'
  printf '{"type":"result","subtype":"success","session_id":"sess-42","is_error":false,"result":"pong"}\n'
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := Start(ctx, Options{
		ClaudePath:     fake,
		Cwd:            t.TempDir(),
		SystemPrompt:   "test prompt",
		PermissionMode: "auto",
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	if err := sess.Turn(ctx, "ping", Image{MediaType: "image/png", Data: []byte("abc")}); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	var gotSessionID, gotModel string
	var gotCommands []SlashCommand
	var gotTurnEnd bool
	for m := range sess.Events() {
		switch m.Type {
		case "ready":
			if m.SessionID != "" {
				gotSessionID = m.SessionID
			}
		case "commands":
			gotCommands = m.Commands
		case "model":
			gotModel = m.Model
		case "turn_end":
			gotTurnEnd = true
			_ = sess.Close()
		}
	}

	if gotSessionID != "sess-42" {
		t.Fatalf("session_id = %q, want sess-42", gotSessionID)
	}
	if gotModel != "sonnet" {
		t.Fatalf("model = %q, want sonnet", gotModel)
	}
	if len(gotCommands) != 2 || gotCommands[0].Name != "compact" {
		t.Fatalf("commands = %+v", gotCommands)
	}
	if !gotTurnEnd {
		t.Fatal("missing turn_end")
	}

	envBytes, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("read env dump: %v", err)
	}
	if strings.Contains(string(envBytes), "HC_TERMINAL=") || strings.Contains(string(envBytes), "\nCLAUDECODE=") {
		t.Fatalf("dirty env leaked into claude child:\n%s", string(envBytes))
	}
}

func TestClaudeModelBotJSONToolLoop(t *testing.T) {
	cfgDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cfgDir, "settings.json"), []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:3425"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", cfgDir)

	cwdDump := filepath.Join(t.TempDir(), "cwd.txt")
	envDump := filepath.Join(t.TempDir(), "env.txt")
	fake := writeFakeClaude(t, `
pwd > "`+cwdDump+`"
env > "`+envDump+`"
round=0
while IFS= read -r line; do
  round=$((round + 1))
  if [ "$round" -eq 1 ]; then
    printf '%s\n' '{"type":"system","subtype":"init","model":"sonnet","tools":[]}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[{\"tool\":\"project_board\",\"args\":{}}],\"reply\":\"收到，我先看项目板。\"}"}'
  else
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[],\"reply\":\"项目板当前有 1 个运行中任务。\"}"}'
  fi
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	projectDir := t.TempDir()
	sess, err := StartBot(ctx, Options{
		ClaudePath:   fake,
		Cwd:          projectDir,
		BotChat:      true,
		SystemPrompt: "bot system prompt",
	})
	if err != nil {
		t.Fatalf("Start bot: %v", err)
	}
	defer sess.Close()

	if err := sess.Turn(ctx, "帮我看看项目进展"); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	var assistantTexts []string
	var toolOps []string
	var gotTurnEnd bool

	for m := range sess.Events() {
		switch m.Type {
		case "bot_request":
			toolOps = append(toolOps, m.Op)
			if err := sess.BotResult(m.RequestID, true, json.RawMessage(`{"running":1}`), ""); err != nil {
				t.Fatalf("BotResult: %v", err)
			}
		case "event":
			var ev struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(m.Event, &ev) == nil && ev.Type == "assistant" {
				for _, c := range ev.Message.Content {
					assistantTexts = append(assistantTexts, c.Text)
				}
			}
		case "turn_end":
			gotTurnEnd = true
			_ = sess.Close()
		}
	}

	if !gotTurnEnd {
		t.Fatal("missing bot turn_end")
	}
	if len(toolOps) != 1 || toolOps[0] != "project_board" {
		t.Fatalf("toolOps = %v, want [project_board]", toolOps)
	}
	if len(assistantTexts) != 2 || assistantTexts[0] != "收到，我先看项目板。" || assistantTexts[1] != "项目板当前有 1 个运行中任务。" {
		t.Fatalf("assistantTexts = %#v", assistantTexts)
	}

	cwdBytes, err := os.ReadFile(cwdDump)
	if err != nil {
		t.Fatalf("read cwd: %v", err)
	}
	if strings.TrimSpace(string(cwdBytes)) == projectDir {
		t.Fatalf("bot ran in project dir %q instead of isolated empty temp dir", projectDir)
	}
	envBytes, err := os.ReadFile(envDump)
	if err != nil {
		t.Fatalf("read env: %v", err)
	}
	if !strings.Contains(string(envBytes), "ANTHROPIC_BASE_URL=http://127.0.0.1:3425") {
		t.Fatalf("bot env missing forwarded settings.json ANTHROPIC_BASE_URL")
	}
}

func TestClaudeModelBotDSMLHiddenAndRecovered(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	fake := writeFakeClaude(t, `
round=0
while IFS= read -r line; do
  round=$((round + 1))
  if [ "$round" -eq 1 ]; then
    printf '%s\n' '{"type":"system","subtype":"init","model":"deepseek","tools":[]}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"< | DSML | calls> < | DSML | invoke name=\"broken\""}'
  elif [ "$round" -eq 2 ]; then
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"< | DSML | calls> [{\"tool\":\"chat_read\",\"args\":{\"chat_id\":\"b34b86a3\",\"limit\":40}}] </ | DSML | >"}'
  else
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[],\"reply\":\"我已经看过会话记录了，是 TLS 证书问题。\"}"}'
  fi
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartBot(ctx, Options{
		ClaudePath:   fake,
		Cwd:          t.TempDir(),
		BotChat:      true,
		SystemPrompt: "bot system prompt",
	})
	if err != nil {
		t.Fatalf("Start bot: %v", err)
	}
	defer sess.Close()

	if err := sess.Turn(ctx, "为什么现在用不了啊"); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	var assistantTexts []string
	var toolOps []string
	var gotTurnEnd bool

	for m := range sess.Events() {
		switch m.Type {
		case "bot_request":
			toolOps = append(toolOps, m.Op)
			if err := sess.BotResult(m.RequestID, true, json.RawMessage(`{"messages":[]}`), ""); err != nil {
				t.Fatalf("BotResult: %v", err)
			}
		case "event":
			var ev struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(m.Event, &ev) == nil && ev.Type == "assistant" {
				for _, c := range ev.Message.Content {
					assistantTexts = append(assistantTexts, c.Text)
				}
			}
		case "turn_end":
			gotTurnEnd = true
			_ = sess.Close()
		}
	}

	if !gotTurnEnd {
		t.Fatal("missing bot turn_end")
	}
	if len(toolOps) != 1 || toolOps[0] != "chat_read" {
		t.Fatalf("toolOps = %v, want [chat_read]", toolOps)
	}
	if len(assistantTexts) != 1 || assistantTexts[0] != "我已经看过会话记录了，是 TLS 证书问题。" {
		t.Fatalf("assistantTexts = %#v, want only clean final reply with no DSML", assistantTexts)
	}
}

func TestClaudeModelBotBrokenJSONWithProseRetriesAndRecovers(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	promptsFile := filepath.Join(t.TempDir(), "prompts.log")

	fake := writeFakeClaude(t, `
round=0
while IFS= read -r line; do
  round=$((round + 1))
  printf '%s\n' "$line" >> "`+promptsFile+`"
  if [ "$round" -eq 1 ]; then
    printf '%s\n' '{"type":"system","subtype":"init","model":"sonnet","tools":[]}'
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"已确认之前没有记录，我现在开一个工作 Chat。{\"calls\":[{\"tool\":\"chat_new\",\"args\":{\"title\":\"SlotsStatsLogTask\",\"brief\":\"日志：{\"@timestamp\":\"2026-12-29\"}\"}}],\"reply\":\"\"}"}'
  elif [ "$round" -eq 2 ]; then
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[{\"tool\":\"chat_new\",\"args\":{\"title\":\"SlotsStatsLogTask\",\"brief\":\"定位 30s 慢调用\"}}],\"reply\":\"\"}"}'
  else
    printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[],\"reply\":\"已开新 Chat c123 跟进修复。\"}"}'
  fi
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartBot(ctx, Options{
		ClaudePath:   fake,
		Cwd:          t.TempDir(),
		BotChat:      true,
		SystemPrompt: "bot system prompt",
	})
	if err != nil {
		t.Fatalf("Start bot: %v", err)
	}
	defer sess.Close()

	if err := sess.Turn(ctx, "查一下这条慢调用日志"); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	var assistantTexts []string
	var toolOps []string
	var endMsg Message
	for m := range sess.Events() {
		switch m.Type {
		case "bot_request":
			toolOps = append(toolOps, m.Op)
			if err := sess.BotResult(m.RequestID, true, json.RawMessage(`{"chat_id":"c123"}`), ""); err != nil {
				t.Fatalf("BotResult: %v", err)
			}
		case "event":
			var ev struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(m.Event, &ev) == nil && ev.Type == "assistant" {
				for _, c := range ev.Message.Content {
					assistantTexts = append(assistantTexts, c.Text)
				}
			}
		case "turn_end":
			endMsg = m
			_ = sess.Close()
		}
	}

	if endMsg.Type != "turn_end" || endMsg.IsError {
		t.Fatalf("turn_end = %+v, want clean success", endMsg)
	}
	if !slices.Equal(toolOps, []string{"chat_new"}) {
		t.Fatalf("toolOps = %v, want [chat_new]", toolOps)
	}
	if !slices.Equal(assistantTexts, []string{"已开新 Chat c123 跟进修复。"}) {
		t.Fatalf("assistantTexts = %#v, want no leaked broken JSON", assistantTexts)
	}
	rawPrompts, err := os.ReadFile(promptsFile)
	if err != nil {
		t.Fatalf("read prompts: %v", err)
	}
	if !strings.Contains(string(rawPrompts), "prose before JSON") || !strings.Contains(string(rawPrompts), "escape all double quotes") {
		t.Fatalf("retry prompt missing JSON diagnostic: %s", string(rawPrompts))
	}
}

func TestClaudeModelBotBrokenJSONExhaustedErrorsInsteadOfLeaking(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())

	fake := writeFakeClaude(t, `
while IFS= read -r line; do
  printf '%s\n' '{"type":"system","subtype":"init","model":"sonnet","tools":[]}'
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"已确认。{\"calls\":[{\"tool\":\"chat_new\",\"args\":{\"brief\":\"{\"bad\":1}\"}}],\"reply\":\"\"}"}'
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartBot(ctx, Options{
		ClaudePath:   fake,
		Cwd:          t.TempDir(),
		BotChat:      true,
		SystemPrompt: "bot system prompt",
	})
	if err != nil {
		t.Fatalf("Start bot: %v", err)
	}
	defer sess.Close()

	if err := sess.Turn(ctx, "开个 chat"); err != nil {
		t.Fatalf("Turn: %v", err)
	}

	var assistantTexts []string
	var endMsg Message
	for m := range sess.Events() {
		switch m.Type {
		case "event":
			var ev struct {
				Type    string `json:"type"`
				Message struct {
					Content []struct {
						Text string `json:"text"`
					} `json:"content"`
				} `json:"message"`
			}
			if json.Unmarshal(m.Event, &ev) == nil && ev.Type == "assistant" {
				for _, c := range ev.Message.Content {
					assistantTexts = append(assistantTexts, c.Text)
				}
			}
		case "turn_end":
			endMsg = m
			_ = sess.Close()
		}
	}

	if len(assistantTexts) != 0 {
		t.Fatalf("broken JSON leaked to assistantTexts: %#v", assistantTexts)
	}
	if !endMsg.IsError || len(endMsg.Errors) == 0 || !strings.Contains(endMsg.Errors[0], "invalid JSON envelope") {
		t.Fatalf("turn_end = %+v, want error turn_end explaining invalid JSON envelope", endMsg)
	}
}

func TestClaudeModelBotTurnRunnerSpawnsPerTurn(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	startsFile := filepath.Join(t.TempDir(), "starts.log")

	fake := writeFakeClaude(t, `
printf 'start\n' >> `+startsFile+`
while IFS= read -r line; do
  printf '%s\n' '{"type":"system","subtype":"init","model":"sonnet","tools":[]}'
  printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"result":"{\"calls\":[],\"reply\":\"ok\"}"}'
  break
done
`)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	sess, err := StartBot(ctx, Options{
		ClaudePath:   fake,
		Cwd:          t.TempDir(),
		BotChat:      true,
		SystemPrompt: "bot system prompt",
	})
	if err != nil {
		t.Fatalf("Start bot: %v", err)
	}
	defer sess.Close()

	for m := range sess.Events() {
		if m.Type == "ready" {
			break
		}
	}
	if _, err := os.Stat(startsFile); !os.IsNotExist(err) {
		t.Fatalf("expected 0 claude processes before first Turn, stat err=%v", err)
	}

	for turn := 1; turn <= 2; turn++ {
		if err := sess.Turn(ctx, "ping"); err != nil {
			t.Fatalf("Turn %d: %v", turn, err)
		}
		gotEnd := false
		for m := range sess.Events() {
			if m.Type == "turn_end" {
				gotEnd = true
				break
			}
		}
		if !gotEnd {
			t.Fatalf("Turn %d missing turn_end", turn)
		}
	}

	raw, err := os.ReadFile(startsFile)
	if err != nil {
		t.Fatalf("read startsFile: %v", err)
	}
	lines := strings.Fields(string(raw))
	if len(lines) != 2 {
		t.Fatalf("claude process starts = %d, want 2 (one per turn)", len(lines))
	}
}

func TestParseInitSlashCommandsFiltersUnsupported(t *testing.T) {
	cmds := parseInitSlashCommands(json.RawMessage(`["compact","context","usage","resume","clear","doctor","insights","review"]`))
	want := []string{"compact", "context", "usage", "review"}
	if len(cmds) != len(want) {
		t.Fatalf("len(cmds) = %d, want %d (%+v)", len(cmds), len(want), cmds)
	}
	for i, w := range want {
		if cmds[i].Name != w {
			t.Fatalf("cmds[%d].Name = %q, want %q", i, cmds[i].Name, w)
		}
	}

	objs := parseInitSlashCommands(json.RawMessage(`[{"name":"context"},{"name":"resume"},{"name":"skill:review"}]`))
	if len(objs) != 2 || objs[0].Name != "context" || objs[1].Name != "skill:review" {
		t.Fatalf("objs = %+v", objs)
	}
}

func TestClaudeModelInterruptSendsControlRequest(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()

	s := &ClaudeModel{
		stdin:  pw,
		events: make(chan Message, 8),
		doneCh: make(chan struct{}),
	}

	lineCh := make(chan string, 1)
	go func() {
		line, _ := bufio.NewReader(pr).ReadString('\n')
		lineCh <- line
	}()

	if err := s.Interrupt(context.Background()); err != nil {
		t.Fatalf("Interrupt: %v", err)
	}

	var frame struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
		Request   struct {
			Subtype string `json:"subtype"`
		} `json:"request"`
	}
	line := <-lineCh
	if err := json.Unmarshal([]byte(line), &frame); err != nil {
		t.Fatalf("unmarshal interrupt frame %q: %v", line, err)
	}
	if frame.Type != "control_request" || frame.Request.Subtype != "interrupt" || !strings.HasPrefix(frame.RequestID, "jijm-interrupt-") {
		t.Fatalf("unexpected interrupt frame: %+v", frame)
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Interrupt(canceledCtx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Interrupt err = %v, want context.Canceled", err)
	}

	_ = s.Close()
	if err := s.Interrupt(context.Background()); !errors.Is(err, ErrClosed) {
		t.Fatalf("closed Interrupt err = %v, want ErrClosed", err)
	}
}

func TestClaudeModelRefreshCapabilitiesSendsInitializeAndEmitsCommands(t *testing.T) {
	fake := writeFakeClaude(t, `
while IFS= read -r line; do
  case "$line" in
    *'"subtype":"initialize"'*)
      req_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
      printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s","response":{"commands":[{"name":"lead","description":"Lead agents","argumentHint":"<goal>","aliases":["alma-lead"]},{"name":"resume","description":"TUI only"}]}}}\n' "$req_id"
      ;;
  esac
done
`)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sess, err := Start(ctx, Options{
		ClaudePath:           fake,
		Cwd:                  t.TempDir(),
		NoSessionPersistence: true,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	defer sess.Close()

	if err := sess.RefreshCapabilities(); err != nil {
		t.Fatalf("RefreshCapabilities: %v", err)
	}

	var gotCommands []SlashCommand
	var leakedControlEvent bool
	deadline := time.After(3 * time.Second)
loop:
	for {
		select {
		case m, ok := <-sess.Events():
			if !ok {
				break loop
			}
			switch m.Type {
			case "commands":
				gotCommands = m.Commands
				break loop
			case "event":
				if strings.Contains(string(m.Event), initControlRequestPrefix) {
					leakedControlEvent = true
				}
			}
		case <-deadline:
			t.Fatal("timed out waiting for commands event")
		}
	}
	if leakedControlEvent {
		t.Fatal("init control_response leaked as raw event")
	}
	if len(gotCommands) != 1 || gotCommands[0].Name != "lead" ||
		gotCommands[0].ArgumentHint != "<goal>" || len(gotCommands[0].Aliases) != 1 || gotCommands[0].Aliases[0] != "alma-lead" {
		t.Fatalf("commands = %+v", gotCommands)
	}
}

func TestWithEnvVarSetsAndOverridesWithoutDuplicates(t *testing.T) {
	got := withEnvVar([]string{"PATH=/bin"}, "JIJM_CLIENT", "1")
	if len(got) != 2 || got[0] != "PATH=/bin" || got[1] != "JIJM_CLIENT=1" {
		t.Fatalf("append = %q", got)
	}
	got = withEnvVar([]string{"JIJM_CLIENT=0", "PATH=/bin", "JIJM_CLIENT=old"}, "JIJM_CLIENT", "1")
	if len(got) != 2 || got[0] != "JIJM_CLIENT=1" || got[1] != "PATH=/bin" {
		t.Fatalf("override = %q", got)
	}
}
