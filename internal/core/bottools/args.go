package bottools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
)

// DecodeArgs decodes an argument object. A missing body is an empty object; a
// body that is not an object is refused.
func DecodeArgs(raw json.RawMessage, v any) error {
	raw = json.RawMessage(strings.TrimSpace(string(raw)))
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage("{}")
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: decode arguments: %v", ErrPolicy, err)
	}
	return nil
}

// NeedsImages reports whether op accepts an images argument.
func NeedsImages(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case OpChatNew, OpChatSend:
		return true
	}
	return false
}

// NormalizeImagePaths trims the picture paths, drops empties and repeats, and
// enforces the count cap. The files themselves are read by the host.
func NormalizeImagePaths(raw []string) ([]string, error) {
	seen := make(map[string]bool, len(raw))
	out := make([]string, 0, len(raw))
	for _, path := range raw {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] {
			continue
		}
		seen[path] = true
		out = append(out, path)
	}
	if len(out) > MaxImages {
		return nil, fmt.Errorf("%w: images accepts at most %d paths, got %d",
			ErrPolicy, MaxImages, len(out))
	}
	return out, nil
}

// ImagePaths decodes just the images argument of an image-carrying op.
func ImagePaths(op string, raw json.RawMessage) ([]string, error) {
	if !NeedsImages(op) {
		return nil, nil
	}
	var args struct {
		Images []string `json:"images"`
	}
	if err := DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	return NormalizeImagePaths(args.Images)
}

type ChatListArgs struct {
	IncludeArchived bool `json:"include_archived"`
	Limit           int  `json:"limit"`
	Offset          int  `json:"offset"`
}

// ParseChatListArgs decodes and bounds chat_list.
func ParseChatListArgs(raw json.RawMessage) (ChatListArgs, error) {
	var args ChatListArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatListArgs{}, err
	}
	if args.Offset < 0 {
		args.Offset = 0
	}
	args.Limit = NormalizeLimit(args.Limit, ChatListDefaultLimit, ChatListMaxLimit)
	return args, nil
}

type ChatReadArgs struct {
	ChatID string `json:"chat_id"`
	Limit  int    `json:"limit"`
}

// ParseChatReadArgs decodes and bounds chat_read.
func ParseChatReadArgs(raw json.RawMessage) (ChatReadArgs, error) {
	var args ChatReadArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatReadArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return ChatReadArgs{}, fmt.Errorf("%w: chat_id is required", ErrPolicy)
	}
	args.Limit = NormalizeLimit(args.Limit, ChatReadDefaultLimit, ChatReadMaxLimit)
	return args, nil
}

type ChatNewArgs struct {
	Title   string   `json:"title"`
	Brief   string   `json:"brief"`
	Message string   `json:"message,omitempty"`
	Images  []string `json:"images"`
}

// ParseChatNewArgs decodes chat_new. A work chat without a brief is not work,
// so both fields are required and the title is normalized the same way a
// rename is. Images stay paths; the host reads their bytes.
func ParseChatNewArgs(raw json.RawMessage) (ChatNewArgs, error) {
	var args ChatNewArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatNewArgs{}, err
	}
	title, err := NormalizeTitle(args.Title)
	if err != nil {
		return ChatNewArgs{}, err
	}
	brief := strings.TrimSpace(args.Brief)
	if brief == "" {
		brief = strings.TrimSpace(args.Message)
	}
	if brief == "" {
		return ChatNewArgs{}, fmt.Errorf("%w: brief is required: state goal, constraints, acceptance and the report wanted back", ErrPolicy)
	}
	images, err := NormalizeImagePaths(args.Images)
	if err != nil {
		return ChatNewArgs{}, err
	}
	return ChatNewArgs{Title: title, Brief: brief, Images: images}, nil
}

type ChatSendArgs struct {
	ChatID  string   `json:"chat_id"`
	Text    string   `json:"text"`
	Message string   `json:"message,omitempty"`
	Images  []string `json:"images"`
}

// ParseChatSendArgs decodes chat_send's required fields.
func ParseChatSendArgs(raw json.RawMessage) (ChatSendArgs, error) {
	var args ChatSendArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatSendArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	args.Text = strings.TrimSpace(args.Text)
	if args.Text == "" {
		args.Text = strings.TrimSpace(args.Message)
	}
	if args.ChatID == "" {
		return ChatSendArgs{}, fmt.Errorf("%w: chat_id is required", ErrPolicy)
	}
	if args.Text == "" {
		return ChatSendArgs{}, fmt.Errorf("%w: text is required", ErrPolicy)
	}
	images, err := NormalizeImagePaths(args.Images)
	if err != nil {
		return ChatSendArgs{}, err
	}
	args.Images = images
	return args, nil
}

type ChatRenameArgs struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

// ParseChatRenameArgs decodes chat_rename and normalizes the title.
func ParseChatRenameArgs(raw json.RawMessage) (ChatRenameArgs, error) {
	var args ChatRenameArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatRenameArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return ChatRenameArgs{}, fmt.Errorf("%w: chat_id is required", ErrPolicy)
	}
	title, err := NormalizeTitle(args.Title)
	if err != nil {
		return ChatRenameArgs{}, err
	}
	args.Title = title
	return args, nil
}

// ChatArchiveArgs is the decoded chat_archive argument object. Archived
// defaults to true, so a bare chat_ids list archives.
type ChatArchiveArgs struct {
	ChatIDs  []string `json:"chat_ids"`
	ChatID   string   `json:"chat_id,omitempty"`
	Archived *bool    `json:"archived"`
}

// ParseChatArchiveArgs decodes chat_archive. At least one chat id is required;
// refs are trimmed and de-duplicated so a repeated id is one row.
func ParseChatArchiveArgs(raw json.RawMessage) (ChatArchiveArgs, error) {
	var args ChatArchiveArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatArchiveArgs{}, err
	}
	if len(args.ChatIDs) == 0 && strings.TrimSpace(args.ChatID) != "" {
		args.ChatIDs = []string{args.ChatID}
	}
	args.ChatIDs = NormalizeRefs(args.ChatIDs)
	if len(args.ChatIDs) == 0 {
		return ChatArchiveArgs{}, fmt.Errorf("%w: chat_ids is required", ErrPolicy)
	}
	return args, nil
}

type ChatInterruptArgs struct {
	ChatID string `json:"chat_id"`
}

// ParseChatInterruptArgs decodes chat_interrupt.
func ParseChatInterruptArgs(raw json.RawMessage) (ChatInterruptArgs, error) {
	var args ChatInterruptArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatInterruptArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return ChatInterruptArgs{}, fmt.Errorf("%w: chat_id is required", ErrPolicy)
	}
	return args, nil
}

type ChatWatchArgs struct {
	ChatID string `json:"chat_id"`
}

// ParseChatWatchArgs decodes chat_watch.
func ParseChatWatchArgs(raw json.RawMessage) (ChatWatchArgs, error) {
	var args ChatWatchArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return ChatWatchArgs{}, err
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	if args.ChatID == "" {
		return ChatWatchArgs{}, fmt.Errorf("%w: chat_id is required", ErrPolicy)
	}
	return args, nil
}

type RememberArgs struct {
	Scope   string   `json:"scope"`
	Kind    string   `json:"kind"`
	Text    string   `json:"text"`
	Content string   `json:"content,omitempty"`
	Tags    []string `json:"tags"`
}

// ParseRememberArgs decodes remember's fields without applying scope policy:
// that needs the bot record and stays in RememberEntry.
func ParseRememberArgs(raw json.RawMessage) (RememberArgs, error) {
	var args RememberArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return RememberArgs{}, err
	}
	args.Scope = strings.TrimSpace(args.Scope)
	args.Kind = strings.TrimSpace(args.Kind)
	args.Text = strings.TrimSpace(args.Text)
	if args.Text == "" {
		args.Text = strings.TrimSpace(args.Content)
	}
	if args.Text == "" {
		return RememberArgs{}, fmt.Errorf("%w: text is required", ErrPolicy)
	}
	if args.Kind == "" {
		return RememberArgs{}, fmt.Errorf("%w: kind is required", ErrPolicy)
	}
	return args, nil
}

type HistoryArgs struct {
	Terms  string `json:"terms"`
	Query  string `json:"query,omitempty"`
	From   string `json:"from"`
	To     string `json:"to"`
	ChatID string `json:"chat_id"`
	Limit  int    `json:"limit"`
}

// ParseHistoryArgs decodes history_search and turns the RFC3339 bounds into a
// core.BotHistoryQuery. The chat filter is validated against the project by
// the caller, which has the Reader.
func ParseHistoryArgs(raw json.RawMessage) (core.BotHistoryQuery, HistoryArgs, error) {
	var args HistoryArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return core.BotHistoryQuery{}, HistoryArgs{}, err
	}
	args.Terms = strings.TrimSpace(args.Terms)
	if args.Terms == "" {
		args.Terms = strings.TrimSpace(args.Query)
	}
	args.From = strings.TrimSpace(args.From)
	args.To = strings.TrimSpace(args.To)
	args.ChatID = core.NormalizeChatRef(args.ChatID)
	if args.Terms == "" {
		return core.BotHistoryQuery{}, HistoryArgs{}, fmt.Errorf("%w: terms is required", ErrPolicy)
	}
	query := core.BotHistoryQuery{
		Terms:  args.Terms,
		ChatID: args.ChatID,
		Limit:  NormalizeLimit(args.Limit, core.BotHistoryDefaultLimit, core.BotHistoryMaxLimit),
	}
	if args.From != "" {
		at, err := time.Parse(time.RFC3339, args.From)
		if err != nil {
			return core.BotHistoryQuery{}, HistoryArgs{}, fmt.Errorf("%w: from must be RFC3339: %v", ErrPolicy, err)
		}
		query.From = at
	}
	if args.To != "" {
		at, err := time.Parse(time.RFC3339, args.To)
		if err != nil {
			return core.BotHistoryQuery{}, HistoryArgs{}, fmt.Errorf("%w: to must be RFC3339: %v", ErrPolicy, err)
		}
		query.To = at
	}
	if !query.From.IsZero() && !query.To.IsZero() && query.From.After(query.To) {
		return core.BotHistoryQuery{}, HistoryArgs{}, fmt.Errorf("%w: from is after to", ErrPolicy)
	}
	return query, args, nil
}

type MemoryArgs struct {
	Scope string `json:"scope"`
	Query string `json:"query"`
	Limit int    `json:"limit"`
}

// ParseMemoryArgs decodes memory_search.
func ParseMemoryArgs(raw json.RawMessage) (MemoryArgs, error) {
	var args MemoryArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return MemoryArgs{}, err
	}
	args.Scope = strings.TrimSpace(args.Scope)
	args.Query = strings.TrimSpace(args.Query)
	return args, nil
}

// GoalStep is one plan step in a goal_update call.
type GoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

// GoalArgs is the decoded goal_update argument object. The optional fields are
// pointers so "not mentioned" is different from "set to empty": an update only
// changes what the call names.
type GoalArgs struct {
	GoalID      string      `json:"goal_id"`
	Title       *string     `json:"title"`
	Status      *string     `json:"status"`
	Plan        *[]GoalStep `json:"plan"`
	Progress    *string     `json:"progress"`
	LinkedChats *[]string   `json:"linked_chats"`
	LinkedRuns  *[]string   `json:"linked_runs"`
}

// ParseGoalArgs decodes goal_update.
func ParseGoalArgs(raw json.RawMessage) (GoalArgs, error) {
	var args GoalArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return GoalArgs{}, err
	}
	args.GoalID = strings.TrimSpace(args.GoalID)
	return args, nil
}

type WaitArgs struct {
	InMinutes int    `json:"in_minutes"`
	Reason    string `json:"reason"`
	ChatID    string `json:"chat_id,omitempty"`
}

// ParseWaitArgs decodes wait and bounds its timer.
func ParseWaitArgs(raw json.RawMessage) (WaitArgs, error) {
	var args WaitArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return WaitArgs{}, err
	}
	if args.InMinutes < WaitMinMinutes || args.InMinutes > WaitMaxMinutes {
		return WaitArgs{}, fmt.Errorf("%w: in_minutes must be between %d and %d",
			ErrPolicy, WaitMinMinutes, WaitMaxMinutes)
	}
	args.ChatID = strings.TrimSpace(args.ChatID)
	args.Reason = strings.TrimSpace(args.Reason)
	if args.Reason == "" {
		return WaitArgs{}, fmt.Errorf("%w: reason is required", ErrPolicy)
	}
	if runes := []rune(args.Reason); len(runes) > WaitReasonRunes {
		args.Reason = string(runes[:WaitReasonRunes])
	}
	return args, nil
}

type TerminalReadArgs struct {
	Terminal string `json:"terminal"`
	Lines    int    `json:"lines"`
}

// ParseTerminalReadArgs decodes terminal_read and bounds its line count.
func ParseTerminalReadArgs(raw json.RawMessage) (TerminalReadArgs, error) {
	var args TerminalReadArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return TerminalReadArgs{}, err
	}
	args.Terminal = strings.TrimSpace(args.Terminal)
	if args.Terminal == "" {
		return TerminalReadArgs{}, fmt.Errorf("%w: terminal address is required", ErrPolicy)
	}
	if args.Lines < 0 {
		return TerminalReadArgs{}, fmt.Errorf("%w: lines must be non-negative", ErrPolicy)
	}
	args.Lines = NormalizeLimit(args.Lines, TerminalReadDefaultLines, TerminalReadMaxLines)
	return args, nil
}
