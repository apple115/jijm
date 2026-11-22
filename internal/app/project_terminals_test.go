package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"jijm/internal/claude"
	"jijm/internal/hc"
)

func TestTerminalPresetResolveCommand(t *testing.T) {
	p := TerminalPreset{
		ID:      "p-agy",
		Name:    "agy",
		Command: "agy",
		HostCommands: map[string]string{
			"linux-dev": "/opt/bin/agy --headless",
		},
	}
	if got := p.ResolveCommand(""); got != "agy" {
		t.Fatalf("local ResolveCommand = %q, want agy", got)
	}
	if got := p.ResolveCommand("other-host"); got != "agy" {
		t.Fatalf("fallback ResolveCommand = %q, want agy", got)
	}
	if got := p.ResolveCommand("linux-dev"); got != "/opt/bin/agy --headless" {
		t.Fatalf("override ResolveCommand = %q", got)
	}
}

func TestProjectTerminalsSidebarSplit(t *testing.T) {
	a := &App{}
	a.terminals.items = []*terminalItem{
		{address: "t1", name: "全局终端", projectID: ""},
		{address: "t2", name: "agy", projectID: "proj-a", presetID: "p-agy"},
		{address: "t3", name: "shell", projectID: "proj-b"},
	}

	globals := a.globalTerminals()
	if len(globals) != 1 || globals[0].address != "t1" {
		t.Fatalf("globalTerminals = %+v, want only t1", globals)
	}
	projA := a.projectTerminalsFor("proj-a")
	if len(projA) != 1 || projA[0].address != "t2" {
		t.Fatalf("projectTerminalsFor(proj-a) = %+v, want only t2", projA)
	}
}

func TestBotProjectBoardAndTerminalReadScope(t *testing.T) {
	a := &App{}
	a.projects = []Project{
		{ID: "proj-a", Name: "Alpha", Path: "/tmp/alpha"},
		{ID: "proj-b", Name: "Beta", Path: "/tmp/beta"},
	}
	a.chats = []*chatState{
		{meta: Chat{ID: "bot-a", ProjectID: "proj-a", Role: ChatRoleBot, BotID: "proj-a"}},
	}
	a.state.Terminals = map[string]hc.Terminal{
		"t10": {
			Address: "t10",
			State:   "running",
			Labels: map[string]string{
				terminalLabel:        "1",
				terminalNameLabel:    "agy-alpha",
				terminalProjectLabel: "proj-a",
				terminalPresetLabel:  "p-agy",
			},
		},
		"t20": {
			Address: "t20",
			State:   "running",
			Labels: map[string]string{
				terminalLabel:        "1",
				terminalNameLabel:    "secret-beta",
				terminalProjectLabel: "proj-b",
			},
		},
	}
	a.botTerminalRead = func(_ context.Context, project Project, address string, lines int) (string, bool, error) {
		return "agy output for " + project.ID + "@" + address, false, nil
	}

	// project_board includes proj-a's terminal and excludes proj-b's.
	rawBoard, err := a.handleBotTool("bot-a", BotOpProjectBoard, nil)
	if err != nil {
		t.Fatalf("project_board error: %v", err)
	}
	board, ok := rawBoard.(botToolBoardResult)
	if !ok {
		t.Fatalf("project_board type = %T", rawBoard)
	}
	if len(board.Terminals) != 1 || board.Terminals[0].Address != "t10" || board.Terminals[0].Name != "agy-alpha" {
		t.Fatalf("board.Terminals = %+v, want only t10", board.Terminals)
	}

	// terminal_read succeeds for proj-a's terminal.
	argsOK, _ := json.Marshal(map[string]any{"terminal": "t10", "lines": 80})
	rawRead, err := a.handleBotTool("bot-a", BotOpTerminalRead, argsOK)
	if err != nil {
		t.Fatalf("terminal_read error: %v", err)
	}
	readRes := rawRead.(botToolTerminalReadResult)
	if readRes.Terminal != "t10" || !strings.Contains(readRes.Text, "agy output for proj-a@t10") {
		t.Fatalf("terminal_read result = %+v", readRes)
	}

	// terminal_read rejects proj-b's terminal with ErrBotToolScope.
	argsOther, _ := json.Marshal(map[string]any{"terminal": "t20"})
	if _, err := a.handleBotTool("bot-a", BotOpTerminalRead, argsOther); !errors.Is(err, ErrBotToolScope) {
		t.Fatalf("cross-project terminal_read err = %v, want ErrBotToolScope", err)
	}

	// BotPrompt documents terminal_read.
	prompt := claude.BotPrompt(claude.BotPromptParts{ProjectID: "proj-a", ProjectName: "Alpha"})
	if !strings.Contains(prompt, "terminal_read") {
		t.Fatalf("BotPrompt missing terminal_read tool documentation")
	}
}
