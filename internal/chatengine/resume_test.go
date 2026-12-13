package chatengine

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Each engine answers a resume for a session it does not have in its own
// words. Open has to report those as ErrSessionNotFound, because retrying the
// same id can only fail again: the runtimes clear the id and start over.

func TestCodexReportsMissingThread(t *testing.T) {
	for name, reply := range map[string]string{
		"unknown thread": `{"id":2,"error":{"code":-32600,"message":"no rollout found for thread id 11111111-2222-3333-4444-555555555555"}}`,
		"malformed id":   `{"id":2,"error":{"code":-32600,"message":"invalid session id: invalid character: expected an optional prefix of ` + "`urn:uuid:`" + `"}}`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			bin := fixtureCLI(t, `
[ "$*" = 'app-server --stdio' ] || exit 10
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"thread/resume"'*) printf '%s\n' '`+reply+`';;
    *) ;;
  esac
done
`)
			_, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "gone", Cwd: t.TempDir()})
			if !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("codex resume error = %v", err)
			}
		})
	}
}

func TestCodexReportsAFailedResumeThatIsNotAMissingThread(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
[ "$*" = 'app-server --stdio' ] || exit 10
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"id":1,"result":{"userAgent":"fixture"}}';;
    *'"method":"thread/resume"'*) printf '%s\n' '{"id":2,"error":{"code":-32000,"message":"timed out reading rollout"}}';;
    *) ;;
  esac
done
`)
	_, err := (CodexEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "old", Cwd: t.TempDir()})
	if err == nil || errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("transient resume failure = %v", err)
	}
}

func TestAgyReportsMissingSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
if [ "$*" != 'acp --stdio' ]; then exit 11; fi
while IFS= read -r line; do
  case "$line" in
    *'"method":"initialize"'*) printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}';;
    *'"method":"session/resume"'*) printf '%s\n' '{"jsonrpc":"2.0","id":2,"error":{"code":-32000,"message":"Failed to read session old-id; retry, or load it with session/load"}}';;
    *) ;;
  esac
done
`)
	_, err := (AgyEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "old-id", Cwd: t.TempDir()})
	if !errors.Is(err, ErrSessionNotFound) {
		t.Fatalf("agy resume error = %v", err)
	}
}

// Pi reports a fresh path even when --session-id did not find a session.
// The startup warning on stderr can arrive after the get_state response.
func TestPiReportsSessionItSilentlyCreated(t *testing.T) {
	for name, warning := range map[string]string{
		"before warning": "",
		"with warning":   `echo "Warning: No project session found with id 'gone'; creating a new session with that id." >&2`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			bin := fixtureCLI(t, `
[ "$*" = '--mode rpc --session-id gone' ] || exit 10
`+warning+`
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*) printf '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"gone","sessionFile":"%s/gone.jsonl","messageCount":0}}\n' "$PWD";;
    *) ;;
  esac
done
`)
			_, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "gone", Cwd: t.TempDir()})
			if !errors.Is(err, ErrSessionNotFound) {
				t.Fatalf("pi resume error = %v", err)
			}
		})
	}
}

// An existing Pi session can have zero messages.
func TestPiKeepsARealSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	bin := fixtureCLI(t, `
[ "$*" = '--mode rpc --session-id kept' ] || exit 10
: > kept.jsonl
while IFS= read -r line; do
  case "$line" in
    *'"type":"get_state"'*) printf '{"id":"1","type":"response","command":"get_state","success":true,"data":{"sessionId":"kept","sessionFile":"%s/kept.jsonl","messageCount":0}}\n' "$PWD";;
    *) ;;
  esac
done
`)
	session, err := (PiEngine{Path: bin}).Open(ctx, OpenOptions{Resume: "kept", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
}
