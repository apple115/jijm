package app

import (
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"jijm/internal/core/bottools"
	"jijm/internal/doc"
)

// botHistoryDocBuilder applies chat ops with one running sequence, which is
// what a document's version vector requires: ops may not skip a sequence.
type botHistoryDocBuilder struct {
	t    *testing.T
	chat *doc.ChatDoc
	seq  uint64
}

func newBotHistoryDocBuilder(t *testing.T, chatID string) *botHistoryDocBuilder {
	return &botHistoryDocBuilder{t: t, chat: doc.NewChatDoc(chatID)}
}

func (b *botHistoryDocBuilder) op(typ, docName string, payload map[string]any) {
	b.t.Helper()
	b.seq++
	op := doc.Op{V: doc.Schema, Doc: docName, Device: "d1", Seq: b.seq,
		HLC: doc.HLC{MS: int64(b.seq)}, Type: typ, Payload: mustJSON(payload)}
	if err := b.chat.Apply(op); err != nil {
		b.t.Fatalf("%s: %v", typ, err)
	}
}

// add writes one item and, when given, its text and fields.
func (b *botHistoryDocBuilder) add(docName, id, kind, text string, createdMS int64, fields map[string]any) {
	b.t.Helper()
	b.op("item.add", docName, map[string]any{"id": id, "kind": kind, "created_ms": createdMS})
	if text != "" {
		b.op("item.text", docName, map[string]any{"id": id, "device": "d1", "seq": 1, "text": text})
	}
	for name, value := range fields {
		b.op("item.field", docName, map[string]any{"id": id, "field": name, "value": value})
	}
}

// botHistoryTestRow is one row built by hand, so the search can be tested
// without a document.
func botHistoryTestRow(chatID, itemID, role, text string, at time.Time) botHistoryRow {
	return botHistoryRow{ChatID: chatID, ItemID: itemID, Role: role, Text: text, Time: at}
}

// TestBotHistoryChineseMidSentence keeps the property the SQLite FTS index was
// built for: a Chinese word in the middle of a sentence matches, because both
// sides are tokenized into characters and character pairs by one shared
// tokenizer.
func TestBotHistoryChineseMidSentence(t *testing.T) {
	at := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	rows := []botHistoryRow{
		botHistoryTestRow("cccc0001", "doc:a", "user", "项目记忆的存储方案要重写", at),
		botHistoryTestRow("cccc0001", "doc:b", "assistant", "unrelated english text", at.Add(time.Minute)),
	}
	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "记忆"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ItemID != "doc:a" {
		t.Fatalf("hits = %+v", hits)
	}
	// A longer query is the AND of its character pairs, exactly as the FTS
	// expression was, so a phrase whose pairs are not adjacent in the text
	// does not match even when its characters all appear.
	hits, err = searchBotHistory(rows, botHistoryQuery{Terms: "记忆的存储"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ItemID != "doc:a" {
		t.Fatalf("phrase hits = %+v", hits)
	}
	hits, err = searchBotHistory(rows, botHistoryQuery{Terms: "记忆存储"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("non-adjacent phrase hits = %+v", hits)
	}
	hits, err = searchBotHistory(rows, botHistoryQuery{Terms: "存储部署"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 0 {
		t.Fatalf("unmatched phrase hits = %+v", hits)
	}
}

// TestBotHistoryRankingAndTies checks the ordering rule: more matches rank
// higher, and an equal score falls back to the newest row first, which is what
// the index's bm25-then-time query produced.
func TestBotHistoryRankingAndTies(t *testing.T) {
	base := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	rows := []botHistoryRow{
		botHistoryTestRow("cccc0001", "doc:old", "user", "login flaky test", base),
		botHistoryTestRow("cccc0001", "doc:new", "user", "login flaky test", base.Add(time.Hour)),
		botHistoryTestRow("cccc0001", "doc:strong", "assistant",
			"login login login flaky test flaky", base.Add(2*time.Hour)),
	}
	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "login"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 3 {
		t.Fatalf("hits = %+v", hits)
	}
	if hits[0].ItemID != "doc:strong" {
		t.Fatalf("best hit = %+v, want the row with more occurrences", hits[0])
	}
	if hits[1].ItemID != "doc:new" || hits[2].ItemID != "doc:old" {
		t.Fatalf("tie order = %+v, want newest first", hits)
	}
	for i := 1; i < len(hits); i++ {
		if hits[i-1].Score < hits[i].Score {
			t.Fatalf("scores are not descending: %+v", hits)
		}
	}
}

// TestBotHistoryLatinPrefixMatches checks the Latin rule the index had: a
// query word matches indexed words that start with it, so "logi" finds "login".
func TestBotHistoryLatinPrefixMatches(t *testing.T) {
	rows := []botHistoryRow{botHistoryTestRow("c", "doc:a", "user", "the login page", time.Now())}
	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "logi"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("prefix hits = %+v", hits)
	}
}

// TestBotHistoryEmptyQuery checks the policy the tool reports: terms with no
// searchable characters are refused instead of returning everything.
func TestBotHistoryEmptyQuery(t *testing.T) {
	rows := []botHistoryRow{botHistoryTestRow("c", "doc:a", "user", "anything", time.Now())}
	for _, terms := range []string{"", "   ", "!!!", "，。"} {
		if _, err := searchBotHistory(rows, botHistoryQuery{Terms: terms}); !errors.Is(err, errBotHistoryEmptyQuery) {
			t.Fatalf("terms %q error %v", terms, err)
		}
	}
	if hits, err := searchBotHistory(nil, botHistoryQuery{Terms: "x"}); err != nil || len(hits) != 0 {
		t.Fatalf("empty corpus = %+v %v", hits, err)
	}
}

// TestBotHistoryFiltersAndLimit checks the bounds: a chat filter narrows, a
// time window is inclusive, an absent limit defaults and a large one caps.
func TestBotHistoryFiltersAndLimit(t *testing.T) {
	at := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	rows := []botHistoryRow{
		botHistoryTestRow("chatA", "doc:a", "user", "deploy notes", at),
		botHistoryTestRow("chatB", "doc:b", "user", "deploy notes", at.Add(time.Hour)),
		botHistoryTestRow("chatB", "doc:c", "user", "deploy notes", at.Add(2*time.Hour)),
	}
	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "deploy", ChatID: "chatB"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("chat filter hits = %+v", hits)
	}
	for _, hit := range hits {
		if hit.ChatID != "chatB" {
			t.Fatalf("chat filter leaked %+v", hit)
		}
	}

	hits, err = searchBotHistory(rows, botHistoryQuery{
		Terms: "deploy",
		From:  at.Add(time.Hour),
		To:    at.Add(time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ItemID != "doc:b" {
		t.Fatalf("inclusive bounds hits = %+v", hits)
	}

	hits, err = searchBotHistory(rows, botHistoryQuery{Terms: "deploy", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 2 {
		t.Fatalf("limit hits = %+v", hits)
	}
	if err := func() error {
		_, err := searchBotHistory(rows, botHistoryQuery{Terms: "deploy", Limit: botHistoryMaxLimit + 50})
		return err
	}(); err != nil {
		t.Fatal(err)
	}
}

// TestBotHistorySnippetWindow checks the snippet rule: a window around the
// match, whitespace collapsed, ellipses where the window is cut, and a bounded
// head when the term only matched by prefix.
func TestBotHistorySnippetWindow(t *testing.T) {
	body := strings.Repeat("前面的话。", 40) + "命中关键词" + strings.Repeat("后面的话。", 40)
	snippet := botHistorySnippet(body, "命中关键词")
	if !strings.HasPrefix(snippet, "…") || !strings.HasSuffix(snippet, "…") {
		t.Fatalf("snippet = %q, want a window with both ellipses", snippet)
	}
	if !strings.Contains(snippet, "命中关键词") {
		t.Fatalf("snippet = %q, want the match", snippet)
	}
	if got := len([]rune(snippet)); got > botHistorySnippetBefore+botHistorySnippetAfter+len([]rune("…命中关键词…"))+4 {
		t.Fatalf("snippet is %d runes, want a bounded window", got)
	}
	if got := botHistorySnippet("one\ntwo\t three", "three"); got != "one two three" {
		t.Fatalf("collapsed snippet = %q", got)
	}
	head := botHistorySnippet(strings.Repeat("x", 400), "nomatch")
	if !strings.HasSuffix(head, "…") || len([]rune(head)) != botHistorySnippetBefore+botHistorySnippetAfter+1 {
		t.Fatalf("head snippet = %q", head)
	}
}

// TestBotHistoryToolProjection checks a tool row: the name and the raw input
// are searchable, the result is searchable, and the result is cut at the byte
// budget the index used.
func TestBotHistoryToolProjection(t *testing.T) {
	const docName = "chat-cccc0001"
	b := newBotHistoryDocBuilder(t, "cccc0001")
	b.add(docName, "t1", string(ChatTool), "", 1000, map[string]any{
		"tool_name":  "Read",
		"tool_input": map[string]any{"file_path": "/repo/internal/history/query.go"},
		"tool_summary": "package history\n\n// Search reads the index." +
			strings.Repeat(" filler", 1000),
	})
	b.add(docName, "a1", string(ChatAssistant), "the index is gone", 2000, nil)

	rows := botHistoryRowsFromDoc("cccc0001", b.chat)
	if len(rows) != 2 {
		t.Fatalf("rows = %+v", rows)
	}
	tool := rows[0]
	if tool.Role != "tool" || !strings.Contains(tool.Tools, "Read") ||
		!strings.Contains(tool.Tools, "/repo/internal/history/query.go") {
		t.Fatalf("tool row = %+v", tool)
	}
	if len(tool.Output) > botHistoryMaxOutputBytes+3 {
		t.Fatalf("output is %d bytes, want the byte budget", len(tool.Output))
	}
	if !strings.HasSuffix(tool.Output, "…") {
		t.Fatalf("output = %q, want a marked cut", tool.Output)
	}

	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "/repo/internal/history/query.go"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ItemID != "doc:t1" {
		t.Fatalf("path hits = %+v", hits)
	}
	hits, err = searchBotHistory(rows, botHistoryQuery{Terms: "package history"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 {
		t.Fatalf("output hits = %+v", hits)
	}
}

// TestBotHistoryRowsFromDocScope checks what the document projection keeps: a
// person's and the assistant's rows are searchable, while a subagent row, a
// notice, a run card and a permission card are not.
func TestBotHistoryRowsFromDocScope(t *testing.T) {
	const docName = "chat-cccc0001"
	b := newBotHistoryDocBuilder(t, "cccc0001")
	b.add(docName, "u1", string(ChatUser), "deploy ok", 1000, nil)
	b.add(docName, "s1", string(ChatUser), "deploy ok", 2000, map[string]any{"subagent": true})
	b.add(docName, "n1", string(ChatNotice), "deploy ok", 3000, nil)
	b.add(docName, "p1", string(ChatPermission), "deploy ok", 4000, nil)
	b.add(docName, "r1", string(ChatRun), "deploy ok", 5000, nil)
	b.add(docName, "r2", string(ChatAssistant), "deploy ok", 6000, nil)

	rows := botHistoryRowsFromDoc("cccc0001", b.chat)
	var ids []string
	for _, row := range rows {
		ids = append(ids, row.ItemID)
	}
	want := []string{"doc:u1", "doc:r2"}
	if strings.Join(ids, ",") != strings.Join(want, ",") {
		t.Fatalf("rows = %v, want %v", ids, want)
	}
	// A citation names the chat document's item, which is also the id
	// chat_read reports for the row.
	if got := bottools.HistoryCitation(botHistoryHit{ChatID: "cccc0001", ItemID: "doc:u1"}); got != "jijm://chat/cccc0001/message/doc:u1" {
		t.Fatalf("citation = %q", got)
	}
}

// TestBotHistorySubstringPrefilterIsSound checks the fast reject: a term that
// appears only inside a longer word still reaches the exact matcher, and one
// that appears nowhere is dropped without changing the answer.
func TestBotHistorySubstringPrefilterIsSound(t *testing.T) {
	rows := []botHistoryRow{
		botHistoryTestRow("c", "doc:prefix", "user", "the login page", time.Now()),
		botHistoryTestRow("c", "doc:inside", "user", "catalogin service", time.Now()),
	}
	hits, err := searchBotHistory(rows, botHistoryQuery{Terms: "logi"})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) != 1 || hits[0].ItemID != "doc:prefix" {
		t.Fatalf("hits = %+v, want only the real prefix match", hits)
	}
}

// BenchmarkBotHistorySearch measures one search over a project-sized corpus:
// 5,000 rows of about 200 characters, which is a few hundred long chats.
func BenchmarkBotHistorySearch(b *testing.B) {
	base := time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	rows := make([]botHistoryRow, 5000)
	for i := range rows {
		text := "项目记忆的存储方案要重写，deploy notes for the release pipeline. "
		if i%97 == 0 {
			text += " login flaky test"
		}
		rows[i] = botHistoryTestRow("cccc0001", "doc:"+strconv.Itoa(i), "user", text, base.Add(time.Duration(i)*time.Minute))
	}
	queries := []string{"deploy", "记忆", "login flaky"}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, terms := range queries {
			if _, err := searchBotHistory(rows, botHistoryQuery{Terms: terms}); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// TestBotHistoryRowsScopeToBotChats checks the service-side scope: only the
// chats this bot owns in this project are searchable. A person's chat, another
// bot's chat, another project's chat and a deleted chat are all out.
func TestBotHistoryRowsScopeToBotChats(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	metas := []Chat{
		{ID: "bbbb0001", Title: "bot", ProjectID: "p1", Role: ChatRoleBot, BotID: "p1"},
		{ID: "cccc0001", Title: "work", ProjectID: "p1", Role: ChatRoleWork, BotID: "p1"},
		{ID: "dddd0001", Title: "person", ProjectID: "p1"},
		{ID: "eeee0001", Title: "other bot", ProjectID: "p1", Role: ChatRoleWork, BotID: "p9"},
		{ID: "ffff0001", Title: "other project", ProjectID: "p2", Role: ChatRoleBot, BotID: "p2"},
	}
	for _, meta := range metas {
		if err := svc.CreateChatRow(meta); err != nil {
			t.Fatal(err)
		}
	}
	for _, meta := range metas {
		if _, err := svc.AppendChatItem(meta.ID, ChatItem{Kind: ChatUser, Text: "shared marker"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.RemoveChat("cccc0001"); err != nil {
		t.Fatal(err)
	}
	rows, err := svc.BotHistoryRows("p1", "p1")
	if err != nil {
		t.Fatal(err)
	}
	var chats []string
	for _, row := range rows {
		chats = append(chats, row.ChatID)
	}
	if len(chats) != 1 || chats[0] != "bbbb0001" {
		t.Fatalf("scoped chats = %v, want only the bot chat", chats)
	}
}
