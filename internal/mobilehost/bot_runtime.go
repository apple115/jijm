package mobilehost

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"jijm/internal/core"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

type BotRuntimeConfig struct {
	Docs    *localstore.Service
	Context context.Context
	Post    func(func())
	Turn    core.BotChatTurnFunc
	Notice  func(string, bool)
}

type botRuntimeTrigger struct {
	running bool
	pending bool
}

type BotRuntime struct {
	cfg  BotRuntimeConfig
	ctx  context.Context
	stop context.CancelFunc

	wg       sync.WaitGroup
	mu       sync.Mutex
	runtimes map[string]*core.BotRuntime
	triggers map[string]*botRuntimeTrigger
	observed map[string]string
	runs     []core.Run
	started  bool
	stopped  bool
}

func NewBotRuntime(cfg BotRuntimeConfig) *BotRuntime {
	return &BotRuntime{cfg: cfg}
}

func BotChatID(projectID, botID string) string {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	sum := sha256.Sum256([]byte("jijm.bot.chat\x1f" + projectID + "\x1f" + botID))
	return hex.EncodeToString(sum[:4])
}

func (r *BotRuntime) Start() error {
	if r == nil {
		return errors.New("mobilehost: nil bot runtime")
	}
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return nil
	}
	if r.cfg.Docs == nil {
		r.mu.Unlock()
		return errors.New("mobilehost: bot runtime requires local documents")
	}
	parent := r.cfg.Context
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	r.ctx = ctx
	r.stop = cancel
	r.runtimes = make(map[string]*core.BotRuntime)
	r.triggers = make(map[string]*botRuntimeTrigger)
	r.observed = make(map[string]string)
	r.started = true
	r.stopped = false
	r.wg.Add(1)
	r.mu.Unlock()

	r.recoverBots()
	go func() {
		defer r.wg.Done()
		r.tickLoop(ctx)
	}()
	return nil
}

func (r *BotRuntime) Stop() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if !r.started && !r.stopped {
		r.mu.Unlock()
		return
	}
	r.started = false
	r.stopped = true
	cancel := r.stop
	r.stop = nil
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
	r.mu.Lock()
	runtimes := r.runtimes
	r.runtimes = nil
	r.triggers = nil
	r.observed = nil
	r.mu.Unlock()
	for _, rt := range runtimes {
		if rt == nil {
			continue
		}
		if err := rt.Close(); err != nil {
			r.notice("Bot 运行时关闭失败："+err.Error(), true)
		}
	}
}

func (r *BotRuntime) post(fn func()) {
	if fn == nil {
		return
	}
	if r.cfg.Post != nil {
		r.cfg.Post(fn)
		return
	}
	fn()
}

func (r *BotRuntime) notice(text string, isErr bool) {
	if r.cfg.Notice != nil {
		r.cfg.Notice(text, isErr)
	}
}

func (r *BotRuntime) running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started && !r.stopped && r.cfg.Docs != nil
}

func botRuntimeKey(projectID, botID string) string {
	return strings.TrimSpace(projectID) + "\x1f" + core.NormalizeChatRef(botID)
}

func (r *BotRuntime) recoverBots() {
	projects := r.cfg.Docs.ProjectList()
	for _, project := range projects {
		projectID := strings.TrimSpace(project.ID)
		if projectID == "" || !runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) {
			continue
		}
		bots := core.ProjectBots(project)
		if len(bots) == 0 {
			if bot, _, err := r.cfg.Docs.EnsureProjectBot(projectID, time.Now()); err == nil {
				bots = []core.Bot{bot}
			} else {
				r.notice("Bot 记录恢复失败："+err.Error(), true)
				continue
			}
		}
		for _, record := range bots {
			botID := core.NormalizeChatRef(record.Key())
			if botID == "" {
				continue
			}
			if _, _, err := r.ensureBotChat(projectID, botID); err != nil {
				r.notice("Bot 会话恢复失败："+err.Error(), true)
				continue
			}
			if _, err := r.runtimeFor(projectID, botID); err != nil {
				r.notice("Bot 运行时恢复失败："+err.Error(), true)
			}
		}
	}
}

func (r *BotRuntime) localProject(projectID string) (core.Project, bool) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return core.Project{}, false
	}
	for _, project := range r.cfg.Docs.ProjectList() {
		if strings.TrimSpace(project.ID) != projectID {
			continue
		}
		if !runtimeProjectLocal(project, r.cfg.Docs.DeviceID()) {
			return core.Project{}, false
		}
		return project, true
	}
	return core.Project{}, false
}

func (r *BotRuntime) findBotChat(projectID, botID string) (core.Chat, bool) {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if projectID == "" || botID == "" {
		return core.Chat{}, false
	}
	for _, chat := range r.cfg.Docs.ChatList() {
		if core.ChatRoleOf(chat) != core.ChatRoleBot {
			continue
		}
		if strings.TrimSpace(chat.ProjectID) != projectID {
			continue
		}
		if core.NormalizeChatRef(chat.BotID) == botID {
			return chat, true
		}
		if botID == core.NormalizeChatRef(projectID) && core.NormalizeChatRef(chat.BotID) == "" {
			return chat, true
		}
	}
	return core.Chat{}, false
}

func (r *BotRuntime) botRecord(projectID, botID string) (core.Bot, error) {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	project, ok := r.localProject(projectID)
	if !ok {
		return core.Bot{}, core.ErrBotProjectMissing
	}
	if bot, ok := botByKeyFold(project, botID); ok {
		return bot, nil
	}
	if botID != core.NormalizeChatRef(projectID) {
		return core.Bot{}, core.ErrProjectBotMissing
	}
	bot, _, err := r.cfg.Docs.EnsureProjectBot(projectID, time.Now())
	return bot, err
}

func (r *BotRuntime) ensureBotChat(projectID, botID string) (core.Chat, bool, error) {
	projectID = strings.TrimSpace(projectID)
	botID = core.NormalizeChatRef(botID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	record, err := r.botRecord(projectID, botID)
	if err != nil {
		return core.Chat{}, false, err
	}
	key := core.NormalizeChatRef(record.Key())
	if chat, ok := r.findBotChat(projectID, key); ok {
		changed := false
		if core.NormalizeChatRef(chat.BotID) != key {
			chat.BotID = key
			changed = true
		}
		if chat.Mode != "auto" {
			chat.Mode = "auto"
			changed = true
		}
		if changed {
			if err := r.cfg.Docs.UpdateChatFields(chat); err != nil {
				return core.Chat{}, false, err
			}
		}
		return chat, false, nil
	}
	now := time.Now()
	title := strings.TrimSpace(record.Name)
	if title == "" {
		title = core.BotDefaultName
	}
	chat := core.Chat{
		ID:        BotChatID(projectID, key),
		Title:     title,
		ProjectID: projectID,
		Role:      core.ChatRoleBot,
		BotID:     key,
		Mode:      "auto",
		AutoTitle: false,
		Created:   now.Unix(),
		Updated:   now.UnixMilli(),
	}
	if _, exists := r.cfg.Docs.ChatMeta(chat.ID); exists {
		return core.Chat{}, false, fmt.Errorf("mobilehost: bot chat id %s is already used", chat.ID)
	}
	if err := r.cfg.Docs.CreateChatRow(chat); err != nil {
		return core.Chat{}, false, err
	}
	return chat, true, nil
}

// LocalProject resolves one project this host owns.
func (r *BotRuntime) LocalProject(projectID string) (core.Project, bool) {
	return r.localProject(projectID)
}

// BotRecord resolves one Bot record on a local project.
func (r *BotRuntime) BotRecord(projectID, botID string) (core.Bot, error) {
	return r.botRecord(projectID, botID)
}

// EnsureBotChat returns the Bot's chat, creating the durable chat row when the
// Bot has never been opened. The main group delivery path uses it so a first
// message always has the queue the executor already understands.
func (r *BotRuntime) EnsureBotChat(projectID, botID string) (core.Chat, bool, error) {
	return r.ensureBotChat(projectID, botID)
}

func (r *BotRuntime) RenameBot(chatID, name string) (remote.BotRenameResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return remote.BotRenameResult{}, remote.ErrNotReady
	}
	chatID = strings.TrimSpace(chatID)
	meta, ok := r.cfg.Docs.ChatMeta(chatID)
	if !ok {
		return remote.BotRenameResult{}, remote.ErrUnknownChat
	}
	if core.ChatRoleOf(meta) != core.ChatRoleBot {
		return remote.BotRenameResult{}, fmt.Errorf("%w: chat %q is not a bot chat", remote.ErrBotInvalid, chatID)
	}
	name, err := validateBotRename(name)
	if err != nil {
		return remote.BotRenameResult{}, err
	}
	projectID := strings.TrimSpace(meta.ProjectID)
	if _, ok := r.localProject(projectID); !ok {
		return remote.BotRenameResult{}, remote.ErrUnknownProject
	}
	botID := core.NormalizeChatRef(meta.BotID)
	if botID == "" {
		botID = core.NormalizeChatRef(projectID)
	}
	previous, err := r.botRecord(projectID, botID)
	if err != nil {
		return remote.BotRenameResult{}, fmt.Errorf("%w: bot %q is not in project %q",
			remote.ErrBotInvalid, botID, projectID)
	}
	next := previous.Clone()
	next.ID = previous.Key()
	next.ProjectID = projectID
	next.Name = name
	updated, err := r.cfg.Docs.UpdateProjectBot(next)
	if err != nil {
		return remote.BotRenameResult{}, err
	}
	rollback := func() {
		restore := updated.Clone()
		restore.Name = previous.Name
		_, _ = r.cfg.Docs.UpdateProjectBot(restore)
	}
	chat, _, err := r.ensureBotChat(projectID, updated.Key())
	if err != nil {
		rollback()
		return remote.BotRenameResult{}, err
	}
	chat.Title = updated.Name
	chat.Updated = time.Now().UnixMilli()
	if err := r.cfg.Docs.UpdateChatFields(chat); err != nil {
		rollback()
		return remote.BotRenameResult{}, fmt.Errorf("%w: the bot chat could not be renamed", remote.ErrNotReady)
	}
	return remote.BotRenameResult{ChatID: chat.ID, Name: updated.Name}, nil
}

func (r *BotRuntime) CreateProjectBot(projectID, name, instructions, model string) (remote.BotCreateResult, error) {
	if r == nil || r.cfg.Docs == nil {
		return remote.BotCreateResult{}, remote.ErrNotReady
	}
	projectID = strings.TrimSpace(projectID)
	if _, ok := r.localProject(projectID); !ok {
		return remote.BotCreateResult{}, remote.ErrUnknownProject
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	projects, version, err := core.LoadProjects(ctx, r.cfg.Docs)
	if err != nil {
		return remote.BotCreateResult{}, err
	}
	var target *core.Project
	for i := range projects {
		if projects[i].ID == projectID {
			target = &projects[i]
			break
		}
	}
	if target == nil {
		return remote.BotCreateResult{}, remote.ErrUnknownProject
	}
	bots := core.ProjectBots(*target)
	if len(bots) >= core.ProjectBotsMax {
		return remote.BotCreateResult{}, fmt.Errorf("%w: project %q already has %d bots",
			remote.ErrBotInvalid, projectID, len(bots))
	}
	cleanName := strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	if cleanName == "" {
		cleanName = fmt.Sprintf("%s %d", core.BotDefaultName, max(len(bots)+1, 2))
	}
	if len([]rune(cleanName)) > core.BotNameMaxRunes {
		return remote.BotCreateResult{}, fmt.Errorf("%w: bot name exceeds %d characters",
			remote.ErrBotInvalid, core.BotNameMaxRunes)
	}
	botID, err := newMobileHostBotID(projectID, bots)
	if err != nil {
		return remote.BotCreateResult{}, err
	}
	record := core.Bot{
		ID:             botID,
		ProjectID:      projectID,
		Name:           cleanName,
		Instructions:   strings.TrimSpace(instructions),
		Model:          strings.TrimSpace(model),
		MemoryScope:    core.BotMemoryScopeProject,
		ProactiveLevel: core.BotProactiveQuiet,
		Created:        time.Now().Unix(),
	}
	if err := record.Validate(); err != nil {
		return remote.BotCreateResult{}, fmt.Errorf("%w: %v", remote.ErrBotInvalid, err)
	}
	next := make([]core.Bot, 0, len(bots)+1)
	next = append(next, bots...)
	next = append(next, record)

	updatedProjects := make([]core.Project, len(projects))
	copy(updatedProjects, projects)
	for i := range updatedProjects {
		if updatedProjects[i].ID == projectID {
			updatedProjects[i].Bots = next
			updatedProjects[i].Bot = nil
		}
	}
	if _, err := core.SaveProjects(ctx, r.cfg.Docs, updatedProjects, version, projects); err != nil {
		return remote.BotCreateResult{}, err
	}
	chat, _, err := r.ensureBotChat(projectID, record.Key())
	if err != nil {
		return remote.BotCreateResult{}, err
	}
	return remote.BotCreateResult{
		BotID:     record.Key(),
		ProjectID: projectID,
		ChatID:    chat.ID,
		Name:      record.Name,
	}, nil
}

func newMobileHostBotID(projectID string, existing []core.Bot) (string, error) {
	used := make(map[string]bool, len(existing))
	for _, b := range existing {
		used[core.NormalizeChatRef(b.Key())] = true
	}
	var raw [4]byte
	for i := 0; i < 100; i++ {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", err
		}
		id := hex.EncodeToString(raw[:])
		if id != core.NormalizeChatRef(projectID) && !used[id] {
			return id, nil
		}
	}
	return "", errors.New("mobilehost: could not generate unique bot id")
}

func validateBotRename(name string) (string, error) {
	name = strings.Join(strings.Fields(strings.TrimSpace(name)), " ")
	if name == "" {
		return "", fmt.Errorf("%w: bot name is empty", remote.ErrBotInvalid)
	}
	if runes := len([]rune(name)); runes > core.BotNameMaxRunes {
		return "", fmt.Errorf("%w: bot name is %d characters; limit is %d",
			remote.ErrBotInvalid, runes, core.BotNameMaxRunes)
	}
	return name, nil
}
