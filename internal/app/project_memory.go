package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"jijm/internal/hc"
)

const (
	projectMemoryTimeout = 5 * time.Second

	projectMemoryMaxBytes = 64 * 1024
)

const projectMemoryResolveLine = `printf 'JIJM_CONFIG=%s\n' "${CLAUDE_CONFIG_DIR:-$HOME/.claude}"
printf 'JIJM_PHYSICAL=%s\n' "$(pwd -P)"`

const projectMemoryScript = `dir=${JIJM_PROJECT_MEMORY_DIR:-}
[ -d "$dir" ] || exit 3
cd "$dir" 2>/dev/null || exit 4
LC_ALL=C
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
emit MEMORY.md
for f in *.md; do
  [ "$f" = MEMORY.md ] && continue
  emit "$f"
done
if [ "$omitted" = 1 ]; then
  printf '%s\n' '--- output limit reached; remaining memory files omitted ---'
fi
`

func readRemoteProjectMemory(ctx context.Context, exec execCaller, p Project) string {
	machine := strings.TrimSpace(p.Machine)
	path := strings.TrimSpace(p.Path)
	if machine == "" || path == "" {
		return ""
	}
	if exec == nil {
		return projectMemoryHeading(machine, "") +
			"Could not locate project memory on " + machine + ": hc is not connected."
	}

	configDir, physical, err := resolveRemoteProjectMemoryPaths(ctx, exec, machine, path)
	if err != nil {
		return projectMemoryHeading(machine, "") +
			"Could not locate project memory on " + machine + ": " + err.Error() + "."
	}
	memoryDir := filepath.Join(configDir, "projects", encodeProjectDir(physical), "memory")
	heading := projectMemoryHeading(machine, memoryDir)
	where := machine + ":" + memoryDir
	manual := "Read it manually with: hc exec --on " + machine +
		" --cwd " + memoryDir + " cat MEMORY.md"

	readCtx, cancel := context.WithTimeout(ctx, projectMemoryTimeout)
	defer cancel()
	result, err := exec.Exec(readCtx, hc.ExecSpec{
		On:      machine,
		Cwd:     path,
		Env:     map[string]string{"JIJM_PROJECT_MEMORY_DIR": memoryDir},
		Line:    projectMemoryScript,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		return heading + "Could not read project memory from " + where +
			": " + err.Error() + ". " + manual
	}
	if result.TimedOut {
		return heading + "Reading project memory from " + where +
			" timed out after " + projectMemoryTimeout.String() + ". " + manual
	}
	if result.Code == nil {
		return heading + "Could not read project memory from " + where +
			": the read ended without an exit code. " + manual
	}
	switch *result.Code {
	case 0:
	case 3:
		return heading + "No project memory found on " + machine + " at " + memoryDir + "."
	case 4:
		return heading + "Could not read project memory from " + where +
			": the memory directory could not be entered. " + manual
	default:
		reason := strings.TrimSpace(result.Stderr)
		if reason == "" {
			reason = fmt.Sprintf("the read exited with code %d", *result.Code)
		}
		return heading + "Could not read project memory from " + where +
			": " + reason + ". " + manual
	}

	content := strings.TrimRight(result.Stdout, "\n")
	truncated := result.Truncated
	if len(content) > projectMemoryMaxBytes {
		content = content[:projectMemoryMaxBytes]
		truncated = true
	}
	if content == "" {
		return heading + "No project memory found on " + machine + " at " + memoryDir + "."
	}
	if truncated {
		content += fmt.Sprintf("\n[Only the first %d bytes are included; the remote read was truncated.]",
			len(content))
	}
	footer := "Memory updates in this chat go to the local project memory, not " +
		machine + "; use a worker on " + machine + " to change its project memory."
	return heading + content + "\n" + footer
}

func projectMemoryHeading(machine, memoryDir string) string {
	where := machine
	if memoryDir != "" {
		where = machine + ":" + memoryDir
	}
	return "\n\nProject memory (read from " + where +
		" on sidecar start; read-only snapshot):\n"
}

func resolveRemoteProjectMemoryPaths(ctx context.Context, exec execCaller, machine, path string) (string, string, error) {
	lookupCtx, cancel := context.WithTimeout(ctx, projectMemoryTimeout)
	defer cancel()
	result, err := exec.Exec(lookupCtx, hc.ExecSpec{
		On:      machine,
		Cwd:     path,
		Line:    projectMemoryResolveLine,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		return "", "", err
	}
	if result.TimedOut {
		return "", "", fmt.Errorf("the path lookup timed out after %s", projectMemoryTimeout)
	}
	if result.Code == nil {
		return "", "", errors.New("the path lookup ended without an exit code")
	}
	if *result.Code != 0 {
		if msg := strings.TrimSpace(result.Stderr); msg != "" {
			return "", "", fmt.Errorf("the path lookup exited %d: %s", *result.Code, msg)
		}
		return "", "", fmt.Errorf("the path lookup exited %d", *result.Code)
	}
	return parseProjectMemoryPaths(result.Stdout)
}

func parseProjectMemoryPaths(stdout string) (string, string, error) {
	var configDir, physical string
	for _, line := range strings.Split(stdout, "\n") {
		line = strings.TrimSpace(line)
		if v, ok := strings.CutPrefix(line, "JIJM_CONFIG="); ok {
			configDir = strings.TrimSpace(v)
		} else if v, ok := strings.CutPrefix(line, "JIJM_PHYSICAL="); ok {
			physical = strings.TrimSpace(v)
		}
	}
	switch {
	case configDir == "" && physical == "":
		return "", "", errors.New("the remote machine did not report its Claude config directory or physical project path")
	case configDir == "":
		return "", "", errors.New("the remote machine did not report its Claude config directory")
	case physical == "":
		return "", "", errors.New("the remote machine did not report its physical project path")
	}
	return filepath.Clean(configDir), filepath.Clean(physical), nil
}
