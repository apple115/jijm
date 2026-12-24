package remote

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/quic-go/quic-go"

	"jijm/internal/host"
	"jijm/internal/localsync"
	"jijm/internal/model"
	"jijm/internal/sshlogs"
)

type sendCall struct {
	chatID      string
	text        string
	itemID      string
	images      []ChatImageUpload
	attachments []ChatAttachmentUpload
}

type approvalCall struct {
	chatID       string
	permissionID int
	allow        bool
}

type answerCall struct {
	chatID       string
	permissionID int
	answers      map[string]string
}

type keyCall struct {
	runID string
	keys  []string
}

// gitRepoCall is one repo-aware Git read as the backend saw it.
type gitRepoCall struct {
	projectID string
	repo      string
}

// botCall is one bot.* request as the backend saw it: which method and which
// project id it carried.
type botCall struct {
	method    string
	projectID string
}

// gitCommitCall is one git.commit request as the backend saw it.
type gitCommitCall struct {
	projectID string
	repo      string
	hash      string
	context   int
}

type fakeBackend struct {
	mu           sync.Mutex
	snapshot     Snapshot
	chats        map[string]ChatSnapshot
	chatErr      error
	chatCalls    int
	sendErr      error
	sends        []sendCall
	newID        string
	newErr       error
	subscribed   []string
	subscribeErr error
	approvals    []approvalCall
	approvalErr  error
	answerCalls  []answerCall
	answerErr    error
	interrupts   []string
	interruptErr error
	chatStops    []string
	chatStopErr  error
	keyCalls     []keyCall
	keysErr      error
	terminals    map[string]TerminalText
	inFlight     map[string]bool
	requested    []string

	settings       map[string]ChatSettings
	settingsErr    error
	modelSets      []string
	effortSets     []string
	permissionSets []string
	engineSets     []string

	gitStatus     GitStatusResult
	gitStatusErr  error
	gitStatusGate chan struct{}
	gitDiff       GitFileDiffResult
	gitDiffErr    error
	gitDiffCalls  []GitEntry

	gitRepos           GitReposResult
	gitReposErr        error
	gitReposCalls      []string
	gitRepoStatus      GitStatusResult
	gitRepoStatusErr   error
	gitRepoStatusCalls []gitRepoCall
	gitRepoDiff        GitFileDiffResult
	gitRepoDiffErr     error
	gitRepoDiffCalls   []gitRepoCall

	gitCommit      GitCommitResult
	gitCommitErr   error
	gitCommitCalls []gitCommitCall

	githubSnapshot      GitHubSnapshotResult
	githubSnapshotErr   error
	githubSnapshotCalls []githubSnapshotCall

	filesList      FilesListResult
	filesListErr   error
	filesListCalls []filesListCall
	filesRead      FilesReadResult
	filesReadErr   error
	filesReadCalls []filesReadCall

	dirList      DirListResult
	dirListErr   error
	dirListCalls []dirListCall

	botBoard  BotBoardResult
	botGoals  BotGoalsResult
	botMemory BotMemoryResult
	botErr    error
	botCalls  []botCall

	chatImage      ChatImageResult
	chatImageErr   error
	chatImageCalls []chatImageCall

	blobs        map[string][]byte
	blobCheckErr error
	blobPutErr   error
	blobGetErr   error
	blobPuts     []blobPutCall
	blobGets     []blobGetCall

	shellStatus     ShellStatusResult
	shellText       string
	shellAtMS       int64
	shellTextReads  int
	shellStarts     int
	shellRestarts   int
	shellStartErr   error
	shellRestartErr error
	shellInputs     []shellInputCall
	shellInputErr   error
	shellKeyCalls   [][]string
	shellKeysErr    error

	// syncEngine, when set, backs the sync method; syncErr forces a failure.
	// syncOut, when non-nil, is returned verbatim instead of running an
	// engine, so a test can hand the server an arbitrary reply size.
	syncEngine  *localsync.Engine
	syncOut     []localsync.Message
	syncErr     error
	syncDevices []string
	syncBatches [][]localsync.Message
}

// shellInputCall is one shell.input request as the backend saw it.
type shellInputCall struct {
	text  string
	enter bool
}

type chatImageCall struct {
	chatID string
	itemID string
	index  int
}

// filesListCall is one files.list request as the backend saw it.
type filesListCall struct {
	projectID string
	dir       string
}

// filesReadCall is one files.read request as the backend saw it.
type filesReadCall struct {
	projectID string
	path      string
}

// dirListCall is one dir.list request as the backend saw it.
type dirListCall struct {
	path string
}

// blobPutCall is one complete blob the server handed to the backend.
type blobPutCall struct {
	id   string
	data []byte
}

// blobGetCall is one blob.get page request as the backend saw it.
type blobGetCall struct {
	id     string
	offset int64
	max    int
}

func newFakeBackend() *fakeBackend {
	return &fakeBackend{
		snapshot: Snapshot{
			Version: 3,
			Chats: []ChatSummary{{
				ID: "chat-1", Title: "First chat", ProjectID: "proj-1", ProjectName: "jijm",
				UpdatedMS: 1700000000000, Preview: "hello", Status: "idle",
			}},
			Runs: []RunSummary{{
				ID: "run-1", Terminal: "term-1", Kind: "claude", ProjectID: "proj-1",
				ChatID: "chat-1", Host: "local", Name: "worker", Cwd: "/tmp/jijm",
				State: "live", Status: "working", CreatedMS: 1700000000000,
			}},
			Projects: []ProjectSummary{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/tmp/jijm"}},
		},
		chats: map[string]ChatSnapshot{
			"chat-1": {
				Version: 4,
				Items: []ChatItem{
					{ID: "item-1", Kind: "user", Text: "hello"},
					{ID: "item-2", Kind: "tool", ToolName: "read", ToolDone: true, ToolOK: true},
				},
			},
		},
		newID:     "new-chat",
		terminals: map[string]TerminalText{"run-1": {Text: "$ ls\nfile\n", Complete: true, AtMS: 42, Address: "addr-1"}},
		inFlight:  map[string]bool{},
		settings: map[string]ChatSettings{
			"chat-1": {
				Model: "sonnet", ModelName: "Sonnet 4.5", ModelsLoaded: true,
				Models: []ChatSettingsChoice{{Name: "默认"}, {Value: "sonnet", Name: "Sonnet 4.5"}},
				Effort: "high", EffortName: "high",
				Efforts: []ChatSettingsChoice{{Value: "", Name: "继承"}, {Value: "high", Name: "high"}},
				Mode:    "default", ModeName: "询问",
				Modes: []ChatSettingsMode{{Value: "default", Name: "询问", Description: "需要额外工具时在聊天里请求授权"}},
			},
		},
		gitStatus: GitStatusResult{
			ProjectID: "proj-1",
			Branch:    "feat/mobile-delta",
			Changed:   1,
			Entries:   []GitEntry{{X: " ", Y: "M", Path: "internal/remote/server.go"}},
			Stat:      GitText{Text: " internal/remote/server.go | 2 +-\n"},
			Log:       []GitCommitSummary{{Hash: "abc1234", Short: "abc1234", Subject: "feat: x", Author: "Ada", TimeMS: 1700000000000}},
		},
		gitDiff: GitFileDiffResult{
			Path: "internal/remote/server.go",
			Work: GitText{Text: "@@ -1 +1 @@\n-old\n+new\n"},
		},
		shellStatus: ShellStatusResult{
			State: "connected", Status: "已连接", Host: "local",
			Cwd: "/tmp/jijm", Running: true,
		},
		shellText: "$ ",
		shellAtMS: 42,
	}
}

func (b *fakeBackend) Snapshot() Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.snapshot
}

func (b *fakeBackend) Chat(chatID string) (ChatSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chatCalls++
	if b.chatErr != nil {
		return ChatSnapshot{}, b.chatErr
	}
	chat, ok := b.chats[chatID]
	if !ok {
		return ChatSnapshot{}, ErrUnknownChat
	}
	return chat, nil
}

func (b *fakeBackend) ChatVersion(chatID string) uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	chat, ok := b.chats[chatID]
	if !ok {
		return 0
	}
	return chat.Version
}

func (b *fakeBackend) chatCallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.chatCalls
}

func (b *fakeBackend) SubscribeChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subscribeErr != nil {
		return b.subscribeErr
	}
	if _, ok := b.chats[chatID]; !ok {
		return ErrUnknownChat
	}
	b.subscribed = append(b.subscribed, chatID)
	return nil
}

func (b *fakeBackend) Send(chatID, text, itemID string, images []ChatImageUpload, attachments []ChatAttachmentUpload) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sendErr != nil {
		return b.sendErr
	}
	sent := sendCall{chatID: chatID, text: text, itemID: itemID, attachments: append([]ChatAttachmentUpload(nil), attachments...)}
	for _, img := range images {
		sent.images = append(sent.images, ChatImageUpload{
			BlobID:    img.BlobID,
			Name:      img.Name,
			MediaType: img.MediaType,
			Data:      append([]byte(nil), img.Data...),
		})
	}
	b.sends = append(b.sends, sent)
	return nil
}

func (b *fakeBackend) NewChat(projectID string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.newID, b.newErr
}

func (b *fakeBackend) ResolveApproval(chatID string, permissionID int, allow bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.approvalErr != nil {
		return b.approvalErr
	}
	b.approvals = append(b.approvals, approvalCall{chatID: chatID, permissionID: permissionID, allow: allow})
	return nil
}

func (b *fakeBackend) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.answerErr != nil {
		return b.answerErr
	}
	copied := make(map[string]string, len(answers))
	for question, answer := range answers {
		copied[question] = answer
	}
	b.answerCalls = append(b.answerCalls, answerCall{chatID: chatID, permissionID: permissionID, answers: copied})
	return nil
}

func (b *fakeBackend) Interrupt(runID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.interruptErr != nil {
		return b.interruptErr
	}
	b.interrupts = append(b.interrupts, runID)
	return nil
}

func (b *fakeBackend) InterruptChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chatStops = append(b.chatStops, chatID)
	return b.chatStopErr
}

func (b *fakeBackend) setChatInterruptErr(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chatStopErr = err
}

func (b *fakeBackend) chatInterruptCalls() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.chatStops...)
}

func (b *fakeBackend) SendRunKeys(runID string, keys []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.keysErr != nil {
		return b.keysErr
	}
	b.keyCalls = append(b.keyCalls, keyCall{runID: runID, keys: append([]string(nil), keys...)})
	return nil
}

func (b *fakeBackend) terminalKeyCalls() []keyCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]keyCall(nil), b.keyCalls...)
}

func (b *fakeBackend) Terminal(runID string) (TerminalText, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, ok := b.terminals[runID]
	if !ok {
		return TerminalText{}, false
	}
	return text, b.inFlight[runID]
}

func (b *fakeBackend) RequestTerminal(runID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requested = append(b.requested, runID)
}

func (b *fakeBackend) ChatSettings(chatID string) (ChatSettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.settingsErr != nil {
		return ChatSettings{}, b.settingsErr
	}
	settings, ok := b.settings[chatID]
	if !ok {
		return ChatSettings{}, ErrUnknownChat
	}
	return settings, nil
}

// setSettings replaces one chat's projection, proving the next Publish
// notices the change.
func (b *fakeBackend) setSettings(chatID string, settings ChatSettings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settings[chatID] = settings
}

func (b *fakeBackend) SetChatModel(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	settings, ok := b.settings[chatID]
	if !ok {
		return ErrUnknownChat
	}
	settings.Model = value
	// The write just started; the pending flag is exactly what the app's
	// setter leaves behind, so the response must describe it.
	settings.ModelPending = true
	b.settings[chatID] = settings
	b.modelSets = append(b.modelSets, value)
	return nil
}

func (b *fakeBackend) SetChatEffort(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	settings, ok := b.settings[chatID]
	if !ok {
		return ErrUnknownChat
	}
	settings.Effort = value
	settings.EffortPending = true
	b.settings[chatID] = settings
	b.effortSets = append(b.effortSets, value)
	return nil
}

func (b *fakeBackend) SetChatPermission(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	settings, ok := b.settings[chatID]
	if !ok {
		return ErrUnknownChat
	}
	settings.Mode = value
	settings.ModePending = true
	b.settings[chatID] = settings
	b.permissionSets = append(b.permissionSets, value)
	return nil
}

func (b *fakeBackend) SetChatEngine(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	settings, ok := b.settings[chatID]
	if !ok {
		return ErrUnknownChat
	}
	settings.Engine = value
	b.settings[chatID] = settings
	b.engineSets = append(b.engineSets, value)
	return nil
}

func (b *fakeBackend) Host() host.Host {
	return fakeBackendHost{b: b}
}

type fakeBackendHost struct{ b *fakeBackend }

func (h fakeBackendHost) ID() string { return "fake" }
func (h fakeBackendHost) Caps() host.Caps {
	return host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll}
}
func (h fakeBackendHost) Git() host.Git                     { return fakeBackendGit{b: h.b} }
func (h fakeBackendHost) Files() host.Files                 { return fakeBackendFiles{b: h.b} }
func (h fakeBackendHost) GitHub() host.GitHub               { return fakeBackendGitHub{b: h.b} }
func (h fakeBackendHost) Terminal() host.Terminal           { return fakeBackendTerminal{} }
func (h fakeBackendHost) ChatTerminals() host.ChatTerminals { return nil }

type fakeBackendGit struct{ b *fakeBackend }

func (g fakeBackendGit) CanWrite() bool { return false }

func (g fakeBackendGit) Repos(_ context.Context, project host.ProjectRef) (host.ReposResult, error) {
	return g.b.GitRepos(project.ProjectID)
}

func (g fakeBackendGit) Status(_ context.Context, project host.ProjectRef, repo string, limit int) (host.StatusResult, error) {
	if repo != "" {
		return g.b.GitStatusRepo(project.ProjectID, repo, limit)
	}
	return g.b.GitStatus(project.ProjectID, limit)
}

func (g fakeBackendGit) Worktrees(_ context.Context, _ host.ProjectRef, _ string) (host.WorktreesResult, error) {
	return host.WorktreesResult{}, ErrUnsupported
}

func (g fakeBackendGit) Branches(_ context.Context, _ host.ProjectRef, _ string) (host.BranchesResult, error) {
	return host.BranchesResult{}, ErrUnsupported
}

func (g fakeBackendGit) Stashes(_ context.Context, _ host.ProjectRef, _ string) ([]host.Stash, error) {
	return nil, ErrUnsupported
}

func (g fakeBackendGit) LogSearch(_ context.Context, _ host.ProjectRef, _ string, _ host.LogQuery) ([]host.CommitSummary, error) {
	return nil, ErrUnsupported
}

func (g fakeBackendGit) FileDiff(_ context.Context, project host.ProjectRef, repo string, entry host.Entry, _ int) (host.FileDiffResult, error) {
	if repo != "" {
		return g.b.GitDiffRepo(project.ProjectID, repo, entry)
	}
	return g.b.GitDiff(project.ProjectID, entry)
}

func (g fakeBackendGit) CommitDiff(_ context.Context, project host.ProjectRef, repo, hash string, contextLines int) (host.DiffResult, error) {
	res, err := g.b.GitCommit(project.ProjectID, repo, hash, contextLines)
	if err != nil {
		return host.DiffResult{}, err
	}
	return host.DiffResult{
		Text:      res.Patch.Text,
		Truncated: res.Patch.Truncated,
		Note:      res.Patch.Note,
		Error:     res.Error,
	}, nil
}

func (g fakeBackendGit) WorktreeDiff(_ context.Context, _ host.ProjectRef, _ string, _ int) (host.FileDiffResult, error) {
	return host.FileDiffResult{}, ErrUnsupported
}

// Write keeps this fixture read-only: the fake backend serves reads, and a
// write answers unsupported exactly as a host without the RPC does.
func (g fakeBackendGit) Write(_ context.Context, _ host.ProjectRef, _ string, _ host.WriteOp) (host.WriteResult, error) {
	return host.WriteResult{}, ErrUnsupported
}

type fakeBackendFiles struct{ b *fakeBackend }

func (f fakeBackendFiles) CanWrite() bool { return false }

func (f fakeBackendFiles) List(_ context.Context, project host.ProjectRef, dir string) (host.FilesListResult, error) {
	return f.b.FilesList(project.ProjectID, dir)
}

func (f fakeBackendFiles) Read(_ context.Context, project host.ProjectRef, path string) (host.FilesReadResult, error) {
	return f.b.FilesRead(project.ProjectID, path)
}

// Save keeps this fixture read-only, as Write does for Git.
func (f fakeBackendFiles) Save(_ context.Context, _ host.ProjectRef, _, _, _ string) (host.FilesSaveResult, error) {
	return host.FilesSaveResult{}, ErrUnsupported
}

func (f fakeBackendFiles) DirList(_ context.Context, path string) (host.DirListResult, error) {
	return f.b.DirList(path)
}

type fakeBackendGitHub struct{ b *fakeBackend }

func (gh fakeBackendGitHub) Snapshot(_ context.Context, project host.ProjectRef, repo string) (host.GitHubSnapshotResult, error) {
	return gh.b.GitHubSnapshot(project.ProjectID, repo)
}

func (gh fakeBackendGitHub) SearchPullRequests(context.Context, host.ProjectRef, string, host.PullRequestQuery) ([]host.GitHubPullRequest, error) {
	return nil, ErrUnsupported
}

func (gh fakeBackendGitHub) PullRequestChecks(context.Context, host.ProjectRef, string, int) ([]host.GitHubCheck, error) {
	return nil, ErrUnsupported
}

func (gh fakeBackendGitHub) PullRequestForCommit(context.Context, host.ProjectRef, string, string) (*host.GitHubPullRequest, error) {
	return nil, ErrUnsupported
}

func (gh fakeBackendGitHub) PullRequestActivity(context.Context, host.ProjectRef, string, int) (host.GitHubActivity, error) {
	return host.GitHubActivity{}, ErrUnsupported
}

type fakeBackendTerminal struct{}

func (fakeBackendTerminal) Attach(_ context.Context, _ host.ProjectRef, _, _ int) (host.Conn, error) {
	return nil, ErrUnsupported
}

func (b *fakeBackend) GitStatus(projectID string, limit int) (GitStatusResult, error) {
	b.mu.Lock()
	gate := b.gitStatusGate
	err := b.gitStatusErr
	status := b.gitStatus
	b.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err != nil {
		return GitStatusResult{}, err
	}
	return status, nil
}

func (b *fakeBackend) GitDiff(projectID string, entry GitEntry) (GitFileDiffResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gitDiffCalls = append(b.gitDiffCalls, entry)
	if b.gitDiffErr != nil {
		return GitFileDiffResult{}, b.gitDiffErr
	}
	return b.gitDiff, nil
}

func (b *fakeBackend) GitRepos(projectID string) (GitReposResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gitReposCalls = append(b.gitReposCalls, projectID)
	return b.gitRepos, b.gitReposErr
}

func (b *fakeBackend) GitStatusRepo(projectID, repo string, limit int) (GitStatusResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gitRepoStatusCalls = append(b.gitRepoStatusCalls, gitRepoCall{projectID: projectID, repo: repo})
	return b.gitRepoStatus, b.gitRepoStatusErr
}

func (b *fakeBackend) GitDiffRepo(projectID, repo string, entry GitEntry) (GitFileDiffResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gitRepoDiffCalls = append(b.gitRepoDiffCalls, gitRepoCall{projectID: projectID, repo: repo})
	return b.gitRepoDiff, b.gitRepoDiffErr
}

func (b *fakeBackend) GitCommit(projectID, repo, hash string, context int) (GitCommitResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.gitCommitCalls = append(b.gitCommitCalls, gitCommitCall{
		projectID: projectID, repo: repo, hash: hash, context: context,
	})
	return b.gitCommit, b.gitCommitErr
}

func (b *fakeBackend) GitHubSnapshot(projectID, repo string) (GitHubSnapshotResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.githubSnapshotCalls = append(b.githubSnapshotCalls, githubSnapshotCall{projectID: projectID, repo: repo})
	return b.githubSnapshot, b.githubSnapshotErr
}

func (b *fakeBackend) BotBoard(projectID string, _ ...string) (BotBoardResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.botCalls = append(b.botCalls, botCall{method: "board", projectID: projectID})
	if b.botErr != nil {
		return BotBoardResult{}, b.botErr
	}
	return b.botBoard, nil
}

func (b *fakeBackend) BotGoals(projectID string, _ ...string) (BotGoalsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.botCalls = append(b.botCalls, botCall{method: "goals", projectID: projectID})
	if b.botErr != nil {
		return BotGoalsResult{}, b.botErr
	}
	return b.botGoals, nil
}

func (b *fakeBackend) BotMemory(projectID string, _ ...string) (BotMemoryResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.botCalls = append(b.botCalls, botCall{method: "memory", projectID: projectID})
	if b.botErr != nil {
		return BotMemoryResult{}, b.botErr
	}
	return b.botMemory, nil
}

// githubSnapshotCall is one github.snapshot request as the backend saw it.
type githubSnapshotCall struct {
	projectID string
	repo      string
}

func (b *fakeBackend) FilesList(projectID, dir string) (FilesListResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.filesListCalls = append(b.filesListCalls, filesListCall{projectID: projectID, dir: dir})
	if b.filesListErr != nil {
		return FilesListResult{}, b.filesListErr
	}
	return b.filesList, nil
}

func (b *fakeBackend) FilesRead(projectID, path string) (FilesReadResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.filesReadCalls = append(b.filesReadCalls, filesReadCall{projectID: projectID, path: path})
	if b.filesReadErr != nil {
		return FilesReadResult{}, b.filesReadErr
	}
	return b.filesRead, nil
}

func (b *fakeBackend) DirList(path string) (DirListResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dirListCalls = append(b.dirListCalls, dirListCall{path: path})
	if b.dirListErr != nil {
		return DirListResult{}, b.dirListErr
	}
	return b.dirList, nil
}

func (b *fakeBackend) ChatImage(chatID, itemID string, index int) (ChatImageResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.chatImageCalls = append(b.chatImageCalls, chatImageCall{chatID: chatID, itemID: itemID, index: index})
	if b.chatImageErr != nil {
		return ChatImageResult{}, b.chatImageErr
	}
	return b.chatImage, nil
}

// settingsWrites reports the values each setter received.
func (b *fakeBackend) settingsWrites() (models, efforts, permissions []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.modelSets...), append([]string(nil), b.effortSets...),
		append([]string(nil), b.permissionSets...)
}

func (b *fakeBackend) engineWrites() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.engineSets...)
}

func (b *fakeBackend) setSendErr(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.sendErr = err
}

func (b *fakeBackend) setAnswerErr(err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.answerErr = err
}

// answerWrites reports every chat.answer_question the backend received.
func (b *fakeBackend) answerWrites() []answerCall {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]answerCall(nil), b.answerCalls...)
}

// BlobCheck reports the requested ids the fake store does not hold.
func (b *fakeBackend) BlobCheck(ids []string) ([]string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blobCheckErr != nil {
		return nil, b.blobCheckErr
	}
	var missing []string
	for _, id := range ids {
		if _, ok := b.blobs[id]; !ok {
			missing = append(missing, id)
		}
	}
	return missing, nil
}

// BlobPut stores one assembled blob and records the call.
func (b *fakeBackend) BlobPut(id string, data []byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blobPutErr != nil {
		return b.blobPutErr
	}
	b.blobPuts = append(b.blobPuts, blobPutCall{id: id, data: append([]byte(nil), data...)})
	if b.blobs == nil {
		b.blobs = map[string][]byte{}
	}
	b.blobs[id] = append([]byte(nil), data...)
	return nil
}

// BlobGet serves one page from the fake store.
func (b *fakeBackend) BlobGet(id string, offset int64, max int) (BlobGetResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.blobGets = append(b.blobGets, blobGetCall{id: id, offset: offset, max: max})
	if b.blobGetErr != nil {
		return BlobGetResult{}, b.blobGetErr
	}
	data, ok := b.blobs[id]
	if !ok {
		return BlobGetResult{}, ErrUnknownBlob
	}
	if offset < 0 {
		offset = 0
	}
	if offset > int64(len(data)) {
		offset = int64(len(data))
	}
	end := offset + int64(max)
	if end > int64(len(data)) {
		end = int64(len(data))
	}
	return BlobGetResult{
		Data: append([]byte(nil), data[offset:end]...),
		Next: end,
		EOF:  end >= int64(len(data)),
	}, nil
}

// Sync records the authenticated device and, when an engine is configured,
// answers with the engine's replies.
func (b *fakeBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	b.mu.Lock()
	b.syncDevices = append(b.syncDevices, deviceID)
	b.syncBatches = append(b.syncBatches, append([]localsync.Message(nil), messages...))
	engine, fixed, err := b.syncEngine, b.syncOut, b.syncErr
	b.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if fixed != nil {
		return append([]localsync.Message(nil), fixed...), nil
	}
	if engine == nil {
		return []localsync.Message{}, nil
	}
	var out []localsync.Message
	for _, msg := range messages {
		replies, err := engine.Handle(msg)
		if err != nil {
			return nil, err
		}
		out = append(out, replies...)
	}
	return out, nil
}

func (b *fakeBackend) setSnapshot(s Snapshot) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.snapshot = s
}

// setSyncOut makes Sync return messages verbatim instead of running an
// engine, so a test can control the reply size.
func (b *fakeBackend) setSyncOut(messages []localsync.Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.syncOut = append([]localsync.Message(nil), messages...)
}

// syncCallCount reports how many batches reached the backend.
func (b *fakeBackend) syncCallCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.syncDevices)
}

func (b *fakeBackend) calls() (subscribed []string, requested []string, sends []sendCall, approvals []approvalCall, interrupts []string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.subscribed...), append([]string(nil), b.requested...),
		append([]sendCall(nil), b.sends...), append([]approvalCall(nil), b.approvals...),
		append([]string(nil), b.interrupts...)
}

func newTestServer(t *testing.T) (*Server, *fakeBackend, Device, []byte) {
	t.Helper()
	backend := newFakeBackend()
	srv, device, certPEM := newTestServerWith(t, backend)
	return srv, backend, device, certPEM
}

// newTestServerWith starts a loopback host serving backend. A backend that
// implements an optional interface (ShellBackend, ComputerBackend, …) makes
// the host answer those methods.
func newTestServerWith(t *testing.T, backend Backend) (*Server, Device, []byte) {
	t.Helper()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() }).WithSSHLogs(testSSHLogsAdapter{})
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, device, certPEM
}

func newTestServerWithStreamLimit(t *testing.T, limit int) (*Server, *fakeBackend, Device, []byte) {
	t.Helper()
	backend := newFakeBackend()
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
	}, backend, func(fn func()) { fn() })
	srv.incomingStreamLimit = limit
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)
	return srv, backend, device, certPEM
}

type testClient struct {
	t      *testing.T
	conn   *quic.Conn
	stream *quic.Stream
	codec  *FrameCodec
	nextID int64
}

func randomNonce() string {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(buf)
}

// testV2Handshake completes the v2 hello/welcome exchange over stream as a
// paired client would: a fresh X25519 key, PSK proofs bound to the full
// transcript, and the same per-direction frame keys the server derives.
func testV2Handshake(stream StreamConn, psk []byte, deviceID, deviceName, nonce string) (*FrameCodec, error) {
	clientKey, err := NewEphemeralKey()
	if err != nil {
		return nil, err
	}
	clientEph := EphemeralPublicText(clientKey)
	hello := map[string]any{
		"t": "hello", "v": ProtocolVersion, "hv": HandshakeVersion,
		"device_id": deviceID, "device_name": deviceName,
		"c_nonce": nonce, "eph": clientEph,
		"proof": base64.RawURLEncoding.EncodeToString(
			HelloProof(psk, HandshakeVersion, deviceID, nonce, clientEph)),
	}
	raw, err := json.Marshal(hello)
	if err != nil {
		return nil, err
	}
	_ = stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err = stream.Write(append(raw, '\n'))
	_ = stream.SetWriteDeadline(time.Time{})
	if err != nil {
		return nil, err
	}

	_ = stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	line, err := readHandshakeLine(stream, maxHandshakeLine)
	_ = stream.SetReadDeadline(time.Time{})
	if err != nil {
		return nil, err
	}
	var welcome welcomeMessage
	if err := json.Unmarshal(line, &welcome); err != nil {
		return nil, fmt.Errorf("decode welcome %q: %w", line, err)
	}
	if welcome.T != "welcome" || welcome.V != ProtocolVersion {
		return nil, fmt.Errorf("unexpected welcome %+v", welcome)
	}
	if welcome.Error != "" {
		return nil, fmt.Errorf("host refused the handshake: %s", welcome.Error)
	}
	if welcome.HV != HandshakeVersion {
		return nil, fmt.Errorf("welcome handshake version %d, want %d", welcome.HV, HandshakeVersion)
	}
	serverPub, err := ParseEphemeralPublic(welcome.Eph)
	if err != nil {
		return nil, err
	}
	proof, err := base64.RawURLEncoding.DecodeString(welcome.Proof)
	if err != nil {
		return nil, err
	}
	if want := WelcomeProof(psk, HandshakeVersion, deviceID, nonce, welcome.SNonce, clientEph, welcome.Eph); !hmac.Equal(proof, want) {
		return nil, errors.New("welcome proof does not verify")
	}
	shared, err := SharedSecret(clientKey, serverPub)
	if err != nil {
		return nil, err
	}
	c2s, s2c := SessionKeys(psk, HandshakeVersion, deviceID, nonce, welcome.SNonce, clientEph, welcome.Eph, shared)
	return NewFrameCodec(c2s, s2c), nil
}

func dialTestClient(t *testing.T, addr string, certPEM []byte, device Device) *testClient {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, addr, pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		conn.CloseWithError(0, "")
		t.Fatalf("open stream: %v", err)
	}
	codec, err := testV2Handshake(stream, device.PSK, device.ID, device.Name, randomNonce())
	if err != nil {
		conn.CloseWithError(0, "")
		t.Fatalf("handshake: %v", err)
	}
	client := &testClient{t: t, conn: conn, stream: stream, codec: codec}
	t.Cleanup(client.close)
	return client
}

func (c *testClient) close() {
	c.conn.CloseWithError(0, "")
}

func (c *testClient) writeLine(t *testing.T, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetWriteDeadline(time.Time{})
	if _, err := c.stream.Write(append(raw, '\n')); err != nil {
		t.Fatalf("write handshake: %v", err)
	}
}

func (c *testClient) readLine(t *testing.T) []byte {
	t.Helper()
	c.stream.SetReadDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetReadDeadline(time.Time{})
	line, err := readHandshakeLine(c.stream, maxHandshakeLine)
	if err != nil {
		t.Fatalf("read handshake: %v", err)
	}
	return line
}

func (c *testClient) writeFrame(t *testing.T, plaintext []byte) {
	t.Helper()
	frame := c.codec.Seal(DirectionC2S, plaintext)
	if frame == nil {
		t.Fatal("client seal failed")
	}
	c.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	defer c.stream.SetWriteDeadline(time.Time{})
	if _, err := c.stream.Write(frame); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func (c *testClient) readFrame(timeout time.Duration) ([]byte, error) {
	c.stream.SetReadDeadline(time.Now().Add(timeout))
	defer c.stream.SetReadDeadline(time.Time{})
	var header [4]byte
	if _, err := io.ReadFull(c.stream, header[:]); err != nil {
		return nil, err
	}
	size := binary.LittleEndian.Uint32(header[:])
	if size > MaxFrameSize {
		return nil, ErrFrameTooLarge
	}
	frame := make([]byte, 4+size)
	copy(frame, header[:])
	if _, err := io.ReadFull(c.stream, frame[4:]); err != nil {
		return nil, err
	}
	return c.codec.Open(DirectionS2C, frame)
}

type serverMessage struct {
	ID     int64           `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data"`
}

func (c *testClient) readMessage(t *testing.T, timeout time.Duration) serverMessage {
	t.Helper()
	raw, err := c.readFrame(timeout)
	if err != nil {
		t.Fatalf("read message: %v", err)
	}
	var msg serverMessage
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("decode message %q: %v", raw, err)
	}
	return msg
}

func (c *testClient) readEvent(t *testing.T, name string, timeout time.Duration) json.RawMessage {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		msg := c.readMessage(t, time.Until(deadline))
		if msg.Event == name {
			return msg.Data
		}
		if time.Now().After(deadline) {
			t.Fatalf("event %q not received", name)
		}
	}
}

func (c *testClient) request(t *testing.T, method string, params any) serverMessage {
	t.Helper()
	c.nextID++
	payload := map[string]any{"id": c.nextID, "method": method}
	if params != nil {
		payload["params"] = params
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	c.writeFrame(t, raw)
	deadline := time.Now().Add(5 * time.Second)
	for {
		msg := c.readMessage(t, time.Until(deadline))
		if msg.Event == "" {
			if msg.ID != c.nextID {
				t.Fatalf("response id %d, want %d", msg.ID, c.nextID)
			}
			return msg
		}
	}
}

func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not reached in time")
}

func TestServerHandshake(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	var hello struct {
		ServerVersion string   `json:"server_version"`
		DeviceName    string   `json:"device_name"`
		Hosts         []string `json:"hosts"`
	}
	if err := json.Unmarshal(client.readEvent(t, "hello", 2*time.Second), &hello); err != nil {
		t.Fatal(err)
	}
	if hello.ServerVersion != ServerVersion || hello.DeviceName != device.Name {
		t.Fatalf("hello event = %+v", hello)
	}
	if len(hello.Hosts) != 0 {
		t.Fatalf("hello event has hosts without a Hosts func: %v", hello.Hosts)
	}
	resp := client.request(t, "ping", nil)
	if !resp.OK {
		t.Fatalf("ping failed: %+v", resp.Error)
	}
	var pong struct {
		ServerMS int64 `json:"server_ms"`
	}
	if err := json.Unmarshal(resp.Result, &pong); err != nil || pong.ServerMS == 0 {
		t.Fatalf("ping result = %s (%v)", resp.Result, err)
	}
	if got := srv.Connected(); got != 1 {
		t.Fatalf("connected = %d, want 1", got)
	}
	if devices := srv.Devices(); len(devices) != 1 || devices[0].LastSeen == 0 {
		t.Fatalf("devices = %+v, want last_seen updated", devices)
	}
}

func TestServerReportsHostsInHello(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	hosts := []string{"100.93.225.64", "192.168.1.103", "127.0.0.1"}
	srv := New(Config{
		Addr:    "127.0.0.1:0",
		Port:    DefaultPort,
		CertPEM: certPEM,
		KeyPEM:  keyPEM,
		Devices: []Device{device},
		Hosts:   func() []string { return append([]string(nil), hosts...) },
	}, newFakeBackend(), func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Stop)

	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	var hello struct {
		ServerVersion string   `json:"server_version"`
		DeviceName    string   `json:"device_name"`
		Hosts         []string `json:"hosts"`
	}
	if err := json.Unmarshal(client.readEvent(t, "hello", 2*time.Second), &hello); err != nil {
		t.Fatal(err)
	}
	if hello.ServerVersion != ServerVersion || hello.DeviceName != device.Name {
		t.Fatalf("hello event = %+v", hello)
	}
	if !reflect.DeepEqual(hello.Hosts, hosts) {
		t.Fatalf("hello hosts = %v, want %v", hello.Hosts, hosts)
	}
}

func TestServerReportsConfiguredVersionInHello(t *testing.T) {
	for _, tc := range []struct {
		name    string
		version string
		want    string
	}{
		{name: "configured", version: "1.2.3", want: "1.2.3"},
		{name: "unset", version: "", want: ServerVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			certPEM, keyPEM, err := GenerateCertificate()
			if err != nil {
				t.Fatal(err)
			}
			device, err := NewDevice("iPhone")
			if err != nil {
				t.Fatal(err)
			}
			srv := New(Config{
				Addr:    "127.0.0.1:0",
				Port:    DefaultPort,
				CertPEM: certPEM,
				KeyPEM:  keyPEM,
				Devices: []Device{device},
				Version: tc.version,
			}, newFakeBackend(), func(fn func()) { fn() })
			if err := srv.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(srv.Stop)

			client := dialTestClient(t, srv.Addr().String(), certPEM, device)
			var hello struct {
				ServerVersion string `json:"server_version"`
			}
			if err := json.Unmarshal(client.readEvent(t, "hello", 2*time.Second), &hello); err != nil {
				t.Fatal(err)
			}
			if hello.ServerVersion != tc.want {
				t.Fatalf("hello server_version = %q, want %q", hello.ServerVersion, tc.want)
			}
		})
	}
}

func TestServerRejectsWrongPSK(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := quic.DialAddr(ctx, srv.Addr().String(), pinningTLSConfig(t, certPEM), &quic.Config{})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseWithError(0, "")
	stream, err := conn.OpenStreamSync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	nonce := randomNonce()
	wrongPSK := bytes.Repeat([]byte{0x42}, 32)
	clientKey, err := NewEphemeralKey()
	if err != nil {
		t.Fatal(err)
	}
	clientEph := EphemeralPublicText(clientKey)
	hello := map[string]any{
		"t": "hello", "v": ProtocolVersion, "hv": HandshakeVersion,
		"device_id": device.ID, "device_name": device.Name,
		"c_nonce": nonce, "eph": clientEph,
		"proof": base64.RawURLEncoding.EncodeToString(HelloProof(wrongPSK, HandshakeVersion, device.ID, nonce, clientEph)),
	}
	raw, _ := json.Marshal(hello)
	stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := stream.Write(append(raw, '\n')); err != nil {
		t.Fatal(err)
	}
	stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	buf := make([]byte, 1)
	if _, err := stream.Read(buf); err == nil {
		t.Fatal("server answered a wrong-PSK hello")
	}
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })
}

func TestServerChatSendAndErrors(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.send", map[string]any{"chat_id": "chat-1", "text": "hello"})
	if !resp.OK {
		t.Fatalf("chat.send failed: %+v", resp.Error)
	}
	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 || sends[0].chatID != "chat-1" || sends[0].text != "hello" || len(sends[0].images) != 0 {
		t.Fatalf("sends = %+v", sends)
	}
	resp = client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1", "text": "queued", "item_id": "abc123",
	})
	if !resp.OK {
		t.Fatalf("chat.send with item_id failed: %+v", resp.Error)
	}
	_, _, sends, _, _ = backend.calls()
	if len(sends) != 2 || sends[1].itemID != "abc123" {
		t.Fatalf("sends = %+v", sends)
	}
	resp = client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1", "text": "bad", "item_id": "../escape",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("invalid item_id response = %+v", resp)
	}
	backend.setSendErr(ErrBusy)
	resp = client.request(t, "chat.send", map[string]any{"chat_id": "chat-1", "text": "again"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "busy" {
		t.Fatalf("busy response = %+v", resp)
	}
}

func TestServerChatSendDeduplicatesClientMsgID(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	// A rejected send (e.g. busy) must NOT be marked as seen, so retrying succeeds.
	backend.setSendErr(ErrBusy)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1", "text": "hello", "client_msg_id": "outbox-1",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "busy" {
		t.Fatalf("busy response = %+v", resp)
	}

	backend.setSendErr(nil)
	for i := range 3 {
		resp = client.request(t, "chat.send", map[string]any{
			"chat_id": "chat-1", "text": "hello", "client_msg_id": "outbox-1",
		})
		if !resp.OK {
			t.Fatalf("attempt %d failed: %+v", i, resp.Error)
		}
	}
	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 {
		t.Fatalf("expected 1 backend Send after 3 retries, got %d: %+v", len(sends), sends)
	}
}

func TestServerChatOpenPushesSnapshot(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"})
	if !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	var data struct {
		ChatID    string     `json:"chat_id"`
		Version   uint64     `json:"version"`
		Items     []ChatItem `json:"items"`
		Truncated bool       `json:"truncated"`
	}
	if err := json.Unmarshal(client.readEvent(t, "chat", 2*time.Second), &data); err != nil {
		t.Fatal(err)
	}
	if data.ChatID != "chat-1" || data.Version != 4 || len(data.Items) != 2 || data.Truncated {
		t.Fatalf("chat event = %+v", data)
	}
	if subscribed, _, _, _, _ := backend.calls(); len(subscribed) != 1 || subscribed[0] != "chat-1" {
		t.Fatalf("subscribed = %v", subscribed)
	}

	resp = client.request(t, "chat.open", map[string]any{"chat_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("unknown chat response = %+v", resp)
	}
}

func TestServerApprovalNewChatInterrupt(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "approval.resolve", map[string]any{"chat_id": "chat-1", "permission_id": 7, "allow": true})
	if !resp.OK {
		t.Fatalf("approval.resolve failed: %+v", resp.Error)
	}
	_, _, _, approvals, _ := backend.calls()
	if len(approvals) != 1 || approvals[0] != (approvalCall{chatID: "chat-1", permissionID: 7, allow: true}) {
		t.Fatalf("approvals = %+v", approvals)
	}

	resp = client.request(t, "chat.new", map[string]any{"project_id": "proj-1"})
	if !resp.OK {
		t.Fatalf("chat.new failed: %+v", resp.Error)
	}
	var created struct {
		ChatID string `json:"chat_id"`
	}
	if err := json.Unmarshal(resp.Result, &created); err != nil || created.ChatID != "new-chat" {
		t.Fatalf("chat.new result = %s (%v)", resp.Result, err)
	}

	resp = client.request(t, "run.interrupt", map[string]any{"run_id": "run-1"})
	if !resp.OK {
		t.Fatalf("run.interrupt failed: %+v", resp.Error)
	}
	_, _, _, _, interrupts := backend.calls()
	if len(interrupts) != 1 || interrupts[0] != "run-1" {
		t.Fatalf("interrupts = %v", interrupts)
	}
}

type clientCreatorBackend struct {
	*fakeBackend
	mu      sync.Mutex
	created []NewChatParams
}

func (b *clientCreatorBackend) CreateChat(params NewChatParams) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.created = append(b.created, params)
	if params.ChatID != "" {
		return params.ChatID, nil
	}
	return b.newID, b.newErr
}

func TestServerClientChatNewAdoptsIDAndRejectsInvalid(t *testing.T) {
	base := newFakeBackend()
	backend := &clientCreatorBackend{fakeBackend: base}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	autoTitle := false
	resp := client.request(t, "chat.new", map[string]any{
		"project_id": "proj-1",
		"chat_id":    "ABCD1234",
		"title":      "fix bug",
		"auto_title": autoTitle,
	})
	if !resp.OK {
		t.Fatalf("chat.new failed: %+v", resp.Error)
	}
	var created struct {
		ChatID string `json:"chat_id"`
	}
	if err := json.Unmarshal(resp.Result, &created); err != nil || created.ChatID != "abcd1234" {
		t.Fatalf("chat.new result = %s (%v)", resp.Result, err)
	}
	backend.mu.Lock()
	calls := append([]NewChatParams(nil), backend.created...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].ChatID != "abcd1234" || calls[0].Title != "fix bug" ||
		calls[0].AutoTitle == nil || *calls[0].AutoTitle {
		t.Fatalf("CreateChat calls = %+v", calls)
	}

	resp = client.request(t, "chat.new", map[string]any{
		"project_id": "proj-1",
		"chat_id":    "not-valid-id",
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
		t.Fatalf("invalid chat_id response = %+v, want bad_request", resp)
	}
}

func TestServerChatNewCarriesLaunchSettings(t *testing.T) {
	base := newFakeBackend()
	backend := &clientCreatorBackend{fakeBackend: base}
	srv, device, certPEM := newTestServerWith(t, backend)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.new", map[string]any{
		"project_id": "proj-1",
		"chat_id":    "abcd1234",
		"settings": map[string]any{
			"engine": "claude",
			"model":  "opus",
			"effort": "",
			"mode":   "auto",
		},
	})
	if !resp.OK {
		t.Fatalf("chat.new with settings failed: %+v", resp.Error)
	}
	backend.mu.Lock()
	calls := append([]NewChatParams(nil), backend.created...)
	backend.mu.Unlock()
	if len(calls) != 1 || calls[0].Settings == nil {
		t.Fatalf("CreateChat calls = %+v, want settings", calls)
	}
	got := calls[0].Settings
	if got.Engine == nil || *got.Engine != "claude" || got.Model == nil || *got.Model != "opus" ||
		got.Effort == nil || *got.Effort != "" || got.Mode == nil || *got.Mode != "auto" {
		t.Fatalf("settings = %+v", got)
	}

	for name, settings := range map[string]map[string]any{
		"engine": {"engine": "unknown"},
		"mode":   {"mode": "wild"},
	} {
		resp = client.request(t, "chat.new", map[string]any{
			"project_id": "proj-1",
			"chat_id":    "abcd1234",
			"settings":   settings,
		})
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("bad %s response = %+v, want bad_request", name, resp)
		}
	}
	backend.mu.Lock()
	if len(backend.created) != 1 {
		t.Fatalf("rejected settings reached CreateChat: %+v", backend.created)
	}
	backend.mu.Unlock()
}

func TestServerChatInterrupt(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "chat.interrupt", map[string]any{"chat_id": "chat-1"})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("chat.interrupt failed: ok=%v error=%+v", resp.OK, resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Fatalf("chat.interrupt result = %s, want {}", resp.Result)
	}
	if calls := backend.chatInterruptCalls(); len(calls) != 1 || calls[0] != "chat-1" {
		t.Fatalf("chat interrupt calls = %v", calls)
	}

	// A missing chat id is a bad request and never reaches the backend.
	for _, params := range []map[string]any{{}, {"chat_id": ""}} {
		resp = client.request(t, "chat.interrupt", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("params %+v response = %+v", params, resp)
		}
	}
	if calls := backend.chatInterruptCalls(); len(calls) != 1 {
		t.Fatalf("rejected interrupts reached the backend: %v", calls)
	}

	// Backend errors map onto the protocol codes like chat.send.
	backend.setChatInterruptErr(ErrNotReady)
	resp = client.request(t, "chat.interrupt", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "not_ready" {
		t.Fatalf("not ready response = %+v", resp)
	}
	backend.setChatInterruptErr(ErrUnknownChat)
	resp = client.request(t, "chat.interrupt", map[string]any{"chat_id": "chat-1"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_chat" {
		t.Fatalf("unknown chat response = %+v", resp)
	}
}

func TestServerAnswerQuestion(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	answers := map[string]string{"这次先改哪一块？": "聊天布局"}
	resp := client.request(t, "chat.answer_question", map[string]any{
		"chat_id": "chat-1", "permission_id": 3, "answers": answers,
	})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("chat.answer_question failed: ok=%v error=%+v", resp.OK, resp.Error)
	}
	calls := backend.answerWrites()
	if len(calls) != 1 || calls[0].chatID != "chat-1" || calls[0].permissionID != 3 ||
		!reflect.DeepEqual(calls[0].answers, answers) {
		t.Fatalf("answer calls = %+v", calls)
	}

	// An empty map and a missing chat id are bad requests and never reach the
	// backend.
	for _, params := range []map[string]any{
		{"chat_id": "chat-1", "permission_id": 3, "answers": map[string]string{}},
		{"chat_id": "", "permission_id": 3, "answers": answers},
	} {
		resp = client.request(t, "chat.answer_question", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("params %+v response = %+v", params, resp)
		}
	}
	if calls := backend.answerWrites(); len(calls) != 1 {
		t.Fatalf("rejected answers reached the backend: %+v", calls)
	}

	// Backend errors map onto the protocol codes exactly like approval.resolve.
	backend.setAnswerErr(ErrUnsupported)
	resp = client.request(t, "chat.answer_question", map[string]any{
		"chat_id": "chat-1", "permission_id": 3, "answers": answers,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("unsupported response = %+v", resp)
	}
	backend.setAnswerErr(ErrStale)
	resp = client.request(t, "chat.answer_question", map[string]any{
		"chat_id": "chat-1", "permission_id": 3, "answers": answers,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "stale" {
		t.Fatalf("stale response = %+v", resp)
	}
}

func TestServerTerminalKeys(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	resp := client.request(t, "terminal.keys", map[string]any{
		"run_id": "run-1",
		"keys":   []string{"esc", "ctrl+c", "enter"},
	})
	if !resp.OK || resp.Error != nil {
		t.Fatalf("terminal.keys failed: ok=%v error=%+v", resp.OK, resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Fatalf("terminal.keys result = %s, want {}", resp.Result)
	}
	calls := backend.terminalKeyCalls()
	if len(calls) != 1 {
		t.Fatalf("backend key calls = %+v", calls)
	}
	if calls[0].runID != "run-1" {
		t.Fatalf("run id = %q, want run-1", calls[0].runID)
	}
	if !reflect.DeepEqual(calls[0].keys, []string{"esc", "ctrl+c", "enter"}) {
		t.Fatalf("keys = %v", calls[0].keys)
	}
}

func TestServerTerminalKeysRejectsBadRequests(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	cases := []struct {
		name   string
		params map[string]any
	}{
		{"empty run id", map[string]any{"run_id": "", "keys": []string{"enter"}}},
		{"missing run id", map[string]any{"keys": []string{"enter"}}},
		{"no keys", map[string]any{"run_id": "run-1", "keys": []string{}}},
		{"too many keys", map[string]any{
			"run_id": "run-1",
			"keys":   []string{"enter", "esc", "tab", "up", "down", "left", "right", "enter", "esc"},
		}},
		{"unknown key", map[string]any{"run_id": "run-1", "keys": []string{"enter", "rm -rf /"}}},
		{"uppercase key", map[string]any{"run_id": "run-1", "keys": []string{"Enter"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := client.request(t, "terminal.keys", tc.params)
			if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
				t.Fatalf("response = %+v, want bad_request", resp)
			}
		})
	}
	if calls := backend.terminalKeyCalls(); len(calls) != 0 {
		t.Fatalf("an invalid request reached the backend: %+v", calls)
	}
}

func TestServerTerminalKeysReturnsBackendError(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	backend.mu.Lock()
	backend.keysErr = ErrUnknownRun
	backend.mu.Unlock()

	resp := client.request(t, "terminal.keys", map[string]any{
		"run_id": "missing",
		"keys":   []string{"enter"},
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_run" {
		t.Fatalf("response = %+v, want unknown_run", resp)
	}
}

func TestServerPublishSnapshots(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	srv.Publish()
	var chats struct {
		Version uint64        `json:"version"`
		Chats   []ChatSummary `json:"chats"`
	}
	if err := json.Unmarshal(client.readEvent(t, "chats", 2*time.Second), &chats); err != nil {
		t.Fatal(err)
	}
	if chats.Version != 3 || len(chats.Chats) != 1 || chats.Chats[0].ID != "chat-1" {
		t.Fatalf("chats event = %+v", chats)
	}
	client.readEvent(t, "runs", 2*time.Second)
	client.readEvent(t, "projects", 2*time.Second)

	srv.Publish()
	if _, err := client.readFrame(200 * time.Millisecond); err == nil {
		t.Fatal("unchanged snapshot was pushed again")
	}

	backend.setSnapshot(Snapshot{
		Version: 4,
		Chats: []ChatSummary{{
			ID: "chat-1", Title: "First chat", ProjectID: "proj-1", ProjectName: "jijm",
			UpdatedMS: 1700000000000, Preview: "updated", Status: "blocked",
			NeedsApproval: true, NeedsAnswer: true,
		}},
		Runs:     []RunSummary{},
		Projects: []ProjectSummary{{ID: "proj-1", Name: "jijm", Machine: "local", Path: "/tmp/jijm"}},
	})
	srv.Publish()
	if err := json.Unmarshal(client.readEvent(t, "chats", 2*time.Second), &chats); err != nil {
		t.Fatal(err)
	}
	if chats.Version != 4 || chats.Chats[0].Preview != "updated" ||
		!chats.Chats[0].NeedsApproval || !chats.Chats[0].NeedsAnswer {
		t.Fatalf("updated chats event = %+v", chats)
	}
}

func TestServerTerminalWatch(t *testing.T) {
	oldInterval := terminalPushInterval
	terminalPushInterval = time.Millisecond
	defer func() { terminalPushInterval = oldInterval }()

	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	resp := client.request(t, "terminal.watch", map[string]any{"run_id": "run-1"})
	if !resp.OK {
		t.Fatalf("terminal.watch failed: %+v", resp.Error)
	}
	var watched struct {
		Address string `json:"address"`
	}
	if err := json.Unmarshal(resp.Result, &watched); err != nil || watched.Address != "addr-1" {
		t.Fatalf("watch result = %s (%v)", resp.Result, err)
	}
	time.Sleep(5 * time.Millisecond)
	srv.Publish()
	var term struct {
		RunID    string `json:"run_id"`
		Text     string `json:"text"`
		Complete bool   `json:"complete"`
		AtMS     int64  `json:"at_ms"`
	}
	if err := json.Unmarshal(client.readEvent(t, "terminal", 2*time.Second), &term); err != nil {
		t.Fatal(err)
	}
	if term.RunID != "run-1" || term.Text != "$ ls\nfile\n" || !term.Complete || term.AtMS != 42 {
		t.Fatalf("terminal event = %+v", term)
	}
	if _, requested, _, _, _ := backend.calls(); len(requested) == 0 || requested[0] != "run-1" {
		t.Fatalf("requested = %v", requested)
	}

	resp = client.request(t, "terminal.watch", map[string]any{"run_id": "missing"})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_run" {
		t.Fatalf("missing run response = %+v", resp)
	}
	if resp = client.request(t, "terminal.unwatch", nil); !resp.OK {
		t.Fatalf("terminal.unwatch failed: %+v", resp.Error)
	}
}

func TestServerOversizedFrameCloses(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	var header [4]byte
	binary.LittleEndian.PutUint32(header[:], MaxFrameSize+1)
	client.stream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := client.stream.Write(header[:]); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })
}

func TestServerDisconnectClearsSubscription(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	if resp := client.request(t, "chat.open", map[string]any{"chat_id": "chat-1"}); !resp.OK {
		t.Fatalf("chat.open failed: %+v", resp.Error)
	}
	if subscribed, _, _, _, _ := backend.calls(); len(subscribed) != 1 {
		t.Fatalf("subscribed = %v", subscribed)
	}
	client.close()
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })
	srv.Publish() // must not panic or block on the dead connection
}

func TestServerSetDevicesClosesRemovedConnections(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)

	// Keeping the device in the list leaves its connection alone.
	srv.SetDevices([]Device{device})
	if got := srv.Connected(); got != 1 {
		t.Fatalf("connected after keeping device = %d, want 1", got)
	}

	srv.SetDevices(nil)
	waitFor(t, 3*time.Second, func() bool { return srv.Connected() == 0 })
	client.stream.SetReadDeadline(time.Now().Add(3 * time.Second))
	var one [1]byte
	if _, err := client.stream.Read(one[:]); err == nil {
		t.Fatal("stream stayed readable after the device was removed")
	}
}

func TestServerPairingURI(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	uri, err := srv.PairingURI(device.ID, "iPhone", []string{"192.168.1.10", "{{SERIAL_jn9kx2md}}"})
	if err != nil {
		t.Fatal(err)
	}
	pairing, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse %q: %v", uri, err)
	}
	fingerprint, err := CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatal(err)
	}
	if pairing.DeviceID != device.ID || pairing.Port != DefaultPort || pairing.CertFingerprint != fingerprint {
		t.Fatalf("pairing = %+v", pairing)
	}
	if !bytes.Equal(pairing.PSK, device.PSK) {
		t.Fatal("pairing psk mismatch")
	}
	if _, err := srv.PairingURI("missing", "iPhone", []string{"127.0.0.1"}); err == nil {
		t.Fatal("PairingURI accepted an unknown device")
	}
}

// TestServerPairingURICarriesWorkspaceIdentity covers the GUI pairing modal:
// the listener's own link names the workspace, host and kind so a phone can
// join this host's document set instead of minting another workspace.
func TestServerPairingURICarriesWorkspaceIdentity(t *testing.T) {
	certPEM, keyPEM, err := GenerateCertificate()
	if err != nil {
		t.Fatal(err)
	}
	device, err := NewDevice("iPhone")
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{
		Addr:        "127.0.0.1:0",
		Port:        DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []Device{device},
		WorkspaceID: "0123456789abcdef",
		HostID:      "fedcba9876543210",
		HostKind:    "macos",
	}, newFakeBackend(), func(fn func()) { fn() })
	uri, err := srv.PairingURI(device.ID, "iPhone", []string{"192.168.1.10"})
	if err != nil {
		t.Fatal(err)
	}
	pairing, err := ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse %q: %v", uri, err)
	}
	if pairing.WorkspaceID != "0123456789abcdef" ||
		pairing.HostID != "fedcba9876543210" || pairing.HostKind != "macos" {
		t.Fatalf("pairing identity = %q/%q/%q", pairing.WorkspaceID, pairing.HostID, pairing.HostKind)
	}
}

func TestServerNotice(t *testing.T) {
	srv, _, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)
	client.readEvent(t, "hello", 2*time.Second)
	srv.Notice("hc 不可用", true)
	var notice struct {
		Text    string `json:"text"`
		IsError bool   `json:"is_error"`
	}
	if err := json.Unmarshal(client.readEvent(t, "notice", 2*time.Second), &notice); err != nil {
		t.Fatal(err)
	}
	if notice.Text != "hc 不可用" || !notice.IsError {
		t.Fatalf("notice = %+v", notice)
	}
}

// testSSHLogsAdapter delegates to the real sshlogs store over a temp
// filename, as the production composition root does.
type testSSHLogsAdapter struct{}

func (testSSHLogsAdapter) List(filename, project string) (map[string]model.SSHResource, error) {
	return sshlogs.List(filename, project)
}

func (testSSHLogsAdapter) Save(filename, project, id, password string, resource model.SSHResource) error {
	return sshlogs.Save(filename, project, id, password, resource)
}

func (testSSHLogsAdapter) Delete(filename, project, id string) error {
	return sshlogs.Delete(filename, project, id)
}

func (testSSHLogsAdapter) ProbeFingerprint(ctx context.Context, address, user string) (string, error) {
	return sshlogs.ProbeFingerprint(ctx, address, user)
}

func (testSSHLogsAdapter) TestDocker(ctx context.Context, filename, project, id string) ([]model.SSHContainer, error) {
	return sshlogs.TestDocker(ctx, filename, project, id)
}

func (testSSHLogsAdapter) TestSource(ctx context.Context, filename, project, id, source string) error {
	return sshlogs.TestSource(ctx, filename, project, id, source)
}

func (testSSHLogsAdapter) Recent(filename, project, target string) ([]model.SSHLogsAuditEntry, error) {
	return sshlogs.Recent(filepath.Join(filepath.Dir(filename), "ssh-logs.audit.jsonl"), project, target)
}
