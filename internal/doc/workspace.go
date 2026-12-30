package doc

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

type Workspace struct {
	Schema          int                         `json:"schema"`
	WorkspaceID     string                      `json:"workspace_id"`
	CreatedAt       int64                       `json:"created_at"`
	Projects        map[string]*Project         `json:"projects"`
	Chats           map[string]*ChatMeta        `json:"chats"`
	Hosts           map[string]*Host            `json:"hosts"`
	TerminalPresets map[string]*TerminalPreset  `json:"terminal_presets,omitempty"`
	BotMemory       map[string]*BotMemoryRecord `json:"bot_memory,omitempty"`
	Assets          map[string]*Asset           `json:"assets,omitempty"`
	VV              VV                          `json:"vv"`
	pending         pendingOps                  `json:"-"`
}

type BotMemoryRecord struct {
	Data    json.RawMessage `json:"data,omitempty"`
	Deleted bool            `json:"deleted,omitempty"`
	Stamp   Stamp           `json:"stamp"`
}

type BotMemoryChange struct {
	ID      string          `json:"id"`
	Data    json.RawMessage `json:"data,omitempty"`
	Deleted bool            `json:"deleted,omitempty"`
}

type Project struct {
	ID        string `json:"-"`
	Name      string `json:"name"`
	Machine   string `json:"machine,omitempty"`
	HostID    string `json:"host_id"`
	Env       string `json:"env,omitempty"`
	Path      string `json:"path"`
	CreatedAt int64  `json:"created_at"`
	Deleted   bool   `json:"deleted"`

	Bots []Bot `json:"bots,omitempty"`

	Bot *Bot `json:"bot,omitempty"`

	BotHome bool `json:"bot_home,omitempty"`

	Owner  *ProjectOwner    `json:"owner,omitempty"`
	Fields map[string]Stamp `json:"fields,omitempty"`
}

type ProjectOwner struct {
	HomeID string `json:"home_id,omitempty"`
	BotID  string `json:"bot_id,omitempty"`
}

type Bot struct {
	ID             string   `json:"id,omitempty"`
	ProjectID      string   `json:"project_id"`
	Name           string   `json:"name"`
	Instructions   string   `json:"instructions,omitempty"`
	Model          string   `json:"model,omitempty"`
	Effort         string   `json:"effort,omitempty"`
	MemoryScope    string   `json:"memory_scope,omitempty"`
	ProactiveLevel string   `json:"proactive_level,omitempty"`
	Skills         []string `json:"skills,omitempty"`
	Created        int64    `json:"created"`
}

type ChatMeta struct {
	ID           string `json:"-"`
	Title        string `json:"title"`
	ProjectID    string `json:"project_id"`
	RepoPath     string `json:"repo_path,omitempty"`
	WorktreePath string `json:"worktree_path,omitempty"`
	HostID       string `json:"host_id"`
	Model        string `json:"model"`
	Effort       string `json:"effort"`
	Mode         string `json:"mode"`

	Engine     string `json:"engine,omitempty"`
	SessionID  string `json:"session_id"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
	ArchivedAt int64  `json:"archived_at,omitempty"`

	AutoTitle bool `json:"auto_title"`

	TitleLocked bool `json:"title_locked,omitempty"`

	Role string `json:"role,omitempty"`

	BotID string `json:"bot_id,omitempty"`

	ParentChat string           `json:"parent_chat,omitempty"`
	Deleted    bool             `json:"deleted"`
	Fields     map[string]Stamp `json:"fields,omitempty"`
}

type Host struct {
	ID         string           `json:"-"`
	Name       string           `json:"name"`
	Kind       string           `json:"kind"`
	LastSeenMS int64            `json:"last_seen_ms"`
	Fields     map[string]Stamp `json:"fields,omitempty"`
}

type TerminalPreset struct {
	ID           string            `json:"-"`
	Name         string            `json:"name"`
	Command      string            `json:"command"`
	HostCommands map[string]string `json:"host_commands,omitempty"`
	CreatedAt    int64             `json:"created_at"`
	Deleted      bool              `json:"deleted"`
	Fields       map[string]Stamp  `json:"fields,omitempty"`
}

// Asset stores synced user-facing asset metadata (web, rdp, vnc).
// Passwords are never stored or synced in Workspace.
type Asset struct {
	ID        string           `json:"-"`
	Kind      string           `json:"kind,omitempty"`
	Title     string           `json:"title,omitempty"`
	URL       string           `json:"url,omitempty"`
	Host      string           `json:"host,omitempty"`
	Port      int              `json:"port,omitempty"`
	Username  string           `json:"username,omitempty"`
	Domain    string           `json:"domain,omitempty"`
	ProjectID string           `json:"project_id,omitempty"`
	ChatID    string           `json:"chat_id,omitempty"`
	CreatedAt int64            `json:"created_at,omitempty"`
	Deleted   bool             `json:"deleted,omitempty"`
	Fields    map[string]Stamp `json:"fields,omitempty"`
}

func NewWorkspace(id string, createdAt int64) *Workspace {
	return &Workspace{
		Schema:          Schema,
		WorkspaceID:     id,
		CreatedAt:       createdAt,
		Projects:        make(map[string]*Project),
		Chats:           make(map[string]*ChatMeta),
		Hosts:           make(map[string]*Host),
		TerminalPresets: make(map[string]*TerminalPreset),
		BotMemory:       make(map[string]*BotMemoryRecord),
		Assets:          make(map[string]*Asset),
		VV:              VV{},
	}
}

func (w *Workspace) UnmarshalJSON(data []byte) error {

	type workspaceAlias Workspace
	var decoded workspaceAlias
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*w = Workspace(decoded)
	NormalizeWorkspace(w)
	return nil
}

func NormalizeWorkspace(w *Workspace) {
	if w.Projects == nil {
		w.Projects = make(map[string]*Project)
	}
	if w.Chats == nil {
		w.Chats = make(map[string]*ChatMeta)
	}
	if w.Hosts == nil {
		w.Hosts = make(map[string]*Host)
	}
	if w.TerminalPresets == nil {
		w.TerminalPresets = make(map[string]*TerminalPreset)
	}
	if w.BotMemory == nil {
		w.BotMemory = make(map[string]*BotMemoryRecord)
	}
	if w.Assets == nil {
		w.Assets = make(map[string]*Asset)
	}
	for id, record := range w.BotMemory {
		if record == nil {
			delete(w.BotMemory, id)
		}
	}
	if w.VV == nil {
		w.VV = VV{}
	}
	for id, project := range w.Projects {
		if project == nil {
			delete(w.Projects, id)
			continue
		}
		project.ID = id
		if project.Fields == nil {
			project.Fields = make(map[string]Stamp)
		}
	}
	for id, chat := range w.Chats {
		if chat == nil {
			delete(w.Chats, id)
			continue
		}
		chat.ID = id
		if chat.Fields == nil {
			chat.Fields = make(map[string]Stamp)
		}
	}
	for id, host := range w.Hosts {
		if host == nil {
			delete(w.Hosts, id)
			continue
		}
		host.ID = id
		if host.Fields == nil {
			host.Fields = make(map[string]Stamp)
		}
	}
	for id, preset := range w.TerminalPresets {
		if preset == nil {
			delete(w.TerminalPresets, id)
			continue
		}
		preset.ID = id
		if preset.Fields == nil {
			preset.Fields = make(map[string]Stamp)
		}
	}
	for id, asset := range w.Assets {
		if asset == nil {
			delete(w.Assets, id)
			continue
		}
		asset.ID = id
		if asset.Fields == nil {
			asset.Fields = make(map[string]Stamp)
		}
	}
}

func (w *Workspace) Snapshot() Workspace {
	cp := *w
	cp.pending = nil
	return cp
}

func (w *Workspace) CloneSnapshot() *Workspace {
	if w == nil {
		return nil
	}
	vv := make(VV, len(w.VV))
	for k, v := range w.VV {
		vv[k] = v
	}
	projects := make(map[string]*Project, len(w.Projects))
	for id, row := range w.Projects {
		if row != nil {
			projects[id] = cloneProjectRow(row)
		}
	}
	chats := make(map[string]*ChatMeta, len(w.Chats))
	for id, row := range w.Chats {
		if row != nil {
			chats[id] = cloneChatRow(row)
		}
	}
	hosts := make(map[string]*Host, len(w.Hosts))
	for id, row := range w.Hosts {
		if row != nil {
			hosts[id] = cloneHostRow(row)
		}
	}
	var presets map[string]*TerminalPreset
	if len(w.TerminalPresets) > 0 {
		presets = make(map[string]*TerminalPreset, len(w.TerminalPresets))
		for id, row := range w.TerminalPresets {
			if row != nil {
				presets[id] = cloneTerminalPresetRow(row)
			}
		}
	}
	var botMemory map[string]*BotMemoryRecord
	if len(w.BotMemory) > 0 {
		botMemory = make(map[string]*BotMemoryRecord, len(w.BotMemory))
		for id, row := range w.BotMemory {
			if row != nil {
				botMemory[id] = cloneBotMemoryRecord(row)
			}
		}
	}
	var assets map[string]*Asset
	if len(w.Assets) > 0 {
		assets = make(map[string]*Asset, len(w.Assets))
		for id, row := range w.Assets {
			if row != nil {
				assets[id] = cloneAssetRow(row)
			}
		}
	}
	return &Workspace{
		Schema:          w.Schema,
		WorkspaceID:     w.WorkspaceID,
		CreatedAt:       w.CreatedAt,
		Projects:        projects,
		Chats:           chats,
		Hosts:           hosts,
		TerminalPresets: presets,
		BotMemory:       botMemory,
		Assets:          assets,
		VV:              vv,
	}
}

func cloneBotMemoryRecord(src *BotMemoryRecord) *BotMemoryRecord {
	if src == nil {
		return nil
	}
	out := *src
	if src.Data != nil {
		out.Data = append(json.RawMessage(nil), src.Data...)
	}
	return &out
}

func (w *Workspace) OverlayLocalState(local *Workspace) {
	if local == nil {
		return
	}
	for id, src := range local.Projects {
		if src == nil {
			continue
		}
		dst := w.Projects[id]
		if dst == nil {
			w.Projects[id] = cloneProjectRow(src)
			continue
		}
		overlayProject(dst, src)
	}
	for id, src := range local.Chats {
		if src == nil {
			continue
		}
		dst := w.Chats[id]
		if dst == nil {
			w.Chats[id] = cloneChatRow(src)
			continue
		}
		overlayChat(dst, src)
	}
	for id, src := range local.Hosts {
		if src == nil {
			continue
		}
		dst := w.Hosts[id]
		if dst == nil {
			w.Hosts[id] = cloneHostRow(src)
			continue
		}
		overlayHost(dst, src)
	}
	for id, src := range local.TerminalPresets {
		if src == nil {
			continue
		}
		dst := w.TerminalPresets[id]
		if dst == nil {
			w.TerminalPresets[id] = cloneTerminalPresetRow(src)
			continue
		}
		overlayTerminalPreset(dst, src)
	}
	for id, src := range local.BotMemory {
		if src == nil {
			continue
		}
		dst := w.BotMemory[id]
		if dst == nil {
			w.BotMemory[id] = cloneBotMemoryRecord(src)
			continue
		}
		overlayBotMemory(dst, src)
	}
	for id, src := range local.Assets {
		if src == nil {
			continue
		}
		dst := w.Assets[id]
		if dst == nil {
			w.Assets[id] = cloneAssetRow(src)
			continue
		}
		overlayAsset(dst, src)
	}
}

func overlayBotMemory(dst, src *BotMemoryRecord) {
	if src.Stamp.After(dst.Stamp) {
		*dst = *cloneBotMemoryRecord(src)
		return
	}
	if src.Stamp == dst.Stamp && len(dst.Data) == 0 && !dst.Deleted && (len(src.Data) > 0 || src.Deleted) {
		*dst = *cloneBotMemoryRecord(src)
	}
}

func localFieldWins(peer, local map[string]Stamp, name string, peerEmpty, localEmpty bool) bool {
	peerStamp, peerOK := peer[name]
	localStamp, localOK := local[name]
	if peerOK && (!localOK || peerStamp.After(localStamp)) {
		return false
	}
	if localOK && (!peerOK || localStamp.After(peerStamp)) {
		return true
	}
	return peerEmpty && !localEmpty
}

func copyStamp(dst, src map[string]Stamp, name string) {
	if stamp, ok := src[name]; ok {
		dst[name] = stamp
	}
}

func overlayProject(dst, src *Project) {
	if dst.Fields == nil {
		dst.Fields = make(map[string]Stamp)
	}
	mergeString := func(name string, dstValue *string, srcValue string) {
		if localFieldWins(dst.Fields, src.Fields, name, *dstValue == "", srcValue == "") {
			*dstValue = srcValue
			copyStamp(dst.Fields, src.Fields, name)
		}
	}
	mergeString("host_id", &dst.HostID, src.HostID)
	mergeString("env", &dst.Env, src.Env)
	mergeString("name", &dst.Name, src.Name)
	mergeString("machine", &dst.Machine, src.Machine)
	mergeString("path", &dst.Path, src.Path)
	if localFieldWins(dst.Fields, src.Fields, "bot_home", !dst.BotHome, !src.BotHome) {
		dst.BotHome = src.BotHome
		copyStamp(dst.Fields, src.Fields, "bot_home")
	}
	if localFieldWins(dst.Fields, src.Fields, "owner", dst.Owner == nil, src.Owner == nil) {
		dst.Owner = nil
		if src.Owner != nil {
			owner := *src.Owner
			dst.Owner = &owner
		}
		copyStamp(dst.Fields, src.Fields, "owner")
	}

	if localFieldWins(dst.Fields, src.Fields, "bots", len(dst.Bots) == 0, len(src.Bots) == 0) {
		dst.Bots = cloneBotRows(src.Bots)
		copyStamp(dst.Fields, src.Fields, "bots")
	}
	if localFieldWins(dst.Fields, src.Fields, "bot", dst.Bot == nil, src.Bot == nil) {
		dst.Bot = cloneBotRow(src.Bot)
		copyStamp(dst.Fields, src.Fields, "bot")
	}
	if dst.CreatedAt == 0 && src.CreatedAt != 0 {
		dst.CreatedAt = src.CreatedAt
		copyStamp(dst.Fields, src.Fields, "created_at")
	}
	mergeTombstone(dst.Fields, src.Fields, &dst.Deleted, src.Deleted)
}

func overlayChat(dst, src *ChatMeta) {
	if dst.Fields == nil {
		dst.Fields = make(map[string]Stamp)
	}
	mergeString := func(name string, dstValue *string, srcValue string) {
		if localFieldWins(dst.Fields, src.Fields, name, *dstValue == "", srcValue == "") {
			*dstValue = srcValue
			copyStamp(dst.Fields, src.Fields, name)
		}
	}
	mergeString("host_id", &dst.HostID, src.HostID)
	mergeString("title", &dst.Title, src.Title)
	mergeString("project_id", &dst.ProjectID, src.ProjectID)
	mergeString("repo_path", &dst.RepoPath, src.RepoPath)
	mergeString("worktree_path", &dst.WorktreePath, src.WorktreePath)
	mergeString("model", &dst.Model, src.Model)
	mergeString("effort", &dst.Effort, src.Effort)
	mergeString("mode", &dst.Mode, src.Mode)
	mergeString("engine", &dst.Engine, src.Engine)
	mergeString("role", &dst.Role, src.Role)
	mergeString("bot_id", &dst.BotID, src.BotID)
	mergeString("parent_chat", &dst.ParentChat, src.ParentChat)
	mergeString("session_id", &dst.SessionID, src.SessionID)
	if localFieldWins(dst.Fields, src.Fields, "updated_at", dst.UpdatedAt == 0, src.UpdatedAt == 0) {
		dst.UpdatedAt = src.UpdatedAt
		copyStamp(dst.Fields, src.Fields, "updated_at")
	}
	if localFieldWins(dst.Fields, src.Fields, "archived_at", dst.ArchivedAt == 0, src.ArchivedAt == 0) {
		dst.ArchivedAt = src.ArchivedAt
		copyStamp(dst.Fields, src.Fields, "archived_at")
	}
	if localFieldWins(dst.Fields, src.Fields, "auto_title", !dst.AutoTitle, !src.AutoTitle) {
		dst.AutoTitle = src.AutoTitle
		copyStamp(dst.Fields, src.Fields, "auto_title")
	}
	if localFieldWins(dst.Fields, src.Fields, "title_locked", !dst.TitleLocked, !src.TitleLocked) {
		dst.TitleLocked = src.TitleLocked
		copyStamp(dst.Fields, src.Fields, "title_locked")
	}
	if dst.CreatedAt == 0 && src.CreatedAt != 0 {
		dst.CreatedAt = src.CreatedAt
		copyStamp(dst.Fields, src.Fields, "created_at")
	}
	mergeTombstone(dst.Fields, src.Fields, &dst.Deleted, src.Deleted)
}

func overlayHost(dst, src *Host) {
	if dst.Fields == nil {
		dst.Fields = make(map[string]Stamp)
	}
	mergeString := func(name string, dstValue *string, srcValue string) {
		if localFieldWins(dst.Fields, src.Fields, name, *dstValue == "", srcValue == "") {
			*dstValue = srcValue
			copyStamp(dst.Fields, src.Fields, name)
		}
	}
	mergeString("name", &dst.Name, src.Name)
	mergeString("kind", &dst.Kind, src.Kind)
	if localFieldWins(dst.Fields, src.Fields, "last_seen_ms", dst.LastSeenMS == 0, src.LastSeenMS == 0) {
		dst.LastSeenMS = src.LastSeenMS
		copyStamp(dst.Fields, src.Fields, "last_seen_ms")
	}
}

func mergeTombstone(dstFields, srcFields map[string]Stamp, dstDeleted *bool, srcDeleted bool) {
	if !srcDeleted || *dstDeleted {
		return
	}
	*dstDeleted = true
	copyStamp(dstFields, srcFields, "deleted")
}

func cloneProjectRow(src *Project) *Project {
	out := *src
	out.Bots = cloneBotRows(src.Bots)
	out.Bot = cloneBotRow(src.Bot)
	if src.Owner != nil {
		owner := *src.Owner
		out.Owner = &owner
	}
	out.Fields = cloneStamps(src.Fields)
	return &out
}

func cloneChatRow(src *ChatMeta) *ChatMeta {
	out := *src
	out.Fields = cloneStamps(src.Fields)
	return &out
}

func cloneHostRow(src *Host) *Host {
	out := *src
	out.Fields = cloneStamps(src.Fields)
	return &out
}

func cloneHostCommands(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneTerminalPresetRow(src *TerminalPreset) *TerminalPreset {
	out := *src
	out.HostCommands = cloneHostCommands(src.HostCommands)
	out.Fields = cloneStamps(src.Fields)
	return &out
}

func overlayTerminalPreset(dst, src *TerminalPreset) {
	if dst.Fields == nil {
		dst.Fields = make(map[string]Stamp)
	}
	mergeString := func(name string, dstValue *string, srcValue string) {
		if localFieldWins(dst.Fields, src.Fields, name, *dstValue == "", srcValue == "") {
			*dstValue = srcValue
			copyStamp(dst.Fields, src.Fields, name)
		}
	}
	mergeString("name", &dst.Name, src.Name)
	mergeString("command", &dst.Command, src.Command)
	if localFieldWins(dst.Fields, src.Fields, "host_commands", len(dst.HostCommands) == 0, len(src.HostCommands) == 0) {
		dst.HostCommands = cloneHostCommands(src.HostCommands)
		copyStamp(dst.Fields, src.Fields, "host_commands")
	}
	if dst.CreatedAt == 0 && src.CreatedAt != 0 {
		dst.CreatedAt = src.CreatedAt
		copyStamp(dst.Fields, src.Fields, "created_at")
	}
	mergeTombstone(dst.Fields, src.Fields, &dst.Deleted, src.Deleted)
}

func cloneAssetRow(src *Asset) *Asset {
	out := *src
	out.Fields = cloneStamps(src.Fields)
	return &out
}

func overlayAsset(dst, src *Asset) {
	if dst.Fields == nil {
		dst.Fields = make(map[string]Stamp)
	}
	mergeString := func(name string, dstValue *string, srcValue string) {
		if localFieldWins(dst.Fields, src.Fields, name, *dstValue == "", srcValue == "") {
			*dstValue = srcValue
			copyStamp(dst.Fields, src.Fields, name)
		}
	}
	mergeString("kind", &dst.Kind, src.Kind)
	mergeString("title", &dst.Title, src.Title)
	mergeString("url", &dst.URL, src.URL)
	mergeString("host", &dst.Host, src.Host)
	if localFieldWins(dst.Fields, src.Fields, "port", dst.Port == 0, src.Port == 0) {
		dst.Port = src.Port
		copyStamp(dst.Fields, src.Fields, "port")
	}
	mergeString("username", &dst.Username, src.Username)
	mergeString("domain", &dst.Domain, src.Domain)
	mergeString("project_id", &dst.ProjectID, src.ProjectID)
	mergeString("chat_id", &dst.ChatID, src.ChatID)
	if dst.CreatedAt == 0 && src.CreatedAt != 0 {
		dst.CreatedAt = src.CreatedAt
		copyStamp(dst.Fields, src.Fields, "created_at")
	}
	mergeTombstone(dst.Fields, src.Fields, &dst.Deleted, src.Deleted)
}

func cloneBotRows(bots []Bot) []Bot {
	if bots == nil {
		return nil
	}
	out := make([]Bot, len(bots))
	for i := range bots {
		out[i] = bots[i]
		out[i].Skills = append([]string(nil), bots[i].Skills...)
	}
	return out
}

func cloneBotRow(bot *Bot) *Bot {
	if bot == nil {
		return nil
	}
	out := *bot
	out.Skills = append([]string(nil), bot.Skills...)
	return &out
}

func cloneStamps(fields map[string]Stamp) map[string]Stamp {
	if fields == nil {
		return nil
	}
	out := make(map[string]Stamp, len(fields))
	for name, stamp := range fields {
		out[name] = stamp
	}
	return out
}

func (w *Workspace) PendingOps() []Op {
	return w.pending.sorted()
}

func (w *Workspace) Apply(op Op) error {
	if err := op.validate(); err != nil {
		return err
	}
	if op.Doc != "workspace" {
		return fmt.Errorf("doc: workspace op names document %q", op.Doc)
	}
	return applySequenced(w.VV, &w.pending, op, w.applyOne)
}

type upsertPayload struct {
	ID           *string `json:"id"`
	HostID       *string `json:"host_id"`
	Env          *string `json:"env"`
	Name         *string `json:"name"`
	Machine      *string `json:"machine"`
	Path         *string `json:"path"`
	CreatedAt    *int64  `json:"created_at"`
	Title        *string `json:"title"`
	ProjectID    *string `json:"project_id"`
	RepoPath     *string `json:"repo_path"`
	WorktreePath *string `json:"worktree_path"`
	Model        *string `json:"model"`
	Effort       *string `json:"effort"`
	Mode         *string `json:"mode"`
	Engine       *string `json:"engine"`
	UpdatedAt    *int64  `json:"updated_at"`
	ArchivedAt   *int64  `json:"archived_at"`
	SessionID    *string `json:"session_id"`

	AutoTitle *bool `json:"auto_title"`

	TitleLocked *bool `json:"title_locked,omitempty"`

	Role       *string `json:"role"`
	BotID      *string `json:"bot_id"`
	ParentChat *string `json:"parent_chat"`

	Bot *Bot `json:"bot,omitempty"`

	BotHome *bool         `json:"bot_home,omitempty"`
	Owner   *ProjectOwner `json:"owner,omitempty"`

	Bots         *[]Bot             `json:"bots,omitempty"`
	Kind         *string            `json:"kind"`
	LastSeenMS   *int64             `json:"last_seen_ms"`
	Command      *string            `json:"command"`
	HostCommands *map[string]string `json:"host_commands"`
	URL          *string            `json:"url"`
	Host         *string            `json:"host"`
	Port         *int               `json:"port"`
	Username     *string            `json:"username"`
	Domain       *string            `json:"domain"`
	ChatID       *string            `json:"chat_id"`
}

func decodeUpsert(op Op) (upsertPayload, error) {
	var p upsertPayload
	if err := json.Unmarshal(op.Payload, &p); err != nil {
		return p, fmt.Errorf("doc: decode %s payload: %w", op.Type, err)
	}
	if p.ID == nil || *p.ID == "" {
		return p, fmt.Errorf("doc: %s payload missing id", op.Type)
	}
	return p, nil
}

func ValidateWorkspaceOp(op Op) error {
	if op.Type == "bot.memory" {
		_, err := decodeBotMemory(op)
		return err
	}
	_, err := decodeWorkspaceOp(op)
	return err
}

func decodeBotMemory(op Op) (BotMemoryChange, error) {
	var p BotMemoryChange
	if err := json.Unmarshal(op.Payload, &p); err != nil {
		return p, fmt.Errorf("doc: decode %s payload: %w", op.Type, err)
	}
	p.ID = strings.TrimSpace(p.ID)
	if p.ID == "" {
		return p, fmt.Errorf("doc: %s payload missing id", op.Type)
	}
	return p, nil
}

func decodeWorkspaceOp(op Op) (upsertPayload, error) {
	switch op.Type {
	case "project.upsert", "project.delete", "chat.upsert", "chat.delete", "host.upsert",
		"terminal_preset.upsert", "terminal_preset.delete",
		"asset.upsert", "asset.delete":
		return decodeUpsert(op)
	case "chat.session":
		p, err := decodeUpsert(op)
		if err != nil {
			return p, err
		}
		if p.SessionID == nil {
			return p, errors.New("doc: chat.session payload missing session_id")
		}
		return p, nil
	default:
		return upsertPayload{}, fmt.Errorf("doc: unsupported workspace op %q", op.Type)
	}
}

func (w *Workspace) applyOne(op Op) error {
	if op.Type == "bot.memory" {
		p, err := decodeBotMemory(op)
		if err != nil {
			return err
		}
		w.applyBotMemory(p, op)
		return nil
	}
	p, err := decodeWorkspaceOp(op)
	if err != nil {
		return err
	}
	switch op.Type {
	case "project.upsert":
		w.applyProjectUpsert(*p.ID, op, p)
	case "project.delete":
		w.applyProjectDelete(*p.ID, op)
	case "chat.upsert":
		w.applyChatUpsert(*p.ID, op, p)
	case "chat.delete":
		w.applyChatDelete(*p.ID, op)
	case "chat.session":
		w.applyChatSession(*p.ID, op, *p.SessionID)
	case "host.upsert":
		w.applyHostUpsert(*p.ID, op, p)
	case "terminal_preset.upsert":
		w.applyTerminalPresetUpsert(*p.ID, op, p)
	case "terminal_preset.delete":
		w.applyTerminalPresetDelete(*p.ID, op)
	case "asset.upsert":
		w.applyAssetUpsert(*p.ID, op, p)
	case "asset.delete":
		w.applyAssetDelete(*p.ID, op)
	}
	return nil
}

func (w *Workspace) applyProjectUpsert(id string, op Op, p upsertPayload) {
	proj := w.Projects[id]
	if proj == nil {
		proj = &Project{ID: id, Fields: make(map[string]Stamp)}
		w.Projects[id] = proj
	}
	if proj.Deleted {
		return
	}
	if proj.Fields == nil {
		proj.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}

	if p.HostID != nil && setField(proj.Fields, "host_id", stamp) {
		proj.HostID = *p.HostID
	}
	if p.Env != nil && setField(proj.Fields, "env", stamp) {
		proj.Env = *p.Env
	}
	if p.Name != nil && setField(proj.Fields, "name", stamp) {
		proj.Name = *p.Name
	}

	if p.Machine != nil && setField(proj.Fields, "machine", stamp) {
		proj.Machine = *p.Machine
	}
	if p.Path != nil && setField(proj.Fields, "path", stamp) {
		proj.Path = *p.Path
	}
	if p.BotHome != nil && setField(proj.Fields, "bot_home", stamp) {
		proj.BotHome = *p.BotHome
	}
	if p.Owner != nil && setField(proj.Fields, "owner", stamp) {
		owner := *p.Owner
		proj.Owner = &owner
	}
	if p.Bots != nil && setField(proj.Fields, "bots", stamp) {
		bots := make([]Bot, len(*p.Bots))
		for i, bot := range *p.Bots {

			bot.Skills = append([]string(nil), bot.Skills...)
			bots[i] = bot
		}
		proj.Bots = bots

		proj.Bot = nil
	}
	if p.Bot != nil && setField(proj.Fields, "bot", stamp) {
		bot := *p.Bot

		bot.Skills = append([]string(nil), p.Bot.Skills...)
		proj.Bot = &bot
	}
	if proj.CreatedAt == 0 && p.CreatedAt != nil {
		proj.CreatedAt = *p.CreatedAt
		proj.Fields["created_at"] = stamp
	}
}

func (w *Workspace) applyBotMemory(p BotMemoryChange, op Op) {
	if w.BotMemory == nil {
		w.BotMemory = make(map[string]*BotMemoryRecord)
	}
	if w.Assets == nil {
		w.Assets = make(map[string]*Asset)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if current := w.BotMemory[p.ID]; current != nil && !stamp.After(current.Stamp) {
		return
	}
	next := &BotMemoryRecord{Deleted: p.Deleted, Stamp: stamp}
	if len(p.Data) > 0 {
		next.Data = append(json.RawMessage(nil), p.Data...)
	}
	w.BotMemory[p.ID] = next
}

func (w *Workspace) applyProjectDelete(id string, op Op) {
	proj := w.Projects[id]
	if proj == nil {
		proj = &Project{ID: id, Fields: make(map[string]Stamp)}
		w.Projects[id] = proj
	}
	if proj.Deleted {
		return
	}
	proj.Deleted = true
	proj.Fields["deleted"] = Stamp{HLC: op.HLC, Device: op.Device}
}

func (w *Workspace) applyChatUpsert(id string, op Op, p upsertPayload) {
	chat := w.Chats[id]
	if chat == nil {
		chat = &ChatMeta{ID: id, Fields: make(map[string]Stamp)}
		w.Chats[id] = chat
	}
	if chat.Deleted {
		return
	}
	if chat.Fields == nil {
		chat.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}

	if p.HostID != nil && setField(chat.Fields, "host_id", stamp) {
		chat.HostID = *p.HostID
	}
	if p.Title != nil && setField(chat.Fields, "title", stamp) {
		chat.Title = *p.Title
	}
	if p.ProjectID != nil && setField(chat.Fields, "project_id", stamp) {
		chat.ProjectID = *p.ProjectID
	}
	if p.RepoPath != nil && setField(chat.Fields, "repo_path", stamp) {
		chat.RepoPath = *p.RepoPath
	}
	if p.WorktreePath != nil && setField(chat.Fields, "worktree_path", stamp) {
		chat.WorktreePath = *p.WorktreePath
	}
	if p.Model != nil && setField(chat.Fields, "model", stamp) {
		chat.Model = *p.Model
	}
	if p.Effort != nil && setField(chat.Fields, "effort", stamp) {
		chat.Effort = *p.Effort
	}
	if p.Mode != nil && setField(chat.Fields, "mode", stamp) {
		chat.Mode = *p.Mode
	}
	if p.Engine != nil && setField(chat.Fields, "engine", stamp) {
		chat.Engine = *p.Engine
	}
	if p.Role != nil && setField(chat.Fields, "role", stamp) {
		chat.Role = *p.Role
	}
	if p.BotID != nil && setField(chat.Fields, "bot_id", stamp) {
		chat.BotID = *p.BotID
	}
	if p.ParentChat != nil && setField(chat.Fields, "parent_chat", stamp) {
		chat.ParentChat = *p.ParentChat
	}
	if chat.CreatedAt == 0 && p.CreatedAt != nil {
		chat.CreatedAt = *p.CreatedAt
		chat.Fields["created_at"] = stamp
	}
	if p.UpdatedAt != nil && setField(chat.Fields, "updated_at", stamp) {
		chat.UpdatedAt = *p.UpdatedAt
	}
	if p.ArchivedAt != nil && setField(chat.Fields, "archived_at", stamp) {
		chat.ArchivedAt = *p.ArchivedAt
	}
	if p.AutoTitle != nil && setField(chat.Fields, "auto_title", stamp) {
		chat.AutoTitle = *p.AutoTitle
	}
	if p.TitleLocked != nil && setField(chat.Fields, "title_locked", stamp) {
		chat.TitleLocked = *p.TitleLocked
	}
}

func (w *Workspace) applyChatDelete(id string, op Op) {
	chat := w.Chats[id]
	if chat == nil {
		chat = &ChatMeta{ID: id, Fields: make(map[string]Stamp)}
		w.Chats[id] = chat
	}
	if chat.Deleted {
		return
	}
	chat.Deleted = true
	chat.Fields["deleted"] = Stamp{HLC: op.HLC, Device: op.Device}
}

func (w *Workspace) applyChatSession(id string, op Op, sessionID string) {
	chat := w.Chats[id]
	if chat == nil {
		chat = &ChatMeta{ID: id, Fields: make(map[string]Stamp)}
		w.Chats[id] = chat
	}
	if chat.Deleted {
		return
	}
	if chat.Fields == nil {
		chat.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if setField(chat.Fields, "session_id", stamp) {
		chat.SessionID = sessionID
	}
}

func (w *Workspace) applyHostUpsert(id string, op Op, p upsertPayload) {
	host := w.Hosts[id]
	if host == nil {
		host = &Host{ID: id, Fields: make(map[string]Stamp)}
		w.Hosts[id] = host
	}
	if host.Fields == nil {
		host.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if p.Name != nil && setField(host.Fields, "name", stamp) {
		host.Name = *p.Name
	}
	if p.Kind != nil && setField(host.Fields, "kind", stamp) {
		host.Kind = *p.Kind
	}
	if p.LastSeenMS != nil && setField(host.Fields, "last_seen_ms", stamp) {
		host.LastSeenMS = *p.LastSeenMS
	}
}

func (w *Workspace) applyTerminalPresetUpsert(id string, op Op, p upsertPayload) {
	preset := w.TerminalPresets[id]
	if preset == nil {
		preset = &TerminalPreset{ID: id, Fields: make(map[string]Stamp)}
		w.TerminalPresets[id] = preset
	}
	if preset.Deleted {
		return
	}
	if preset.Fields == nil {
		preset.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if p.Name != nil && setField(preset.Fields, "name", stamp) {
		preset.Name = *p.Name
	}
	if p.Command != nil && setField(preset.Fields, "command", stamp) {
		preset.Command = *p.Command
	}
	if p.HostCommands != nil && setField(preset.Fields, "host_commands", stamp) {
		preset.HostCommands = cloneHostCommands(*p.HostCommands)
	}
	if preset.CreatedAt == 0 && p.CreatedAt != nil {
		preset.CreatedAt = *p.CreatedAt
		preset.Fields["created_at"] = stamp
	}
}

func (w *Workspace) applyTerminalPresetDelete(id string, op Op) {
	preset := w.TerminalPresets[id]
	if preset == nil {
		preset = &TerminalPreset{ID: id, Fields: make(map[string]Stamp)}
		w.TerminalPresets[id] = preset
	}
	if preset.Deleted {
		return
	}
	preset.Deleted = true
	preset.Fields["deleted"] = Stamp{HLC: op.HLC, Device: op.Device}
}

func (w *Workspace) applyAssetUpsert(id string, op Op, p upsertPayload) {
	if w.Assets == nil {
		w.Assets = make(map[string]*Asset)
	}
	asset := w.Assets[id]
	if asset == nil {
		asset = &Asset{ID: id, Fields: make(map[string]Stamp)}
		w.Assets[id] = asset
	}
	if asset.Deleted {
		return
	}
	if asset.Fields == nil {
		asset.Fields = make(map[string]Stamp)
	}
	stamp := Stamp{HLC: op.HLC, Device: op.Device}
	if p.Kind != nil && setField(asset.Fields, "kind", stamp) {
		asset.Kind = *p.Kind
	}
	if p.Title != nil && setField(asset.Fields, "title", stamp) {
		asset.Title = *p.Title
	}
	if p.URL != nil && setField(asset.Fields, "url", stamp) {
		asset.URL = *p.URL
	}
	if p.Host != nil && setField(asset.Fields, "host", stamp) {
		asset.Host = *p.Host
	}
	if p.Port != nil && setField(asset.Fields, "port", stamp) {
		asset.Port = *p.Port
	}
	if p.Username != nil && setField(asset.Fields, "username", stamp) {
		asset.Username = *p.Username
	}
	if p.Domain != nil && setField(asset.Fields, "domain", stamp) {
		asset.Domain = *p.Domain
	}
	if p.ProjectID != nil && setField(asset.Fields, "project_id", stamp) {
		asset.ProjectID = *p.ProjectID
	}
	if p.ChatID != nil && setField(asset.Fields, "chat_id", stamp) {
		asset.ChatID = *p.ChatID
	}
	if asset.CreatedAt == 0 && p.CreatedAt != nil {
		asset.CreatedAt = *p.CreatedAt
		asset.Fields["created_at"] = stamp
	}
}

func (w *Workspace) applyAssetDelete(id string, op Op) {
	if w.Assets == nil {
		w.Assets = make(map[string]*Asset)
	}
	asset := w.Assets[id]
	if asset == nil {
		asset = &Asset{ID: id, Fields: make(map[string]Stamp)}
		w.Assets[id] = asset
	}
	if asset.Deleted {
		return
	}
	asset.Deleted = true
	asset.Fields["deleted"] = Stamp{HLC: op.HLC, Device: op.Device}
}
