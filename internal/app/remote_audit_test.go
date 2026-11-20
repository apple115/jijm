package app

import (
	"context"
	"encoding/json"
	"errors"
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

func TestRemoteCapabilityAudit(t *testing.T) {
	cases := []struct {
		id, name string
		probe    func(t *testing.T) auditResult
	}{
		{"slash-commands", "SDK 与斜杠命令及补全", auditSlashCommands},
		{"skills-apply", "Skills 导入与应用", auditSkillsApply},
		{"mcp-manage", "MCP 管理", auditMCPManage},
		{"diff-preview", "diff 预览", auditDiffPreview},
		{"terminal-tab", "本地终端 tab", auditTerminalTab},
		{"browser-panel", "Browser 面板", auditBrowserPanel},
		{"computer-panel", "Computer 面板", auditComputerPanel},
		{"files-panel", "Files 面板", auditFilesPanel},
		{"git-panel", "Git 面板", auditGitPanel},
		{"github-panel", "GitHub 面板", auditGitHubPanel},
		{"model-effort-permission", "模型与推理强度与权限模式", auditModelEffortPermission},
		{"at-file-search", "@ 文件检索", auditAtFileSearch},
		{"images-attachments", "图片与附件", auditImagesAttachments},
		{"notifications", "通知", auditNotifications},
		{"question-card", "提问卡片", auditQuestionCard},
		{"approval-card", "批准卡片", auditApprovalCard},
		{"failed-retry", "失败重试", auditFailedRetry},
		{"archive", "归档", auditArchive},
		{"bot-send", "Bot 向远端 work chat 发送消息", auditBotSend},
		{"bot-interrupt", "Bot 中断远端 chat", auditBotInterrupt},
		{"review", "review", auditReview},
		{"header-controls", "chat 头部其它控件", auditHeaderControls},
		{"header-restart", "chat 头部重启编排器", auditHeaderRestart},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.id, func(t *testing.T) {
			result := tc.probe(t)
			if result.local != auditSupported && result.local != auditUnsupported && result.local != auditNeedsHost {
				t.Fatalf("%s: local status %q", tc.id, result.local)
			}
			if result.remote != auditSupported && result.remote != auditUnsupported && result.remote != auditNeedsHost {
				t.Fatalf("%s: remote status %q", tc.id, result.remote)
			}
			evidence := auditOneLine(result.evidence)
			if evidence == "" {
				t.Fatalf("%s: a status without evidence is not auditable", tc.id)
			}
			fmt.Printf("AUDIT\t%s\t%s\t%s\t%s\t%s\n",
				tc.id, tc.name, result.local, result.remote, evidence)
		})
	}
}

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
	f.app.chatList = c.list
}

func (f *auditFixture) render(c *chatState, configure func()) *ui.Tester {
	f.selectChat(c)
	if configure != nil {
		configure()
	}
	tt := ui.NewTester(f.app.View, 1400, 860)
	tt.Frame()
	return tt
}

func auditSessionOf(f *auditFixture, c *chatState) chatSession {
	f.t.Helper()
	s := f.app.chatSessionFor(c)
	if f.app.chatIsRemote(c) {
		if _, ok := s.(remoteChatSession); !ok {
			f.t.Fatalf("remote chat got %T, want remoteChatSession", s)
		}
		return s
	}
	if _, ok := s.(localChatSession); !ok {
		f.t.Fatalf("local chat got %T, want localChatSession", s)
	}
	return s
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
func (s *auditSession) MCPStatus(_ int) error {
	s.mu.Lock()
	s.mcpStatus++
	s.mu.Unlock()
	return nil
}
func (s *auditSession) SetMCPServers(_ map[string]claude.MCPServerConfig, _ int) error {
	s.mu.Lock()
	s.mcpSets++
	s.mu.Unlock()
	return nil
}
func (s *auditSession) ReconnectMCP(_ string, _ int) error {
	s.mu.Lock()
	s.mcpReconn++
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

func auditSlashCommands(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.local.commands = []claude.SlashCommand{{Name: "audit-command", Description: "audit command"}}
	f.local.commandsLoaded = true

	local := auditSessionOf(f, f.local)
	localCaps := local.Caps()
	localCommands, localLoaded, localErr := local.Commands()
	remote := auditSessionOf(f, f.remote)
	remoteCaps := remote.Caps()
	remoteCommands, remoteLoaded, remoteErr := remote.Commands()

	localTT := f.render(f.local, func() { f.app.draft = "" })
	localTT.Type("/")
	localTT.Frame()
	localPalette := false
	if _, ok := localTT.Find("slash palette"); ok {
		localPalette = true
	}
	localCommand := false
	if _, ok := localTT.Find("slash command audit-command"); ok {
		localCommand = true
	}

	remoteTT := f.render(f.remote, func() { f.app.draft = "" })
	remoteTT.Type("/")
	remoteTT.Frame()
	remotePalette := false
	if _, ok := remoteTT.Find("slash palette"); ok {
		remotePalette = true
	}
	remoteNoticeShown := remoteErr != "" && remoteTT.HasText(remoteErr)

	localOK := localCaps.Commands && localLoaded && localErr == "" && len(localCommands) == 1 && localPalette && localCommand
	remoteStatus := auditUnsupported
	if remoteCaps.Commands {
		remoteStatus = auditNeedsHost
	}
	remoteOK := !remoteLoaded && remoteErr != "" && len(remoteCommands) == 0 && remotePalette && remoteNoticeShown
	if !localOK {
		t.Errorf("local slash evidence incomplete: caps=%+v loaded=%v err=%q commands=%d palette=%v row=%v",
			localCaps, localLoaded, localErr, len(localCommands), localPalette, localCommand)
	}
	if !remoteOK {
		t.Errorf("remote slash evidence incomplete: caps=%+v loaded=%v err=%q commands=%d palette=%v notice=%v",
			remoteCaps, remoteLoaded, remoteErr, len(remoteCommands), remotePalette, remoteNoticeShown)
	}
	return auditResult{
		local:  auditStatus(localOK),
		remote: remoteStatus,
		evidence: fmt.Sprintf("local Caps.Commands=%v loaded=%v rows=%d palette=%v; remote Caps.Commands=%v loaded=%v rows=%d error=%q rendered=%v",
			localCaps.Commands, localLoaded, len(localCommands), localPalette,
			remoteCaps.Commands, remoteLoaded, len(remoteCommands), remoteErr, remoteNoticeShown),
	}
}

func auditStatus(ok bool) string {
	if ok {
		return auditSupported
	}
	return auditUnsupported
}

func auditCapabilityPanel(t *testing.T, f *auditFixture, c *chatState, tab string) *ui.Tester {
	t.Helper()
	f.app.git.open = true
	f.app.inspector.docked = true
	f.app.inspector.tab = inspectorCapabilities
	scope := f.app.capabilityScopeFor(c)
	f.app.capabilities = capabilityManagerState{
		open: true, tab: tab, chatID: c.meta.ID, scope: scope,
		config: capabilityConfig{Version: 1, Skills: []managedSkill{{
			ID: "audit-skill", Name: "audit-skill", Description: "audit", Source: "audit", Enabled: true,
		}}},
	}
	tt := f.render(c, nil)
	auditText(t, tt, "Skills & MCP")
	auditText(t, tt, "Skills")
	auditText(t, tt, "MCP")
	if tab == "skills" {
		auditText(t, tt, "SDK 命令")
		if _, ok := tt.Access("add managed skill"); !ok {
			t.Errorf("Skills panel has no import control: %v", tt.Texts())
		}
	} else {
		if _, ok := tt.Access("add managed mcp"); !ok {
			t.Errorf("MCP panel has no add control: %v", tt.Texts())
		}
	}
	return tt
}

func auditSkillsApply(t *testing.T) auditResult {
	f := newAuditFixture(t)
	auditCapabilityPanel(t, f, f.local, "skills")
	auditCapabilityPanel(t, f, f.remote, "skills")

	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	started := make(chan struct{}, 4)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		started <- struct{}{}
		return nil, errors.New("audit fixture stops the sidecar")
	}
	f.local.orch = nil
	f.remote.orch = nil
	f.app.startChatOrchestrator(f.local)
	localStarted := false
	select {
	case <-started:
		localStarted = true
	case <-time.After(2 * time.Second):
	}
	f.app.startChatOrchestrator(f.remote)
	select {
	case <-started:
		t.Errorf("a remote chat started a local sidecar for Skills")
	case <-time.After(250 * time.Millisecond):
	}
	remoteNoSidecar := f.remote.orch == nil
	f.selectChat(f.remote)
	f.app.openCapabilities("skills")
	remotePanel := f.app.capabilities
	remoteHostBacked := remotePanel.remote && !remotePanel.unsupported && remotePanel.err == "host 未连接" &&
		remotePanel.revision == ""
	okLocal := localStarted
	if !okLocal {
		t.Errorf("local Skills path did not start its sidecar")
	}
	if !remoteNoSidecar {
		t.Errorf("remote Skills path left a local sidecar attached")
	}
	if !remoteHostBacked {
		t.Errorf("remote Skills panel did not read the host: %+v", remotePanel)
	}
	remoteStatus := auditUnsupported
	if remoteNoSidecar && remoteHostBacked {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(okLocal),
		remote: remoteStatus,
		evidence: fmt.Sprintf("panel rendered in both chats; remote panel is host-backed: remote=%v unsupported=%v offline error=%q empty revision=%v; startChatOrchestrator local called startSidecar=%v, remote called startSidecar=false remote.orch=%v; the host chat.capabilities RPC needs a live link",
			remotePanel.remote, remotePanel.unsupported, remotePanel.err, remotePanel.revision == "",
			localStarted, f.remote.orch),
	}
}

func auditMCPManage(t *testing.T) auditResult {
	f := newAuditFixture(t)
	auditCapabilityPanel(t, f, f.local, "mcp")
	auditCapabilityPanel(t, f, f.remote, "mcp")

	localSession := &auditSession{}
	f.local.orch = localSession
	f.remote.orch = nil
	f.app.requestMCP(f.local, "apply", "")
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, _, _, _, mcp := localSession.counts()
		if mcp > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("local requestMCP did not reach the sidecar")
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.app.requestMCP(f.remote, "apply", "")
	time.Sleep(100 * time.Millisecond)
	_, _, _, _, _, remoteMCP := localSession.counts()
	remoteRuntime := f.app.capabilityRuntimeFor(f.remote)
	remoteHostBacked := remoteMCP == 1 && f.remote.orch == nil && remoteRuntime.err == "host 未连接"
	if !remoteHostBacked {
		t.Errorf("remote MCP path: local session calls=%d remote.orch=%v runtime.err=%q", remoteMCP, f.remote.orch, remoteRuntime.err)
	}
	remoteStatus := auditUnsupported
	if remoteHostBacked {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditSupported,
		remote: remoteStatus,
		evidence: fmt.Sprintf("panel rendered in both chats; requestMCP(apply) local sidecar mcp calls=%d, remote sidecar=nil, remote capability runtime error=%q and the local session stayed at %d calls; the host chat.capabilities MCP action needs a live link",
			remoteMCP, remoteRuntime.err, remoteMCP),
	}
}

func auditDiffPreview(t *testing.T) auditResult {
	f := newAuditFixture(t)
	remoteOrigin := f.app.chatFileOriginFor(f.remote)
	if !isRemoteFilesTarget(remoteOrigin.target) {
		t.Fatalf("remote chat file origin is not a remote target: %+v", remoteOrigin.target)
	}
	f.selectChat(f.remote)
	beforeNotices := len(f.app.notices)
	f.app.openChatFile(remoteOrigin, chatFileRef{path: "README.md"}, &chatFileDiffRequest{workspace: true})
	refusedText := ""
	for _, n := range f.app.notices[beforeNotices:] {
		if n.isErr && strings.Contains(n.text, "host 离线") {
			refusedText = n.text
			break
		}
	}
	refused := refusedText != "" && f.app.files.req.diff == nil

	f.selectChat(f.local)
	localOrigin := f.app.chatFileOriginFor(f.local)
	if isRemoteFilesTarget(localOrigin.target) {
		t.Fatalf("local chat file origin became remote: %+v", localOrigin.target)
	}
	f.app.openChatFile(localOrigin, chatFileRef{path: "README.md"}, &chatFileDiffRequest{workspace: true})
	localDiff := f.app.files.req.diff != nil
	if !refused || !localDiff {
		t.Errorf("diff evidence: remote offline diff notice=%q local diff request=%v", refusedText, localDiff)
	}
	remoteStatus := auditUnsupported
	if refused {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localDiff),
		remote: remoteStatus,
		evidence: fmt.Sprintf("remote diff with no link said %q and installed no local diff; local openChatFile installed files.request.diff=%v; a live remote tool patch and workspace diff are read through the host link in TestParityAppRemoteToolPatchDiffOpens and TestParityAppRemoteWorkspaceDiffReadsHostGit; a dirty Files draft still refuses a workspace diff, and commit/range review still has no git.review RPC",
			refusedText, localDiff),
	}
}

func auditTerminalTab(t *testing.T) auditResult {
	f := newAuditFixture(t)
	railLocal := f.render(f.local, func() { f.app.git.open = false; f.app.inspector.tab = inspectorGit })
	auditRailHas(t, railLocal, "rail tool terminal")
	localPanel := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorTerminal
	})
	localBlocked := localPanel.HasText("此会话在")
	railRemote := f.render(f.remote, func() { f.app.git.open = false; f.app.inspector.tab = inspectorGit })
	auditRailHas(t, railRemote, "rail tool terminal")
	remotePanel := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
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

func auditBrowserPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail tool browser")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorBrowser
	})
	localOK := auditText(t, local, "浏览器") && local.HasText("输入地址后按回车") && !local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail tool browser")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorBrowser
	})
	remoteOK := auditText(t, remote, "浏览器") && remote.HasText("输入地址后按回车") && !remote.HasText("此会话在")
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditStatus(remoteOK),
		evidence: fmt.Sprintf("rail entry in both; local browser empty state=%v; remote browser empty state=%v and no host-unavailable branch", localOK, remoteOK),
	}
}

func auditComputerPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail tool computer")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorComputer
	})
	localBlocked := local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail tool computer")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorComputer
	})
	remoteBlocked := remote.HasText("此会话在 audit-host 上运行") && remote.HasText("host 未配对")
	if localBlocked || !remoteBlocked {
		t.Errorf("computer panel: local blocked=%v remote blocked=%v", localBlocked, remoteBlocked)
	}
	return auditResult{
		local:    auditSupported,
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("rail entry in both; local host-unavailable=%v; remote host-unavailable=%v (remote Computer reads computer.watch over the live link)", localBlocked, remoteBlocked),
	}
}

func auditFilesPanel(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail files")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorFiles
	})
	localBlocked := local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail files")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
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
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorGit
	})
	localBlocked := local.HasText("此会话在")
	remoteRail := f.render(f.remote, func() { f.app.git.open = false })
	auditRailHas(t, remoteRail, "rail changes", "rail history")
	remote := f.render(f.remote, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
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
		f.app.inspector.docked = true
		f.app.inspector.tab = inspectorGitHub
	})
	remoteActive := f.app.remoteGitHubActive()
	remoteOffline := f.app.remoteGitHubOffline()
	remoteText := remote.HasText("主机离线") && remote.HasText("audit-host 的连接已断开")
	localRail := f.render(f.local, func() { f.app.git.open = false })
	auditRailHas(t, localRail, "rail tool github")
	local := f.render(f.local, func() {
		f.app.git.open = true
		f.app.inspector.docked = true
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

func auditModelEffortPermission(t *testing.T) auditResult {
	f := newAuditFixture(t)
	localSession := &auditSession{}
	f.local.orch = localSession
	f.local.models = []claude.ModelInfo{{Value: "opus", DisplayName: "Opus"}}
	f.local.modelsLoaded = true
	f.selectChat(f.local)
	localTT := f.render(f.local, nil)
	localChips := false
	if _, ok := localTT.Find("chat model"); ok {
		localChips = true
	}
	if _, ok := localTT.Find("chat effort"); !ok {
		localChips = false
	}
	if _, ok := localTT.Find("chat permission"); !ok {
		localChips = false
	}
	f.app.setChatModel(f.local, "opus")
	f.app.setChatEffort(f.local, "high")
	f.app.setChatPermissionMode(f.local, "plan")
	deadline := time.Now().Add(2 * time.Second)
	for {
		m, e, p, _, _, _ := localSession.counts()
		if m > 0 && e > 0 && p > 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("local model/effort/permission setters did not reach the sidecar")
		}
		time.Sleep(5 * time.Millisecond)
	}

	remoteSession := auditSessionOf(f, f.remote)
	remoteCaps := remoteSession.Caps()
	remoteTT := f.render(f.remote, nil)
	remoteChips := false
	if _, ok := remoteTT.Find("chat model"); ok {
		remoteChips = true
	}
	if _, ok := remoteTT.Find("chat effort"); !ok {
		remoteChips = false
	}
	if _, ok := remoteTT.Find("chat permission"); !ok {
		remoteChips = false
	}
	f.app.setChatModel(f.remote, "opus")
	f.app.setChatEffort(f.remote, "high")
	f.app.setChatPermissionMode(f.remote, "plan")
	remoteModelErr := f.remote.modelError
	remoteEffortErr := f.remote.effortError
	remoteModeWaiting := f.remote.modePending && f.remote.modeError == ""
	localOK := localChips
	remoteOK := remoteCaps.LiveModel && remoteCaps.LiveEffort && remoteCaps.LivePermission && remoteChips &&
		remoteModelErr != "" && remoteEffortErr != "" && remoteModeWaiting
	if !localOK || !remoteOK {
		t.Errorf("model/effort/permission: local chips=%v remote caps=%+v chips=%v modelErr=%q effortErr=%q modePending=%v modeErr=%q",
			localChips, remoteCaps, remoteChips, remoteModelErr, remoteEffortErr, f.remote.modePending, f.remote.modeError)
	}
	return auditResult{
		local:  auditStatus(localOK),
		remote: auditNeedsHost,
		evidence: fmt.Sprintf("local chips=%v and setters reached sidecar; remote Caps model/effort/permission=%v/%v/%v chips=%v, offline modelError=%q effortError=%q permission waiting=%v",
			localChips, remoteCaps.LiveModel, remoteCaps.LiveEffort, remoteCaps.LivePermission, remoteChips, remoteModelErr, remoteEffortErr, remoteModeWaiting),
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
			localCount, localSpecs[0].On, remoteState.err, remoteTarget.root, remoteFilesActive),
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
	f.app.sendRemoteTurn(f.remote, "with picture", f.app.draftImages)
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

func auditQuestionCard(t *testing.T) auditResult {
	f := newAuditFixture(t)
	q := ChatQuestion{Header: "Audit", Question: "Continue?", Options: []ChatQuestionOption{{Label: "Yes"}}}
	item := ChatItem{ID: "question:1", Kind: ChatPermission, PermissionID: 7,
		PermissionState: permissionPending, ToolName: "AskUserQuestion", Questions: []ChatQuestion{q}}
	f.remote.items = append(f.remote.items, item)
	f.remote.items[0].QuestionDraft = newChatQuestionDraft([]ChatQuestion{q})
	f.remote.items[0].QuestionDraft.Other[0] = "yes"
	remoteTT := f.render(f.remote, nil)
	remoteCard := auditText(t, remoteTT, "Claude 提问") && remoteTT.HasText("Continue?")
	f.selectChat(f.remote)
	f.app.submitQuestionAnswer(f.remote, f.remote.items[0])
	remoteBlocked := auditChatNotice(f.remote, "host 未连接，无法发送回答")

	localSession := &auditSession{}
	localQ := ChatQuestion{Header: "Audit", Question: "Continue?", Options: []ChatQuestionOption{{Label: "Yes"}}}
	localItem := ChatItem{ID: "question:1", Kind: ChatPermission, PermissionID: 7,
		PermissionState: permissionPending, ToolName: "AskUserQuestion", Questions: []ChatQuestion{localQ}}
	f.local.items = append(f.local.items, localItem)
	f.local.items[0].QuestionDraft = newChatQuestionDraft([]ChatQuestion{localQ})
	f.local.items[0].QuestionDraft.Other[0] = "yes"
	f.local.orch = localSession
	localTT := f.render(f.local, nil)
	localCard := auditText(t, localTT, "Claude 提问") && localTT.HasText("Continue?")
	f.selectChat(f.local)
	idx := len(f.local.items) - 1
	f.app.submitQuestionAnswer(f.local, f.local.items[idx])
	answers := 0
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, _, _, answers, _ = localSession.counts()
		if answers == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	localOK := localCard && answers == 1
	remoteOK := remoteCard && remoteBlocked
	if !localOK || !remoteOK {
		t.Errorf("question card: local card=%v answers=%d; remote card=%v blocked=%v", localCard, answers, remoteCard, remoteBlocked)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("card rendered local=%v remote=%v; local AnswerQuestion calls=%d; remote submit with no link said host-unavailable=%v", localCard, remoteCard, answers, remoteBlocked),
	}
}

func auditApprovalCard(t *testing.T) auditResult {
	f := newAuditFixture(t)
	item := ChatItem{ID: "permission:1", Kind: ChatPermission, PermissionID: 9,
		PermissionState: permissionPending, ToolName: "Bash", ToolDetail: "go test ./..."}
	f.remote.items = append(f.remote.items, item)
	remoteTT := f.render(f.remote, nil)
	remoteCard := auditText(t, remoteTT, "Claude 请求权限") && remoteTT.HasText("Bash")
	f.selectChat(f.remote)
	f.app.decidePermission(f.remote, f.remote.items[0], true)
	remoteBlocked := auditChatNotice(f.remote, "host 未连接，无法发送权限决定")

	localSession := &auditSession{}
	localItem := ChatItem{ID: "permission:1", Kind: ChatPermission, PermissionID: 9,
		PermissionState: permissionPending, ToolName: "Bash", ToolDetail: "go test ./..."}
	f.local.items = append(f.local.items, localItem)
	f.local.orch = localSession
	localTT := f.render(f.local, nil)
	localCard := auditText(t, localTT, "Claude 请求权限") && localTT.HasText("Bash")
	f.selectChat(f.local)
	idx := len(f.local.items) - 1
	f.app.decidePermission(f.local, f.local.items[idx], true)
	decisions := 0
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, _, decisions, _, _ = localSession.counts()
		if decisions == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	localOK := localCard && decisions == 1
	remoteOK := remoteCard && remoteBlocked
	if !localOK || !remoteOK {
		t.Errorf("approval card: local card=%v decisions=%d; remote card=%v blocked=%v", localCard, decisions, remoteCard, remoteBlocked)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditNeedsHost,
		evidence: fmt.Sprintf("card rendered local=%v remote=%v; local DecidePermission calls=%d; remote decide with no link said host-unavailable=%v", localCard, remoteCard, decisions, remoteBlocked),
	}
}

func auditFailedRetry(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.remote.items = append(f.remote.items, ChatItem{
		ID: "msg:1", Kind: ChatUser, Text: "failed", DocID: "doc:1", ExecState: "error",
	})
	remoteTT := f.render(f.remote, nil)
	remoteRetry, remoteRetryOK := remoteTT.Access("retry message")
	f.selectChat(f.remote)
	f.app.retryRemoteUserItem(f.remote, f.remote.items[0])
	remoteBlocked := auditChatNotice(f.remote, "host 未连接，无法重试")

	f.local.items = append(f.local.items, ChatItem{
		ID: "msg:1", Kind: ChatUser, Text: "failed", Undelivered: true,
	})
	localTT := f.render(f.local, nil)
	localResend, localResendOK := localTT.Access("resend message")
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

func auditBotSend(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.remote.meta.Role = ChatRoleWork
	f.remote.meta.BotID = "bot-audit"
	f.remote.draft = "bot hello remote"
	scope := botToolScope{BotID: "bot-audit", ProjectID: auditRemoteProjID, BotChatID: "botchat"}
	raw, _ := json.Marshal(map[string]string{"chat_id": auditRemoteChatID, "text": "bot hello remote"})
	got, remoteErr := f.app.botToolChatSend(scope, raw)
	remoteResult, _ := got.(botToolChatSendResult)
	remoteRow := false
	for _, item := range f.remote.items {
		if item.Kind == ChatUser && item.Text == "bot hello remote" && item.DocID != "" {
			remoteRow = true
		}
	}

	localSession := &auditSession{}
	f.local.meta.Role = ChatRoleWork
	f.local.meta.BotID = "bot-audit"
	f.local.orch = localSession
	f.local.draft = "bot hello local"
	localScope := botToolScope{BotID: "bot-audit", ProjectID: auditLocalProjID, BotChatID: "botchat"}
	localRaw, _ := json.Marshal(map[string]string{"chat_id": auditLocalChatID, "text": "bot hello local"})
	localGot, localErr := f.app.botToolChatSend(localScope, localRaw)
	localResult, _ := localGot.(botToolChatSendResult)
	deadline := time.Now().Add(2 * time.Second)
	for {
		localSession.mu.Lock()
		turns := localSession.turns
		localSession.mu.Unlock()
		if turns > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	f.app.disarmTurnWatchdog(f.local)
	localSession.mu.Lock()
	localTurns := localSession.turns
	localSession.mu.Unlock()
	localOK := localErr == nil && localResult.Sent && localTurns == 1
	remoteOK := remoteErr == nil && remoteResult.Sent && remoteRow
	if !localOK || !remoteOK {
		t.Errorf("bot send: local err=%v result=%+v turns=%d; remote err=%v result=%+v persisted=%v",
			localErr, localResult, localTurns, remoteErr, remoteResult, remoteRow)
	}
	return auditResult{
		local:    auditStatus(localOK),
		remote:   auditStatus(remoteOK),
		evidence: fmt.Sprintf("botToolChatSend local Sent=%v turns=%d; remote Sent=%v persisted user row=%v", localResult.Sent, localTurns, remoteResult.Sent, remoteRow),
	}
}

func auditBotInterrupt(t *testing.T) auditResult {
	f := newAuditFixture(t)
	scope := botToolScope{BotID: "bot-audit", ProjectID: auditRemoteProjID, BotChatID: "botchat"}
	raw, _ := json.Marshal(map[string]string{"chat_id": auditRemoteChatID})
	f.remote.meta.Role = ChatRoleWork
	f.remote.meta.BotID = scope.BotID
	f.app.runs = []Run{{ID: "run-audit", ChatID: auditRemoteChatID, State: "live"}}
	remoteSession := &auditSession{}
	f.remote.orch = remoteSession
	_, remoteErr := f.app.botToolChatInterrupt(scope, raw)
	remoteBlocked := remoteErr != nil && strings.Contains(remoteErr.Error(), "host 未连接，无法中断")
	remoteUntouched := remoteSession.interrupts == 0
	f.remote.orch = nil

	localScope := botToolScope{BotID: "bot-audit", ProjectID: auditLocalProjID, BotChatID: "botchat"}
	localRaw, _ := json.Marshal(map[string]string{"chat_id": auditLocalChatID})
	f.local.meta.Role = ChatRoleWork
	f.local.meta.BotID = localScope.BotID
	localSession := &auditSession{}
	f.local.orch = localSession
	_, localErr := f.app.botToolChatInterrupt(localScope, localRaw)
	deadline := time.Now().Add(2 * time.Second)
	for {
		_, _, _, _, _, _ = localSession.counts()
		if localSession.interrupts > 0 {
			break
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	localOK := localErr == nil && localSession.interrupts > 0
	remoteOK := remoteBlocked && remoteUntouched
	if !localOK || !remoteOK {
		t.Errorf("bot interrupt: local err=%v interrupts=%d; remote err=%v remoteInterrupts=%d",
			localErr, localSession.interrupts, remoteErr, remoteSession.interrupts)
	}
	remoteStatus := auditUnsupported
	if remoteOK {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localOK),
		remote: remoteStatus,
		evidence: fmt.Sprintf("botToolChatInterrupt local err=%v interrupts=%d; remote without a link sent no local interrupt and answered %q; chat.interrupt over a live link is proven by TestParityAppBotInterruptRemoteReachesHost",
			localErr, localSession.interrupts, fmt.Sprint(remoteErr)),
	}
}

func auditReview(t *testing.T) auditResult {
	f := newAuditFixture(t)
	f.selectChat(f.local)
	localOK := f.app.gitCanReview()
	localAvailable, localTip := f.app.railReviewAvailability()
	localTT := f.render(f.local, func() { f.app.git.open = false })
	localInfo, localFound := localTT.Access("rail review")
	f.selectChat(f.remote)
	remoteOK := f.app.gitCanReview()
	remoteAvailable, remoteTip := f.app.railReviewAvailability()
	remoteTT := f.render(f.remote, func() { f.app.git.open = false })
	remoteInfo, remoteFound := remoteTT.Access("rail review")
	localEvidence := localFound && !localInfo.Disabled && localAvailable && localOK
	remoteEvidence := remoteFound && remoteInfo.Disabled && !remoteAvailable && !remoteOK &&
		strings.Contains(remoteTip, "host 离线")
	gitHost, files, _ := remoteReviewTestHost(t)
	commitRequest := remoteReviewTestRequest(review.Commit)
	commitRequest.Commit = "abc123"
	_, commitErr := captureRemoteGitReview(context.Background(), gitHost, files,
		host.ProjectRef{ProjectID: "proj", Machine: "host"}, "/host/work", "/host/work", commitRequest)
	commitUnsupported := commitErr != nil && strings.Contains(commitErr.Error(), "git.review")
	if !localEvidence || !remoteEvidence || !commitUnsupported {
		t.Errorf("review: local can=%v available=%v found=%v disabled=%v tip=%q; remote can=%v available=%v found=%v disabled=%v tip=%q; commit err=%v",
			localOK, localAvailable, localFound, localInfo.Disabled, localTip,
			remoteOK, remoteAvailable, remoteFound, remoteInfo.Disabled, remoteTip, commitErr)
	}
	remoteStatus := auditUnsupported
	if remoteEvidence && commitUnsupported {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localEvidence),
		remote: remoteStatus,
		evidence: fmt.Sprintf("local gitCanReview=%v rail enabled=%v; remote offline gitCanReview=%v rail disabled=%v tooltip=%q; commit/range still unsupported because the host has no git.review RPC (capture error %q); a live host builds the workspace/staged snapshot from git.status/git.diff/files (TestParityAppRemoteReviewCaptureWiring)",
			localOK, localAvailable, remoteOK, remoteInfo.Disabled, remoteTip, commitErr),
	}
}

func auditHeaderControls(t *testing.T) auditResult {
	f := newAuditFixture(t)
	local := f.render(f.local, nil)
	localFound := true
	for _, label := range []string{"toggle inspector", "settings", "new worker"} {
		if _, ok := local.Access(label); !ok {
			localFound = false
			t.Errorf("local header missing %q", label)
		}
	}
	remote := f.render(f.remote, nil)
	remoteFound := true
	for _, label := range []string{"toggle inspector", "settings", "new worker"} {
		if _, ok := remote.Access(label); !ok {
			remoteFound = false
			t.Errorf("remote header missing %q", label)
		}
	}
	return auditResult{
		local:    auditStatus(localFound),
		remote:   auditStatus(remoteFound),
		evidence: fmt.Sprintf("chat header controls toggle inspector/settings/new worker rendered local=%v remote=%v", localFound, remoteFound),
	}
}

func auditHeaderRestart(t *testing.T) auditResult {
	f := newAuditFixture(t)
	oldStart := startSidecar
	t.Cleanup(func() { startSidecar = oldStart })
	started := make(chan struct{}, 4)
	startSidecar = func(context.Context, claude.Options) (claudeSession, error) {
		started <- struct{}{}
		return nil, errors.New("audit fixture stops the sidecar")
	}
	f.local.orch = &auditSession{}
	f.remote.orch = nil
	f.app.forceRestartChatOrchestrator(f.local)
	localStarted := false
	select {
	case <-started:
		localStarted = true
	case <-time.After(2 * time.Second):
	}
	f.app.forceRestartChatOrchestrator(f.remote)
	select {
	case <-started:
		t.Errorf("remote restart started a local sidecar")
	case <-time.After(250 * time.Millisecond):
	}
	remoteRestartNotice := ""
	for _, n := range f.app.notices {
		if n.isErr && strings.Contains(n.text, "无法重启远端编排器：host 未连接") {
			remoteRestartNotice = n.text
		}
	}
	localTT := f.render(f.local, nil)
	_, localButton := localTT.Access("restart orchestrator")
	remoteTT := f.render(f.remote, nil)
	_, remoteButton := remoteTT.Access("restart orchestrator")
	localOK := localButton && localStarted
	remoteOK := remoteButton && f.remote.orch == nil && remoteRestartNotice != ""
	if !localOK || !remoteOK {
		t.Errorf("header restart: local button=%v started=%v; remote button=%v orch=%v notice=%q",
			localButton, localStarted, remoteButton, f.remote.orch, remoteRestartNotice)
	}
	remoteStatus := auditUnsupported
	if remoteOK {
		remoteStatus = auditNeedsHost
	}
	return auditResult{
		local:  auditStatus(localOK),
		remote: remoteStatus,
		evidence: fmt.Sprintf("header restart rendered local=%v remote=%v; forceRestart local started sidecar=%v, remote left orch=%v and said %q; chat.restart over a live link is proven by TestRemoteChatRestartCrossesTheHost",
			localButton, remoteButton, localStarted, f.remote.orch, remoteRestartNotice),
	}
}
