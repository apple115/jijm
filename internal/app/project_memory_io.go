package app

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"jijm/internal/hc"

	"jijm/internal/i18n"
)

// projectMemoryListScript lists the memory directory named by
// JIJM_PROJECT_MEMORY_DIR as "name<TAB>size" lines. The directory arrives
// through ExecSpec.Env and is never interpolated into this line. MEMORY.md
// is the index and comes first; the other *.md files follow in byte order
// because $LC_ALL=C disables locale collation. Exit 3 means the directory
// does not exist, exit 4 that it cannot be entered.
const projectMemoryListScript = `dir=${JIJM_PROJECT_MEMORY_DIR:-}
[ -d "$dir" ] || exit 3
cd "$dir" 2>/dev/null || exit 4
LC_ALL=C
export LC_ALL
if [ -f MEMORY.md ]; then
  printf 'MEMORY.md\t%s\n' "$(wc -c < MEMORY.md | tr -d '[:space:]')"
fi
for f in *.md; do
  [ "$f" = MEMORY.md ] && continue
  [ -f "$f" ] || continue
  printf '%s\t%s\n' "$f" "$(wc -c < "$f" | tr -d '[:space:]')"
done
`

// projectMemoryReadScript reads one member of that directory. The file
// name arrives through ExecSpec.Env, never in this line. The case rejects
// a separator or a leading dash so a listing cannot steer the read out of
// memoryDir or turn the name into an option; the Go side rejects the same
// names before they reach a machine. The first stdout line carries the
// real size, then at most 64 KiB of bytes follow. Exit 5 is a refused
// name, exit 6 a missing file.
const projectMemoryReadScript = `dir=${JIJM_PROJECT_MEMORY_DIR:-}
file=${JIJM_PROJECT_MEMORY_FILE:-}
case "$file" in
  ''|.|..|*/*|*\\*|-*) exit 5 ;;
esac
[ -d "$dir" ] || exit 3
cd "$dir" 2>/dev/null || exit 4
[ -f "$file" ] || exit 6
size=$(wc -c < "$file" | tr -d '[:space:]')
printf 'JIJM_SIZE=%s\n' "$size"
head -c 65536 < "$file"
`

// projectMemoryRPC is the part of *hc.Client the panel uses. It is an
// interface only so tests can answer without a connection. Every read runs
// on the project's own machine, even for a local project, so the panel
// never touches a remote path here.
type projectMemoryRPC interface {
	Exec(ctx context.Context, spec hc.ExecSpec) (hc.ExecResult, error)
}

// fetchProjectMemory reads one listing or one document on the target
// machine. It is pure data: no App and no ui.Element cross the goroutine.
func fetchProjectMemory(ctx context.Context, client projectMemoryRPC, req projectMemoryRequest) projectMemoryData {
	if req.full {
		return fetchProjectMemoryListing(ctx, client, req)
	}
	return fetchProjectMemoryFile(ctx, client, req.target, req.dir, req.file)
}

func fetchProjectMemoryListing(ctx context.Context, client projectMemoryRPC, req projectMemoryRequest) projectMemoryData {
	configDir, physical, err := resolveRemoteProjectMemoryPaths(ctx, client, req.target.on, req.target.path)
	if err != nil {
		return projectMemoryData{err: i18n.T("Failed to locate the memory directory: ", "定位记忆目录失败：") + err.Error()}
	}
	dir := filepath.Join(configDir, "projects", encodeProjectDir(physical), "memory")
	data := projectMemoryData{dir: dir}
	entries, empty, failure := listProjectMemoryFiles(ctx, client, req.target, dir)
	if failure != "" {
		data.err = failure
		return data
	}
	data.entries = entries
	if empty || len(entries) == 0 {
		data.empty = true
		return data
	}
	name := projectMemoryDefaultFile(entries)
	data.file = name
	content := fetchProjectMemoryFile(ctx, client, req.target, dir, name)
	data.text, data.size = content.text, content.size
	data.truncated, data.err = content.truncated, content.err
	return data
}

func listProjectMemoryFiles(ctx context.Context, client projectMemoryRPC, target projectMemoryTarget, dir string) ([]projectMemoryEntry, bool, string) {
	result, err := client.Exec(ctx, hc.ExecSpec{
		On:      target.on,
		Cwd:     target.path,
		Env:     map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir},
		Line:    projectMemoryListScript,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		return nil, false, i18n.T("Cannot list memory files: ", "无法列出记忆文件：") + err.Error()
	}
	switch {
	case result.TimedOut:
		return nil, false, fmt.Sprintf(i18n.T("Listing memory files timed out (%s)", "列出记忆文件超时（%s）"), projectMemoryTimeout)
	case result.Code == nil:
		return nil, false, i18n.T("Cannot list memory files: command returned no exit code", "无法列出记忆文件：命令未返回退出码")
	case *result.Code == 0:
		entries := parseProjectMemoryEntries(result.Stdout)
		return entries, len(entries) == 0, ""
	case *result.Code == projectMemoryMissingExit:
		return nil, true, ""
	case *result.Code == projectMemoryDeniedExit:
		return nil, false, i18n.T("Cannot enter the memory directory", "无法进入记忆目录")
	default:
		return nil, false, i18n.T("Cannot list memory files: ", "无法列出记忆文件：") + projectMemoryExitReason(result)
	}
}

// fetchProjectMemoryFile reads one document at most
// projectMemoryPanelMaxFileBytes long and annotates a cut in the text
// itself, so the person sees why it ends early.
func fetchProjectMemoryFile(ctx context.Context, client projectMemoryRPC, target projectMemoryTarget, dir, name string) projectMemoryData {
	data := projectMemoryData{dir: dir, file: name}
	if !validProjectMemoryFileName(name) {
		data.err = i18n.T("Invalid file name: ", "文件名无效：") + name
		return data
	}
	result, err := client.Exec(ctx, hc.ExecSpec{
		On:      target.on,
		Cwd:     target.path,
		Env:     map[string]string{"JIJM_PROJECT_MEMORY_DIR": dir, "JIJM_PROJECT_MEMORY_FILE": name},
		Line:    projectMemoryReadScript,
		Timeout: projectMemoryTimeout,
	})
	if err != nil {
		data.err = i18n.T("Cannot read memory file: ", "无法读取记忆文件：") + err.Error()
		return data
	}
	switch {
	case result.TimedOut:
		data.err = fmt.Sprintf(i18n.T("Reading memory file timed out (%s)", "读取记忆文件超时（%s）"), projectMemoryTimeout)
		return data
	case result.Code == nil:
		data.err = i18n.T("Cannot read memory file: command returned no exit code", "无法读取记忆文件：命令未返回退出码")
		return data
	case *result.Code != 0:
		switch *result.Code {
		case projectMemoryMissingExit:
			data.err = i18n.T("Memory directory does not exist", "记忆目录不存在")
		case projectMemoryDeniedExit:
			data.err = i18n.T("Cannot enter the memory directory", "无法进入记忆目录")
		case projectMemoryNameExit:
			data.err = i18n.T("Invalid file name: ", "文件名无效：") + name
		case projectMemoryFileExit:
			data.err = i18n.T("Memory file does not exist: ", "记忆文件不存在：") + name
		default:
			data.err = i18n.T("Cannot read memory file: ", "无法读取记忆文件：") + projectMemoryExitReason(result)
		}
		return data
	}
	data.size, data.text = parseProjectMemoryDocument(result.Stdout)
	if data.size < int64(len(data.text)) {
		data.size = int64(len(data.text))
	}
	truncated := result.Truncated || data.size > projectMemoryPanelMaxFileBytes ||
		len(data.text) > projectMemoryPanelMaxFileBytes
	if len(data.text) > projectMemoryPanelMaxFileBytes {
		data.text = data.text[:projectMemoryPanelMaxFileBytes]
		// Do not cut a UTF-8 rune in half at the boundary.
		for len(data.text) > 0 {
			r, size := utf8.DecodeLastRuneInString(data.text)
			if r != utf8.RuneError || size > 1 {
				break
			}
			data.text = data.text[:len(data.text)-1]
		}
	}
	if truncated {
		data.truncated = true
		data.text = strings.TrimRight(data.text, "\n") + fmt.Sprintf(
			"\n\n[已截断：文件共 %s，仅显示前 %d KiB]",
			formatBytes(int(data.size)), projectMemoryPanelMaxFileBytes/1024)
	}
	return data
}

// projectMemoryExitReason keeps the remote's own words when it wrote any;
// otherwise the exit code is all there is to report.
func projectMemoryExitReason(result hc.ExecResult) string {
	if msg := strings.TrimSpace(result.Stderr); msg != "" && result.Code != nil {
		return fmt.Sprintf(i18n.T("exit code %d: %s", "退出码 %d：%s"), *result.Code, msg)
	}
	if result.Code != nil {
		return fmt.Sprintf(i18n.T("exit code %d", "退出码 %d"), *result.Code)
	}
	return i18n.T("Unknown error", "未知错误")
}
