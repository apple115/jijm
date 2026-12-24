package hc

import (
	"context"
	"encoding/base64"
	"fmt"
	"jijm/internal/model"
)

// MethodMachineExec runs one program without a terminal.
const MethodMachineExec = "machine.exec"

// ExecSpec and ExecResult are defined in internal/model; aliased here.
type ExecSpec = model.ExecSpec

type ExecResult = model.ExecResult

// execParams is the by-name params object of machine.exec (hc schema).
type execParams struct {
	Argv    []string          `json:"argv,omitempty"`
	Cwd     string            `json:"cwd,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Input   string            `json:"input,omitempty"`
	Line    string            `json:"line,omitempty"`
	On      string            `json:"on,omitempty"`
	Timeout float64           `json:"timeout,omitempty"`
}

// execWireResult matches ExecResult on the wire. stdout and stderr are
// base64 there.
type execWireResult struct {
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	Code      *int32 `json:"code"`
	Signal    *int32 `json:"signal"`
	TimedOut  bool   `json:"timed_out"`
	Truncated bool   `json:"truncated"`
	MS        uint64 `json:"ms"`
}

// Exec runs one program here or on a machine and returns exactly what it
// wrote. A nonzero exit, a timeout and truncated output are results; only
// transport, RPC and malformed-output failures are errors.
func (c *Client) Exec(ctx context.Context, spec ExecSpec) (ExecResult, error) {
	params := execParams{
		Argv: spec.Argv,
		Cwd:  spec.Cwd,
		Env:  spec.Env,
		Line: spec.Line,
		On:   spec.On,
	}
	if len(spec.Input) > 0 {
		params.Input = base64.StdEncoding.EncodeToString(spec.Input)
	}
	// Timeout is a double in seconds; zero or negative keeps hc's default.
	if spec.Timeout > 0 {
		params.Timeout = spec.Timeout.Seconds()
	}

	var wire execWireResult
	if err := c.call(ctx, MethodMachineExec, params, &wire); err != nil {
		return ExecResult{}, err
	}
	stdout, err := base64.StdEncoding.DecodeString(wire.Stdout)
	if err != nil {
		return ExecResult{}, fmt.Errorf("hc: decode machine.exec stdout: %w", err)
	}
	stderr, err := base64.StdEncoding.DecodeString(wire.Stderr)
	if err != nil {
		return ExecResult{}, fmt.Errorf("hc: decode machine.exec stderr: %w", err)
	}
	return ExecResult{
		Stdout:    string(stdout),
		Stderr:    string(stderr),
		Code:      wire.Code,
		Signal:    wire.Signal,
		TimedOut:  wire.TimedOut,
		Truncated: wire.Truncated,
		MS:        wire.MS,
	}, nil
}
