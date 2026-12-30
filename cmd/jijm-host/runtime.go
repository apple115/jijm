package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"jijm/internal/bark"
	"jijm/internal/board"
	"jijm/internal/claude"
	"jijm/internal/core"
	"jijm/internal/diag"
	"jijm/internal/git"
	githubpkg "jijm/internal/github"
	"jijm/internal/gitwatch"
	"jijm/internal/hc"
	"jijm/internal/host"
	"jijm/internal/hostcore"
	"jijm/internal/hostwire"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
	"jijm/internal/memory"
	"jijm/internal/model"
	"jijm/internal/remote"
	"jijm/internal/schedule"
	"jijm/internal/workflow"
)

const (
	hostReconcileEvery = 30 * time.Second
	hostMetricsEvery   = 30 * time.Second
)

func init() {
	hostwire.WireAll()
}

type runtimeSettings struct {
	HCPath          string       `json:"hc_path"`
	WSLHcPath       string       `json:"wsl_hc_path,omitempty"`
	DefaultEnv      string       `json:"default_env,omitempty"`
	ClaudePath      string       `json:"claude_path"`
	Model           string       `json:"model"`
	SelectedProject string       `json:"selected_project"`
	ActiveChat      string       `json:"active_chat"`
	Bark            *bark.Config `json:"bark,omitempty"`
}

var _ remote.ConcurrentSyncBackend = (*hostRuntime)(nil)

type hostRuntime struct {
	*hostcore.ChatRuntime
	*hostcore.Terminals
	*hostcore.BotReadBackend
	hostcore.StoreBackend

	ctx                   context.Context
	cancel                context.CancelFunc
	loop                  *core.Loop
	logs                  *diag.Logger
	logFile               *os.File
	counters              *diag.Registry
	metricsPath           string
	startedAt             time.Time
	metricsWG             sync.WaitGroup
	docs                  *localstore.Service
	boards                *board.Store
	client                *hc.Client
	mobile                *hostcore.Host
	local                 *hostcore.Host
	localEndpointPath     string
	bot                   *hostcore.BotRuntime
	workflows             *workflow.Service
	schedules             *schedule.Store
	peers                 *hostcore.PairedHostManager
	localHost             *host.LocalHost
	wsl                   *wslRuntimeState
	chatTerms             *host.HCChatTerminals
	botTools              *hostcore.BotTools
	parkWake              *parkWakeTracker
	settings              runtimeSettings
	cwd                   string
	state                 hc.State
	runsMu                sync.RWMutex
	runs                  []core.Run
	restartCh             chan struct{}
	screenPermissionOnce  sync.Once
	controlPermissionOnce sync.Once
	virtualDisplay        reusableVirtualDisplay
	unlock                unlockMemory
}

func startHostRuntime(parent context.Context, stderr io.Writer) (*hostRuntime, hostcore.State, error) {
	ctx, cancel := context.WithCancel(parent)
	logOut := stderr
	var logFile *os.File
	if runtime.GOOS == "windows" {
		if logDir := core.HostLogDir(); logDir != "" {
			if os.MkdirAll(logDir, 0o755) == nil {
				if f, err := os.OpenFile(filepath.Join(logDir, "host.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
					logFile = f
					logOut = io.MultiWriter(stderr, f)
				}
			}
		}
	}
	r := &hostRuntime{
		ctx: ctx, cancel: cancel, loop: core.NewLoop(128),
		logs:      diag.NewLogger(logOut),
		logFile:   logFile,
		counters:  diag.NewRegistry(),
		startedAt: time.Now(),
		restartCh: make(chan struct{}, 1),
	}
	r.cwd, _ = os.Getwd()
	r.metricsPath = diag.MetricsPath(core.SettingsPath())
	r.logInfo("host starting", map[string]any{"settings": core.SettingsPath(), "docs": core.LocalDocsDir()})
	r.settings = r.readSettings()
	docs, err := localstore.OpenService(core.LocalDocsDir())
	if err != nil {
		cancel()
		return nil, hostcore.State{}, fmt.Errorf("open workspace: %w", err)
	}
	r.docs = docs
	r.boards = board.OpenStore(docs.Dir(), filepath.Join(docs.Dir(), "cache"))
	r.boards.SetOnChange(r.boardOpsChanged)
	r.schedules, err = schedule.Open(filepath.Join(docs.Dir(), "schedules.json"))
	if err != nil {
		r.notice("读取定时任务失败："+err.Error(), true)
	}
	docs.SetWriteErrorHook(func(err error) { r.notice("本地文档写入失败："+err.Error(), true) })
	if _, err := docs.RepairChatProjectBindings(); err != nil {
		r.notice("恢复会话的项目归属失败："+err.Error(), true)
	}
	if _, err := docs.RepairChatSessionHosts(); err != nil {
		r.notice("恢复会话的 host 归属失败："+err.Error(), true)
	}
	if migrated, err := hostcore.MigrateProjectBots(docs); err != nil {
		r.notice("迁移独立 Bot 失败："+err.Error(), true)
	} else if migrated > 0 {
		r.logInfo("bot homes migrated", map[string]any{"bots": migrated})
	}
	if root, err := core.BotMemoryRoot(); err == nil {
		if seeded, err := hostcore.SeedBotMemory(docs, root); err != nil {
			r.notice("导入 Bot 记忆失败："+err.Error(), true)
		} else if seeded > 0 {
			r.logInfo("bot memory seeded", map[string]any{"rows": seeded})
		}
	}

	r.initWindowsWSL()
	hcPath := strings.TrimSpace(r.settings.HCPath)
	if hcPath == "" || strings.TrimSpace(os.Getenv("JIJM_HC")) != "" {
		hcPath = hc.FindPath()
	}
	hcOpts := hc.Options{Path: hcPath}
	if tr := r.primaryHCTransport(); tr != nil {
		hcOpts.Transport = tr
	}
	r.client = hc.New(hcOpts)
	r.chatTerms = r.chatTerminals()
	r.ChatRuntime = hostcore.NewChatRuntime(hostcore.SessionConfig{
		Docs: docs, Context: ctx, Post: r.post, Notice: r.notice, BlobWanted: r.blobWanted,
		WatchPaths: r.watchPathsForEnv, LoadChatFile: r.loadChatFileForEnv, StageAttachment: r.stageAttachmentForEnv,
		SSHLogs: sshLogsAdapter{}, BoardSocketPath: core.LocalSocketPath(), Engine: hostwire.EnginePort(),
		ClaudePath: r.settings.ClaudePath, Model: r.settings.Model, Cwd: r.cwd,
		Changed: r.mobileChanged,
		Runs:    r.runsSnapshot,
		SuggestTitle: func(ctx context.Context, input core.ChatTitleInput) (string, bool, error) {
			return claude.SuggestChatTitle(ctx, r.settings.ClaudePath, input)
		},
		BotPrompt: func(meta core.Chat) (string, string) { return r.bot.Prompt(meta) },
		BotTool: func(ctx context.Context, botChatID, op string, args json.RawMessage) (any, error) {
			return r.botTools.Handle(ctx, botChatID, op, args)
		},
		ChatTurnEnded: func(meta core.Chat, turnID, state, sourceBotID, summary string) {
			r.counters.Inc(diag.CounterBotEvents)
			r.bot.ChatTurnEnded(meta, turnID, state, sourceBotID, summary)
		},
		ChatWaiting: func(meta core.Chat, waitID, waitKind, summary string) {
			r.counters.Inc(diag.CounterBotEvents)
			r.bot.ChatWaiting(meta, waitID, waitKind, summary)
		},
		TurnCompleted: r.turnCompleted,
		ChatArchived:  r.closeChatTerminalsAsync,
	})
	var _ hostcore.TerminalHC = (*hc.Client)(nil)

	r.Terminals = hostcore.NewTerminals(hostcore.TerminalsConfig{
		Context: ctx, Client: r.client, Post: r.post, Run: r.run, HasTerminal: r.chatTerms.HasAddress, Active: r.activeTarget, Notice: r.notice,
		Attach: func(ctx context.Context, address string, opts model.AttachOptions) (core.TerminalConn, error) {
			return r.client.Attach(ctx, address, opts)
		},
		NewFrameStream: func(conn core.TerminalConn, cols, rows int) core.TerminalStream {
			return host.NewFrameStream(conn, cols, rows)
		},
		LocalShellArgv: hc.LocalShellArgv,
		Changed:        r.mobileChanged, Wake: r.mobileWakePublish,
	})
	r.BotReadBackend = &hostcore.BotReadBackend{Project: r.project, Projects: r.docs.ProjectList, Chats: r.boardChats, Runs: r.boardRuns, Memory: r.botMemoryStore}
	r.bot = hostcore.NewBotRuntime(hostcore.BotRuntimeConfig{
		Docs: docs, Context: ctx, Post: r.post, Notice: r.notice, Memory: r.botMemoryStore,
		Turn: func(ctx context.Context, snap core.BotRunSnapshot, text string) (core.BotTurnResult, error) {
			r.counters.Inc(diag.CounterBotRuns)
			result, err := r.ChatRuntime.RunBotTurn(ctx, snap, text)
			if err != nil {
				r.counters.Inc(diag.CounterBotRunErrors)
			}
			return result, err
		},
	})
	r.botTools = hostcore.NewBotTools(docs, hostcore.BotToolConfig{
		Runs:           r.runsSnapshot,
		Send:           r.botSendWork,
		Interrupt:      r.botInterruptChat,
		WorkChatState:  r.botWorkChatState,
		ActiveUserText: r.botActiveUserText,
		ChatArchived:   r.closeChatTerminalsAsync,
		Memory:         r.botMemoryStore,
		Stopping:       func() bool { return r.ctx.Err() != nil },
		UpsertTimer: func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error {
			r.counters.Inc(diag.CounterBotTimerSets)
			return r.bot.UpsertTimer(projectID, botID, chatID, timerID, eventType, at, payload)
		},
		CancelTimer: func(projectID, botID, timerID string) error {
			r.counters.Inc(diag.CounterBotTimerCancels)
			return r.bot.CancelTimer(projectID, botID, timerID)
		},
		CronTimers: r.bot.CronTimers,
		Notify:     r.botNotify,
	})
	r.peers = hostcore.NewPairedHostManager(hostcore.NewHostRegistry(hostcore.HostsPath()), docs,
		hostcore.PairedHostManagerConfig{Notice: r.notice, ReadOnlyRegistry: true})
	r.StoreBackend.Configure(func() core.DocService { return docs }, r.documentChanged)
	exec := func() host.ExecCaller { return r.client }
	gitWatchDeps := host.GitWatchDeps{Resolve: gitwatch.Resolve, WatchMany: gitwatch.WatchMany}
	if r.wsl != nil {
		gitWatchDeps.ResolveForEnv = r.resolveGitRootsForEnv
		gitWatchDeps.WatchManyForEnv = r.watchGitManyForEnv
	}
	r.localHost = host.NewServerHost(host.ServerConfig{
		ID: "local", Lookup: r.hostProject, Exec: exec, ExecForEnv: r.execForEnv,
		GitHub:   serverGitHubDeps(exec),
		GitWatch: gitWatchDeps,
		GitRepoFactory: func(runner host.GitRunner, on, cwd string, contextLines int) host.GitRepo {
			repo := git.New(runner, on, cwd)
			repo.ContextLines = contextLines
			return repo
		},
		Terminal: r.Terminals, ChatTerminals: r.chatTerms,
	})
	if r.wsl != nil {
		r.localHost.WithEnvironments(r.listHostEnvironments, r.dirListEnv)
		r.localHost.WithEnvFiles(r.envFilesHooks())
	}
	if r.schedules != nil {
		r.localHost.WithSchedules(r.scheduleRequest)
	}
	r.mobile = hostcore.NewHost(hostcore.Deps{
		Path: core.MobilePath, Backend: func() core.Backend { return r }, SSHLogs: remoteSSHLogsAdapter{},
		Post: r.post, RunOnUI: r.post, Notice: r.notice, Identity: r.WorkspaceIdentity,
	})
	docs.SetDocumentChangeHook(r.documentChanged)

	r.ChatRuntime.SetDocChangeBroadcaster(func(docID string) {
		for _, h := range []*hostcore.Host{r.mobile, r.local} {
			if h == nil {
				continue
			}
			if srv, ok := h.Server.(interface{ BroadcastDocsChanged(string) }); ok {
				srv.BroadcastDocsChanged(docID)
			}
		}
	})
	docs.SetChatPrunedHook(func(chatID string) {
		r.closeChatTerminalsAsync(chatID)
		r.documentChanged("chat-" + chatID)
	})
	docs.SetBlobStoredHook(func(blobID string) { r.post(func() { r.BlobStored(blobID) }) })
	docs.SetBlobPruneLogf(func(format string, args ...any) { r.logInfo(fmt.Sprintf(format, args...), nil) })
	docs.SweepOrphanBlobsAsync(localstore.BlobOrphanGrace, func(err error) { r.notice("清理未引用图片失败："+err.Error(), true) })

	r.mobile.LoadConfig()
	r.mobile.StartIfEnabled()
	state := r.mobile.State()
	if ctx.Err() == nil && (os.Getenv("JIJM_MANAGED_DESKTOP") == "1" || !(state.Enabled && state.LastError != "" && !state.Listening)) {
		_ = r.peers.Start(ctx)
		r.ChatRuntime.Start()
		if err := r.bot.Start(); err != nil {
			r.notice("Bot 运行时启动失败："+err.Error(), true)
		}
		r.startHC()
	}
	if ctx.Err() == nil {
		if err := r.startLocalGUI(); err != nil {
			r.notice("本机 GUI socket 启动失败："+err.Error(), true)
		}
	}
	r.writeMetrics()
	r.metricsWG.Add(1)
	go func() {
		defer r.metricsWG.Done()
		r.metricsLoop()
	}()
	go r.loop.Run()
	return r, state, nil
}

func (r *hostRuntime) readSettings() runtimeSettings {
	var settings runtimeSettings
	path := core.SettingsPath()
	if path == "" {
		return settings
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return settings
	}
	if err != nil || json.Unmarshal(raw, &settings) != nil {
		r.notice("设置文件损坏，已使用默认值", true)
		return runtimeSettings{}
	}
	return settings
}

func (r *hostRuntime) botNotify(ctx context.Context, title, body, url string) error {
	path := core.SettingsPath()
	if path == "" {
		return fmt.Errorf("%w: 没有 settings.json 路径", bark.ErrNotConfigured)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("%w: 读取 settings.json 失败: %v", bark.ErrNotConfigured, err)
	}
	var settings runtimeSettings
	if err := json.Unmarshal(raw, &settings); err != nil {
		return fmt.Errorf("%w: settings.json 无法解析: %v", bark.ErrNotConfigured, err)
	}
	if settings.Bark == nil || !settings.Bark.Configured() {
		return fmt.Errorf("%w: 运行 jijm-host bark --key <key> 配置", bark.ErrNotConfigured)
	}
	return (bark.Sender{}).Send(ctx, *settings.Bark, bark.Message{
		Title: title, Body: body, URL: url, Group: "jijm",
	})
}

func (r *hostRuntime) turnCompleted(meta core.Chat, turnID string, state, lastText string, idle bool) {
	if state == "error" {
		r.counters.Inc(diag.CounterTurnsError)
	} else {
		r.counters.Inc(diag.CounterTurnsDone)
	}
	r.logInfo("turn completed", map[string]any{
		"chat_id": meta.ID, "turn_id": turnID, "state": state, "idle": idle,
	})
	if !idle {
		return
	}
	cfg, ok := r.barkCompletionConfig()
	if !ok {
		return
	}
	title := strings.TrimSpace(meta.Title)
	if title == "" {
		title = "jijm"
	}
	body := "已完成"
	if state == "error" {
		body = "运行失败"
	} else if text := strings.TrimSpace(lastText); text != "" {
		body = barkLine(text)
	}
	go func() {
		_ = (bark.Sender{}).Send(context.Background(), cfg, bark.Message{
			Title: title, Body: body, URL: "jijm://chat/" + meta.ID, Group: "jijm",
		})
	}()
}

func (r *hostRuntime) barkCompletionConfig() (bark.Config, bool) {
	path := core.SettingsPath()
	if path == "" {
		return bark.Config{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return bark.Config{}, false
	}
	var settings runtimeSettings
	if err := json.Unmarshal(raw, &settings); err != nil || settings.Bark == nil {
		return bark.Config{}, false
	}
	if !settings.Bark.Configured() || !settings.Bark.CompletionEnabled() {
		return bark.Config{}, false
	}
	return *settings.Bark, true
}

func barkLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	runes := []rune(s)
	if len(runes) <= 112 {
		return s
	}
	return string(runes[:112]) + "…"
}

func (r *hostRuntime) notice(text string, isError bool) {
	if r == nil || r.logs == nil {
		return
	}
	if isError {
		_ = r.logs.Error(text, nil)
		return
	}
	_ = r.logs.Info(text, nil)
}

func (r *hostRuntime) logInfo(msg string, fields map[string]any) {
	if r == nil || r.logs == nil {
		return
	}
	_ = r.logs.Info(msg, fields)
}

func (r *hostRuntime) logError(msg string, fields map[string]any) {
	if r == nil || r.logs == nil {
		return
	}
	_ = r.logs.Error(msg, fields)
}

func (r *hostRuntime) metricsLoop() {
	ticker := time.NewTicker(hostMetricsEvery)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
			r.writeMetrics()
		}
	}
}

func (r *hostRuntime) metricsSnapshot() diag.Snapshot {
	gauges := map[string]int64{}
	if !r.startedAt.IsZero() {
		gauges["uptime_seconds"] = int64(time.Since(r.startedAt) / time.Second)
	}
	if r.docs != nil {
		chats := r.docs.ChatList()
		botChats := 0
		for _, chat := range chats {
			if core.ChatRoleOf(chat) == core.ChatRoleBot {
				botChats++
			}
		}
		gauges["chats"] = int64(len(chats))
		gauges["bot_chats"] = int64(botChats)
		gauges["projects"] = int64(len(r.docs.ProjectList()))
	}
	return diag.NewSnapshot(r.counters.Snapshot(), gauges, time.Now())
}

func (r *hostRuntime) writeMetrics() {
	if r == nil || r.metricsPath == "" {
		return
	}
	if err := diag.WriteMetrics(r.metricsPath, r.metricsSnapshot()); err != nil {
		r.logError("metrics write failed: "+err.Error(), map[string]any{"path": r.metricsPath})
	}
}

func (r *hostRuntime) Send(chatID, text, itemID string, uploads []remote.ChatImageUpload, attachments []remote.ChatAttachmentUpload) error {
	err := r.ChatRuntime.Send(chatID, text, itemID, uploads, attachments)
	if err == nil && (strings.TrimSpace(text) != "" || len(uploads) > 0 || len(attachments) > 0) {
		r.counters.Inc(diag.CounterTurnsStarted)
	}
	return err
}

func (r *hostRuntime) OpenScheduledChat(projectID, title, message string, bypass bool) error {
	err := r.ChatRuntime.OpenScheduledChat(projectID, title, message, bypass)
	if err == nil && strings.TrimSpace(message) != "" {
		r.counters.Inc(diag.CounterTurnsStarted)
	}
	return err
}

func (r *hostRuntime) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	r.counters.Inc(diag.CounterSyncBatches)
	r.counters.Add(diag.CounterSyncMessages, int64(len(messages)))
	out, err := r.StoreBackend.Sync(deviceID, messages)
	r.recordSyncError(deviceID, err)
	return out, err
}

func (r *hostRuntime) SyncWithPolicy(deviceID string, policy localsync.Policy, messages []localsync.Message) ([]localsync.Message, error) {
	r.counters.Inc(diag.CounterSyncBatches)
	r.counters.Add(diag.CounterSyncMessages, int64(len(messages)))
	out, err := r.StoreBackend.SyncWithPolicy(deviceID, policy, messages)
	r.recordSyncError(deviceID, err)
	return out, err
}

func (r *hostRuntime) recordSyncError(deviceID string, err error) {
	if err == nil {
		return
	}
	r.counters.Inc(diag.CounterSyncErrors)
	r.logError("sync failed", map[string]any{"device": deviceID, "error": err.Error()})
	if errors.Is(err, localsync.ErrClockSkew) {
		r.counters.Inc(diag.CounterSyncClockSkew)
	}
}

func (r *hostRuntime) BlobCheck(ids []string) ([]string, error) {
	r.counters.Inc(diag.CounterBlobChecks)
	missing, err := r.StoreBackend.BlobCheck(ids)
	if err != nil {
		r.counters.Inc(diag.CounterBlobErrors)
	}
	return missing, err
}

func (r *hostRuntime) BlobPut(id string, data []byte) error {
	r.counters.Inc(diag.CounterBlobPuts)
	err := r.StoreBackend.BlobPut(id, data)
	if err != nil {
		r.counters.Inc(diag.CounterBlobErrors)
		return err
	}
	r.counters.Add(diag.CounterBlobPutBytes, int64(len(data)))
	return nil
}

func (r *hostRuntime) BlobGet(id string, offset int64, max int) (remote.BlobGetResult, error) {
	r.counters.Inc(diag.CounterBlobGets)
	result, err := r.StoreBackend.BlobGet(id, offset, max)
	if err != nil {
		r.counters.Inc(diag.CounterBlobErrors)
		return result, err
	}
	r.counters.Add(diag.CounterBlobGetBytes, int64(len(result.Data)))
	return result, nil
}

func (r *hostRuntime) post(fn func()) {
	r.loop.Enqueue(func() {
		if r.ctx.Err() == nil {
			fn()
		}
	})
}

func (r *hostRuntime) documentChanged(docID string) {
	r.peers.DocumentChanged(docID)
	r.post(func() {
		r.ChatRuntime.DocumentsChanged(docID)
		r.bot.DocumentsChanged(docID)
		if docID == "" || docID == "workspace" {
			r.sweepInactiveChatTerminals()
		}
		r.mobileChanged()
	})
}

func (r *hostRuntime) mobileChanged() {
	if r.mobile != nil {
		r.mobile.PublishSoon()
	}
	if r.local != nil {
		r.local.WakePublish()
	}
}

func (r *hostRuntime) mobileWakePublish() {
	if r.mobile != nil {
		r.mobile.WakePublish()
	}
	if r.local != nil {
		r.local.WakePublish()
	}
}

func (r *hostRuntime) blobWanted(author string, ids []string) {
	if srv, ok := r.mobile.Server.(interface{ PushBlobWanted(string, []string) }); ok {
		srv.PushBlobWanted(author, ids)
	}
	if r.local != nil {
		if srv, ok := r.local.Server.(*remote.Server); ok {
			srv.PushBlobWanted(author, ids)
		}
	}
}

func (r *hostRuntime) boardOpsChanged(chatID string, revision uint64, ops []board.BoardOp) {
	if r.mobile != nil {
		if srv, ok := r.mobile.Server.(interface {
			PushBoardOps(string, uint64, []board.BoardOp)
		}); ok {
			srv.PushBoardOps(chatID, revision, ops)
		}
	}
	if r.local != nil {
		if srv, ok := r.local.Server.(*remote.Server); ok {
			srv.PushBoardOps(chatID, revision, ops)
		}
	}
}

func (r *hostRuntime) startHC() {
	if r.parkWake == nil {
		r.parkWake = newParkWakeTracker(func(chatID, text string) error {
			return r.ChatRuntime.Send(chatID, text, "", nil, nil)
		}, func(msg string, fields map[string]any) { r.logInfo(msg, fields) })
	}
	root, err := core.WorkflowDirForDocs(r.docs.Dir())
	if err != nil {
		r.notice("编排目录不可用："+err.Error(), true)
	} else {
		r.workflows = workflow.Start(r.ctx, root, r.client)
	}
	r.client.SetHandlers(hc.Handlers{
		OnSnapshot: func(snapshot hc.Snapshot) {
			r.post(func() {
				state := hc.StateFrom(snapshot.Seq, snapshot.Terminals)
				r.installHCState(state)
				r.parkWake.Seed(state)
				r.workflows.Wake()
			})
		},
		OnEvent: func(event hc.Event) {
			r.post(func() {
				if event.Seq <= r.state.Seq {
					return
				}
				before := r.state
				r.installHCState(before.Apply(event))
				r.parkWake.OnEvent(before, event)
				if event.Type == "finished" || event.Type == "lost" || event.Type == "turn" {
					r.workflows.Wake()
				}
			})
		},
		OnStatus: func(status hc.ConnStatus) {
			_ = status
		},
	})
	r.client.Start(r.ctx)
	go r.reconcileHC()
}

func (r *hostRuntime) reconcileHC() {
	ticker := time.NewTicker(hostReconcileEvery)
	defer ticker.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-ticker.C:
		}
		if r.schedules != nil {
			r.post(func() { r.dispatchDueSchedules(time.Now()) })
		}
		_ = r.peers.ReloadRegistry()
		ctx, cancel := context.WithTimeout(r.ctx, 5*time.Second)
		result, err := r.client.List(ctx)
		cancel()
		if err != nil {
			continue
		}
		r.post(func() {
			if result.Seq >= r.state.Seq {
				r.installHCState(hc.StateFrom(result.Seq, result.Terminals))
			}
		})
	}
}

func (r *hostRuntime) installHCState(state hc.State) {
	r.runsMu.Lock()
	before := r.runs
	r.state = state
	runs := host.RunsFrom(state)
	r.runs = runs
	r.runsMu.Unlock()
	r.Terminals.ApplySnapshot(state)
	r.bot.RunsChanged(before, runs)
	r.mobileChanged()
}

func (r *hostRuntime) runsSnapshot() []core.Run {
	r.runsMu.RLock()
	defer r.runsMu.RUnlock()
	return append([]core.Run(nil), r.runs...)
}

func (r *hostRuntime) callLoop(ctx context.Context, fn func()) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := r.ctx.Err(); err != nil {
		return err
	}
	done := make(chan struct{})
	if !r.loop.Enqueue(func() {
		defer close(done)
		if r.ctx.Err() == nil {
			fn()
		}
	}) {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		return context.Canceled
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-r.ctx.Done():
		return r.ctx.Err()
	}
}

func (r *hostRuntime) botSendWork(ctx context.Context, chatID, sourceBotID, text string, images []core.ChatImage) (bool, error) {
	var queued bool
	var sendErr error
	if err := r.callLoop(ctx, func() {
		queued, sendErr = r.ChatRuntime.SendBotWork(chatID, sourceBotID, text, images)
	}); err != nil {
		return false, err
	}
	return queued, sendErr
}

func (r *hostRuntime) botInterruptChat(ctx context.Context, chatID string) ([]string, error) {
	var interruptErr error
	if err := r.callLoop(ctx, func() {
		interruptErr = r.ChatRuntime.InterruptChat(chatID)
	}); err != nil {
		return nil, err
	}
	var live []string
	var liveTerminals []string
	for _, run := range r.runsSnapshot() {
		if strings.TrimSpace(run.ChatID) == chatID && strings.EqualFold(strings.TrimSpace(run.State), "live") {
			live = append(live, run.ID)
			if run.Terminal != "" {
				liveTerminals = append(liveTerminals, run.Terminal)
			}
		}
	}
	if interruptErr != nil && !(errors.Is(interruptErr, remote.ErrNotReady) && len(live) > 0) {
		return nil, interruptErr
	}
	for _, addr := range liveTerminals {
		if _, err := r.client.Interrupt(ctx, addr); err != nil && interruptErr == nil {
			interruptErr = err
		}
	}
	if len(live) == 0 && interruptErr != nil {
		return nil, interruptErr
	}
	return live, nil
}

func (r *hostRuntime) botWorkChatState(chatID string) (hostcore.BotToolChatState, bool) {
	var state hostcore.BotToolChatState
	var ok bool
	if err := r.callLoop(r.ctx, func() {
		state, ok = r.ChatRuntime.WorkChatState(chatID)
	}); err != nil {
		return hostcore.BotToolChatState{}, false
	}
	return state, ok
}

func (r *hostRuntime) botActiveUserText(chatID string) (string, bool) {
	var text string
	var ok bool
	if err := r.callLoop(r.ctx, func() {
		text, ok = r.ChatRuntime.ActiveBotUserText(chatID)
	}); err != nil {
		return "", false
	}
	return text, ok
}

func (r *hostRuntime) stop() {
	r.logInfo("host stopping", nil)
	r.cancel()
	r.metricsWG.Wait()
	r.ChatRuntime.CancelBotTools()
	done := make(chan struct{})
	if r.loop.Enqueue(func() {
		defer close(done)
		r.mobile.SyncLastSeen()
		r.mobile.Stop()
		r.stopLocalGUI()
		r.ChatRuntime.Stop()
		r.Terminals.Stop()
	}) {
		<-done
	}
	r.loop.Stop()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = r.ChatRuntime.WaitBotTools(waitCtx)
	waitCancel()
	r.bot.Stop()
	r.workflows.Close()
	r.client.Close()
	r.stopWindowsWSL()
	r.peers.Stop()
	r.writeMetrics()
	if r.logFile != nil {
		_ = r.logFile.Close()
		r.logFile = nil
	}
	if err := r.docs.Close(); err != nil {
		r.notice("关闭本地文档失败："+err.Error(), true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := r.mobile.FlushConfig(ctx); err != nil {
		r.notice("保存移动端设置失败："+err.Error(), true)
	}
	r.logInfo("host stopped", nil)
}

func (r *hostRuntime) Host() host.Host { return r.localHost }

func (r *hostRuntime) RenameBot(chatID, name string) (remote.BotRenameResult, error) {
	return r.bot.RenameBot(chatID, name)
}

func (r *hostRuntime) CreateProjectBot(projectID, name, instructions, model string) (remote.BotCreateResult, error) {
	return r.bot.CreateProjectBot(projectID, name, instructions, model)
}

func (r *hostRuntime) EditBotMemory(edit remote.BotMemoryEdit, deleting bool) (remote.BotMemorySaved, error) {
	return r.bot.EditBotMemory(edit, deleting)
}

func (r *hostRuntime) SetBotOwner(projectID, homeID, botID string) (remote.BotOwnerResult, error) {
	return r.bot.SetBotOwner(projectID, homeID, botID)
}

func (r *hostRuntime) DeleteBot(homeID, botID string) (remote.BotDeleteResult, error) {
	return r.bot.DeleteBot(homeID, botID)
}

func (r *hostRuntime) Snapshot() remote.Snapshot {
	return hostcore.WorkspaceSnapshot(r.state.Seq, r.docs.ProjectList(), r.runsSnapshot(), r.SummaryListState())
}

func (r *hostRuntime) run(id string) (core.Run, bool) {
	r.runsMu.RLock()
	defer r.runsMu.RUnlock()
	for _, run := range r.runs {
		if run.ID == id {
			return run, true
		}
	}
	return core.Run{}, false
}

func (r *hostRuntime) project(id string) (core.Project, bool) {
	for _, p := range r.docs.ProjectList() {
		if p.ID == id {
			return p, true
		}
	}
	return core.Project{}, false
}

func (r *hostRuntime) hostProject(id string) (host.ProjectTarget, bool) {
	p, ok := r.project(id)
	if !ok || (p.HostID != "" && p.HostID != r.docs.DeviceID()) {
		return host.ProjectTarget{}, false
	}
	on := strings.TrimSpace(p.Machine)
	if on == "local" {
		on = ""
	}
	return host.ProjectTarget{On: on, Env: p.Env, Cwd: p.Path}, true
}

func (r *hostRuntime) activeTarget() (on, cwd string) {
	id := r.settings.SelectedProject
	if chat, ok := r.docs.ChatMeta(r.settings.ActiveChat); ok {
		id = chat.ProjectID
	}
	if p, ok := r.hostProject(id); ok && p.Cwd != "" {
		return p.On, p.Cwd
	}
	if home, err := os.UserHomeDir(); err == nil {
		return "", home
	}
	return "", r.cwd
}

func (r *hostRuntime) SSHResourcesConfigPath() string {
	if path := core.SettingsPath(); path != "" {
		return filepath.Join(filepath.Dir(path), "ssh-logs.json")
	}
	return ""
}

func (r *hostRuntime) OnSSHResourcesChanged(projectID string) {
	r.post(func() { r.ChatRuntime.SSHResourcesChanged(projectID) })
}

func (r *hostRuntime) boardChats() []core.BoardChat {
	states := r.SummaryListState()
	chats := make([]core.BoardChat, 0, len(states))
	for _, state := range states {
		meta := state.Meta
		if meta.ArchivedAt > 0 {
			continue
		}
		chat := core.BoardChat{
			ID: meta.ID, Title: meta.Title, Role: core.ChatRoleOf(meta), ProjectID: meta.ProjectID, BotID: meta.BotID,
			UpdatedMS: meta.Updated, Running: state.Working, Waiting: state.PendingApproval,
			Turns: state.AssistantTurns, Error: state.LastExecError,
		}
		if chat.UpdatedMS == 0 {
			chat.UpdatedMS = meta.Created * 1000
		}
		if state.PendingQuestion {
			chat.WaitKind = "question"
		} else if state.PendingApproval {
			chat.WaitKind = "permission"
		}
		chats = append(chats, chat)
	}
	return chats
}

func (r *hostRuntime) boardRuns() []core.BoardRun {
	snap := r.runsSnapshot()
	runs := make([]core.BoardRun, 0, len(snap))
	for _, run := range snap {
		runs = append(runs, core.BoardRun{
			ChatID: run.ChatID, State: run.State, Status: run.Status, StatusKind: run.StatusKind,
			Message: run.StatusMsg, CreatedMS: run.CreatedMS, FinishedMS: run.FinishedMS,
		})
	}
	return runs
}

func (r *hostRuntime) botMemoryStore() (*memory.Store, error) {
	root, err := core.BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return hostcore.OpenSyncedMemory(r.docs, root)
}

func serverGitHubDeps(exec func() host.ExecCaller) host.GitHubDeps {
	deps := host.HCGitHubDeps(exec, githubpkg.FindGH, githubpkg.FindGit, 20*time.Second)
	deps.NewClient = func(gitPath string, runner host.GitHubRunner, timeout time.Duration) host.GitHubClient {
		if runner == nil {
			runner = githubpkg.ExecRunner{}
		}
		return &githubpkg.Client{GitPath: gitPath, Runner: runner, Timeout: timeout}
	}
	return deps
}
