package history

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// chineseChat writes one chat whose text hides the interesting words in the
// middle of a sentence, the case FTS5's default tokenizer cannot handle.
func chineseChat(t *testing.T, ix *Index) {
	t.Helper()
	path := writeFile(t, "chinese.jsonl",
		userText(t, "u1", testClock(0),
			"这是很早以前的一段背景说明，用来把命中推到句子中间而不是开头。"+
				"我们记录了很多细节，包括发布节奏、测试覆盖和几个历史遗留的缺陷，这些都不重要。"+
				"今天讨论项目记忆的存储方案，结论是先用 SQLite 而不是向量库。"),
		assistantText(t, "a1", testClock(1),
			"同意，记忆的检索走全文索引就够，暂时不引入向量。"),
	)
	if _, err := ix.IngestChat(context.Background(), "chat-zh", path); err != nil {
		t.Fatalf("ingest Chinese chat: %v", err)
	}
}

func TestChineseMidSentence(t *testing.T) {
	ix := newIndex(t)
	chineseChat(t, ix)

	cases := []struct {
		query string
		want  int
	}{
		// Two-character words from the middle of a sentence; both are
		// invisible to unicode61 and too short for trigram.
		{"记忆", 2},
		{"存储", 1},
		{"结论", 1},
		{"检索", 1},
		// A four-character phrase and a single character.
		{"存储方案", 1},
		{"忆", 2},
		// Mixed Chinese and Latin terms must both match.
		{"SQLite 记忆", 1},
		// A pair that never appears together must not match.
		{"记忆库", 0},
		{"不存在的词", 0},
	}
	for _, c := range cases {
		hits := search(t, ix, Query{Terms: c.query})
		if len(hits) != c.want {
			t.Errorf("Search(%q) hits = %d, want %d: %+v", c.query, len(hits), c.want, hits)
		}
	}

	// The snippet must show the middle-of-sentence match with context.
	hits := search(t, ix, Query{Terms: "存储"})
	if len(hits) != 1 {
		t.Fatalf("存储 hits = %d, want 1", len(hits))
	}
	snippet := hits[0].Snippet
	if !strings.Contains(snippet, "存储") {
		t.Fatalf("snippet %q does not contain the match", snippet)
	}
	if !strings.Contains(snippet, "记忆") || !strings.Contains(snippet, "方案") {
		t.Fatalf("snippet %q lacks surrounding context", snippet)
	}
	if !strings.HasPrefix(snippet, "…") {
		t.Fatalf("snippet %q does not mark the elided beginning", snippet)
	}
}

func TestTimeAndChatFilters(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	chatA := writeFile(t, "a.jsonl",
		userText(t, "a1", testClock(0), "release checklist one"),
		userText(t, "a2", testClock(10), "release checklist two"),
		userText(t, "a3", testClock(20), "release checklist three"),
	)
	chatB := writeFile(t, "b.jsonl",
		userText(t, "b1", testClock(5), "release notes elsewhere"),
	)
	for _, src := range []Source{{"chat-a", chatA}, {"chat-b", chatB}} {
		if _, err := ix.IngestChat(ctx, src.ChatID, src.Path); err != nil {
			t.Fatalf("ingest %s: %v", src.ChatID, err)
		}
	}
	from := testTime.Add(5 * time.Minute)
	to := testTime.Add(10 * time.Minute)

	cases := []struct {
		name  string
		query Query
		want  int
	}{
		{"all", Query{Terms: "release"}, 4},
		{"from inclusive", Query{Terms: "release", From: to}, 2},
		{"to inclusive", Query{Terms: "release", To: to}, 3},
		{"range", Query{Terms: "release", From: from, To: to}, 2},
		{"chat only", Query{Terms: "release", ChatID: "chat-b"}, 1},
		{"chat and range", Query{Terms: "release", ChatID: "chat-a", From: to}, 2},
		{"chat no match", Query{Terms: "release", ChatID: "chat-b", From: to}, 0},
		{"limit", Query{Terms: "release", Limit: 2}, 2},
		{"other terms", Query{Terms: "checklist"}, 3},
		{"prefix", Query{Terms: "releas"}, 4},
		{"case folded", Query{Terms: "RELEASE"}, 4},
	}
	for _, c := range cases {
		hits := search(t, ix, c.query)
		if len(hits) != c.want {
			t.Errorf("%s: hits = %d, want %d", c.name, len(hits), c.want)
		}
		for _, hit := range hits {
			if c.query.ChatID != "" && hit.ChatID != c.query.ChatID {
				t.Errorf("%s: hit from chat %q, want %q", c.name, hit.ChatID, c.query.ChatID)
			}
			if !c.query.From.IsZero() && hit.Time.Before(c.query.From) {
				t.Errorf("%s: hit time %v before from %v", c.name, hit.Time, c.query.From)
			}
			if !c.query.To.IsZero() && hit.Time.After(c.query.To) {
				t.Errorf("%s: hit time %v after to %v", c.name, hit.Time, c.query.To)
			}
		}
	}

	// Results are best-first; with equal text the newer entry wins the tie.
	hits := search(t, ix, Query{Terms: "release", ChatID: "chat-a"})
	if len(hits) != 3 {
		t.Fatalf("chat-a hits = %d, want 3", len(hits))
	}
	if hits[0].EntryID != "a3" {
		t.Fatalf("first chat-a hit = %q, want newest (a3)", hits[0].EntryID)
	}
}

func TestCitations(t *testing.T) {
	ix := newIndex(t)
	chineseChat(t, ix)
	at := testTime

	hits := search(t, ix, Query{Terms: "存储"})
	if len(hits) != 1 {
		t.Fatalf("hits = %d, want 1", len(hits))
	}
	hit := hits[0]
	if hit.ChatID != "chat-zh" {
		t.Errorf("ChatID = %q, want chat-zh", hit.ChatID)
	}
	if hit.EntryID != "u1" {
		t.Errorf("EntryID = %q, want the transcript message id u1", hit.EntryID)
	}
	if !hit.Time.Equal(at) {
		t.Errorf("Time = %v, want %v", hit.Time, at)
	}
	if hit.Role != "user" {
		t.Errorf("Role = %q, want user", hit.Role)
	}
	if hit.Seq != 0 {
		t.Errorf("Seq = %d, want 0", hit.Seq)
	}
	target := hit.Citation.Target()
	if !strings.Contains(target, "chat-zh") || !strings.Contains(target, "u1") {
		t.Errorf("citation target %q does not name chat and message", target)
	}
	if !strings.HasPrefix(target, "jijm://chat/") {
		t.Errorf("citation target %q is not a jump-back link", target)
	}
}

func TestSearchEmptyQuery(t *testing.T) {
	ix := newIndex(t)
	chineseChat(t, ix)
	for _, q := range []string{"", "   ", "，。！", "-"} {
		if _, err := ix.Search(context.Background(), Query{Terms: q}); !errors.Is(err, ErrEmptyQuery) {
			t.Errorf("Search(%q) error = %v, want ErrEmptyQuery", q, err)
		}
	}
}

func TestSnippetCollapsesWhitespace(t *testing.T) {
	ctx := context.Background()
	ix := newIndex(t)
	path := writeFile(t, "multi.jsonl",
		assistantLine(t, "a1", testClock(0),
			fixtureBlock{Type: "text", Text: "before the match\n\nline two"},
			fixtureBlock{Type: "tool_use", ID: "t1", Name: "Bash",
				Input: map[string]any{"command": "grep needle file.txt"}},
		),
	)
	if _, err := ix.IngestChat(ctx, "chat-multi", path); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	hits := search(t, ix, Query{Terms: "needle"})
	if len(hits) != 1 {
		t.Fatalf("needle hits = %d, want 1", len(hits))
	}
	snippet := hits[0].Snippet
	if strings.Contains(snippet, "\n") {
		t.Fatalf("snippet %q still contains a newline", snippet)
	}
	if !strings.Contains(snippet, "needle") {
		t.Fatalf("snippet %q does not contain the match", snippet)
	}
}
