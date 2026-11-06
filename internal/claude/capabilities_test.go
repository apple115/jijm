package claude

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"
)

type capabilityPipe struct{ bytes.Buffer }

func (*capabilityPipe) Close() error { return nil }

func TestManagedCapabilityControlWire(t *testing.T) {
	pipe := &capabilityPipe{}
	s := &Session{stdin: pipe}
	servers := map[string]MCPServerConfig{"docs": {Type: "http", URL: "https://fixture.invalid/mcp"}}
	for _, call := range []func() error{
		s.RefreshCapabilities,
		func() error { return s.SetMCPServers(servers, 7) },
		func() error { return s.ReconnectMCP("docs", 8) },
		func() error { return s.MCPStatus(9) },
		func() error { return s.SetMCPServers(map[string]MCPServerConfig{}, 10) },
	} {
		if err := call(); err != nil {
			t.Fatal(err)
		}
	}
	decoder := json.NewDecoder(strings.NewReader(pipe.String()))
	var got []command
	for {
		var c command
		err := decoder.Decode(&c)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, c)
	}
	if len(got) != 5 || got[0].Type != "refresh_capabilities" || got[1].MCPServers["docs"].URL != servers["docs"].URL || got[1].RequestID != 7 || got[2].Server != "docs" || got[3].Type != "mcp_status" || len(got[4].MCPServers) != 0 {
		t.Fatalf("controls %+v", got)
	}
	var status Message
	if err := json.Unmarshal([]byte(`{"type":"mcp_status","request_id":7,"servers":[{"name":"docs","status":"connected","tool_count":0},{"name":"auth","status":"needs-auth","tool_count":null}],"errors":["fixture failed"]}`), &status); err != nil {
		t.Fatal(err)
	}
	if status.Servers[0].ToolCount == nil || *status.Servers[0].ToolCount != 0 || status.Servers[1].ToolCount != nil || status.Errors[0] != "fixture failed" {
		t.Fatalf("status %+v", status)
	}
}
