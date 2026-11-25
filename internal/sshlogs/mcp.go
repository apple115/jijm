package sshlogs

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

const MCPCommand = "ssh-logs-mcp"

type ToolCall struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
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

var logTools = []toolDefinition{
	{"list_sources", "List SSH servers, Docker access policies, and approved log sources granted to this project.", json.RawMessage(`{"type":"object","additionalProperties":false}`)},
	{"query_logs", "Read recent logs from an approved file or systemd source. Use tail [-n N] SOURCE, optionally followed by | grep -F 'literal'.", json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"},"query":{"type":"string"}},"required":["target","query"],"additionalProperties":false}`)},
	{"docker_ps", "List Docker containers (docker ps -a) on an approved SSH server.", json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"}},"required":["target"],"additionalProperties":false}`)},
	{"docker_logs", "Read recent logs (docker logs --tail N) from an approved Docker container on an SSH server. Supports since/until (duration like 10m/24h or RFC3339 timestamp), literal contains filter, and pagination via offset (skip newest N matching lines; check has_more/next_offset). ANSI color codes and blank lines are stripped automatically.", json.RawMessage(`{"type":"object","properties":{"target":{"type":"string"},"container":{"type":"string"},"lines":{"type":"integer","minimum":1},"offset":{"type":"integer","minimum":0},"since":{"type":"string"},"until":{"type":"string"},"contains":{"type":"string"}},"required":["target","container"],"additionalProperties":false}`)},
}

// ServeMCP exposes a small stdio MCP adapter. The host makes all authorization
// decisions and supplies the result text over the session-bound bridge.
func ServeMCP(ctx context.Context, input io.Reader, output io.Writer, call func(context.Context, ToolCall) (string, error)) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 4096), 64<<10)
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
			response["result"] = map[string]any{"protocolVersion": version, "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]string{"name": "jijm_ssh", "version": "1.0.0"}}
		case "ping":
			response["result"] = map[string]any{}
		case "tools/list":
			response["result"] = map[string]any{"tools": logTools}
		case "tools/call":
			var tool ToolCall
			if err := json.Unmarshal(request.Params, &tool); err != nil {
				response = rpcError(request.ID, -32602, "invalid tool arguments")
				break
			}
			value, err := call(ctx, tool)
			if err != nil {
				value = err.Error()
			}
			response["result"] = map[string]any{"isError": err != nil, "content": []map[string]string{{"type": "text", "text": value}}}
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

func BridgeCall(client *http.Client, url, token string) func(context.Context, ToolCall) (string, error) {
	return func(ctx context.Context, tool ToolCall) (string, error) {
		payload, err := json.Marshal(tool)
		if err != nil {
			return "", err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		res, err := client.Do(req)
		if err != nil {
			return "", errors.New("SSH log host is unavailable")
		}
		defer res.Body.Close()
		value, err := io.ReadAll(io.LimitReader(res.Body, 512<<10))
		if err != nil {
			return "", err
		}
		if res.StatusCode != http.StatusOK {
			return "", fmt.Errorf("%s", value)
		}
		return string(value), nil
	}
}

// RunCommand serves the CLI-launched stdio subprocess without opening the GUI.
func RunCommand(ctx context.Context, args []string, input io.Reader, output io.Writer) error {
	if len(args) != 1 {
		return errors.New("missing SSH log host endpoint")
	}
	endpoint, err := url.Parse(args[0])
	token := os.Getenv("JIJM_SSH_LOGS_SESSION")
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" || endpoint.Port() == "" || endpoint.User != nil || len(token) != 64 {
		return errors.New("invalid SSH log host endpoint")
	}
	client := &http.Client{
		Timeout:       20 * time.Second,
		Transport:     &http.Transport{},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	return ServeMCP(ctx, input, output, BridgeCall(client, endpoint.String(), token))
}
