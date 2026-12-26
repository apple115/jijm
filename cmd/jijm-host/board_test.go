package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/board"
)

func TestBoardCLIOfflineLocalFirstAndMCP(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("JIJM_SETTINGS", filepath.Join(dir, "settings.json"))
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_BOARD_SOCKET", filepath.Join(dir, "missing.sock"))
	t.Setenv("JIJM_CHAT_ID", "chat-cli-1")

	var out, errBuf bytes.Buffer
	opsJSON := `[{"op_id":"cli-1","kind":"board.upsert_node","node":{"id":"10000001","kind":"card","x":80,"y":80,"w":240,"h":100,"title":"Local Store","body":"Offline first","tone":"blue"}}]`
	code := boardCommand(context.Background(), []string{"write-board", "--title", "架构草图", "--ops", "-"}, strings.NewReader(opsJSON), &out, &errBuf)
	if code != 0 {
		t.Fatalf("write-board exit %d: %s", code, errBuf.String())
	}

	var writeResp struct {
		PageID   string `json:"page_id"`
		Revision uint64 `json:"revision"`
	}
	if err := json.Unmarshal(out.Bytes(), &writeResp); err != nil {
		t.Fatalf("parse write-board output: %v (%s)", err, out.String())
	}
	if writeResp.PageID == "" || writeResp.Revision != 1 {
		t.Fatalf("unexpected writeResp: %+v", writeResp)
	}

	out.Reset()
	errBuf.Reset()
	if code := boardCommand(context.Background(), []string{"list"}, nil, &out, &errBuf); code != 0 {
		t.Fatalf("list exit %d: %s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), writeResp.PageID) {
		t.Fatalf("list missing page %s: %s", writeResp.PageID, out.String())
	}

	// Verify agent cannot delete human ink via offline CLI fallback either.
	st := board.OpenStore(filepath.Join(dir, "docs"), filepath.Join(dir, "docs", "cache"))
	if _, err := st.Apply("chat-cli-1", board.ActorHuman, []board.BoardOp{
		{OpID: "hu-stroke", Kind: board.OpInkAdd, PageID: writeResp.PageID, Stroke: &board.InkStroke{
			ID: "aabbccddeeff0011", Tool: board.ToolPen, Color: "#C4342F", Width: 3,
			Points: [][3]float32{{70, 70, 0.8}, {340, 200, 0.8}},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errBuf.Reset()
	delJSON := `[{"op_id":"ag-del","kind":"ink.delete_stroke","stroke_id":"aabbccddeeff0011"}]`
	if code := boardCommand(context.Background(), []string{"write-board", "--page", writeResp.PageID, "--ops", "-"}, strings.NewReader(delJSON), &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit when agent deletes human ink")
	}
	if !strings.Contains(errBuf.String(), "forbidden") {
		t.Fatalf("expected forbidden message, got: %s", errBuf.String())
	}

	// End-to-end MCP stdio check through offline local-first fallback.
	mcpIn := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"board_read","arguments":{"include_image":true}}}` + "\n"
	out.Reset()
	errBuf.Reset()
	if code := boardMCPCommand(context.Background(), nil, strings.NewReader(mcpIn), &out, &errBuf); code != 0 {
		t.Fatalf("board-mcp exit %d: %s", code, errBuf.String())
	}
	var mcpResp struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type     string `json:"type"`
				Text     string `json:"text"`
				MimeType string `json:"mimeType"`
				Data     string `json:"data"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &mcpResp); err != nil {
		t.Fatalf("parse board-mcp response: %v (%s)", err, out.String())
	}
	if mcpResp.Result.IsError || len(mcpResp.Result.Content) != 2 {
		t.Fatalf("expected text+image without error, got %+v", mcpResp.Result)
	}
	if !strings.Contains(mcpResp.Result.Content[0].Text, "10000001") {
		t.Fatalf("board-mcp read missing hit node: %s", mcpResp.Result.Content[0].Text)
	}
	if mcpResp.Result.Content[1].Type != "image" || len(mcpResp.Result.Content[1].Data) == 0 {
		t.Fatalf("board-mcp read missing image block")
	}
}
