package model

import (
	"encoding/json"
	"fmt"
)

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
