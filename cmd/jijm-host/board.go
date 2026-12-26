package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/board"
	"jijm/internal/core"
	"jijm/internal/remote"
)

var _ core.BoardBackend = (*hostRuntime)(nil)

func (r *hostRuntime) BoardGet(chatID string, sinceRevision uint64) (board.GetResult, error) {
	if r.boards == nil {
		return board.GetResult{}, errors.New("board store unavailable")
	}
	return r.boards.Get(chatID, sinceRevision)
}

func (r *hostRuntime) BoardApply(chatID string, actor board.Actor, ops []board.BoardOp) (board.ApplyResult, error) {
	if r.boards == nil {
		return board.ApplyResult{}, errors.New("board store unavailable")
	}
	return r.boards.Apply(chatID, actor, ops)
}

func (r *hostRuntime) BoardRender(chatID, pageID string) (board.RenderResult, error) {
	if r.boards == nil {
		return board.RenderResult{}, errors.New("board store unavailable")
	}
	return r.boards.Render(chatID, pageID)
}

func (r *hostRuntime) BoardDefaultChatID() (string, error) {
	if id := strings.TrimSpace(r.settings.ActiveChat); id != "" {
		return id, nil
	}
	if r.ChatRuntime != nil {
		chats := r.ChatRuntime.ChatDocList()
		if len(chats) > 0 {
			best := chats[0]
			for _, c := range chats[1:] {
				if c.Updated > best.Updated {
					best = c
				}
			}
			if best.ID != "" {
				return best.ID, nil
			}
		}
	}
	return "", fmt.Errorf("%w: no active chat found", board.ErrNotFound)
}

func (r *hostRuntime) DeleteChatDoc(chatID string) error {
	err := r.ChatRuntime.DeleteChatDoc(chatID)
	if err == nil && r.boards != nil {
		_ = r.boards.Delete(chatID)
	}
	return err
}

// hybridBoardClient is local-first: it connects to the live host Unix socket
// when available (so host serializes writes and pushes board.ops live), and
// falls back to local disk when offline or running without a live host.
type hybridBoardClient struct {
	socketPath string
	store      *board.Store
	settings   string
}

func newHybridBoardClient() *hybridBoardClient {
	socket := strings.TrimSpace(os.Getenv("JIJM_BOARD_SOCKET"))
	if socket == "" {
		socket = core.LocalSocketPath()
	}
	docsDir := core.LocalDocsDir()
	var store *board.Store
	if docsDir != "" {
		store = board.OpenStore(docsDir, filepath.Join(docsDir, "cache"))
	}
	return &hybridBoardClient{
		socketPath: socket,
		store:      store,
		settings:   core.SettingsPath(),
	}
}

func (c *hybridBoardClient) withRemote(ctx context.Context, fn func(context.Context, core.PairedClient) error) bool {
	if c.socketPath == "" {
		return false
	}
	if _, err := os.Stat(c.socketPath); err != nil {
		return false
	}
	dctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	tr := remote.NewLocalTransport(c.socketPath)
	defer tr.Close()
	cli, err := tr.OpenClient(dctx, remote.ClientConfig{
		DeviceID:   "board-cli",
		DeviceName: "jijm board",
	})
	if err != nil {
		return false
	}
	defer cli.Close()
	return fn(dctx, cli) == nil
}

func (c *hybridBoardClient) DefaultChatID(ctx context.Context) (string, error) {
	var chatID string
	ok := c.withRemote(ctx, func(rctx context.Context, cli core.PairedClient) error {
		var out map[string]string
		if err := cli.Call(rctx, "board.default_chat", nil, &out); err != nil {
			return err
		}
		chatID = strings.TrimSpace(out["chat_id"])
		return nil
	})
	if ok && chatID != "" {
		return chatID, nil
	}
	if raw, err := os.ReadFile(c.settings); err == nil {
		var s runtimeSettings
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s.ActiveChat) != "" {
			return strings.TrimSpace(s.ActiveChat), nil
		}
	}
	return "", fmt.Errorf("%w: no active chat found (pass --chat or set JIJM_CHAT_ID)", board.ErrNotFound)
}

func (c *hybridBoardClient) Get(ctx context.Context, chatID string, sinceRevision uint64) (board.GetResult, error) {
	var res board.GetResult
	var rpcErr error
	used := c.withRemote(ctx, func(rctx context.Context, cli core.PairedClient) error {
		rpcErr = cli.Call(rctx, "board.get", map[string]any{
			"chat_id":        chatID,
			"since_revision": sinceRevision,
		}, &res)
		return nil
	})
	if used {
		return res, rpcErr
	}
	if c.store == nil {
		return board.GetResult{}, errors.New("board host unreachable and local docs dir unavailable")
	}
	return c.store.Get(chatID, sinceRevision)
}

func (c *hybridBoardClient) Apply(ctx context.Context, chatID string, ops []board.BoardOp) (board.ApplyResult, error) {
	var res board.ApplyResult
	var rpcErr error
	used := c.withRemote(ctx, func(rctx context.Context, cli core.PairedClient) error {
		rpcErr = cli.Call(rctx, "board.apply", map[string]any{
			"chat_id": chatID,
			"actor":   board.ActorAgent,
			"ops":     ops,
		}, &res)
		return nil
	})
	if used {
		return res, rpcErr
	}
	if c.store == nil {
		return board.ApplyResult{}, errors.New("board host unreachable and local docs dir unavailable")
	}
	return c.store.Apply(chatID, board.ActorAgent, ops)
}

func (c *hybridBoardClient) Render(ctx context.Context, chatID, pageID string) (board.RenderResult, error) {
	var res board.RenderResult
	var rpcErr error
	used := c.withRemote(ctx, func(rctx context.Context, cli core.PairedClient) error {
		rpcErr = cli.Call(rctx, "board.render", map[string]any{
			"chat_id": chatID,
			"page_id": pageID,
		}, &res)
		return nil
	})
	if used {
		return res, rpcErr
	}
	if c.store == nil {
		return board.RenderResult{}, errors.New("board host unreachable and local docs dir unavailable")
	}
	return c.store.Render(chatID, pageID)
}

func boardMCPCommand(ctx context.Context, _ []string, stdin io.Reader, stdout, stderr io.Writer) int {
	client := newHybridBoardClient()
	if err := board.ServeMCP(ctx, stdin, stdout, func(cctx context.Context, call board.ToolCall) (board.ToolOutput, error) {
		return board.DispatchTool(cctx, client, call)
	}); err != nil {
		fmt.Fprintln(stderr, "jijm-host board-mcp:", err)
		return 1
	}
	return 0
}

func boardCommand(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: jijm-host board <list|read|write-doc|write-board|comment|render> [--chat ID] [--page ID] [--title T] [--ops FILE|-] [--no-image] [--json]")
		return 2
	}
	sub, rest := args[0], args[1:]
	fs := flag.NewFlagSet("board "+sub, flag.ContinueOnError)
	fs.SetOutput(stderr)
	chatID := fs.String("chat", "", "chat id (defaults to $JIJM_CHAT_ID or active chat)")
	pageID := fs.String("page", "", "page id")
	title := fs.String("title", "", "page title when creating")
	opsPath := fs.String("ops", "", "JSON ops file path or - for stdin")
	noImage := fs.Bool("no-image", false, "skip PNG rendering on read")
	action := fs.String("action", "", "comment action: reply|resolve|reopen|settle_ask")
	commentID := fs.String("comment", "", "comment thread id")
	blockID := fs.String("block", "", "doc block id (for settle_ask)")
	text := fs.String("text", "", "comment reply or ask settle note")
	_ = fs.Bool("json", true, "emit JSON output")
	if err := fs.Parse(rest); err != nil {
		return 2
	}

	client := newHybridBoardClient()
	var toolName string
	payload := map[string]any{}
	if *chatID != "" {
		payload["chat_id"] = *chatID
	}
	if *pageID != "" {
		payload["page_id"] = *pageID
	}

	switch sub {
	case "list":
		toolName = "board_list"
	case "read":
		toolName = "board_read"
		payload["include_image"] = !*noImage
	case "write-doc", "write-board":
		if sub == "write-doc" {
			toolName = "board_write_doc"
		} else {
			toolName = "board_write_board"
		}
		if *title != "" {
			payload["title"] = *title
		}
		rawOps, err := readOpsInput(*opsPath, stdin)
		if err != nil {
			fmt.Fprintln(stderr, "jijm-host board:", err)
			return 1
		}
		var ops []json.RawMessage
		if err := json.Unmarshal(rawOps, &ops); err != nil {
			fmt.Fprintln(stderr, "jijm-host board: invalid ops JSON:", err)
			return 1
		}
		payload["ops"] = ops
	case "comment":
		toolName = "board_comment"
		payload["action"] = *action
		if *commentID != "" {
			payload["comment_id"] = *commentID
		}
		if *blockID != "" {
			payload["block_id"] = *blockID
		}
		if *text != "" {
			payload["text"] = *text
		}
	case "render":
		toolName = "board_render"
	default:
		fmt.Fprintf(stderr, "jijm-host board: unknown subcommand %q\n", sub)
		return 2
	}

	rawArgs, _ := json.Marshal(payload)
	out, err := board.DispatchTool(ctx, client, board.ToolCall{Name: toolName, Arguments: rawArgs})
	if err != nil {
		fmt.Fprintln(stderr, "jijm-host board:", err)
		return 1
	}
	fmt.Fprintln(stdout, out.Text)
	return 0
}

func readOpsInput(path string, stdin io.Reader) ([]byte, error) {
	if path == "" || path == "-" {
		return io.ReadAll(stdin)
	}
	return os.ReadFile(path)
}
