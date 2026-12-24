package app

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"jijm/internal/claude"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/review"
)

const (
	auditSupported   = "supported"
	auditUnsupported = "unsupported"
	auditNeedsHost   = "needs-host"
)

type auditResult struct {
	local, remote, evidence string
}

func auditOneLine(s string) string {
	s = strings.ReplaceAll(s, "\t", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.Join(strings.Fields(s), " ")
}

const (
	auditLocalChatID  = "a11c0001"
	auditRemoteChatID = "a11c0002"
	auditLocalProjID  = "a11c1001"
	auditRemoteProjID = "a11c1002"
	auditRemoteHostID = "a11c2002"
)

type auditFixture struct {
	t      *testing.T
	app    *App
	local  *chatState
	remote *chatState
}

func newAuditFixture(t *testing.T) *auditFixture {
	t.Helper()
	t.Setenv("JIJM_SETTINGS", t.TempDir()+"/settings.json")
	t.Setenv("JIJM_DOCS", "")
	a := New("")
	svc := mustOpenLocalDocs(t, t.TempDir())
	a.localDocs = svc
	a.runCtx = context.Background()
	a.projects = []Project{
		{ID: auditLocalProjID, Name: "audit local", Path: t.TempDir()},
		{ID: auditRemoteProjID, Name: "audit remote", HostID: auditRemoteHostID, Path: "/srv/audit-remote"},
	}
	a.projectsLoaded = true

	local := &chatState{meta: Chat{
		ID: auditLocalChatID, Title: "audit local", ProjectID: auditLocalProjID,
		HostID: svc.DeviceID(), Created: time.Now().Unix(), Updated: time.Now().UnixMilli(),
	}}
	remote := &chatState{meta: Chat{
		ID: auditRemoteChatID, Title: "audit remote", ProjectID: auditRemoteProjID,
		HostID: auditRemoteHostID, Host: "audit-host", Created: time.Now().Unix(), Updated: time.Now().UnixMilli(),
	}}
	local.list.FollowEnd = true
	remote.list.FollowEnd = true
	a.chats = []*chatState{local, remote}
	a.activeChatID = local.meta.ID
	a.chat = local.items
	f := &auditFixture{t: t, app: a, local: local, remote: remote}
	f.selectChat(local)
	return f
}

func (f *auditFixture) selectChat(c *chatState) {
	f.t.Helper()
	f.app.activeChatID = c.meta.ID
	f.app.chat = c.items
	f.app.draft = c.draft
	f.app.draftImages = c.images
	f.app.selectedProjectID = c.meta.ProjectID
	f.app.chatFollowEnd = c.list.FollowEnd
}

func (f *auditFixture) render(c *chatState, configure func()) *ui.Tester {
	f.selectChat(c)
	if configure != nil {
		configure()
	}
	tt := ui.NewTester(f.app.View, float32(1400), float32(860))
	tt.Frame()
	return tt
}

func auditRailHas(t *testing.T, tt *ui.Tester, labels ...string) []string {
	t.Helper()
	var found []string
	for _, label := range labels {
		if _, ok := tt.Find(label); !ok {
			t.Errorf("tool rail does not show %q: %v", label, tt.Texts())
			continue
		}
		found = append(found, label)
	}
	return found
}

func auditText(t *testing.T, tt *ui.Tester, want string) bool {
	t.Helper()
	if !tt.HasText(want) {
		t.Errorf("rendered frame does not show %q: %v", want, tt.Texts())
		return false
	}
	return true
}

func auditChatNotice(c *chatState, want string) bool {
	if c == nil {
		return false
	}
	for _, item := range c.items {
		if item.Kind == ChatNotice && strings.Contains(item.Text, want) {
			return true
		}
	}
	return false
}

type auditSession struct {
	mu         sync.Mutex
	turns      int
	interrupts int
	models     []string
	efforts    []string
	permission []string
	decisions  []bool
	answers    []map[string]string
	mcpStatus  int
	mcpSets    int
	mcpReconn  int
}

func (s *auditSession) Turn(context.Context, string, ...claude.Image) error {
	s.mu.Lock()
	s.turns++
	s.mu.Unlock()
	return nil
}
func (s *auditSession) Interrupt(context.Context) error {
	s.mu.Lock()
	s.interrupts++
	s.mu.Unlock()
	return nil
}
func (s *auditSession) SetModel(model string, _ int) error {
	s.mu.Lock()
	s.models = append(s.models, model)
	s.mu.Unlock()
	return nil
}
func (s *auditSession) SetEffort(effort string, _ int) error {
	s.mu.Lock()
	s.efforts = append(s.efforts, effort)
	s.mu.Unlock()
	return nil
}
func (s *auditSession) SetPermissionMode(mode string, _ int) error {
	s.mu.Lock()
	s.permission = append(s.permission, mode)
	s.mu.Unlock()
	return nil
}
func (s *auditSession) DecidePermission(_ int, allow bool) error {
	s.mu.Lock()
	s.decisions = append(s.decisions, allow)
	s.mu.Unlock()
	return nil
}
func (s *auditSession) AnswerQuestion(_ int, answers map[string]string) error {
	s.mu.Lock()
	s.answers = append(s.answers, answers)
	s.mu.Unlock()
	return nil
}
func (s *auditSession) Close() error                  { return nil }
func (s *auditSession) Events() <-chan claude.Message { return nil }

func (s *auditSession) counts() (models, efforts, permission, decisions, answers, mcp int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.models), len(s.efforts), len(s.permission), len(s.decisions), len(s.answers), s.mcpStatus + s.mcpSets + s.mcpReconn
}

func auditStatus(ok bool) string {
	if ok {
		return auditSupported
	}
	return auditUnsupported
}

func auditDiffPreview(t *testing.T) auditResult {
	f := newAuditFixture(t)
	remoteOrigin := f.app.chatFileOriginFor(f.remote)
	if !isRemoteFilesTarget(remoteOrigin.Target) {
		t.Fatalf("remote chat file origin is not a remote target: %+v", remoteOrigin.Target)
	}
	f.selectChat(f.remote)
	beforeNotices := len(f.app.notices)
	f.app.openChatFile(remoteOrigin, chatFileRef{Path: "README.md"}, &chatFileDiffRequest{workspace: true})
	// The refusal is in place now: the Files panel's error state carries
	// the offline reason and no global notice is raised.
	refusedText := f.app.files.data.err
	refused := refusedText != "" && f.app.files.req.diff == nil &&
		len(f.app.notices) == beforeNotices

	f.selectChat(f.local)
	localOrigin := f.app.chatFileOriginFor(f.local)
	if isRemoteFilesTarget(localOrigin.Target) {
		t.Fatalf("local chat file origin became remote: %+v", localOrigin.Target)
	}
	f.app.openChatFile(localOrigin, chatFileRef{Path: "README.md"}, &chatFileDiffRequest{workspace: true})
	localDiff := f.app.files.req.diff != nil
	if !refused || !localDiff {
		t.Errorf("diff evidence: remote offline diff err=%q local diff request=%v", refusedText, localDiff)
	}
	remoteStatus := auditUnsupported
	if refused {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localDiff),
		remote: remoteStatus,
		evidence: fmt.Sprintf("remote diff with no link put %q in the Files panel error state (no global notice) and installed no local diff; local openChatFile installed files.request.diff=%v; a live remote tool patch and workspace diff are read through the host link in TestParityAppRemoteToolPatchDiffOpens and TestParityAppRemoteWorkspaceDiffReadsHostGit; a dirty Files draft still refuses a workspace diff, and commit/range review still has no git.review RPC",
			refusedText, localDiff),
	}
}

func auditTerminalTab(t *testing.T) auditResult {
	f := newAuditFixture(t)
	railLocal := f.render(f.local, func() { f.app.git.open = false; f.app.inspector.tab = inspectorGit })
	auditRailHas(t, railLocal, "rail tool terminal")
	localPanel := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorTerminal
	})
	localBlocked := localPanel.HasText("此会话在")
	railRemote := f.render(f.remote, func() { f.app.git.open = false; f.app.inspector.tab = inspectorGit })
	auditRailHas(t, railRemote, "rail tool terminal")
	remotePanel := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorTerminal
	})
	remoteBlocked := remotePanel.HasText("此会话在 audit-host 上运行") && remotePanel.HasText("host 未配对")
	if localBlocked || !remoteBlocked {
		t.Errorf("terminal panel: local blocked=%v remote blocked=%v", localBlocked, remoteBlocked)
	}
	return auditResult{
		local:    auditSupported,
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("rail entry in both; local host-unavailable=%v; remote host-unavailable=%v (needs live link for terminal.attach/keys)", localBlocked, remoteBlocked),
	}
}

func auditFilesPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail files")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
	})
	localBlocked := local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail files")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorFiles
	})
	remoteBlocked := remote.HasText("此会话在 audit-host 上运行") && remote.HasText("host 未配对")
	if localBlocked || !remoteBlocked {
		t.Errorf("files panel: local blocked=%v remote blocked=%v", localBlocked, remoteBlocked)
	}
	return auditResult{
		local:    auditSupported,
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("rail entry in both; local host-unavailable=%v; remote host-unavailable=%v (Files reads files.list/files.read on the live link)", localBlocked, remoteBlocked),
	}
}

func auditGitPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail changes", "rail history")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
	})
	localBlocked := local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail changes", "rail history")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGit
	})
	remoteBlocked := remote.HasText("此会话在 audit-host 上运行") && remote.HasText("host 未配对")
	if localBlocked || !remoteBlocked {
		t.Errorf("git panel: local blocked=%v remote blocked=%v", localBlocked, remoteBlocked)
	}
	return auditResult{
		local:    auditSupported,
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("rail entry in both; local host-unavailable=%v; remote host-unavailable=%v (remote Git reads git.status/git.diff over the live link)", localBlocked, remoteBlocked),
	}
}

func auditGitHubPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail tool github")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGitHub
	})
	remoteActive := f.app.remoteGitHubActive()
	remoteOffline := f.app.remoteGitHubOffline()
	remoteText := remote.HasText("主机离线") && remote.HasText("audit-host 的连接已断开")
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail tool github")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.tab = inspectorGitHub
	})
	localRemote := f.app.remoteGitHubActive()
	if !remoteActive || !remoteOffline || !remoteText || localRemote || local.HasText("主机离线") {
		t.Errorf("github evidence: remoteActive=%v remoteOffline=%v remoteText=%v localRemote=%v localOfflineText=%v",
			remoteActive, remoteOffline, remoteText, localRemote, local.HasText("主机离线"))
	}
	return auditResult{
		local:    auditSupported,
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("rail entry in both; remoteGitHubActive(remote)=%v offline=%v rendered offline state=%v; local remote-active=%v (remote reads git.repos/github.snapshot over the link)", remoteActive, remoteOffline, remoteText, localRemote),
	}
}

type auditFilesRPC struct {
	mu    sync.Mutex
	execs []hc.ExecSpec
	reads int
}

func (r *auditFilesRPC) Exec(_ context.Context, spec hc.ExecSpec) (hc.ExecResult, error) {
	r.mu.Lock()
	r.execs = append(r.execs, spec)
	r.mu.Unlock()
	code := int32(0)
	return hc.ExecResult{Code: &code, Stdout: `{"hits":[]}`}, nil
}
func (r *auditFilesRPC) FileRead(context.Context, string, string) (string, error) {
	r.mu.Lock()
	r.reads++
	r.mu.Unlock()
	return "", nil
}
func (r *auditFilesRPC) count() (int, []hc.ExecSpec) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.execs), append([]hc.ExecSpec(nil), r.execs...)
}

func auditAtFileSearch(t *testing.T) auditResult {
	f := newAuditFixture(t)
	rpc := &auditFilesRPC{}
	f.app.files.rpc = rpc
	f.app.post = func(fn func()) { fn() }

	f.selectChat(f.local)
	f.app.draft = ""
	f.app.refreshComposerFiles(f.local, "@", 1, 1, true)
	if !auditWaitFilesExec(t, rpc, 1) {
		t.Fatalf("local @ search did not use the files RPC")
	}
	localCount, localSpecs := rpc.count()

	rpc2 := &auditFilesRPC{}
	f.app.files.rpc = rpc2
	f.selectChat(f.remote)
	f.app.draft = ""
	f.app.refreshComposerFiles(f.remote, "@", 1, 1, true)
	remoteCount, _ := rpc2.count()
	remoteTarget, ok := f.app.composerFileTarget(f.remote)
	if !ok {
		t.Fatalf("remote @ search has no target")
	}
	remoteState := f.remote.composer.files
	remoteHostSearch := isRemoteFilesTarget(remoteTarget) && remoteCount == 0 &&
		!remoteState.loading && remoteState.err == "host 未连接，无法检索文件"
	remoteFilesActive := f.app.remoteFilesActive()
	if !remoteHostSearch {
		t.Errorf("@ file search: remote execs=%d target=%+v state=%+v remoteFilesActive=%v",
			remoteCount, remoteTarget, remoteState, remoteFilesActive)
	}
	remoteStatus := auditUnsupported
	if remoteHostSearch {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditSupported,
		remote: remoteStatus,
		evidence: fmt.Sprintf("local @ search filesRPC execs=%d on=%q; remote @ search routes to host files.search, issued 0 machine.exec calls here, and with no link the composer said %q (target root=%q); remoteFilesActive=%v; live host search proven by TestParityAppRemoteComposerSearchCallsHostFilesSearch",
			localCount, localSpecs[0].On, remoteState.err, remoteTarget.Root, remoteFilesActive),
	}
}

func auditWaitFilesExec(t *testing.T, rpc *auditFilesRPC, want int) bool {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		n, _ := rpc.count()
		if n >= want {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func auditImagesAttachments(t *testing.T) auditResult {
	f := newAuditFixture(t)
	img := ChatImage{Name: "audit.png", MediaType: "image/png", Data: []byte{0x89, 'P', 'N', 'G'}}
	f.selectChat(f.remote)
	f.app.draft = "with picture"
	f.app.addDraftImages([]ChatImage{img})
	ready, note := f.app.composerSendReady(f.remote)
	remoteTT := f.render(f.remote, nil)
	chip := false
	if _, ok := remoteTT.Find("attachment 1 audit.png"); ok {
		chip = true
	}
	f.app.sendRemoteTurn(f.remote, "with picture", f.app.draftImages, nil)
	persisted := 0
	for _, item := range f.remote.items {
		if item.Kind == ChatUser && len(item.Images) == 1 && item.DocID != "" {
			persisted++
		}
	}
	f.selectChat(f.local)
	f.app.draft = "with picture"
	f.app.addDraftImages([]ChatImage{img})
	localReady, _ := f.app.composerSendReady(f.local)
	localTT := f.render(f.local, nil)
	localChip := false
	if _, ok := localTT.Find("attachment 1 audit.png"); ok {
		localChip = true
	}
	localOK := localReady && localChip
	remoteOK := ready && note == "" && chip && persisted == 1
	if !localOK || !remoteOK {
		t.Errorf("attachments: local ready=%v chip=%v; remote ready=%v note=%q chip=%v persisted rows=%d",
			localReady, localChip, ready, note, chip, persisted)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditStatus(remoteOK),
		evidence: fmt.Sprintf("local composer ready=%v attachment chip=%v; remote composer ready=%v chip=%v, sendRemoteTurn persisted image rows=%d with document ids", localReady, localChip, ready, chip, persisted),
	}
}

func auditNotifications(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.app.windowActive = func() bool { return true }
	f.selectChat(f.local)
	before := len(f.app.notices)
	f.app.notifyChatPrompt(f.remote, "Claude 提问：audit")
	remoteToast := false
	for _, n := range f.app.notices[before:] {
		if strings.Contains(n.text, "audit remote") {
			remoteToast = true
		}
	}
	f.selectChat(f.remote)
	before = len(f.app.notices)
	f.app.notifyChatPrompt(f.local, "Claude 提问：audit")
	localToast := false
	for _, n := range f.app.notices[before:] {
		if strings.Contains(n.text, "audit local") {
			localToast = true
		}
	}
	localOK, remoteOK := localToast, remoteToast
	if !localOK || !remoteOK {
		t.Errorf("notification: local toast=%v remote toast=%v", localToast, remoteToast)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditStatus(remoteOK),
		evidence: fmt.Sprintf("notifyChatPrompt produced a background toast for local=%v and remote=%v; the path consults no chatIsRemote branch", localToast, remoteToast),
	}
}

func auditFailedRetry(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.remote.items = append(f.remote.items, ChatItem{
		ID: "msg:1", Kind: ChatUser, Text: "failed", DocID: "doc:1", ExecState: "error",
	})
	remoteTT := f.render(f.remote, nil)
	remoteRetry, remoteRetryOK := remoteTT.AccessNamed("retry message")
	f.selectChat(f.remote)
	f.app.retryRemoteUserItem(f.remote, f.remote.items[0])
	remoteBlocked := auditChatNotice(f.remote, "host 未连接，无法重试")

	f.local.items = append(f.local.items, ChatItem{
		ID: "msg:1", Kind: ChatUser, Text: "failed", Undelivered: true,
	})
	localTT := f.render(f.local, nil)
	localResend, localResendOK := localTT.AccessNamed("resend message")
	localOK := localResendOK && !localResend.Disabled
	remoteOK := remoteRetryOK && !remoteRetry.Disabled && remoteBlocked
	if !localOK || !remoteOK {
		t.Errorf("retry: local resend=%v/%v; remote retry=%v/%v blocked=%v",
			localResendOK, localResend, remoteRetryOK, remoteRetry, remoteBlocked)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("local undelivered row exposes enabled 重发=%v; remote failed row exposes 重试=%v and with no link said host-unavailable=%v", localOK, remoteOK, remoteBlocked),
	}
}

func auditArchive(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localChanged, localErr := f.app.applyChatArchive(f.local, true, time.Now())
	remoteChanged, remoteErr := f.app.applyChatArchive(f.remote, true, time.Now())
	localOK := localChanged && localErr == nil && f.local.meta.ArchivedAt > 0
	remoteOK := remoteChanged && remoteErr == nil && f.remote.meta.ArchivedAt > 0
	if !localOK || !remoteOK {
		t.Errorf("archive: local changed=%v err=%v stamp=%d; remote changed=%v err=%v stamp=%d",
			localChanged, localErr, f.local.meta.ArchivedAt, remoteChanged, remoteErr, f.remote.meta.ArchivedAt)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditStatus(remoteOK),
		evidence: fmt.Sprintf("applyChatArchive idle local changed=%v stamp=%d; remote changed=%v stamp=%d", localChanged, f.local.meta.ArchivedAt, remoteChanged, f.remote.meta.ArchivedAt),
	}
}

func auditReview(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.selectChat(f.local)
	localOK := f.app.gitCanReview()
	f.selectChat(f.remote)
	remoteOK := f.app.gitCanReview()
	gitHost, files, _ := remoteReviewTestHost(t)
	commitRequest := remoteReviewTestRequest(review.Commit)
	commitRequest.Commit = "abc123"
	_, commitErr := captureRemoteGitReview(context.Background(), gitHost, files,
		host.ProjectRef{ProjectID: "proj", Machine: "host"}, "/host/work", "/host/work", commitRequest)
	commitUnsupported := commitErr != nil && strings.Contains(commitErr.Error(), "git.review")
	localEvidence := localOK
	remoteEvidence := !remoteOK
	if !localEvidence || !remoteEvidence || !commitUnsupported {
		t.Errorf("review: local can=%v; remote can=%v; commit err=%v",
			localOK, remoteOK, commitErr)
	}
	remoteStatus := auditUnsupported
	if remoteEvidence && commitUnsupported {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localEvidence),
		remote: remoteStatus,
		evidence: fmt.Sprintf("local gitCanReview=%v; remote offline gitCanReview=%v; commit/range still unsupported because the host has no git.review RPC (capture error %q); a live host builds the workspace/staged snapshot from git.status/git.diff/files (TestParityAppRemoteReviewCaptureWiring)",
			localOK, remoteOK, commitErr),
	}
}

func auditHeaderControls(t *testing.T) auditResult {
	f := newAuditFixture(t)
	local := f.render(f.local, nil)
	localFound := true
	for _, label := range []string{"chat search", "settings", "new chat"} {
		if _, ok := local.AccessNamed(label); !ok {
			localFound = false
			t.Errorf("local header missing %q", label)
		}
	}
	remote := f.render(f.remote, nil)
	remoteFound := true
	for _, label := range []string{"chat search", "settings", "new chat"} {
		if _, ok := remote.AccessNamed(label); !ok {
			remoteFound = false
			t.Errorf("remote header missing %q", label)
		}
	}
	return auditResult{
		local:    auditStatus(localFound),
		remote:   auditStatus(remoteFound),
		evidence: fmt.Sprintf("chat header controls chat search/settings/new chat rendered local=%v remote=%v", localFound, remoteFound),
	}
}
