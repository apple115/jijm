package remote

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"unicode/utf8"
)

const maxGitTextBytes = 300 << 10

func clampGitText(t GitText) GitText {
	if len(t.Text) <= maxGitTextBytes {
		return t
	}
	cut := maxGitTextBytes
	for cut > 0 && !utf8.RuneStart(t.Text[cut]) {
		cut--
	}
	t.Text = t.Text[:cut]
	t.Truncated = true
	return t
}

func nonNilGitStatus(result GitStatusResult) GitStatusResult {
	if result.Entries == nil {
		result.Entries = []GitEntry{}
	}
	if result.Log == nil {
		result.Log = []GitCommitSummary{}
	}
	result.Stat = clampGitText(result.Stat)
	return result
}

func gitDiffResultFits(result GitFileDiffResult) bool {
	raw, err := json.Marshal(result)
	return err == nil && len(raw) <= maxFilesResultBytes
}

func clampGitDiffResult(result GitFileDiffResult) GitFileDiffResult {
	result.Staged = clampGitText(result.Staged)
	result.Work = clampGitText(result.Work)
	for i := range result.UntrackedEntries {
		result.UntrackedEntries[i].Diff = clampGitText(result.UntrackedEntries[i].Diff)
	}
	if gitDiffResultFits(result) {
		return result
	}
	result.Truncated = true
	entries := result.UntrackedEntries
	result.UntrackedEntries = []GitUntrackedEntry{}
	best := 0
	lo, hi := 0, len(entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := result
		candidate.UntrackedEntries = entries[:mid]
		if gitDiffResultFits(candidate) {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	result.UntrackedEntries = append([]GitUntrackedEntry{}, entries[:best]...)

	for !gitDiffResultFits(result) {
		switch {
		case len(result.Work.Text) > 0 && len(result.Work.Text) >= len(result.Staged.Text):
			result.Work.Text = cutGitTextAt(result.Work.Text, len(result.Work.Text)/2)
			result.Work.Truncated = true
		case len(result.Staged.Text) > 0:
			result.Staged.Text = cutGitTextAt(result.Staged.Text, len(result.Staged.Text)/2)
			result.Staged.Truncated = true
		default:
			result.UntrackedEntries = []GitUntrackedEntry{}
			return result
		}
	}
	return result
}

func cutGitTextAt(text string, size int) string {
	if size >= len(text) {
		return text
	}
	if size < 0 {
		size = 0
	}
	for size > 0 && !utf8.RuneStart(text[size]) {
		size--
	}
	return text[:size]
}

func clampGitFullTextResult(result GitFullTextResult) GitFullTextResult {
	out := GitFullTextResult{Sections: []GitSectionFullText{}}
	for _, sec := range result.Sections {
		out.Sections = append(out.Sections, sec)
		raw, err := json.Marshal(out)
		if err != nil || len(raw) > maxFilesResultBytes {
			out.Sections = out.Sections[:len(out.Sections)-1]
		}
	}
	return out
}

func clampGitCommitResult(result GitCommitResult) GitCommitResult {
	result.Patch = clampGitText(result.Patch)
	return result
}

func gitCommitHashOK(hash string) bool {
	if len(hash) < 4 || len(hash) > 64 {
		return false
	}
	for _, r := range hash {
		if (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') {
			continue
		}
		return false
	}
	return true
}

const maxFilesResultBytes = MaxFrameSize - aeadTagSize - 1024

func clampGitRepos(result GitReposResult) GitReposResult {
	if result.Paths == nil {
		result.Paths = []string{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := GitReposResult{
		ProjectID: result.ProjectID, Root: result.Root,
		Paths: []string{}, Limited: true, Error: result.Error,
	}
	lo, hi := 0, len(result.Paths)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := GitReposResult{
			ProjectID: result.ProjectID, Root: result.Root,
			Paths: result.Paths[:mid], Limited: true, Error: result.Error,
		}
		if candidate.Paths == nil {
			candidate.Paths = []string{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampFilesList(result FilesListResult) FilesListResult {
	if result.Entries == nil {
		result.Entries = []FileEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := FilesListResult{Path: result.Path, Entries: []FileEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := FilesListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []FileEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampDirList(result DirListResult) DirListResult {
	if result.Entries == nil {
		result.Entries = []DirEntry{}
	}
	raw, err := json.Marshal(result)
	if err == nil && len(raw) <= maxFilesResultBytes {
		return result
	}
	best := DirListResult{Path: result.Path, Entries: []DirEntry{}}
	lo, hi := 0, len(result.Entries)
	for lo <= hi {
		mid := (lo + hi) / 2
		candidate := DirListResult{Path: result.Path, Entries: result.Entries[:mid]}
		if candidate.Entries == nil {
			candidate.Entries = []DirEntry{}
		}
		raw, err := json.Marshal(candidate)
		if err == nil && len(raw) <= maxFilesResultBytes {
			best = candidate
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func clampFilesRead(result FilesReadResult) FilesReadResult {
	for {
		raw, err := json.Marshal(result)
		if err == nil && len(raw) <= maxFilesResultBytes {
			return result
		}
		if len(result.ImageData) > 0 {
			result.ImageData = nil
			result.ImageMediaType = ""
			result.Binary = true
			continue
		}
		if err != nil || result.Text == "" {
			return result
		}
		cut := len(result.Text) * 3 / 4
		for cut > 0 && !utf8.RuneStart(result.Text[cut]) {
			cut--
		}
		result.Text = result.Text[:cut]
		result.Truncated = true
	}
}

func (c *conn) handleBotRPC(req request) bool {
	s := c.srv
	switch req.Method {
	case "bot.board":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return true
		}
		projectID, botID, ok := c.botScopeParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotBoardResult, error) {
			result, err := backend.BotBoard(projectID, botID)
			return normalizeBotBoard(result), err
		})

	case "bot.goals":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return true
		}
		projectID, botID, ok := c.botScopeParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotGoalsResult, error) {
			result, err := backend.BotGoals(projectID, botID)
			return clampBotGoals(result), err
		})

	case "bot.memory":
		backend, ok := s.backend.(BotBackend)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host does not serve the project bot")
			return true
		}
		projectID, botID, ok := c.botScopeParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotMemoryResult, error) {
			result, err := backend.BotMemory(projectID, botID)
			return clampBotMemory(result), err
		})

	case "bot.memory.save", "bot.memory.delete":
		backend, ok := s.backend.(BotMemoryEditor)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot edit bot memory")
			return true
		}
		var edit BotMemoryEdit
		deleting := req.Method == "bot.memory.delete"
		if err := decodeParams(req.Params, &edit); err != nil || strings.TrimSpace(edit.HomeID) == "" || strings.TrimSpace(edit.BotID) == "" || (deleting && strings.TrimSpace(edit.ID) == "") || (!deleting && (strings.TrimSpace(edit.Body) == "" || len(edit.Body) > BotBodyMaxBytes)) {
			c.respondError(req.ID, "bad_request", "invalid bot memory edit")
			return true
		}
		var result BotMemorySaved
		var callErr error
		s.callUIAsync(func() { result, callErr = backend.EditBotMemory(edit, deleting) }, func(ok bool) {
			c.respondUIResultBusy(req.ID, ok, "host is busy", result, callErr)
		})

	case "bot.rename":
		backend, ok := s.backend.(BotRenamer)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot rename the project bot")
			return true
		}
		chatID, name, ok := c.botRenameParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotRenameResult, error) { return backend.RenameBot(chatID, name) })

	case "bot.create":
		backend, ok := s.backend.(BotCreator)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot create project bots")
			return true
		}
		projectID, name, instructions, model, ok := c.botCreateParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotCreateResult, error) {
			return backend.CreateProjectBot(projectID, name, instructions, model)
		})

	case "bot.owner":
		backend, ok := s.backend.(BotOwnerSetter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot assign bots")
			return true
		}
		projectID, homeID, botID, ok := c.botOwnerParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotOwnerResult, error) {
			return backend.SetBotOwner(projectID, homeID, botID)
		})

	case "bot.delete":
		backend, ok := s.backend.(BotDeleter)
		if !ok {
			c.respondError(req.ID, "unsupported", "the host cannot delete bots")
			return true
		}
		homeID, botID, ok := c.botDeleteParam(req)
		if !ok {
			return true
		}
		runUIResult(c, req.ID, func() (BotDeleteResult, error) { return backend.DeleteBot(homeID, botID) })

	default:
		return false
	}
	return true
}

func (c *conn) handlePreviewOpenRPC(req request) {
	s := c.srv
	var params PreviewOpenParams
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return
	}
	result, err := s.openPreviewProxy(params.Host, params.Port, c.remoteAddr)
	if err != nil {
		c.respondError(req.ID, previewErrorCode(err), err.Error())
		return
	}
	s.logf("conn %s ip=%s: preview.open target=%s:%d url=%s tailscale=%v", c.id, c.remoteAddr, params.Host, params.Port, result.URL, result.Tailscale)
	c.respond(req.ID, result)

}

func (s *Server) openPreviewProxy(host string, port int, clientAddr string) (PreviewOpenResult, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return PreviewOpenResult{}, errors.New("remote: server closed")
	}
	if s.previewProxies == nil {
		s.previewProxies = newPreviewProxyManager()
	}
	mgr := s.previewProxies
	bindOverride := s.previewBindIP
	s.mu.Unlock()
	return mgr.open(context.Background(), host, port, bindOverride, previewClientIP(clientAddr))
}

func previewClientIP(remoteAddr string) net.IP {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return nil
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		trimmed = host
	}
	ip := net.ParseIP(strings.Trim(trimmed, "[]"))
	if ip4 := ip.To4(); ip4 != nil {
		return ip4
	}
	return ip
}

func previewErrorCode(err error) string {
	switch {
	case errors.Is(err, errPreviewBadTarget):
		return "bad_request"
	case errors.Is(err, errPreviewNoAddress):
		return "no_preview_address"
	case errors.Is(err, errPreviewTargetUnavailable):
		return "target_unavailable"
	default:
		return "internal"
	}
}

func (c *conn) botScopeParam(req request) (string, string, bool) {
	var params struct {
		ProjectID string `json:"project_id"`
		BotID     string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	projectID := strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", "", false
	}
	return projectID, strings.TrimSpace(params.BotID), true
}

func (c *conn) botCreateParam(req request) (projectID, name, instructions, model string, ok bool) {
	var params struct {
		ProjectID    string `json:"project_id"`
		Name         string `json:"name"`
		Instructions string `json:"instructions"`
		Model        string `json:"model"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	return projectID, params.Name, params.Instructions, params.Model, true
}

func (c *conn) botOwnerParam(req request) (projectID, homeID, botID string, ok bool) {
	var params struct {
		ProjectID string `json:"project_id"`
		HomeID    string `json:"home_id"`
		BotID     string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", "", false
	}
	projectID = strings.TrimSpace(params.ProjectID)
	if projectID == "" {
		c.respondError(req.ID, "bad_request", "project_id required")
		return "", "", "", false
	}
	return projectID, strings.TrimSpace(params.HomeID), strings.TrimSpace(params.BotID), true
}

func (c *conn) botDeleteParam(req request) (homeID, botID string, ok bool) {
	var params struct {
		HomeID string `json:"home_id"`
		BotID  string `json:"bot_id"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	homeID = strings.TrimSpace(params.HomeID)
	if homeID == "" {
		c.respondError(req.ID, "bad_request", "home_id required")
		return "", "", false
	}
	return homeID, strings.TrimSpace(params.BotID), true
}

func (c *conn) botRenameParam(req request) (chatID, name string, ok bool) {
	var params struct {
		ChatID string `json:"chat_id"`
		Name   string `json:"name"`
	}
	if err := decodeParams(req.Params, &params); err != nil {
		c.respondError(req.ID, "bad_request", "malformed params")
		return "", "", false
	}
	chatID = strings.TrimSpace(params.ChatID)
	if chatID == "" {
		c.respondError(req.ID, "bad_request", "chat_id required")
		return "", "", false
	}
	return chatID, params.Name, true
}
