package hc

import (
	"encoding/json"
	"strings"
	"testing"
)

const terminalJSON = `{
	"address": "t7",
	"name": "fix-auth",
	"state": "live",
	"status": {"state": "working", "progress": 40},
	"turn": 2,
	"title": "fix-auth",
	"labels": {"jijm.run": "0123456789abcdef", "jijm.kind": "claude"},
	"parent": null,
	"cwd": "/srv/app",
	"foreground": {"cmd": "claude"},
	"created_ms": 1700000000000,
	"finished_ms": null,
	"exit_code": null,
	"reason": null,
	"reported": true
}`

func TestDecodeTerminalListObject(t *testing.T) {
	raw := json.RawMessage(`{"seq": 42, "terminals": [` + terminalJSON + `]}`)
	terminals, seq, err := decodeTerminals(raw)
	if err != nil {
		t.Fatal(err)
	}
	if seq != 42 || len(terminals) != 1 {
		t.Fatalf("seq=%d terminals=%d", seq, len(terminals))
	}
	term := terminals[0]
	if term.Address != "t7" || term.Turn != 2 || term.Labels["jijm.run"] != "0123456789abcdef" {
		t.Fatalf("decoded %+v", term)
	}
	if term.Status == nil || term.Status.State != "working" || term.Status.Progress == nil || *term.Status.Progress != 40 {
		t.Fatalf("status %+v", term.Status)
	}
	if term.CreatedMS != 1700000000000 || !term.Reported {
		t.Fatalf("created=%d reported=%v", term.CreatedMS, term.Reported)
	}
	if string(term.Foreground) != `{"cmd": "claude"}` {
		t.Fatalf("foreground %s", term.Foreground)
	}
}

func TestDecodeTerminalListArray(t *testing.T) {
	raw := json.RawMessage(`[` + terminalJSON + `]`)
	terminals, seq, err := decodeTerminals(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(terminals) != 1 || terminals[0].Address != "t7" {
		t.Fatalf("terminals %+v", terminals)
	}
	if seq != 0 {
		t.Fatalf("seq %d", seq)
	}
}

func TestDecodeTerminalListEmpty(t *testing.T) {
	for _, raw := range []string{"", "null", `{"terminals": []}`} {
		terminals, _, err := decodeTerminals(json.RawMessage(raw))
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if len(terminals) != 0 {
			t.Fatalf("%q: %+v", raw, terminals)
		}
	}
}

func TestDecodeSnapshot(t *testing.T) {
	snap, err := decodeSnapshot(json.RawMessage(`{"seq": 7, "terminals": [` + terminalJSON + `]}`))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Seq != 7 || len(snap.Terminals) != 1 || snap.Reconnected {
		t.Fatalf("snapshot %+v", snap)
	}
}

func TestRPCError(t *testing.T) {
	err := &RPCError{Code: -32601, Message: "method not found"}
	if got := err.Error(); !strings.Contains(got, "method not found") || !strings.Contains(got, "-32601") {
		t.Fatalf("error %q", got)
	}
}

func TestStateFromSkipsEmptyAddress(t *testing.T) {
	s := StateFrom(1, []Terminal{{Address: ""}, {Address: "t7"}})
	if len(s.Terminals) != 1 || s.Terminals["t7"].Address != "t7" {
		t.Fatalf("state %+v", s.Terminals)
	}
}
