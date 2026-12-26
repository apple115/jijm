package iui

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/MoeForge/moejs"
)

//go:embed reconciler.js
var reconcilerSource string

const (
	defaultMemoryLimit = 8 << 20
	defaultEvalTimeout = 50 * time.Millisecond
	maxDecodeBytes     = 512 << 10
	maxDecodeNodes     = 4096
)

var (
	reconcilerOnce   sync.Once
	reconcilerScript *moejs.Script
	reconcilerErr    error
)

func loadReconcilerScript() (*moejs.Script, error) {
	reconcilerOnce.Do(func() {
		reconcilerScript, reconcilerErr = moejs.CompileScript("reconciler.js", reconcilerSource)
	})
	return reconcilerScript, reconcilerErr
}

type jsResult struct {
	OK        bool           `json:"ok"`
	Error     string         `json:"error,omitempty"`
	Tree      *VNode         `json:"tree,omitempty"`
	Intervals []IntervalSpec `json:"intervals,omitempty"`
	Actions   []Action       `json:"actions,omitempty"`
	Dirty     bool           `json:"dirty,omitempty"`
}

type Instance struct {
	rt       *moejs.Runtime
	ctrl     moejs.Value
	mount    moejs.Value
	dispatch moejs.Value
	tick     moejs.Value
	reset    moejs.Value
	unroot   func()

	timeout       time.Duration
	memoryLimit   int64
	lastHash      [sha256.Size]byte
	hasHash       bool
	lastStreaming bool
	snap          Snapshot
}

func NewInstance() (*Instance, error) {
	return newInstanceWithLimits(defaultMemoryLimit, defaultEvalTimeout)
}

func newInstanceWithLimits(memoryLimit int64, timeout time.Duration) (*Instance, error) {
	if memoryLimit <= 0 {
		memoryLimit = defaultMemoryLimit
	}
	if timeout <= 0 {
		timeout = defaultEvalTimeout
	}
	rec, err := loadReconcilerScript()
	if err != nil {
		return nil, fmt.Errorf("compile reconciler: %w", err)
	}
	rt := moejs.NewRuntime(moejs.Options{
		DisableDynamicCode: true,
		MemoryLimit:        memoryLimit,
		MutableIntrinsics:  false,
	})
	inst := &Instance{
		rt:          rt,
		timeout:     timeout,
		memoryLimit: memoryLimit,
	}
	err = inst.runWithTimeout(func(rt *moejs.Runtime) error {
		ctrl, err := rt.RunScript(rec)
		if err != nil {
			return err
		}
		mount, err := rt.Get(ctrl, "mount")
		if err != nil {
			return err
		}
		dispatch, err := rt.Get(ctrl, "dispatch")
		if err != nil {
			return err
		}
		tick, err := rt.Get(ctrl, "tick")
		if err != nil {
			return err
		}
		reset, err := rt.Get(ctrl, "reset")
		if err != nil {
			return err
		}
		inst.ctrl = ctrl
		inst.mount = mount
		inst.dispatch = dispatch
		inst.tick = tick
		inst.reset = reset
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("init reconciler: %w", err)
	}
	inst.unroot = rt.AddLiveRoots(func(add func(moejs.Value)) {
		add(inst.ctrl)
		add(inst.mount)
		add(inst.dispatch)
		add(inst.tick)
		add(inst.reset)
	})
	rt.ResetAllocation()
	return inst, nil
}

func (inst *Instance) Close() {
	if inst == nil {
		return
	}
	if inst.unroot != nil {
		inst.unroot()
		inst.unroot = nil
	}
	if inst.rt != nil {
		inst.rt.ReleaseCallData()
	}
}

func (inst *Instance) Snapshot() Snapshot {
	if inst == nil {
		return Snapshot{}
	}
	return inst.snap
}

func (inst *Instance) runWithTimeout(fn func(*moejs.Runtime) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), inst.timeout)
	defer cancel()
	err := inst.rt.RunContext(ctx, fn)
	inst.rt.ClearInterrupt()
	inst.rt.ReleaseCallData()
	return err
}

func (inst *Instance) formatErr(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, moejs.ErrMemoryLimit) {
		return "ui 内存超出限制"
	}
	var interrupted *moejs.InterruptedError
	if errors.As(err, &interrupted) {
		if cause, ok := interrupted.Value.(error); ok && errors.Is(cause, context.DeadlineExceeded) {
			return "ui 执行超时"
		}
		if fmt.Sprint(interrupted.Value) == "context deadline exceeded" {
			return "ui 执行超时"
		}
		return shortError("ui 执行中断：" + fmt.Sprint(interrupted.Value))
	}
	return shortError(err.Error())
}

func (inst *Instance) EvalSource(src string, streaming bool) Snapshot {
	hash := sha256.Sum256([]byte(src))
	if inst.hasHash && hash == inst.lastHash && streaming == inst.lastStreaming {
		return inst.snap
	}
	inst.lastHash = hash
	inst.lastStreaming = streaming

	js, err := TranspileJSX(src, streaming)
	if err != nil {
		return inst.handleEvalFailure(streaming, err.Error())
	}

	ctx, cancel := context.WithTimeout(context.Background(), inst.timeout)
	defer cancel()
	script, err := moejs.CompileScriptWith("ui.tsx", js, moejs.CompileOptions{
		TypeScript: true,
		Context:    ctx,
	})
	if err != nil {
		return inst.handleEvalFailure(streaming, inst.formatErr(err))
	}

	var decoded jsResult
	err = inst.runWithTimeout(func(rt *moejs.Runtime) error {
		appFn, err := rt.RunScript(script)
		if err != nil {
			return err
		}
		resVal, err := rt.CallFunction(inst.mount, inst.ctrl, appFn)
		if err != nil {
			return err
		}
		return rt.UnmarshalWith(resVal, &decoded, moejs.DecodeOptions{
			MaxBytes: maxDecodeBytes,
			MaxNodes: maxDecodeNodes,
		})
	})
	if err != nil {
		return inst.handleEvalFailure(streaming, inst.formatErr(err))
	}
	if !decoded.OK {
		msg := decoded.Error
		if msg == "" {
			msg = "ui 渲染失败"
		}
		return inst.handleEvalFailure(streaming, msg)
	}
	tree, err := ValidateAndNormalize(decoded.Tree)
	if err != nil {
		return inst.handleEvalFailure(streaming, err.Error())
	}
	inst.snap.Tree = tree
	inst.snap.Intervals = ValidateIntervals(decoded.Intervals)
	inst.snap.Wide = IsWideTree(tree)
	inst.snap.Dirty = decoded.Dirty
	inst.snap.Streaming = streaming
	inst.snap.Err = ""
	inst.snap.Rev++
	return inst.snap
}

func (inst *Instance) handleEvalFailure(streaming bool, msg string) Snapshot {
	inst.snap.Streaming = streaming
	if streaming {

		inst.snap.Err = ""
		inst.snap.Rev++
		return inst.snap
	}
	inst.snap.Tree = nil
	inst.snap.Intervals = nil
	inst.snap.Wide = false
	inst.snap.Err = shortError(msg)
	inst.snap.Rev++
	return inst.snap
}

func (inst *Instance) Dispatch(handlerID string, payload any) (Snapshot, []Action) {
	if handlerID == "" {
		return inst.snap, nil
	}
	var decoded jsResult
	err := inst.runWithTimeout(func(rt *moejs.Runtime) error {
		idVal, err := rt.FromGo(handlerID)
		if err != nil {
			return err
		}
		var argVal moejs.Value
		if payload != nil {
			argVal, err = rt.FromGo(payload)
			if err != nil {
				return err
			}
		} else {
			argVal = moejs.Undefined()
		}
		resVal, err := rt.CallFunction(inst.dispatch, inst.ctrl, idVal, argVal)
		if err != nil {
			return err
		}
		return rt.UnmarshalWith(resVal, &decoded, moejs.DecodeOptions{
			MaxBytes: maxDecodeBytes,
			MaxNodes: maxDecodeNodes,
		})
	})
	if err != nil {

		inst.snap.Err = inst.formatErr(err)
		inst.snap.Rev++
		return inst.snap, nil
	}
	actions := ValidateActions(decoded.Actions)
	if !decoded.OK {
		if decoded.Error != "" {
			inst.snap.Err = shortError(decoded.Error)
		}
		inst.snap.Dirty = decoded.Dirty
		inst.snap.Rev++
		return inst.snap, actions
	}
	if decoded.Tree != nil {
		tree, err := ValidateAndNormalize(decoded.Tree)
		if err == nil {
			inst.snap.Tree = tree
			inst.snap.Wide = IsWideTree(tree)
			inst.snap.Err = ""
		}
	}
	inst.snap.Intervals = ValidateIntervals(decoded.Intervals)
	inst.snap.Dirty = decoded.Dirty
	inst.snap.Rev++
	return inst.snap, actions
}

func (inst *Instance) Tick(intervalID string) Snapshot {
	if intervalID == "" {
		return inst.snap
	}
	var decoded jsResult
	err := inst.runWithTimeout(func(rt *moejs.Runtime) error {
		idVal, err := rt.FromGo(intervalID)
		if err != nil {
			return err
		}
		resVal, err := rt.CallFunction(inst.tick, inst.ctrl, idVal)
		if err != nil {
			return err
		}
		return rt.UnmarshalWith(resVal, &decoded, moejs.DecodeOptions{
			MaxBytes: maxDecodeBytes,
			MaxNodes: maxDecodeNodes,
		})
	})
	if err != nil {
		inst.snap.Err = inst.formatErr(err)
		inst.snap.Intervals = nil
		inst.snap.Rev++
		return inst.snap
	}
	if !decoded.OK {
		if decoded.Error != "" {
			inst.snap.Err = shortError(decoded.Error)
		}
		inst.snap.Intervals = nil
		inst.snap.Dirty = decoded.Dirty
		inst.snap.Rev++
		return inst.snap
	}
	if decoded.Tree != nil {
		tree, err := ValidateAndNormalize(decoded.Tree)
		if err != nil {
			inst.snap.Err = shortError(err.Error())
			inst.snap.Intervals = nil
			inst.snap.Rev++
			return inst.snap
		}
		inst.snap.Tree = tree
		inst.snap.Wide = IsWideTree(tree)
		inst.snap.Err = ""
	}
	inst.snap.Intervals = ValidateIntervals(decoded.Intervals)
	inst.snap.Dirty = decoded.Dirty
	inst.snap.Rev++
	return inst.snap
}

func (inst *Instance) Reset() Snapshot {
	var decoded jsResult
	err := inst.runWithTimeout(func(rt *moejs.Runtime) error {
		resVal, err := rt.CallFunction(inst.reset, inst.ctrl)
		if err != nil {
			return err
		}
		return rt.UnmarshalWith(resVal, &decoded, moejs.DecodeOptions{
			MaxBytes: maxDecodeBytes,
			MaxNodes: maxDecodeNodes,
		})
	})
	if err != nil {
		inst.snap.Err = inst.formatErr(err)
		inst.snap.Intervals = nil
		inst.snap.Rev++
		return inst.snap
	}
	if !decoded.OK {
		if decoded.Error != "" {
			inst.snap.Err = shortError(decoded.Error)
		}
		inst.snap.Intervals = nil
		inst.snap.Rev++
		return inst.snap
	}
	tree, err := ValidateAndNormalize(decoded.Tree)
	if err != nil {
		inst.snap.Err = shortError(err.Error())
		inst.snap.Intervals = nil
		inst.snap.Rev++
		return inst.snap
	}
	inst.snap.Tree = tree
	inst.snap.Intervals = ValidateIntervals(decoded.Intervals)
	inst.snap.Wide = IsWideTree(tree)
	inst.snap.Dirty = false
	inst.snap.Err = ""
	inst.snap.Rev++
	return inst.snap
}
