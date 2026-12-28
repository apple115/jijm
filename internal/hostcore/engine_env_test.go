package hostcore

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jijm/internal/core"
	"jijm/internal/model"
)

func fakeEngineLookPath(t *testing.T, present map[string]bool) {
	t.Helper()
	orig := engineEnvLookPath
	engineEnvLookPath = func(name string) (string, error) {
		if present[name] {
			return "/fake/" + name, nil
		}
		return "", errors.New("not found")
	}
	t.Cleanup(func() { engineEnvLookPath = orig })
}

func TestHostEngineEnvSetJudgesAndApplies(t *testing.T) {
	fakeEngineLookPath(t, map[string]bool{"pi": true})
	path := filepath.Join(t.TempDir(), "engine-env.json")
	t.Setenv("JIJM_ENGINE_ENV", path)
	t.Cleanup(func() { _ = os.Unsetenv("JIJM_TEST_ENGINE_KEY") })

	h := &Host{}
	res := h.EngineEnv(model.EngineEnvRequest{Action: "set", Key: "JIJM_TEST_ENGINE_KEY", Value: "secret-1", Engines: []string{"pi"}})
	if res.Error != "" {
		t.Fatalf("set: %v", res.Error)
	}
	if len(res.Entries) != 1 || !res.Entries[0].Applied || !res.Entries[0].Enabled {
		t.Fatalf("entries = %+v, want one applied entry", res.Entries)
	}
	if got := os.Getenv("JIJM_TEST_ENGINE_KEY"); got != "secret-1" {
		t.Fatalf("process env = %q, want applied secret", got)
	}

	// Disable: still listed, no longer applied or present in the env.
	res = h.EngineEnv(model.EngineEnvRequest{Action: "disable", Key: "JIJM_TEST_ENGINE_KEY"})
	if res.Error != "" || len(res.Entries) != 1 || res.Entries[0].Applied {
		t.Fatalf("disable res = %+v", res)
	}
	if _, present := os.LookupEnv("JIJM_TEST_ENGINE_KEY"); present {
		t.Fatal("disabled entry must be removed from the process env")
	}

	// Enable again, then an entry for a missing engine is stored but not applied.
	res = h.EngineEnv(model.EngineEnvRequest{Action: "enable", Key: "JIJM_TEST_ENGINE_KEY"})
	if res.Error != "" || !res.Entries[0].Applied {
		t.Fatalf("enable res = %+v", res)
	}
	res = h.EngineEnv(model.EngineEnvRequest{Action: "set", Key: "JIJM_TEST_ENGINE_KEY", Value: "secret-2", Engines: []string{"definitely-missing-engine-xyz"}})
	if res.Error != "" {
		t.Fatalf("set missing-engine entry: %v", res.Error)
	}
	for _, e := range res.Entries {
		if e.Key == "JIJM_TEST_ENGINE_KEY" && e.Applied {
			t.Fatal("entry for absent engine must not be applied")
		}
	}
	if got := os.Getenv("JIJM_TEST_ENGINE_KEY"); got != "" {
		t.Fatalf("process env = %q, want unset for non-applicable entry", got)
	}
	entries, err := core.LoadEngineEnvStore(path)
	if err != nil || len(entries) != 1 || entries[0].Value != "secret-2" {
		t.Fatalf("store = %+v err=%v", entries, err)
	}

	// Unset removes it everywhere.
	res = h.EngineEnv(model.EngineEnvRequest{Action: "unset", Key: "JIJM_TEST_ENGINE_KEY"})
	if res.Error != "" || len(res.Entries) != 0 {
		t.Fatalf("unset res = %+v", res)
	}
}

func TestHostEngineEnvRejectsBadRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "engine-env.json")
	t.Setenv("JIJM_ENGINE_ENV", path)
	h := &Host{}
	for _, req := range []model.EngineEnvRequest{
		{Action: "set", Key: "1BAD", Value: "x"},
		{Action: "set", Key: "GOOD_KEY", Value: ""},
		{Action: "unset", Key: "MISSING"},
		{Action: "disable", Key: "MISSING"},
		{Action: "bogus"},
	} {
		if res := h.EngineEnv(req); res.Error == "" {
			t.Fatalf("EngineEnv(%+v) succeeded, want error", req)
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("rejected requests must not create the store")
	}
}

func TestHostEngineEnvTextRoundTripThroughRPC(t *testing.T) {
	fakeEngineLookPath(t, map[string]bool{"pi": true})
	path := filepath.Join(t.TempDir(), "engine-env.json")
	t.Setenv("JIJM_ENGINE_ENV", path)
	t.Cleanup(func() { _ = os.Unsetenv("OPENCODE_API_KEY") })

	h := &Host{}
	text := "[pi]\nexport OPENCODE_API_KEY=text-secret\n[all]\n# export DISABLED_KEY=off\n"
	res := h.EngineEnv(model.EngineEnvRequest{Action: "set_text", Text: text})
	if res.Error != "" {
		t.Fatalf("set_text: %v", res.Error)
	}
	if got := os.Getenv("OPENCODE_API_KEY"); got != "text-secret" {
		t.Fatalf("process env = %q, want text-secret applied for pi", got)
	}
	res = h.EngineEnv(model.EngineEnvRequest{Action: "get_text"})
	if res.Error != "" {
		t.Fatalf("get_text: %v", res.Error)
	}
	if !strings.Contains(res.Text, "[pi]") || !strings.Contains(res.Text, "export OPENCODE_API_KEY=text-secret") {
		t.Fatalf("get_text text = %q", res.Text)
	}
	if !strings.Contains(res.Text, "#export DISABLED_KEY=off") {
		t.Fatalf("get_text should render the disabled entry commented:\n%s", res.Text)
	}

	// Bad text is rejected and the store is left unchanged.
	res = h.EngineEnv(model.EngineEnvRequest{Action: "set_text", Text: "not an assignment\n"})
	if res.Error == "" {
		t.Fatal("set_text with bad line succeeded, want error")
	}
	res = h.EngineEnv(model.EngineEnvRequest{Action: "get_text"})
	if !strings.Contains(res.Text, "text-secret") {
		t.Fatalf("store changed after rejected set_text:\n%s", res.Text)
	}
}
