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
	return out, nil
}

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
		Messages: ChatMessagesFiltered(items, args.Limit, args.IncludeTools),
		Runs:     ChatRunStates(r.Runs(), meta.ID),
	}, nil
}

func ChatMessages(items []core.ChatItem, limit int) []ChatMessage {
	return ChatMessagesFiltered(items, limit, false)
}

func ChatMessagesFiltered(items []core.ChatItem, limit int, includeTools bool) []ChatMessage {
	limit = NormalizeLimit(limit, ChatReadDefaultLimit, ChatReadMaxLimit)
	rows := make([]ChatMessage, 0, limit)
	var toolCount int
	var toolNames []string
	toolSeen := map[string]bool{}
	flushTools := func() {
		if toolCount == 0 || len(rows) >= limit {
			toolCount = 0
			toolNames = nil
			clear(toolSeen)
			return
		}
		text := fmt.Sprintf("ran %d tool call(s)", toolCount)
		if len(toolNames) > 0 {
			for a, b := 0, len(toolNames)-1; a < b; a, b = a+1, b-1 {
				toolNames[a], toolNames[b] = toolNames[b], toolNames[a]
			}
			shown := toolNames
			suffix := ""
			if len(shown) > 4 {
				shown = shown[:4]
				suffix = ", …"
			}
			text += ": " + strings.Join(shown, ", ") + suffix
		}
		rows = append(rows, ChatMessage{
			Kind: "tool_summary",
			Text: text,
		})
		toolCount = 0
		toolNames = nil
		clear(toolSeen)
	}

	for i := len(items) - 1; i >= 0 && len(rows) < limit; i-- {
		item := items[i]
		if item.Kind == core.ChatRun {
			continue
		}
		isFailedTool := item.Kind == core.ChatTool && item.ToolDone && !item.ToolOK
		if !includeTools && item.Kind == core.ChatTool && !isFailedTool {
			toolCount++
			if name := strings.TrimSpace(item.ToolName); name != "" && !toolSeen[name] {
				toolSeen[name] = true
				toolNames = append(toolNames, name)
			}
			continue
		}
		flushTools()
		if len(rows) >= limit {
			break
		}
		text := item.Text
		if item.Kind == core.ChatPermission && strings.TrimSpace(text) == "" {
			text = permissionSummaryText(item)
		}
		rows = append(rows, ChatMessage{
			ID:              item.ID,
			Kind:            string(item.Kind),
			Text:            core.TruncateRunes(text, MessageMaxRunes),
			Time:            Time(item.Time),
			Tool:            item.ToolName,
			ToolDetail:      core.TruncateRunes(item.ToolDetail, MessageMaxRunes),
			ToolDone:        item.ToolDone,
			ToolOK:          item.ToolOK,
			IsError:         item.IsErr || isFailedTool,
			PermissionState: item.PermissionState,
		})
	}
	flushTools()

	for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
		rows[i], rows[j] = rows[j], rows[i]
	}
	return rows
}

func permissionSummaryText(item core.ChatItem) string {
	if len(item.Questions) > 0 {
		parts := make([]string, 0, len(item.Questions))
		for _, q := range item.Questions {
			if s := strings.TrimSpace(q.Question); s != "" {
				parts = append(parts, s)
			} else if s := strings.TrimSpace(q.Header); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			return "Waiting for answer: " + strings.Join(parts, "; ")
		}
		return "Waiting for user answer"
	}
	if detail := strings.TrimSpace(item.ToolDetail); detail != "" {
		return fmt.Sprintf("Waiting for approval (%s): %s", item.ToolName, detail)
	}
	if name := strings.TrimSpace(item.ToolName); name != "" {
		return "Waiting for approval: " + name
	}
	return "Waiting for approval"
}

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

func HistoryCitation(hit core.BotHistoryHit) string {
	return "jijm://chat/" + url.PathEscape(hit.ChatID) + "/message/" + url.PathEscape(hit.ItemID)
}
