package app

import (
	"context"
	"errors"
	"jijm/internal/hc"
	"jijm/internal/i18n"
	"jijm/internal/remote"
	"os"
	"strings"
	"time"
)

type hcClient = hc.Client
type hcConnStatus = hc.ConnStatus
type hcState = hc.State
type hcMachineView = hc.MachineView
type localHostEndpoint = remote.LocalEndpoint

func appCwdHome() (string, string) {
	cwd, _ := os.Getwd()
	homeDir, _ := os.UserHomeDir()
	return cwd, homeDir
}

func emptyHCState() hcState { return hc.EmptyState() }

func (a *App) applyConfig(cfg settingsState, err error) {
	if err != nil {
		cfg = settingsState{}
		a.notify(i18n.T("Bad settings; defaults", "设置损坏，用默认"), true)
	}
	a.cfg = cfg
	i18n.Set(i18n.Resolve(cfg.Language))
	a.unread = nil
	if len(cfg.UnreadChats) > 0 {
		a.unread = make(map[string]bool, len(cfg.UnreadChats))
		for id, unread := range cfg.UnreadChats {
			if unread {
				a.unread[id] = true
			}
		}
	}

	switch {
	case strings.TrimSpace(os.Getenv("JIJM_HC")) != "":
		a.hcPath = hc.FindPath()
	case strings.TrimSpace(cfg.HCPath) != "":
		a.hcPath = strings.TrimSpace(cfg.HCPath)
	}
	if a.hcPath == "" {
		_, a.hcResolveErr = hc.Find("")
	} else {
		a.hcResolveErr = nil
	}
	a.restoreSettings(cfg)
}

func (a *App) startHCClient(ctx context.Context) {
	var client *hc.Client
	if a.newHC != nil {
		client = a.newHC(a.hcPath)
	} else {
		client = hc.New(hc.Options{Path: a.hcPath})
	}
	client.SetHandlers(hc.Handlers{

		OnSnapshot: func(s hc.Snapshot) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applySnapshot(s)
			})
		},
		OnEvent: func(ev hc.Event) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applyEvent(ev)
			})
		},
		OnMissed: func(m hc.Missed) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.applyMissedNotifications(m)
			})
		},
		OnStatus: func(st hc.ConnStatus) {
			a.submit(func() {
				if a.hc != client {
					return
				}
				a.conn = st
				if st.Connected() {
					if !a.machinesLoaded {
						a.loadMachines()
					}

					a.loadProjects()
					a.loadChats()
				}
			})
		},
	})
	a.hc = client
	client.Start(ctx)
}

func (a *App) Stop() {
	a.stopping = true
	a.stopPower()
	if a.updateUnwatch != nil {
		a.updateUnwatch()
		a.updateUnwatch = nil
	}
	a.detachChatTerminal()
	a.stopScreenCastSession()
	if a.mobileSketch.canvas != nil {
		_ = a.mobileSketch.canvas.Close()
		a.mobileSketch.canvas = nil
	}
	if a.mobileDictation.svc != nil {
		a.mobileDictation.svc.Cancel()
		a.mobileDictation.svc = nil
	}
	a.stopIdleTimers()
	if a.resizeTimer != nil {
		a.resizeTimer.Stop()
		a.resizeTimer = nil
	}
	if a.liveGit != nil {
		a.liveGit.cancel()
		a.liveGit = nil
	}
	a.stopRemoteGitWatch()
	a.closeProjectHostLink()
	if a.assets.sleepTimer != nil {
		a.assets.sleepTimer.Stop()
		a.assets.sleepTimer = nil
	}
	for _, view := range a.assets.views {
		if view != nil && view.web != nil {
			view.web.Destroy()
			view.web = nil
		}
	}
	if a.assets.rd != nil {
		for id := range a.assets.rd.entries {
			a.destroyRemoteDesktopSession(id)
		}
		if a.assets.rd.idleTimer != nil {
			a.assets.rd.idleTimer.Stop()
			a.assets.rd.idleTimer = nil
		}
	}
	a.closeSnapshotWindow()
	a.stopDiagrams()
	a.stopUIBlocks()
	if a.chatsSaveTimer != nil {
		a.chatsSaveTimer.Stop()
		a.chatsSaveTimer = nil
	}
	for _, st := range a.deleting {
		stopChatDeleteTimer(st)
	}
	if a.cancel != nil {
		a.cancel()
	}
	if a.hc != nil {
		a.hc.Close()
	}

	a.closePreviewTunnels()
	a.stopRemoteChatLinks()

	a.stopRemoteHosts()
	if a.localDocs != nil {
		_ = a.localDocs.Close()
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = flushChatEngineStore(flushCtx)
	_ = flushChatContextStore(flushCtx)
	flushCancel()
	a.frames.close()
}

func (a *App) reconcileTick(ctx context.Context) {
	client := a.hc
	if client == nil {

		a.submit(func() {
			a.refreshChats()
			a.flushRemoteChatPermissionModes()
		})
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, listTimeout)
	result, err := client.List(callCtx)
	cancel()
	if err != nil {

		a.submit(func() {
			if a.hc != client {
				return
			}
			a.refreshChats()
			a.flushRemoteChatPermissionModes()
		})
		return
	}
	a.submit(func() {
		if a.hc != client || result.Seq < a.state.Seq {
			return
		}

		a.applySnapshot(hc.Snapshot{
			Seq:       result.Seq,
			Terminals: result.Terminals,
		})
		if !a.machinesLoaded {
			a.loadMachines()
		}
		a.refreshProjects()
		a.refreshChats()
		a.flushRemoteChatPermissionModes()
		a.syncPowerAwake()
	})
}

func (a *App) applySnapshot(s hc.Snapshot) {
	a.state = hc.StateFrom(s.Seq, s.Terminals)
	a.refresh()
	a.watchNotifications(s.Reconnected)
	a.applyNotificationTarget()
	if s.Reconnected {

		a.loadMachines()
		a.reloadProjects()
		a.reloadChats()
	}
}

func (a *App) applyEvent(ev hc.Event) {
	if ev.Seq <= a.state.Seq {
		return
	}
	a.state = a.state.Apply(ev)
	a.refresh()
	a.watchNotifications(false)
}

func readLines(r Run) int {
	if r.Status == "working" || r.Status == "blocked" {
		return 0
	}
	return historyLines
}

var readTerminal = func(client *hc.Client, ctx context.Context, address string, lines int) (hc.ReadResult, error) {
	return client.Read(ctx, address, lines)
}

func (a *App) finishRead(address string, result hc.ReadResult, err error) {
	delete(a.reading, address)
	out := a.outputs[address]
	if out == nil {
		out = &TerminalOutput{}
		a.outputs[address] = out
	}
	out.Loading = false
	out.At = time.Now()
	if err != nil {
		out.Err = err.Error()
	} else {
		out.Err = ""
		out.Text = stripANSI(result.Text)
		out.Complete = result.Complete
		out.How = result.How
		out.Why = ""
		if result.Why != nil {
			out.Why = *result.Why
		}
	}
	if lines, ok := a.readAgain[address]; ok {
		delete(a.readAgain, address)
		a.readLater(address, lines)
	}
}

func (a *App) composerSendReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, i18n.T("No chat", "无打开对话")
	}
	if chat.btw.open {
		if chat.btw.working {
			return false, i18n.T("Aside busy", "旁白回复中")
		}
		return true, ""
	}
	if chat.sending {
		return false, i18n.T("Sending previous", "上条处理中")
	}
	if a.localDocs == nil || a.chatHostID(chat) == "" {
		return false, i18n.T("Connecting…", "连接中…")
	}
	text, images, attachments := chat.draft, chat.images, chat.attachments
	if chat.meta.ID == a.activeChatID {
		text, images, attachments = a.draft, a.draftImages, a.draftAttachments
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return false, i18n.T("Empty message", "消息为空")
	}
	if len(text) > remote.MaxBlobBytes {
		return false, i18n.T("Message too large (max 32 MiB)", "消息过长（上限 32 MiB）")
	}
	if len(attachments) > remote.MaxChatAttachments {
		return false, errAttachmentCount.Error()
	}
	if len(images) > remote.MaxChatImages {
		return false, errImageCount.Error()
	}
	if limit := a.draftImageBudget(chat); totalImageBytes(images) > limit {
		return false, draftImagesFull(limit).Error()
	}
	return true, ""
}

func (a *App) launch(spec launchSpec) {
	c := a.active()
	if a.hc == nil || strings.TrimSpace(spec.task) == "" {
		return
	}
	if c != nil && c.sending {
		return
	}
	if c == nil && a.sending {
		return
	}
	client := a.hc
	if c != nil {
		c.sending = true
		a.mirrorActive(c)
	} else {
		a.sending = true
	}
	labels := map[string]string{"jijm.run": spec.runID, "jijm.kind": spec.kind}
	if c != nil {
		labels["jijm.chat"] = c.meta.ID
	}
	if p, ok := a.chatProject(); ok {
		labels["jijm.project"] = p.ID
	}
	base := hc.RunSpec{
		Name:     spec.name,
		Cwd:      spec.cwd,
		On:       spec.on,
		Labels:   labels,
		NoParent: true,
	}
	templateSpec := base
	templateSpec.Argv = []string{"jijm-" + spec.kind, spec.task}
	directSpec := base
	directSpec.Argv = directArgv(spec.kind)

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		_, err := client.Run(ctx, templateSpec)
		if err != nil {
			if !isNotFound(err) {
				a.finishLaunch(spec, c, err)
				return
			}
			result, runErr := client.Run(ctx, directSpec)
			if runErr != nil {
				a.finishLaunch(spec, c, runErr)
				return
			}
			if waitErr := waitReady(ctx, client, result.Address); waitErr != nil {
				a.finishLaunch(spec, c, waitErr)
				return
			}
			if _, sendErr := client.Send(ctx, result.Address, spec.task, false); sendErr != nil {
				a.finishLaunch(spec, c, sendErr)
				return
			}
		}

		a.submit(func() {
			if c != nil {
				c.sending = false
				a.mirrorActive(c)
			} else {
				a.sending = false
			}
			if spec.selectIt {
				a.pendingSelect = spec.runID
				a.syncSelection()
			}
			if spec.fromModal {
				a.newWorkerOpen = false
				a.newWorker.Task = ""
				a.newWorker.Name = ""
			}
		})
	}()
}

func waitReady(ctx context.Context, client *hc.Client, address string) error {
	started := time.Now()
	for {
		if term, err := client.Get(ctx, address); err == nil {
			if term.Reported {
				if term.Status == nil || term.Status.State != "working" {
					return nil
				}
			} else if time.Since(started) > 6*time.Second {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func isNotFound(err error) bool {
	var rpc *hc.RPCError
	return errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found")
}

func runError(kind string, err error) string {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found") {
		return i18n.T("Missing template jijm-", "缺少模板 jijm-") + kind + i18n.T(" (templates)", " (templates)")
	}
	return i18n.T("Startup failed: ", "启动失败：") + err.Error()
}

func (a *App) connConnecting() bool {
	return a.conn.RPC == hc.Connecting || a.conn.Events == hc.Connecting
}

func (a *App) connHint() (label, hint string) {
	if a.conn.Connected() {
		return "hc", ""
	}
	if errors.Is(a.conn.Err, hc.ErrHCPath) {
		if a.hcResolveErr != nil {
			return "hc", a.hcResolveErr.Error()
		}
		return "hc", i18n.T("Install herdr-core", "请装 herdr-core")
	}
	if a.conn.Err != nil {
		return "hc", a.conn.Err.Error()
	}
	return "hc", i18n.T("hc server start", "hc server start")
}
