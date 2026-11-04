package hc

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// The hc methods this milestone calls (docs/architecture.md 7.1).
const (
	MethodTerminalList      = "terminal.list"
	MethodTerminalGet       = "terminal.get"
	MethodTerminalRead      = "terminal.read"
	MethodTerminalSend      = "terminal.send"
	MethodTerminalKeys      = "terminal.keys"
	MethodTerminalInterrupt = "terminal.interrupt"
	MethodTerminalRun       = "terminal.run"
	MethodTerminalKill      = "terminal.kill"
	MethodTerminalRm        = "terminal.rm"
	MethodMachineList       = "machine.list"
	MethodEventsSubscribe   = "events.subscribe"
)

// wireRequest is one JSON-RPC 2.0 request, one line on stdio.
type wireRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      uint64 `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

// wireResponse holds a response (ID set) or a notification (Method set).
type wireResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *uint64         `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is a JSON-RPC error returned by hc.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "hc: rpc error"
	}
	if e.Code == 0 {
		return "hc: " + e.Message
	}
	return fmt.Sprintf("hc: %s (code %d)", e.Message, e.Code)
}

// decodeTerminals accepts both shapes hc may use for a terminal list: an
// object with terminals and seq (the events.subscribe snapshot) or a bare
// array. Keeping both readers here makes the shape a single contract when
// hc is available to verify against.
func decodeTerminals(raw json.RawMessage) ([]Terminal, uint64, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, 0, nil
	}
	switch raw[0] {
	case '[':
		var terminals []Terminal
		if err := json.Unmarshal(raw, &terminals); err != nil {
			return nil, 0, fmt.Errorf("hc: decode terminals: %w", err)
		}
		return terminals, 0, nil
	case '{':
		var result struct {
			Seq       uint64     `json:"seq"`
			Terminals []Terminal `json:"terminals"`
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return nil, 0, fmt.Errorf("hc: decode terminals: %w", err)
		}
		return result.Terminals, result.Seq, nil
	default:
		return nil, 0, fmt.Errorf("hc: decode terminals: unexpected JSON %q", raw[0])
	}
}

func decodeSnapshot(raw json.RawMessage) (Snapshot, error) {
	terminals, seq, err := decodeTerminals(raw)
	if err != nil {
		return Snapshot{}, err
	}
	return Snapshot{Seq: seq, Terminals: terminals}, nil
}

// eventParams is the params of a "event" notification.
type eventParams struct {
	Seq      uint64          `json:"seq"`
	Type     string          `json:"type"`
	Terminal string          `json:"terminal"`
	Data     json.RawMessage `json:"data"`
}
