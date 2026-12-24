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

// hcClient, hcConnStatus, hcState, hcMachineView and localHostEndpoint are
// the concrete host/transport types behind aliases: app.go (a mygo/ui file)
// names only the aliases, so it stays free of hc/remote imports. The real
// types live here in a non-UI file.
type hcClient = hc.Client
type hcConnStatus = hc.ConnStatus
type hcState = hc.State
type hcMachineView = hc.MachineView
type localHostEndpoint = remote.LocalEndpoint

// appCwdHome reads the process working directory and home directory. It
// lives in this non-UI file so app.go's constructor need not import os.
func appCwdHome() (string, string) {
	cwd, _ := os.Getwd()
	homeDir, _ := os.UserHomeDir()
	return cwd, homeDir
}

func emptyHCState() hcState { return hc.EmptyState() }

func (a *App) applyConfig(cfg settingsState, err error) {
	if err != nil {
		cfg = settingsState{}
		a.notify(i18n.T("Settings file is corrupted; using defaults", "设置文件损坏，已使用默认值"), true)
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
	// JIJM_HC is an explicit override, then the saved path. With neither,
	// keep the autodetected path (hc.FindPath) that New received.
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

// startHCClient installs the hc handlers and starts one client. Handlers
// check that they still belong to the current client, so a callback from
// a client replaced by a new hc path cannot overwrite the new state.
func (a *App) startHCClient(ctx context.Context) {
	var client *hc.Client
	if a.newHC != nil {
		client = a.newHC(a.hcPath)
	} else {
		client = hc.New(hc.Options{Path: a.hcPath})
	}
	client.SetHandlers(hc.Handlers{
		// These run on hc connection goroutines: plain data in, and the
		// state is changed on the UI thread by Window.Update.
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
					// With local docs open these read the private workspace
					// document, not hc. The one-time hc-document read belongs
					// to the legacy migration, so a connection must not start
					// a second hc document path here.
					a.loadProjects()
					a.loadChats()
					a.maybeMigrateLegacy()
				}
			})
		},
	})
	a.hc = client
	client.Start(ctx)
}

// Stop closes the hc connections and every host link. Workers keep running
// in hc.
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
	// Every host link holds a connection; close them before the client
	// sessions and the document service they read.
	a.closePreviewTunnels()
	a.stopRemoteChatLinks()
	// Client sessions write documents, so they stop before the service closes.
	a.stopRemoteHosts()
	if a.localDocs != nil {
		_ = a.localDocs.Close()
	}
	// Desktop split: when a.localDocs is the local-host proxy its Close
	// is a no-op, so the projection staging store would leak its
	// database handle. Close it here; when localDocs IS the projection
	// the second Close is idempotent.
	if a.projection != nil {
		_ = a.projection.Close()
	}
	flushCtx, flushCancel := context.WithTimeout(context.Background(), 3*time.Second)
	_ = flushChatEngineStore(flushCtx)
	_ = flushChatContextStore(flushCtx)
	flushCancel()
	a.frames.close()
}

// reconcileTick is one periodic reconcile pass. The client that answered is
// captured before the call and checked again on the UI thread: a reconnect
// may have replaced it, and an event may have moved the projection past
// this list while the call was in flight. Either result is stale and must
// not replace the newer state.
func (a *App) reconcileTick(ctx context.Context) {
	client := a.hc
	if client == nil {
		// A headless host may have no hc connection at all. Its document
		// still changes through sync, so the chat metadata reconcile must
		// not depend on terminal.list answering.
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
		// The events stream keeps the UI current; the document list is
		// independent. A mode written by another replica must still reach
		// a live sidecar when hc is unavailable.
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
		// A reconcile list is not a reconnect: it keeps the
		// notification seeds and reloads a document only when its
		// version moved, so another instance's writes show up
		// without re-reading on every tick.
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
		// The connection was lost and came back. Anything the document
		// gained while jijm was disconnected must be read even when its
		// version happens to match the cached one.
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

// readLines asks for history only once a worker has stopped working: while
// it works a full-screen program is not scrolled, so only the screen is
// trustworthy (docs/architecture.md 5.3).
func readLines(r Run) int {
	if r.Status == "working" || r.Status == "blocked" {
		return 0
	}
	return historyLines
}

// readTerminal is (*hc.Client).Read in production. Tests replace it to
// drive the read state machine without a connection.
var readTerminal = func(client *hc.Client, ctx context.Context, address string, lines int) (hc.ReadResult, error) {
	return client.Read(ctx, address, lines)
}

// finishRead installs one read's projection and performs the single
// follow-up that was requested while it was in flight.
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

// composerSendReady is the single readiness predicate behind the send
// button and the Enter key. The bound host executes the chat, so a draft
// with text or pictures is all this machine needs to write the row and no
// sidecar is involved (spec 9, 11.2).
func (a *App) composerSendReady(chat *chatState) (bool, string) {
	if chat == nil {
		return false, i18n.T("No open chat", "没有打开的聊天")
	}
	if chat.btw.open {
		if chat.btw.working {
			return false, i18n.T("Aside is still replying", "旁白还在回复中")
		}
		return true, ""
	}
	if chat.sending {
		return false, i18n.T("Previous message is still processing; send again shortly", "上一条消息还在处理，稍后再发送")
	}
	if a.localDocs == nil || a.chatHostID(chat) == "" {
		return false, i18n.T("Wait for the workspace connection, then send", "等待工作区连接后再发送")
	}
	text, images, attachments := chat.draft, chat.images, chat.attachments
	if chat.meta.ID == a.activeChatID {
		text, images, attachments = a.draft, a.draftImages, a.draftAttachments
	}
	if strings.TrimSpace(text) == "" && len(images) == 0 && len(attachments) == 0 {
		return false, i18n.T("Type a message to send", "输入消息后发送")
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

// launch tries the jijm template first, because only a template delivers
// the task as the agent's first message (docs/architecture.md ADR 12).
// Without a template it starts the agent directly, waits for it to be
// ready, then sends the task (the fallback the architecture allows).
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

// waitReady waits until a directly started agent can take a message:
// reported status must have left working, or a program that never reports
// gets a few seconds to draw its first screen.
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

// runError names the missing template, which is the one setup a person
// must do by hand (docs/architecture.md 4.5).
func runError(kind string, err error) string {
	var rpc *hc.RPCError
	if errors.As(err, &rpc) && strings.Contains(rpc.Message, "not_found") {
		return i18n.T("Missing template jijm-", "缺少模板 jijm-") + kind + i18n.T(" (~/.config/herdr-core/templates)", "（~/.config/herdr-core/templates）")
	}
	return i18n.T("Startup failed: ", "启动失败：") + err.Error()
}

func (a *App) connConnecting() bool {
	return a.conn.RPC == hc.Connecting || a.conn.Events == hc.Connecting
}

// connHint is the connection's meaning for the plug's tooltip and toast.
func (a *App) connHint() (label, hint string) {
	if a.conn.Connected() {
		return "hc", ""
	}
	if errors.Is(a.conn.Err, hc.ErrHCPath) {
		if a.hcResolveErr != nil {
			return "hc", a.hcResolveErr.Error()
		}
		return "hc", i18n.T("hc is not installed; install herdr-core and restart jijm", "未安装 hc；安装 herdr-core 后重启 jijm")
	}
	if a.conn.Err != nil {
		return "hc", a.conn.Err.Error()
	}
	return "hc", i18n.T("Run hc server start in a terminal", "在终端运行 hc server start")
}
