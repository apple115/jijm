package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jijm/internal/hc"
)

const (
	// projectInstructionsTimeout bounds the one machine.exec that reads a
	// remote project's instruction files.
	projectInstructionsTimeout = 5 * time.Second
	// projectInstructionsMaxBytes is the total stdout budget of that read.
	// The script enforces it too; the Go side re-checks so a misbehaving
	// remote head cannot grow the system prompt without bound.
	projectInstructionsMaxBytes = 64 * 1024
)

// projectInstructionsScript reads the candidate instruction files below the
// project cwd. It only names fixed relative paths: the project path travels
// as ExecSpec.Cwd and is never interpolated into the shell line. Each file is
// cut at 16 KiB, the whole output at 64 KiB, and every cut is annotated. The
// script exits 0 even when no candidate exists; empty output means "none".
// $LC_ALL=C makes the rules glob sort by filename bytes instead of by locale.
const projectInstructionsScript = `LC_ALL=C
export LC_ALL
total=0
budget=65408
each=16384
omitted=0
emit() {
  f=$1
  [ -f "$f" ] || return 0
  header="===== $f ====="
  hlen=$((${#header} + 1))
  size=$(wc -c < "$f" | tr -d '[:space:]')
  reserve=$((${#f} + 64))
  room=$((budget - total - hlen - reserve))
  cap=$each
  [ "$room" -lt "$cap" ] && cap=$room
  if [ "$cap" -le 0 ]; then
    omitted=1
    return 0
  fi
  take=$cap
  [ "$size" -lt "$take" ] && take=$size
  printf '%s\n' "$header"
  head -c "$take" "$f"
  printf '\n'
  total=$((total + hlen + take + 1))
  if [ "$size" -gt "$take" ]; then
    printf '[truncated: %s is %s bytes; first %s shown]\n' "$f" "$size" "$take"
    total=$((total + ${#f} + ${#size} + ${#take} + 40))
  fi
  return 0
}
for f in AGENTS.md CLAUDE.md CLAUDE.local.md .claude/CLAUDE.md .claude/AGENTS.md; do
  emit "$f"
done
for f in .claude/rules/*.md; do
  emit "$f"
done
if [ "$omitted" = 1 ]; then
  printf '%s\n' '--- output limit reached; remaining instruction files omitted ---'
fi
`

// readRemoteProjectInstructions reads the instruction files a remote project
// keeps on its own machine and turns them into the Project instructions
// section of the supervisor prompt. The sidecar always runs locally and the
// Claude SDK loads CLAUDE.md only from its own cwd, so a remote project's
// files would otherwise never reach the orchestrator.
//
// It never returns an error. A missing hc, a transport failure, a timeout, a
// nonzero exit or a truncated read all become a readable prompt note: none of
// them may keep the sidecar from starting. A local project returns "" without
// running anything; the SDK already loads its files from the project cwd.
func readRemoteProjectInstructions(ctx context.Context, exec execCaller, p Project) string {
	machine := strings.TrimSpace(p.Machine)
	path := strings.TrimSpace(p.Path)
	if machine == "" || path == "" {
		return ""
	}
	where := machine + ":" + path
	heading := "\n\nProject instructions (read from " + where +
		" on sidecar start; remote project files are not auto-loaded):\n"
	manual := "Read them manually with: hc exec --on " + machine +
		" --cwd " + path + " cat AGENTS.md"
	if exec == nil {
		return heading + "Could not read project instructions: hc is not connected. " + manual
	}

	result, err := exec.Exec(ctx, hc.ExecSpec{
		On:      machine,
		Cwd:     path,
		Line:    projectInstructionsScript,
		Timeout: projectInstructionsTimeout,
	})
	if err != nil {
		return heading + "Could not read project instructions from " + where +
			": " + err.Error() + ". " + manual
	}
	if result.TimedOut {
		return heading + "Reading project instructions from " + where +
			" timed out after " + projectInstructionsTimeout.String() + ". " + manual
	}
	if result.Code == nil {
		return heading + "Could not read project instructions from " + where +
			": the read ended without an exit code. " + manual
	}
	if *result.Code != 0 {
		reason := strings.TrimSpace(result.Stderr)
		if reason == "" {
			reason = fmt.Sprintf("the read exited with code %d", *result.Code)
		}
		return heading + "Could not read project instructions from " + where +
			": " + reason + ". " + manual
	}

	content := strings.TrimRight(result.Stdout, "\n")
	truncated := result.Truncated
	if len(content) > projectInstructionsMaxBytes {
		content = content[:projectInstructionsMaxBytes]
		truncated = true
	}
	if content == "" {
		return heading + "No AGENTS.md, CLAUDE.md or .claude instruction files found in " +
			where + "."
	}
	if truncated {
		content += fmt.Sprintf("\n[Only the first %d bytes are included; the remote read was truncated.]",
			len(content))
	}
	return heading + content
}
