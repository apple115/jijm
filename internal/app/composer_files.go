package app

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"jijm/internal/hc"
	"jijm/internal/host"
)

const (
	composerFileLimit    = 40
	composerFileDebounce = 160 * time.Millisecond
	composerFileTimeout  = 3 * time.Second
)

type composerMention struct {
	start, end int // rune offsets, including the @ token
	query      string
}

type composerFileState struct {
	open, dismissed, loading, loaded, limited bool
	dismissedDraft, draft, query, err         string
	target                                    filesTarget
	mention                                   composerMention
	cursor, generation, seq                   int
	reveal                                    bool
	hits                                      []filesHit
	cancel                                    context.CancelFunc
	keys                                      []int
}

// Complete only a token at the caret. Quotes allow spaces while searching;
// completed quoted paths and machine/path objects are inert references.
func composerMentionAt(text string, start, end int) (composerMention, bool) {
	r := []rune(text)
	if start != end || end < 0 || end > len(r) {
		return composerMention{}, false
	}
	for i := end - 1; i >= 0; i-- {
		if r[i] == '\n' {
			break
		}
		if r[i] != '@' || i > 0 && !unicode.IsSpace(r[i-1]) && !strings.ContainsRune("([{", r[i-1]) {
			continue
		}
		query := string(r[i+1 : end])
		quoted := strings.HasPrefix(query, "\"")
		if quoted {
			query = strings.TrimPrefix(query, "\"")
			if strings.ContainsAny(query, "\"\n\r") {
				return composerMention{}, false
			}
		} else if strings.ContainsFunc(query, unicode.IsSpace) || strings.ContainsAny(query, "\"{}") {
			return composerMention{}, false
		}
		stop := end
		for stop < len(r) {
			if r[stop] == '\n' || (!quoted && unicode.IsSpace(r[stop])) {
				break
			}
			if quoted && r[stop] == '"' {
				stop++
				break
			}
			stop++
		}
		return composerMention{start: i, end: stop, query: query}, true
	}
	return composerMention{}, false
}

func (a *App) composerFileTarget(chat *chatState) (filesTarget, bool) {
	if chat == nil || chat.meta.ProjectID == "" {
		return filesTarget{}, false
	}
	if a.chatIsRemote(chat) {
		return filesTarget{
			key:  "remote:" + chat.meta.ID + "\x00" + chat.meta.ProjectID,
			on:   remoteHostName(chat),
			root: remoteFilesRoot,
		}, true
	}
	p, ok := a.projectByID(chat.meta.ProjectID)
	if !ok || !filepath.IsAbs(p.Path) {
		return filesTarget{}, false
	}
	return filesTarget{key: "project:" + p.ID, on: p.Machine, root: filepath.Clean(p.Path)}, true
}

func (s *composerFileState) stop() {
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}
	s.seq++
	s.loading = false
}

func (s *composerFileState) dismiss(draft string) {
	s.stop()
	s.open, s.dismissed, s.dismissedDraft = false, true, draft
	s.keys = nil
}

func (a *App) refreshComposerFiles(chat *chatState, draft string, start, end int, focused bool) {
	s := &chat.composer.files
	mention, valid := composerMentionAt(draft, start, end)
	if draft != s.dismissedDraft {
		s.dismissed = false
	}
	if !valid || !focused || s.dismissed {
		if s.open || s.loading {
			s.stop()
		}
		s.open = false
		return
	}
	target, ok := a.composerFileTarget(chat)
	changed := !s.open || s.target != target || s.query != mention.query || s.generation != chat.generation
	s.open, s.draft, s.mention = true, draft, mention
	if !changed {
		return
	}
	s.stop()
	s.target, s.query, s.generation = target, mention.query, chat.generation
	s.cursor, s.reveal, s.loaded, s.err = 0, true, false, ""
	s.hits, s.limited = nil, false
	if !ok {
		s.err = "未选择聊天项目"
		return
	}
	a.searchComposerFiles(chat)
}

func (a *App) searchComposerFiles(chat *chatState) {
	s := &chat.composer.files
	s.stop()
	s.err, s.loaded = "", false
	if isRemoteFilesTarget(s.target) {
		a.searchRemoteComposerFiles(chat)
		return
	}
	client := a.filesClient()
	if client == nil {
		s.err = "hc 未连接"
		return
	}
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, composerFileTimeout)
	s.cancel, s.loading = cancel, true
	seq, gen, target, query := s.seq, chat.generation, s.target, s.query
	go func() {
		defer cancel()
		timer := time.NewTimer(composerFileDebounce)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		reply, err := searchComposerFilePaths(ctx, client, target, query)
		a.submit(func() { a.applyComposerFiles(chat, seq, gen, target, reply, err) })
	}()
}

func (a *App) applyComposerFiles(chat *chatState, seq, gen int, target filesTarget, reply filesReply, err error) {
	s := &chat.composer.files
	current, ok := a.composerFileTarget(chat)
	if s.seq != seq || chat.generation != gen || s.target != target || !ok || current != target {
		return
	}
	s.loading, s.cancel = false, nil
	// An inactive chat may keep its own draft, but its old lookup never owns
	// the shared input or the next active chat's menu.
	if a.active() != chat {
		s.open, s.loaded = false, false
		return
	}
	if err != nil {
		s.err = err.Error()
		return
	}
	if isRemoteFilesTarget(target) {
		s.loaded, s.err, s.limited = true, "", reply.Limited
		s.hits = nil
		for _, hit := range reply.Hits {
			rel := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(hit.Path)), "./")
			if rel == "" || rel == "." || strings.HasPrefix(rel, "../") || strings.HasPrefix(rel, "/") {
				continue
			}
			name := strings.TrimSpace(hit.Name)
			if name == "" {
				name = rel
			}
			s.hits = append(s.hits, filesHit{Path: filepath.Join(target.root, filepath.FromSlash(rel)), Name: name})
			if len(s.hits) == composerFileLimit {
				s.limited = true
				break
			}
		}
		s.cursor, s.reveal = 0, true
		return
	}
	s.loaded, s.err, s.limited = true, "", reply.Limited
	s.hits = nil
	for _, hit := range reply.Hits {
		if !filepath.IsAbs(hit.Path) || hit.Path == target.root || !filesInside(target.root, hit.Path) {
			continue
		}
		hit.Name, _ = filepath.Rel(target.root, hit.Path)
		s.hits = append(s.hits, hit)
		if len(s.hits) == composerFileLimit {
			s.limited = s.limited || len(reply.Hits) > composerFileLimit
			break
		}
	}
	s.cursor, s.reveal = 0, true
}

func composerFileReference(target filesTarget, path string) string {
	if isRemoteFilesTarget(target) {
		quoted, _ := json.Marshal(path)
		return "@" + string(quoted)
	}
	if target.on == "" {
		quoted, _ := json.Marshal(path)
		return "@" + string(quoted)
	}
	ref := struct {
		Machine string `json:"machine"`
		Path    string `json:"path"`
	}{target.on, path}
	quoted, _ := json.Marshal(ref)
	return "@" + string(quoted)
}

func insertComposerFile(draft string, mention composerMention, target filesTarget, hit filesHit) (string, int) {
	r := []rune(draft)
	path := hit.Path
	if isRemoteFilesTarget(target) {
		path = hit.Name
	}
	ref := composerFileReference(target, path) + " "
	return string(r[:mention.start]) + ref + string(r[mention.end:]), mention.start + len([]rune(ref))
}

func (a *App) remoteComposerPanel(chat *chatState) (remotePanelTarget, bool) {
	if chat == nil {
		return remotePanelTarget{}, false
	}
	projectID := a.remoteChatProject(chat)
	link := a.remoteChatLinkForHost(chat.meta.HostID)
	if projectID == "" || link == nil || link.ChatID() != chat.meta.ID || link.State() != remoteChatOnline {
		return remotePanelTarget{}, false
	}
	return remotePanelTarget{link: link, chatID: chat.meta.ID, projectID: projectID, host: remoteHostName(chat)}, true
}

func (a *App) remoteFileSearcher(target remotePanelTarget) host.FileSearch {
	h, ok := a.remoteHost(target).(*host.RemoteHost)
	if !ok {
		return nil
	}
	return h.Search()
}

func (a *App) searchRemoteComposerFiles(chat *chatState) {
	s := &chat.composer.files
	panel, ok := a.remoteComposerPanel(chat)
	if !ok {
		s.err = "host 未连接，无法检索文件"
		return
	}
	search := a.remoteFileSearcher(panel)
	if search == nil || !search.CanSearch() {
		s.err = "host 版本过旧，无法检索文件"
		return
	}
	ctx := a.runCtx
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, composerFileTimeout)
	s.cancel, s.loading = cancel, true
	seq, gen, target, query := s.seq, chat.generation, s.target, s.query
	projectID := panel.projectID
	go func() {
		defer cancel()
		timer := time.NewTimer(composerFileDebounce)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		reply, err := remoteComposerSearch(ctx, search, projectID, query)
		a.submit(func() { a.applyComposerFiles(chat, seq, gen, target, reply, err) })
	}()
}

func remoteComposerSearch(ctx context.Context, search host.FileSearch, projectID, query string) (filesReply, error) {
	res, err := search.SearchFiles(ctx, host.ProjectRef{ProjectID: projectID}, query, composerFileLimit)
	if err != nil {
		return filesReply{}, err
	}
	reply := filesReply{Limited: res.Truncated, Hits: make([]filesHit, 0, len(res.Paths))}
	for _, path := range res.Paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		reply.Hits = append(reply.Hits, filesHit{Path: path, Name: path})
	}
	return reply, nil
}

// Like Files, this runs through hc on the captured machine. It enumerates
// regular paths only: no file bodies, symlink traversal, shell interpolation,
// or unbounded directory reads. The helper also has a remote-side deadline.
const composerFilesHelper = `import os, sys, json, time, stat
r = json.load(sys.stdin)
root = os.path.realpath(r['root'])
query = r['query'].casefold()
hits, pending, count = [], [r['root']], 0
limited = False
deadline = time.monotonic() + 1.0
ignore = {'.git', 'node_modules', 'vendor', '.venv', 'dist', 'build'}
try:
    if not os.path.isdir(root): raise ValueError('项目目录不存在')
    while pending and not limited:
        base = pending.pop()
        if os.path.commonpath([root, os.path.realpath(base)]) != root: continue
        children = []
        with os.scandir(base) as entries:
            for entry in entries:
                count += 1
                if count > 6000 or time.monotonic() >= deadline:
                    limited = True
                    break
                if entry.is_symlink(): continue
                if entry.is_dir(follow_symlinks=False):
                    if entry.name not in ignore: children.append(entry.path)
                    continue
                if not entry.is_file(follow_symlinks=False): continue
                if os.path.commonpath([root, os.path.realpath(entry.path)]) != root: continue
                rel = os.path.relpath(entry.path, r['root'])
                if query not in rel.casefold(): continue
                hits.append(dict(path=entry.path, name=rel))
                if len(hits) >= 40:
                    limited = True
                    break
        pending.extend(sorted(children, reverse=True))
    hits.sort(key=lambda h: (not os.path.basename(h['name']).casefold().startswith(query), h['name'].casefold()))
    print(json.dumps(dict(hits=hits, limited=limited)))
except Exception as e:
    print(json.dumps(dict(error=str(e))))
`

func searchComposerFilePaths(ctx context.Context, client filesRPC, target filesTarget, query string) (filesReply, error) {
	input, err := json.Marshal(struct {
		Root  string `json:"root"`
		Query string `json:"query"`
	}{target.root, query})
	if err != nil {
		return filesReply{}, err
	}
	result, err := client.Exec(ctx, hc.ExecSpec{On: target.on, Argv: []string{"python3", "-I", "-c", composerFilesHelper}, Input: input, Timeout: composerFileTimeout})
	if err != nil {
		return filesReply{}, err
	}
	if result.TimedOut || result.Truncated || result.Code == nil || *result.Code != 0 {
		return filesReply{}, fmt.Errorf("文件检索失败（超时=%t，输出截断=%t）：%s", result.TimedOut, result.Truncated, strings.TrimSpace(result.Stderr))
	}
	var reply filesReply
	if err := json.Unmarshal([]byte(result.Stdout), &reply); err != nil {
		return reply, fmt.Errorf("文件检索返回无效数据：%w", err)
	}
	if reply.Error != "" {
		return reply, fmt.Errorf("%s", reply.Error)
	}
	return reply, nil
}
