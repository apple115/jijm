package board

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
)

const MCPCommand = "board-mcp"

type ToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ToolOutput struct {
	Text      string
	ImagePNG  []byte
	ImageMime string
}

type toolRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

var boardTools = []toolDefinition{
	{
		Name:        "board_list",
		Description: "List all paper pages (doc and board tabs) for a chat, with revision, stroke counts, open ask counts, and open comment counts.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"}},"additionalProperties":false}`),
	},
	{
		Name:        "board_read",
		Description: "Read a paper page as structured JSON (blocks/nodes/edges, ask answers, open comments, and spatial stroke clusters with hit targets) plus a rendered composite PNG image by default.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"},"page_id":{"type":"string"},"include_image":{"type":"boolean"}},"additionalProperties":false}`),
	},
	{
		Name:        "board_write_doc",
		Description: "Create a doc page or apply incremental doc.upsert_block / doc.delete_block ops as agent. Cannot delete human ink or overwrite human ask answers.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"},"page_id":{"type":"string"},"title":{"type":"string"},"ops":{"type":"array","items":{"type":"object"}}},"required":["ops"],"additionalProperties":false}`),
	},
	{
		Name:        "board_write_board",
		Description: "Create a board page or apply incremental node/edge/agent-callout ops as agent. Cannot delete human ink.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"},"page_id":{"type":"string"},"title":{"type":"string"},"ops":{"type":"array","items":{"type":"object"}}},"required":["ops"],"additionalProperties":false}`),
	},
	{
		Name:        "board_comment",
		Description: "Reply to or resolve a comment thread, or settle an ask decision with a note.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"},"page_id":{"type":"string"},"action":{"type":"string","enum":["reply","resolve","reopen","settle_ask"]},"comment_id":{"type":"string"},"block_id":{"type":"string"},"text":{"type":"string"}},"required":["page_id","action"],"additionalProperties":false}`),
	},
	{
		Name:        "board_render",
		Description: "Render a paper page to a cached composite PNG and return its local path and dimensions.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"chat_id":{"type":"string"},"page_id":{"type":"string"}},"required":["page_id"],"additionalProperties":false}`),
	},
}

func ServeMCP(ctx context.Context, input io.Reader, output io.Writer, call func(context.Context, ToolCall) (ToolOutput, error)) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 8<<20)
	encoder := json.NewEncoder(output)
	for scanner.Scan() {
		if err := ctx.Err(); err != nil {
			return err
		}
		var request toolRequest
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			if err := encoder.Encode(rpcError(json.RawMessage("null"), -32700, "parse error")); err != nil {
				return err
			}
			continue
		}
		if len(request.ID) == 0 {
			continue
		}
		response := map[string]any{"jsonrpc": "2.0", "id": request.ID}
		switch request.Method {
		case "initialize":
			var params struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(request.Params, &params)
			version := "2025-03-26"
			switch params.ProtocolVersion {
			case "2024-11-05", "2025-03-26", "2025-06-18", "2025-11-25":
				version = params.ProtocolVersion
			}
			response["result"] = map[string]any{
				"protocolVersion": version,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]string{"name": "jijm_board", "version": "1.0.0"},
			}
		case "ping":
			response["result"] = map[string]any{}
		case "tools/list":
			response["result"] = map[string]any{"tools": boardTools}
		case "tools/call":
			var tool ToolCall
			if err := json.Unmarshal(request.Params, &tool); err != nil {
				response = rpcError(request.ID, -32602, "invalid tool arguments")
				break
			}
			out, err := call(ctx, tool)
			if err != nil {
				response["result"] = map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
				}
				break
			}
			content := []map[string]any{{"type": "text", "text": out.Text}}
			if len(out.ImagePNG) > 0 {
				mime := out.ImageMime
				if mime == "" {
					mime = "image/png"
				}
				content = append(content, map[string]any{
					"type":     "image",
					"mimeType": mime,
					"data":     base64.StdEncoding.EncodeToString(out.ImagePNG),
				})
			}
			response["result"] = map[string]any{"isError": false, "content": content}
		default:
			response = rpcError(request.ID, -32601, "method not found")
		}
		if err := encoder.Encode(response); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func rpcError(id json.RawMessage, code int, message string) map[string]any {
	return map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}}
}

// Client is the minimal transport interface shared by board CLI and board-mcp.
type Client interface {
	DefaultChatID(ctx context.Context) (string, error)
	Get(ctx context.Context, chatID string, sinceRevision uint64) (GetResult, error)
	Apply(ctx context.Context, chatID string, ops []BoardOp) (ApplyResult, error)
	Render(ctx context.Context, chatID, pageID string) (RenderResult, error)
}

func DispatchTool(ctx context.Context, client Client, tool ToolCall) (ToolOutput, error) {
	if client == nil {
		return ToolOutput{}, errors.New("board client unavailable")
	}
	resolveChat := func(explicit string) (string, error) {
		chatID := strings.TrimSpace(explicit)
		if chatID == "" {
			chatID = strings.TrimSpace(os.Getenv("JIJM_CHAT_ID"))
		}
		if chatID == "" {
			var err error
			chatID, err = client.DefaultChatID(ctx)
			if err != nil {
				return "", fmt.Errorf("chat_id not specified and fallback failed: %w", err)
			}
		}
		if !ValidChatID(chatID) {
			return "", fmt.Errorf("%w: invalid chat_id %q", ErrInvalid, chatID)
		}
		return chatID, nil
	}

	switch tool.Name {
	case "board_list":
		var args struct {
			ChatID string `json:"chat_id"`
		}
		if len(tool.Arguments) > 0 {
			if err := json.Unmarshal(tool.Arguments, &args); err != nil {
				return ToolOutput{}, err
			}
		}
		chatID, err := resolveChat(args.ChatID)
		if err != nil {
			return ToolOutput{}, err
		}
		got, err := client.Get(ctx, chatID, 0)
		if err != nil {
			return ToolOutput{}, err
		}
		payload := map[string]any{
			"chat_id":        chatID,
			"revision":       got.Revision,
			"active_page_id": "",
			"pages":          []PageSummary{},
		}
		if got.Deck != nil {
			payload["active_page_id"] = got.Deck.ActivePageID
			payload["pages"] = SummarizePages(*got.Deck)
		}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		return ToolOutput{Text: string(raw)}, nil

	case "board_read":
		var args struct {
			ChatID       string `json:"chat_id"`
			PageID       string `json:"page_id"`
			IncludeImage *bool  `json:"include_image"`
		}
		if len(tool.Arguments) > 0 {
			if err := json.Unmarshal(tool.Arguments, &args); err != nil {
				return ToolOutput{}, err
			}
		}
		chatID, err := resolveChat(args.ChatID)
		if err != nil {
			return ToolOutput{}, err
		}
		got, err := client.Get(ctx, chatID, 0)
		if err != nil {
			return ToolOutput{}, err
		}
		if got.Deck == nil || len(got.Deck.Pages) == 0 {
			raw, _ := json.MarshalIndent(map[string]any{"chat_id": chatID, "revision": got.Revision, "pages": []PageSummary{}}, "", "  ")
			return ToolOutput{Text: string(raw)}, nil
		}
		pageID := strings.TrimSpace(args.PageID)
		if pageID == "" {
			pageID = got.Deck.ActivePageID
		}
		if pageID == "" {
			pageID = got.Deck.Pages[0].ID
		}
		_, page := findPage(got.Deck, pageID)
		if page == nil {
			return ToolOutput{}, fmt.Errorf("%w: page %s", ErrNotFound, pageID)
		}
		spatial := AnalyzeSpatial(page)
		includeImg := true
		if args.IncludeImage != nil {
			includeImg = *args.IncludeImage
		}
		var pngBytes []byte
		var renderPath string
		if includeImg {
			rr, err := client.Render(ctx, chatID, page.ID)
			if err == nil {
				renderPath = rr.Path
				if data, readErr := os.ReadFile(rr.Path); readErr == nil {
					pngBytes = data
				}
			}
		}
		payload := map[string]any{
			"chat_id":     chatID,
			"revision":    got.Revision,
			"page":        page,
			"spatial":     spatial,
			"render_path": renderPath,
		}
		raw, _ := json.MarshalIndent(payload, "", "  ")
		return ToolOutput{Text: string(raw), ImagePNG: pngBytes, ImageMime: "image/png"}, nil

	case "board_write_doc", "board_write_board":
		wantKind := PageDoc
		if tool.Name == "board_write_board" {
			wantKind = PageBoard
		}
		var args struct {
			ChatID string    `json:"chat_id"`
			PageID string    `json:"page_id"`
			Title  string    `json:"title"`
			Ops    []BoardOp `json:"ops"`
		}
		if err := json.Unmarshal(tool.Arguments, &args); err != nil {
			return ToolOutput{}, err
		}
		chatID, err := resolveChat(args.ChatID)
		if err != nil {
			return ToolOutput{}, err
		}
		pageID := strings.TrimSpace(args.PageID)
		ops := make([]BoardOp, 0, len(args.Ops)+1)
		if pageID == "" {
			pageID = NewID(4)
			ops = append(ops, BoardOp{
				OpID:     "auto-" + NewID(6),
				Kind:     OpPageCreate,
				PageID:   pageID,
				PageKind: wantKind,
				Title:    args.Title,
			})
		}
		for _, op := range args.Ops {
			if op.OpID == "" {
				op.OpID = "mcp-" + NewID(6)
			}
			if op.PageID == "" {
				op.PageID = pageID
			}
			ops = append(ops, op)
		}
		res, err := client.Apply(ctx, chatID, ops)
		if err != nil {
			return ToolOutput{}, err
		}
		raw, _ := json.MarshalIndent(map[string]any{
			"chat_id":        chatID,
			"page_id":        pageID,
			"revision":       res.Revision,
			"applied_op_ids": res.AppliedOpIDs,
			"deduped_op_ids": res.DedupedOpIDs,
		}, "", "  ")
		return ToolOutput{Text: string(raw)}, nil

	case "board_comment":
		var args struct {
			ChatID    string `json:"chat_id"`
			PageID    string `json:"page_id"`
			Action    string `json:"action"`
			CommentID string `json:"comment_id"`
			BlockID   string `json:"block_id"`
			Text      string `json:"text"`
		}
		if err := json.Unmarshal(tool.Arguments, &args); err != nil {
			return ToolOutput{}, err
		}
		chatID, err := resolveChat(args.ChatID)
		if err != nil {
			return ToolOutput{}, err
		}
		var op BoardOp
		op.OpID = "mcp-" + NewID(6)
		op.PageID = args.PageID
		switch args.Action {
		case "reply":
			op.Kind = OpCommentReply
			op.CommentID = args.CommentID
			op.CommentMessage = &CommentMessage{Text: args.Text}
		case "resolve":
			op.Kind = OpCommentResolve
			op.CommentID = args.CommentID
			op.CommentStatus = CommentResolved
		case "reopen":
			op.Kind = OpCommentResolve
			op.CommentID = args.CommentID
			op.CommentStatus = CommentOpen
		case "settle_ask":
			op.Kind = OpDocAnswerAsk
			op.BlockID = args.BlockID
			op.AskNote = args.Text
			op.AskState = AskSettled
		default:
			return ToolOutput{}, fmt.Errorf("%w: unknown comment action %q", ErrInvalid, args.Action)
		}
		res, err := client.Apply(ctx, chatID, []BoardOp{op})
		if err != nil {
			return ToolOutput{}, err
		}
		raw, _ := json.MarshalIndent(res, "", "  ")
		return ToolOutput{Text: string(raw)}, nil

	case "board_render":
		var args struct {
			ChatID string `json:"chat_id"`
			PageID string `json:"page_id"`
		}
		if err := json.Unmarshal(tool.Arguments, &args); err != nil {
			return ToolOutput{}, err
		}
		chatID, err := resolveChat(args.ChatID)
		if err != nil {
			return ToolOutput{}, err
		}
		rr, err := client.Render(ctx, chatID, args.PageID)
		if err != nil {
			return ToolOutput{}, err
		}
		raw, _ := json.MarshalIndent(rr, "", "  ")
		return ToolOutput{Text: string(raw)}, nil

	default:
		return ToolOutput{}, fmt.Errorf("%w: unknown tool %q", ErrInvalid, tool.Name)
	}
}
