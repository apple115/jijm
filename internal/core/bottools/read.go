package bottools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode"

	"jijm/internal/core"
)

// ProjectBoard reads this project's board. It is read-only and builds the same
// deterministic groups the UI draws from chat and run state alone.
func ProjectBoard(r Reader, scope Scope, raw json.RawMessage) (BoardResult, error) {
	var args struct {
		ProjectID string `json:"project_id"`
	}
	if text := strings.TrimSpace(string(raw)); text != "" && text != "null" {
		dec := json.NewDecoder(strings.NewReader(text))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&args); err != nil {
			return BoardResult{}, fmt.Errorf("%w: decode arguments: %v", ErrPolicy, err)
		}
	}
	board := core.BuildBoard(scope.ProjectID, scope.BotID, r.BoardChats(), BoardRuns(r.Runs()))
	out := BoardResult{
		ProjectID:   board.ProjectID,
		ProjectName: scope.Project.Name,
		Groups:      make([]BoardGroup, 0, len(board.Groups)),
	}
	for _, group := range board.Groups {
		wire := BoardGroup{
			Key:   group.Key,
			Title: group.Title,
			Rows:  make([]BoardRow, 0, len(group.Rows)),
		}
		for _, row := range group.Rows {
			wire.Rows = append(wire.Rows, BoardRow{
				ChatID:         row.ChatID,
				Title:          row.Title,
				Status:         row.Status,
				LastActivityMS: row.LastActivity,
				LastActivity:   Millis(row.LastActivity),
			})
		}
		out.Rows += len(wire.Rows)
		out.Groups = append(out.Groups, wire)
	}
	out.Terminals = r.Terminals(scope.ProjectID)
	return out, nil
}

// ChatList lists all chats in this bot's project, including user chats, other
// bots' chats and unstarted chats.
func ChatList(r Reader, scope Scope, raw json.RawMessage) (ChatListResult, error) {
	args, err := ParseChatListArgs(raw)
	if err != nil {
		return ChatListResult{}, err
	}
	boards := make(map[string]core.BoardChat)
	for _, board := range r.BoardChats() {
		boards[core.NormalizeChatRef(board.ID)] = board
	}
	boardRuns := BoardRuns(r.Runs())
	type rankedChat struct {
		item      ChatListItem
		updatedMS int64
	}
	metas := r.Chats()
	matched := make([]rankedChat, 0, len(metas))
	for _, meta := range metas {
		if strings.TrimSpace(meta.ProjectID) != scope.ProjectID {
			continue
		}
		if scope.BotHome && scope.ProjectID == scope.HomeID && core.ChatRoleOf(meta) != core.ChatRoleBot {
			continue
		}
		archived := meta.ArchivedAt > 0
		if archived && !args.IncludeArchived {
			continue
		}
		board, ok := boards[core.NormalizeChatRef(meta.ID)]
		if !ok {
			board = BoardChatMeta(meta)
		}
		matched = append(matched, rankedChat{
			item: ChatListItem{
				ChatID:     meta.ID,
				Title:      meta.Title,
				Role:       core.ChatRoleOf(meta),
				BotID:      strings.TrimSpace(meta.BotID),
				Archived:   archived,
				Running:    board.Running,
				Waiting:    board.Waiting,
				WaitKind:   board.WaitKind,
				Status:     core.ChatStatusSubtitle(board, boardRuns),
				Turns:      board.Turns,
				LastActive: Millis(board.UpdatedMS),
			},
			updatedMS: board.UpdatedMS,
		})
	}
	sort.SliceStable(matched, func(i, j int) bool {
		if matched[i].updatedMS != matched[j].updatedMS {
			return matched[i].updatedMS > matched[j].updatedMS
		}
		return matched[i].item.ChatID < matched[j].item.ChatID
	})
	total := len(matched)
	start := min(args.Offset, total)
	end := min(start+args.Limit, total)
	chats := make([]ChatListItem, 0, end-start)
	for _, entry := range matched[start:end] {
		chats = append(chats, entry.item)
	}
	return ChatListResult{
		ProjectID:   scope.ProjectID,
		ProjectName: scope.Project.Name,
		Total:       total,
		Offset:      start,
		Limit:       args.Limit,
		HasMore:     end < total,
		Chats:       chats,
	}, nil
}

// ChatRead reads one chat's recent messages and current run status. It is
// read-only and only resolves chats in this bot's project.
func ChatRead(r Reader, scope Scope, raw json.RawMessage) (ChatReadResult, error) {
	args, err := ParseChatReadArgs(raw)
	if err != nil {
		return ChatReadResult{}, err
	}
	meta, err := ChatInScope(r, scope, args.ChatID)
	if err != nil {
		return ChatReadResult{}, err
	}
	items, err := r.ChatItems(meta.ID)
	if err != nil {
		return ChatReadResult{}, err
	}
	board, ok := r.BoardChat(meta.ID)
	if !ok {
		board = BoardChatMeta(meta)
	}
	boardRuns := BoardRuns(r.Runs())
	summary := ChatSummary{
		ChatID:     meta.ID,
		Title:      meta.Title,
		Role:       core.ChatRoleOf(meta),
		ProjectID:  strings.TrimSpace(meta.ProjectID),
		Running:    board.Running,
		Waiting:    board.Waiting,
		WaitKind:   board.WaitKind,
		Status:     core.ChatStatusSubtitle(board, boardRuns),
		LastActive: Millis(board.UpdatedMS),
	}
	return ChatReadResult{
		Chat:     summary,
		Messages: ChatMessages(items, args.Limit),
		Runs:     ChatRunStates(r.Runs(), meta.ID),
	}, nil
}

// ChatMessages keeps the last limit conversation rows. Run cards are left out:
// runs are reported separately as state, not as messages.
func ChatMessages(items []core.ChatItem, limit int) []ChatMessage {
	limit = NormalizeLimit(limit, ChatReadDefaultLimit, ChatReadMaxLimit)
	rows := make([]ChatMessage, 0, limit)
	for i := len(items) - 1; i >= 0 && len(rows) < limit; i-- {
		item := items[i]
		if item.Kind == core.ChatRun {
			continue
		}
		rows = append(rows, ChatMessage{
			ID:              item.ID,
			Kind:            string(item.Kind),
			Text:            core.TruncateRunes(item.Text, MessageMaxRunes),
			Time:            Time(item.Time),
			Tool:            item.ToolName,
			ToolDetail:      core.TruncateRunes(item.ToolDetail, MessageMaxRunes),
			ToolDone:        item.ToolDone,
			ToolOK:          item.ToolOK,
			IsError:         item.IsErr || (item.Kind == core.ChatTool && item.ToolDone && !item.ToolOK),
			PermissionState: item.PermissionState,
		})
	}
	// The rows were gathered newest-first; a reader expects oldest-first.
	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

// ChatRunStates projects the runs of one chat, newest first.
func ChatRunStates(runs []core.Run, chatID string) []RunState {
	out := make([]RunState, 0, 2)
	for i := len(runs) - 1; i >= 0; i-- {
		run := runs[i]
		if strings.TrimSpace(run.ChatID) != chatID {
			continue
		}
		out = append(out, RunState{
			ID:         run.ID,
			Terminal:   run.Terminal,
			State:      run.State,
			Status:     run.Status,
			StatusKind: run.StatusKind,
			Message:    core.TruncateRunes(run.StatusMsg, MessageMaxRunes),
			CreatedMS:  run.CreatedMS,
			FinishedMS: run.FinishedMS,
		})
	}
	return out
}

// HistorySearch searches this project's raw history. It reads the bot's chat
// documents, which already hold the conversation, so the search needs no
// derived index: nothing is ingested, rebuilt or written.
func HistorySearch(ctx context.Context, r Reader, scope Scope, raw json.RawMessage) (HistoryResult, error) {
	query, args, err := ParseHistoryArgs(raw)
	if err != nil {
		return HistoryResult{}, err
	}
	if query.ChatID != "" {
		if _, err := ChatInScope(r, scope, query.ChatID); err != nil {
			return HistoryResult{}, err
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return HistoryResult{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	rows, err := historyRowsForQuery(r, scope, args.Terms)
	if err != nil {
		return HistoryResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return HistoryResult{}, err
	}
	hits, err := core.SearchBotHistory(rows, query)
	if err != nil {
		if errors.Is(err, core.ErrBotHistoryEmptyQuery) {
			return HistoryResult{}, fmt.Errorf("%w: terms has no searchable characters", ErrPolicy)
		}
		return HistoryResult{}, err
	}
	out := HistoryResult{
		Terms:  args.Terms,
		Count:  len(hits),
		ChatID: args.ChatID,
		From:   args.From,
		To:     args.To,
		Hits:   make([]HistoryHit, 0, len(hits)),
	}
	for _, hit := range hits {
		out.Hits = append(out.Hits, HistoryHit{
			ChatID:   hit.ChatID,
			EntryID:  hit.ItemID,
			Time:     Time(hit.Time),
			Role:     hit.Role,
			Seq:      hit.Seq,
			Score:    hit.Score,
			Snippet:  hit.Snippet,
			Citation: HistoryCitation(hit),
		})
	}
	return out, nil
}

func historyRowsForQuery(r Reader, scope Scope, terms string) ([]core.BotHistoryRow, error) {
	if searcher, ok := r.(HistoryChatSearcher); ok && ftsSafeTerms(terms) {
		ids, narrowed, err := searcher.SearchHistoryChatIDs(scope.ProjectID, scope.BotID, terms)
		if err == nil && narrowed {
			return searcher.HistoryRowsForChats(ids)
		}
	}
	return r.HistoryRows(scope.ProjectID, scope.BotID)
}

func ftsSafeTerms(terms string) bool {
	fields := strings.Fields(terms)
	if len(fields) == 0 {
		return false
	}
	for _, term := range fields {
		if len([]rune(term)) < 3 {
			return false
		}
		for _, r := range term {
			if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r)) {
				return false
			}
		}
	}
	return true
}

// HistoryCitation is the jump-back target of one hit:
// jijm://chat/<chat>/message/<item>.
func HistoryCitation(hit core.BotHistoryHit) string {
	return "jijm://chat/" + url.PathEscape(hit.ChatID) + "/message/" + url.PathEscape(hit.ItemID)
}

// TerminalRead reads a project-scoped terminal's screen and scrollback
// history. Strictly read-only and project-scoped.
func TerminalRead(ctx context.Context, r Reader, scope Scope, raw json.RawMessage) (TerminalReadResult, error) {
	args, err := ParseTerminalReadArgs(raw)
	if err != nil {
		return TerminalReadResult{}, err
	}
	var matched *core.BotBoardTerminal
	for _, terminal := range r.Terminals(scope.ProjectID) {
		if terminal.Address == args.Terminal {
			found := terminal
			matched = &found
			break
		}
	}
	if matched == nil {
		return TerminalReadResult{}, fmt.Errorf("%w: terminal %q is not in project %q",
			ErrScope, args.Terminal, scope.ProjectID)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, QueryTimeout)
	defer cancel()
	text, truncated, err := r.TerminalTail(ctx, scope.ProjectID, args.Terminal, args.Lines)
	if err != nil {
		return TerminalReadResult{}, err
	}
	if len(text) > TerminalReadMaxBytes {
		text = TruncateTail(text, TerminalReadMaxBytes)
		truncated = true
	}
	return TerminalReadResult{
		Terminal:  args.Terminal,
		Name:      matched.Name,
		Text:      text,
		Truncated: truncated,
	}, nil
}
