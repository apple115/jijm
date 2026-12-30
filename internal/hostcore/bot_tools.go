package hostcore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "golang.org/x/image/webp"

	"jijm/internal/bot"
	"jijm/internal/core"
	"jijm/internal/core/bottools"
	"jijm/internal/memory"
)

const botToolMaxImagesBytes = 10 << 20

var (
	ErrBotToolUnknownOp   = bottools.ErrUnknownOp
	ErrBotToolNotBotChat  = bottools.ErrNotBotChat
	ErrBotToolScope       = bottools.ErrScope
	ErrBotToolPolicy      = bottools.ErrPolicy
	ErrBotToolUnavailable = errors.New("hostcore: bot tools are unavailable")
)

type BotToolChatState struct {
	Running  bool
	Waiting  bool
	WaitKind string
}

type BotToolConfig struct {
	Runs           func() []core.Run
	Send           func(ctx context.Context, chatID, sourceBotID, text string, images []core.ChatImage) (queued bool, err error)
	Interrupt      func(ctx context.Context, chatID string) (runs []string, err error)
	WorkChatState  func(chatID string) (BotToolChatState, bool)
	ActiveUserText func(botChatID string) (string, bool)
	ChatArchived   func(chatID string)
	Memory         func() (*memory.Store, error)
	Now            func() time.Time
	Stopping       func() bool
	UpsertTimer    func(projectID, botID, chatID, timerID, eventType string, at time.Time, payload json.RawMessage) error
	CancelTimer    func(projectID, botID, timerID string) error
	CronTimers     func(projectID, botID string) (*bot.Timers, error)
	Notify         func(ctx context.Context, title, body, url string) error
}

type BotTools struct {
	docs core.DocService
	cfg  BotToolConfig
}

func NewBotTools(docs core.DocService, cfg BotToolConfig) *BotTools {
	return &BotTools{docs: docs, cfg: cfg}
}

type botToolScope = bottools.Scope

func (t *BotTools) Handle(ctx context.Context, botChatID, op string, args json.RawMessage) (any, error) {
	if t == nil || t.docs == nil {
		return nil, ErrBotToolUnavailable
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, err := t.resolveScope(botChatID)
	if err != nil {
		return nil, err
	}
	op = strings.ToLower(strings.TrimSpace(op))
	if scope, err = scope.Retarget(t, op, args); err != nil {
		return nil, err
	}
	switch op {
	case bottools.OpProjectBoard:
		return t.projectBoard(scope, args)
	case bottools.OpChatList:
		return t.chatList(scope, args)
	case bottools.OpChatRead:
		return t.chatRead(scope, args)
	case bottools.OpChatNew:
		return t.chatNew(ctx, scope, args)
	case bottools.OpChatSend:
		return t.chatSend(ctx, scope, args)
	case bottools.OpChatRename:
		return t.chatRename(scope, args)
	case bottools.OpChatArchive:
		return t.chatArchive(scope, args)
	case bottools.OpChatInterrupt:
		return t.chatInterrupt(ctx, scope, args)
	case bottools.OpChatWatch:
		return t.chatWatch(scope, args)
	case bottools.OpRemember:
		return t.remember(scope, args)
	case bottools.OpHistorySearch:
		return t.historySearch(ctx, scope, args)
	case bottools.OpMemorySearch:
		return t.memorySearch(scope, args)
	case bottools.OpGoalUpdate:
		return t.goalUpdate(scope, args)
	case bottools.OpWait:
		return t.wait(scope, args)
	case bottools.OpCron:
		if t.cfg.CronTimers == nil {
			return nil, ErrBotToolUnavailable
		}
		timers, err := t.cfg.CronTimers(scope.HomeID, scope.BotID)
		if err != nil {
			return nil, err
		}
		return bottools.Cron(timers, scope.BotChatID, args)
	case bottools.OpNotify:
		return t.notify(ctx, scope, args)
	}
	return nil, fmt.Errorf("%w: %q", ErrBotToolUnknownOp, op)
}

func (t *BotTools) project(projectID string) (core.Project, bool) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return core.Project{}, false
	}
	for _, project := range t.docs.ProjectList() {
		if strings.TrimSpace(project.ID) == projectID {
			return project, true
		}
	}
	return core.Project{}, false
}

func (t *BotTools) now() time.Time {
	if t.cfg.Now != nil {
		return t.cfg.Now()
	}
	return time.Now()
}

func (t *BotTools) stopping() bool {
	return t.cfg.Stopping != nil && t.cfg.Stopping()
}

func (t *BotTools) memoryStore() (*memory.Store, error) {
	if t.cfg.Memory != nil {
		return t.cfg.Memory()
	}
	root, err := core.BotMemoryRoot()
	if err != nil {
		return nil, err
	}
	return memory.Open(root)
}

func (t *BotTools) resolveScope(botChatID string) (botToolScope, error) {
	return bottools.ResolveScope(t, botChatID, bottools.ScopeOptions{
		Now:                 t.now(),
		RequireLocalProject: true,
	})
}

func (t *BotTools) chatInScope(scope botToolScope, raw string) (core.Chat, error) {
	return bottools.ChatInScope(t, scope, raw)
}

func (t *BotTools) boardChat(meta core.Chat) core.BoardChat {
	items, err := t.docs.LoadChatItems(meta.ID)
	if err != nil {
		items = nil
	}
	return t.applyWorkChatState(meta, boardChatFromHeadless(meta, items))
}

func (t *BotTools) applyWorkChatState(meta core.Chat, board core.BoardChat) core.BoardChat {
	if t.cfg.WorkChatState == nil || core.ChatRoleOf(meta) != core.ChatRoleWork {
		return board
	}
	live, ok := t.cfg.WorkChatState(meta.ID)
	if !ok {
		return board
	}

	board.Running = board.Running || live.Running
	if live.Waiting {
		board.Waiting = true
		if kind := strings.TrimSpace(live.WaitKind); kind != "" {
			board.WaitKind = kind
		}
	}
	return board
}

func (t *BotTools) runs() []core.Run {
	if t.cfg.Runs == nil {
		return nil
	}
	return t.cfg.Runs()
}

func (t *BotTools) boardChats() []core.BoardChat {
	metas := t.docs.ChatList()
	out := make([]core.BoardChat, 0, len(metas))
	for _, meta := range metas {
		out = append(out, t.boardChat(meta))
	}
	return out
}

func (t *BotTools) liveRuns(chatID string, runs []core.Run) []string {
	var out []string
	for _, run := range runs {
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		if strings.ToLower(strings.TrimSpace(run.State)) == "live" {
			out = append(out, run.ID)
		}
	}
	return out
}

type botToolBoardResult = bottools.BoardResult

func (t *BotTools) projectBoard(scope botToolScope, args json.RawMessage) (any, error) {
	out, err := bottools.ProjectBoard(t, scope, args)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatListResult = bottools.ChatListResult

func (t *BotTools) chatList(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatList(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatReadResult = bottools.ChatReadResult

func (t *BotTools) chatRead(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.ChatRead(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolChatNewResult = bottools.ChatNewResult

func (t *BotTools) chatNew(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	var probe bottools.ChatNewArgs
	if err := bottools.DecodeArgs(raw, &probe); err != nil {
		return nil, err
	}
	if t.stopping() {
		return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
	}
	args, err := bottools.ParseChatNewArgs(raw)
	if err != nil {
		return nil, err
	}
	title := args.Title
	userQuote := t.resolveForwardedUserQuote(scope.BotChatID, args.ForwardUser, args.UserQuote, true)
	brief := bottools.ComposeWorkMessage(userQuote, args.Brief, "Bot 理解与任务要求")
	images, err := t.toolImages(args.Images)
	if err != nil {
		return nil, err
	}
	if t.cfg.Send == nil {
		return nil, ErrBotToolUnavailable
	}
	id := core.NewChatID()
	for i := 0; i < 100; i++ {
		if _, exists := t.docs.ChatMeta(id); !exists {
			break
		}
		id = core.NewChatID()
	}
	hostID, hostName := t.docs.ChatHostBinding(scope.ProjectID)
	if hostID == "" {
		hostID = t.docs.DeviceID()
	}
	now := t.now()
	meta := core.Chat{
		ID:         id,
		Title:      title,
		ProjectID:  scope.ProjectID,
		Role:       core.ChatRoleWork,
		BotID:      scope.BotID,
		ParentChat: scope.BotChatID,
		HostID:     hostID,
		Host:       hostName,
		Mode:       "auto",
		Created:    now.Unix(),
		Updated:    now.UnixMilli(),
	}
	if err := t.docs.CreateChatRow(meta); err != nil {
		return nil, err
	}
	if _, err := t.cfg.Send(ctx, meta.ID, scope.BotID, brief, images); err != nil {
		return nil, err
	}
	return botToolChatNewResult{
		ChatID:      meta.ID,
		Title:       meta.Title,
		Role:        core.ChatRoleWork,
		ProjectID:   scope.ProjectID,
		ProjectName: scope.Project.Name,
		Placement:   "project/" + scope.ProjectID,
	}, nil
}

type botToolChatSendResult = bottools.ChatSendResult

func (t *BotTools) chatSend(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseChatSendArgs(raw)
	if err != nil {
		return nil, err
	}
	images, err := t.toolImages(args.Images)
	if err != nil {
		return nil, err
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if err := bottools.MaySend(scope, meta); err != nil {
		return nil, err
	}
	if t.stopping() {
		return nil, fmt.Errorf("%w: the app is shutting down", ErrBotToolPolicy)
	}
	if t.cfg.Send == nil {
		return nil, ErrBotToolUnavailable
	}
	userQuote := t.resolveForwardedUserQuote(scope.BotChatID, args.ForwardUser, args.UserQuote, false)
	text := bottools.ComposeWorkMessage(userQuote, args.Text, "Bot 理解与补充")
	queued, err := t.cfg.Send(ctx, meta.ID, scope.BotID, text, images)
	if err != nil {
		return nil, err
	}
	return botToolChatSendResult{ChatID: meta.ID, Sent: true, Queued: queued}, nil
}

func (t *BotTools) resolveForwardedUserQuote(botChatID string, forward *bool, explicitQuote string, defaultForward bool) string {
	if forward != nil && !*forward {
		return ""
	}
	if q := strings.TrimSpace(explicitQuote); q != "" {
		return q
	}
	explicit := forward != nil && *forward
	if !explicit && !defaultForward {
		return ""
	}
	if t.cfg.ActiveUserText != nil {
		if text, ok := t.cfg.ActiveUserText(botChatID); ok {
			return core.TruncateRunes(strings.TrimSpace(text), bottools.MessageMaxRunes)
		}
		if !explicit {
			return ""
		}
	}
	items, err := t.docs.LoadChatItems(botChatID)
	if err != nil {
		return ""
	}
	return bottools.LatestActiveUserQuote(items, explicit, t.now())
}

func (t *BotTools) chatRename(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseChatRenameArgs(raw)
	if err != nil {
		return nil, err
	}
	title := args.Title
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if err := bottools.MayRename(scope, meta); err != nil {
		return nil, err
	}
	if meta.Title == title {
		return bottools.ChatRenameResult{ChatID: meta.ID, Title: title}, nil
	}
	meta.Title = title
	meta.TitleLocked = true
	if err := t.docs.UpdateChatFields(meta); err != nil {
		return nil, err
	}
	return bottools.ChatRenameResult{ChatID: meta.ID, Title: title}, nil
}

type botToolChatArchiveItem = bottools.ChatArchiveItem

type botToolChatArchiveResult = bottools.ChatArchiveResult

func (t *BotTools) chatArchive(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseChatArchiveArgs(raw)
	if err != nil {
		return nil, err
	}
	archived := true
	if args.Archived != nil {
		archived = *args.Archived
	}
	now := t.now()
	out := botToolChatArchiveResult{
		Archived: archived,
		Results:  make([]botToolChatArchiveItem, 0, len(args.ChatIDs)),
	}
	for _, id := range args.ChatIDs {
		item := botToolChatArchiveItem{ChatID: id}
		meta, err := t.chatInScope(scope, id)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.Title = meta.Title
		changed, err := t.archiveChat(meta, archived, now)
		if err != nil {
			item.Reason = err.Error()
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		persisted, ok := t.docs.ChatMeta(meta.ID)
		if !ok {
			item.Reason = "chat row disappeared while archiving"
			out.Failed++
			out.Results = append(out.Results, item)
			continue
		}
		item.OK = true
		item.Archived = persisted.ArchivedAt > 0
		item.Changed = changed
		out.Succeeded++
		out.Results = append(out.Results, item)
	}
	return out, nil
}

func (t *BotTools) archiveChat(meta core.Chat, archived bool, now time.Time) (bool, error) {
	changed, err := bottools.PlanArchive(meta, archived)
	if err != nil {
		return false, err
	}
	if !changed {
		return false, nil
	}
	if archived {
		meta.ArchivedAt = now.UnixMilli()
	} else {
		meta.ArchivedAt = 0
	}
	if err := t.docs.UpdateChatFields(meta); err != nil {
		return true, err
	}
	if archived && t.cfg.ChatArchived != nil {
		t.cfg.ChatArchived(meta.ID)
	}
	return true, nil
}

type botToolChatInterruptResult = bottools.ChatInterruptResult

func (t *BotTools) chatInterrupt(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseChatInterruptArgs(raw)
	if err != nil {
		return nil, err
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	runs := t.runs()
	board := t.boardChat(meta)
	running := board.Running || len(t.liveRuns(meta.ID, runs)) > 0
	if err := bottools.MayInterrupt(scope, meta, running); err != nil {
		return nil, err
	}
	if t.cfg.Interrupt == nil {
		return nil, ErrBotToolUnavailable
	}
	live, err := t.cfg.Interrupt(ctx, meta.ID)
	if err != nil {
		return nil, err
	}
	if live == nil {
		live = []string{}
	}
	return botToolChatInterruptResult{ChatID: meta.ID, Interrupted: true, Runs: live}, nil
}

func (t *BotTools) chatWatch(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseChatWatchArgs(raw)
	if err != nil {
		return nil, err
	}
	meta, err := t.chatInScope(scope, args.ChatID)
	if err != nil {
		return nil, err
	}
	if err := bottools.MayWatch(scope, meta); err != nil {
		return nil, err
	}
	var root string
	if scope.BotHome {
		root, err = core.BotRuntimeRootFor(scope.HomeID, scope.BotID)
	} else {
		root, err = core.BotRuntimeRoot(scope.HomeID)
	}
	if err != nil {
		return nil, err
	}
	if core.ChatRoleOf(meta) == core.ChatRoleWork && core.NormalizeChatRef(meta.BotID) == scope.BotID &&
		core.NormalizeChatRef(meta.ParentChat) != "" {
		watches, err := core.LoadBotWatches(root)
		if err != nil {
			return nil, err
		}
		return core.BotWatchResult{ChatID: meta.ID, Watching: true, Added: false,
			Watched: core.CountBotWatches(watches, scope.HomeID, scope.BotID), Limit: core.BotWatchLimit}, nil
	}
	result, err := core.RegisterBotWatch(root, scope.HomeID, scope.BotID, meta.ID, t.now(), core.BotWatchLimit)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrBotToolPolicy, err)
	}
	return result, nil
}

type botToolRememberResult = bottools.RememberResult

func (t *BotTools) remember(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.Remember(t, scope, raw, t.now())
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolHistoryResult = bottools.HistoryResult

func (t *BotTools) historySearch(ctx context.Context, scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.HistorySearch(ctx, t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolMemoryResult = bottools.MemoryResult

func (t *BotTools) memorySearch(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.MemorySearch(t, scope, raw)
	if err != nil {
		return nil, err
	}
	return out, nil
}

type botToolGoalResult = bottools.GoalResult

func (t *BotTools) goalUpdate(scope botToolScope, raw json.RawMessage) (any, error) {
	out, err := bottools.GoalUpdate(t, scope, raw, t.now(), t.syncGoalCheck)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (t *BotTools) syncGoalCheck(scope botToolScope, goal memory.Goal, now time.Time) (time.Time, error) {
	id := bottools.GoalTimerPrefix + goal.ID
	if !goal.IsActive() || len(goal.OpenSteps()) == 0 {
		if t.cfg.CancelTimer != nil {
			if err := t.cfg.CancelTimer(scope.HomeID, scope.BotID, id); err != nil {
				return time.Time{}, err
			}
		}
		return time.Time{}, nil
	}
	if t.cfg.UpsertTimer == nil {
		return time.Time{}, nil
	}
	payload, err := json.Marshal(map[string]string{
		"kind":       "goal",
		"goal_id":    goal.ID,
		"title":      goal.Title,
		"project_id": scope.ProjectID,
	})
	if err != nil {
		return time.Time{}, err
	}
	at := now.Add(bottools.GoalCheckEvery)
	if err := t.cfg.UpsertTimer(scope.HomeID, scope.BotID, scope.BotChatID, id, bottools.GoalCheckEvent, at, payload); err != nil {
		return time.Time{}, err
	}
	return at, nil
}

type botToolWaitResult = bottools.WaitResult

func (t *BotTools) wait(scope botToolScope, raw json.RawMessage) (any, error) {
	args, err := bottools.ParseWaitArgs(raw)
	if err != nil {
		return nil, err
	}
	target := scope.BotChatID
	if args.ChatID != "" {
		c, err := t.chatInScope(scope, args.ChatID)
		if err != nil {
			return nil, err
		}
		target = c.ID
	}
	if t.cfg.UpsertTimer == nil {
		return nil, ErrBotToolUnavailable
	}
	payload, err := json.Marshal(map[string]string{"kind": "wait", "reason": args.Reason})
	if err != nil {
		return nil, err
	}
	at := t.now().Add(time.Duration(args.InMinutes) * time.Minute)
	if err := t.cfg.UpsertTimer(scope.HomeID, scope.BotID, target, bottools.WaitTimerPrefix+target, "", at, payload); err != nil {
		return nil, err
	}
	return botToolWaitResult{
		TimerID:   bottools.WaitTimerPrefix + target,
		ChatID:    target,
		FireAt:    bottools.Time(at),
		InMinutes: args.InMinutes,
	}, nil
}

func (t *BotTools) toolImages(paths []string) ([]core.ChatImage, error) {
	normalized, err := bottools.NormalizeImagePaths(paths)
	if err != nil {
		return nil, err
	}
	images := make([]core.ChatImage, 0, len(normalized))
	total := 0
	for i, path := range normalized {
		img, reason := botToolImageFile(path)
		if reason != "" {
			return nil, fmt.Errorf("%w: images[%d] %q %s", ErrBotToolPolicy, i, path, reason)
		}
		if total+len(img.Data) > botToolMaxImagesBytes {
			return nil, fmt.Errorf("%w: images total %d bytes, over the %d MB limit",
				ErrBotToolPolicy, total+len(img.Data), botToolMaxImagesBytes>>20)
		}
		total += len(img.Data)
		images = append(images, img)
	}
	return images, nil
}

func botToolImageFile(path string) (core.ChatImage, string) {
	if !filepath.IsAbs(path) {
		return core.ChatImage{}, "must be an absolute path"
	}
	mime, ok := core.ImageMIME(path)
	if !ok {
		return core.ChatImage{}, "not a supported image; use PNG, JPEG, GIF or WebP"
	}
	info, err := os.Stat(path)
	if err != nil {
		reason := err.Error()
		if pathErr, ok := err.(*os.PathError); ok && pathErr.Err != nil {
			reason = pathErr.Err.Error()
		}
		return core.ChatImage{}, "cannot be read: " + reason
	}
	if info.IsDir() {
		return core.ChatImage{}, "is a directory, not a file"
	}
	if info.Size() > core.MaxImageBytes {
		return core.ChatImage{}, fmt.Sprintf("larger than %d MB", core.MaxImageBytes>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return core.ChatImage{}, "could not be decoded as an image: " + err.Error()
	}
	if len(data) > core.MaxImageBytes {
		return core.ChatImage{}, fmt.Sprintf("larger than %d MB", core.MaxImageBytes>>20)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return core.ChatImage{}, "could not be decoded as an image: " + err.Error()
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > core.MaxImagePixels {
		return core.ChatImage{}, "image dimensions are too large"
	}
	name := path
	if at := strings.LastIndexAny(path, `/\`); at >= 0 {
		name = path[at+1:]
	}
	return core.ChatImage{Name: name, MediaType: mime, Data: data}, ""
}
