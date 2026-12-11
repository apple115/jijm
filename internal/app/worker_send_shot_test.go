package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/hc"
)

// The run card's send composer is inline, so its evidence is the card itself:
// the field under the run's own controls, with hc's refusal staying in the
// row. It writes into the repository, so it runs only when JIJM_SHOTS=1.
func TestWorkerSendRowShots(t *testing.T) {
	if os.Getenv(shotEnv) != "1" {
		t.Skip("set " + shotEnv + "=1 to write the send composer screenshots")
	}
	dir := filepath.Join(shotRepoRoot(t), "build", "worker-send-shots")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	save := func(name string, tt *ui.Tester) {
		t.Helper()
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, tt.Image()); err != nil {
			f.Close()
			t.Fatal(err)
		}
		if err := f.Close(); err != nil {
			t.Fatal(err)
		}
	}
	fixture := func(t *testing.T) (*App, *ui.Tester) {
		t.Helper()
		term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
		a, fake, _ := workerTestApp(t, term)
		_ = fake
		now := time.Now()
		a.chat = []ChatItem{
			{ID: "u1", Kind: ChatUser, Time: now.Add(-6 * time.Minute), Text: "把登录修好，跑一遍测试。"},
			{ID: "r1", Kind: ChatRun, RunID: a.runs[0].ID, Time: now.Add(-5 * time.Minute)},
			{ID: "a1", Kind: ChatAssistant, Time: now.Add(-2 * time.Minute), Text: "worker 还在跑，登录用例已经过了两个。"},
		}
		return a, ui.NewTester(a.View, float32(1180), float32(760))
	}

	t.Run("empty composer", func(t *testing.T) {
		a, tt := fixture(t)
		a.openWorkerSend(a.runs[0])
		tt.Frame()
		save("send-row-empty.png", tt)
	})

	t.Run("composer with text", func(t *testing.T) {
		a, tt := fixture(t)
		a.openWorkerSend(a.runs[0])
		tt.Frame()
		tt.Type("也顺手把 go vet 跑一下")
		tt.Frame()
		save("send-row-typed.png", tt)
	})

	t.Run("refused send", func(t *testing.T) {
		a, tt := fixture(t)
		a.openWorkerSend(a.runs[0])
		a.worker.send.err = (&hc.RPCError{Code: -32000, Message: "blocked: permission prompt"}).Error()
		a.publishUI()
		tt.Frame()
		save("send-row-error.png", tt)
	})
}
