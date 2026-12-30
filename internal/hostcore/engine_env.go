package hostcore

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	"jijm/internal/core"
	"jijm/internal/fileutil"
	"jijm/internal/model"
)

// engineEnvLookPath is a var so tests can fake engine presence.
var engineEnvLookPath = exec.LookPath

var (
	engineEnvMu          sync.Mutex
	appliedEnvKeys       = map[string]bool{}
	engineApplicableHook func([]string) bool
)

// SetEngineApplicableHook allows platform hosts (e.g. Windows + WSL) to mark
// engines installed inside WSL as applicable even when absent from Windows PATH.
func SetEngineApplicableHook(fn func([]string) bool) {
	engineEnvMu.Lock()
	engineApplicableHook = fn
	engineEnvMu.Unlock()
}

// EngineEnvForEngine returns the enabled engine-env variables applicable to
// engineName without mutating the current process environment. Used when
// launching engines inside WSL or per-environment subprocesses.
func EngineEnvForEngine(engineName string) map[string]string {
	path := core.EngineEnvPath()
	if path == "" {
		return nil
	}
	engineEnvMu.Lock()
	defer engineEnvMu.Unlock()
	entries, err := core.LoadEngineEnvStore(path)
	if err != nil || len(entries) == 0 {
		return nil
	}
	engineName = strings.ToLower(strings.TrimSpace(engineName))
	return core.EngineEnvMap(entries, func(engines []string) bool {
		if len(engines) == 0 {
			return true
		}
		for _, name := range engines {
			if strings.EqualFold(strings.TrimSpace(name), engineName) {
				return true
			}
		}
		return false
	})
}

// HostEngineApplicable is engineApplicable exported for the headless CLI
// and doctor, which report the same judgment the host applies.
func HostEngineApplicable(engines []string) bool { return engineApplicable(engines) }

// engineApplicable judges an entry against this host: no engine restriction
// applies everywhere; otherwise at least one named engine binary must be
// present on this machine.
func engineApplicable(engines []string) bool {
	if len(engines) == 0 {
		return true
	}
	if engineApplicableHook != nil && engineApplicableHook(engines) {
		return true
	}
	for _, name := range engines {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if _, err := fileutil.FindExecutable(fileutil.ExecutableSpec{
			Name:        name,
			LookPath:    engineEnvLookPath,
			UserHomeDir: os.UserHomeDir,
		}); err == nil {
			return true
		}
	}
	return false
}

// ApplyEngineEnv syncs the process environment with the stored entries:
// applicable enabled entries are set, entries we previously applied but
// which no longer are get unset. Every engine subprocess (chatengine and
// the Claude CLI paths alike) inherits os.Environ(), so this single point
// covers them all. A missing store is a no-op.
func ApplyEngineEnv() error {
	engineEnvMu.Lock()
	defer engineEnvMu.Unlock()
	return applyEngineEnvLocked()
}

func applyEngineEnvLocked() error {
	// On Windows, engine credentials are injected per engine subprocess launch
	// (via EngineEnvForEngine) so jijm-host.exe's global process environment is
	// never polluted across native Windows / WSL distros.
	if runtime.GOOS == "windows" {
		return nil
	}
	entries, err := core.LoadEngineEnvStore(core.EngineEnvPath())
	if err != nil {
		return err
	}
	want := core.EngineEnvMap(entries, engineApplicable)
	for key := range appliedEnvKeys {
		if _, ok := want[key]; !ok {
			_ = os.Unsetenv(key)
			delete(appliedEnvKeys, key)
		}
	}
	for key, value := range want {
		if err := os.Setenv(key, value); err != nil {
			return err
		}
		appliedEnvKeys[key] = true
	}
	return nil
}

// EngineEnv serves the "engine.env" RPC: a paired client manages this
// host's entries; the host validates, stores, judges applicability and
// applies to its own process environment. Values are never returned.
func (h *Host) EngineEnv(req model.EngineEnvRequest) model.EngineEnvResult {
	path := core.EngineEnvPath()
	if path == "" {
		return model.EngineEnvResult{Error: "engine env path unavailable"}
	}
	engineEnvMu.Lock()
	defer engineEnvMu.Unlock()

	entries, err := core.LoadEngineEnvStore(path)
	if err != nil {
		return model.EngineEnvResult{Error: err.Error()}
	}
	views := func() model.EngineEnvResult {
		return model.EngineEnvResult{Entries: core.EngineEnvViews(entries, engineApplicable)}
	}
	withText := func() model.EngineEnvResult {
		result := views()
		result.Text = core.RenderEngineEnvText(entries)
		return result
	}
	switch req.Action {
	case "", "list":
		return views()
	case "get_text":
		return withText()
	case "set_text":
		parsed, err := core.ParseEngineEnvText(req.Text)
		if err != nil {
			return model.EngineEnvResult{Error: err.Error()}
		}
		entries = parsed
	case "set":
		key := strings.TrimSpace(req.Key)
		if !core.ValidEngineEnvKey(key) {
			return model.EngineEnvResult{Error: core.ErrInvalidEngineEnvKey.Error()}
		}
		if req.Value == "" {
			return model.EngineEnvResult{Error: "engine env value is empty"}
		}
		enabled := true
		if req.Enabled != nil {
			enabled = *req.Enabled
		}
		var engines []string
		for _, name := range req.Engines {
			if name = strings.TrimSpace(name); name != "" {
				engines = append(engines, name)
			}
		}
		entries = core.UpsertEngineEnvEntry(entries, core.EngineEnvEntry{
			Key: key, Value: req.Value, Enabled: enabled, Engines: engines,
		})
	case "unset":
		key := strings.TrimSpace(req.Key)
		if _, ok := core.FindEngineEnvEntry(entries, key); !ok {
			return model.EngineEnvResult{Error: fmt.Sprintf("engine env key %q is not set", key)}
		}
		entries = core.RemoveEngineEnvEntry(entries, key)
	case "enable", "disable":
		key := strings.TrimSpace(req.Key)
		entry, ok := core.FindEngineEnvEntry(entries, key)
		if !ok {
			return model.EngineEnvResult{Error: fmt.Sprintf("engine env key %q is not set", key)}
		}
		entry.Enabled = req.Action == "enable"
		entries = core.UpsertEngineEnvEntry(entries, entry)
	default:
		return model.EngineEnvResult{Error: fmt.Sprintf("unknown engine env action %q", req.Action)}
	}
	if err := core.SaveEngineEnvStore(path, entries); err != nil {
		if errors.Is(err, core.ErrInvalidEngineEnvKey) {
			return model.EngineEnvResult{Error: err.Error()}
		}
		return model.EngineEnvResult{Error: err.Error()}
	}
	if err := applyEngineEnvLocked(); err != nil {
		result := views()
		result.Error = err.Error()
		return result
	}
	return views()
}
