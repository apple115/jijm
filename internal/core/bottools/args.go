package bottools

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"jijm/internal/core"
)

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

func NeedsImages(op string) bool {
	switch strings.ToLower(strings.TrimSpace(op)) {
	case OpChatNew, OpChatSend:
		return true
	}
	return false
}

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
	ChatID       string `json:"chat_id"`
	Limit        int    `json:"limit"`
	IncludeTools bool   `json:"include_tools,omitempty"`
}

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
	Title       string   `json:"title"`
	Brief       string   `json:"brief"`
	Message     string   `json:"message,omitempty"`
	Images      []string `json:"images"`
	ForwardUser *bool    `json:"forward_user,omitempty"`
	UserQuote   string   `json:"user_quote,omitempty"`
}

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
	return ChatNewArgs{
		Title:       title,
		Brief:       brief,
		Images:      images,
		ForwardUser: args.ForwardUser,
		UserQuote:   strings.TrimSpace(args.UserQuote),
	}, nil
}

type ChatSendArgs struct {
	ChatID      string   `json:"chat_id"`
	Text        string   `json:"text"`
	Message     string   `json:"message,omitempty"`
	Images      []string `json:"images"`
	ForwardUser *bool    `json:"forward_user,omitempty"`
	UserQuote   string   `json:"user_quote,omitempty"`
}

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
	args.UserQuote = strings.TrimSpace(args.UserQuote)
	return args, nil
}

func LatestActiveUserQuote(items []core.ChatItem, explicitForward bool, now time.Time) string {
	lastUserIdx := -1
	for i := len(items) - 1; i >= 0; i-- {
		item := items[i]
		if item.Subagent || item.Kind != core.ChatUser {
			continue
		}
		if strings.TrimSpace(item.Text) == "" {
			continue
		}
		lastUserIdx = i
		break
	}
	if lastUserIdx < 0 {
		return ""
	}
	userItem := items[lastUserIdx]
	text := core.TruncateRunes(strings.TrimSpace(userItem.Text), MessageMaxRunes)
	if explicitForward {
		return text
	}
	switch strings.TrimSpace(userItem.ExecState) {
	case "running", "queued":
		return text
	case "done", "error", "interrupted":
		return ""
	default:
		for i := lastUserIdx + 1; i < len(items); i++ {
			if !items[i].Subagent && items[i].Kind == core.ChatAssistant && strings.TrimSpace(items[i].Text) != "" {
				return ""
			}
		}
		if !userItem.Time.IsZero() && !now.IsZero() && now.Sub(userItem.Time) > 10*time.Minute {
			return ""
		}
		return text
	}
}

func ComposeWorkMessage(userQuote, body, bodyHeading string) string {
	userQuote = strings.TrimSpace(userQuote)
	body = strings.TrimSpace(body)
	if userQuote == "" || strings.Contains(body, userQuote) {
		return body
	}
	if strings.TrimSpace(bodyHeading) == "" {
		bodyHeading = "Bot 理解与任务要求"
	}
	return "【用户原话】\n" + userQuote + "\n\n【" + bodyHeading + "】\n" + body
}

type ChatRenameArgs struct {
	ChatID string `json:"chat_id"`
	Title  string `json:"title"`
}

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

type ChatArchiveArgs struct {
	ChatIDs  []string `json:"chat_ids"`
	ChatID   string   `json:"chat_id,omitempty"`
	Archived *bool    `json:"archived"`
}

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

func ParseMemoryArgs(raw json.RawMessage) (MemoryArgs, error) {
	var args MemoryArgs
	if err := DecodeArgs(raw, &args); err != nil {
		return MemoryArgs{}, err
	}
	args.Scope = strings.TrimSpace(args.Scope)
	args.Query = strings.TrimSpace(args.Query)
	return args, nil
}

type GoalStep struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}

type GoalArgs struct {
	GoalID      string      `json:"goal_id"`
	Title       *string     `json:"title"`
	Status      *string     `json:"status"`
	Plan        *[]GoalStep `json:"plan"`
	Progress    *string     `json:"progress"`
	LinkedChats *[]string   `json:"linked_chats"`
	LinkedRuns  *[]string   `json:"linked_runs"`
}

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
