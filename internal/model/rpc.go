package model

import (
	"encoding/json"
	"fmt"
)

// RPCError is a JSON-RPC error returned by hc. It lives in the domain
// model (not the hc client) because every layer that speaks JSON-RPC --
// the local store's not-found replies included -- must construct and
// inspect it without depending on the hc transport package. hc aliases
// it as hc.RPCError so existing callers keep compiling.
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
