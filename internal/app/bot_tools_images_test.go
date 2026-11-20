package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"jijm/internal/claude"
)

// botImageSession records the turns and image blocks one bot tool call sends
// to a local work chat, and the tool answers it writes back.
type botImageSession struct {
	turns   chan string
	images  chan []claude.Image
	results chan botImageAnswer
}

type botImageAnswer struct {
	requestID int
	ok        bool
	payload   json.RawMessage
	errText   string
}

func newBotImageSession() *botImageSession {
	return &botImageSession{
		turns:   make(chan string, 4),
		images:  make(chan []claude.Image, 4),
		results: make(chan botImageAnswer, 4),
	}
}

func (s *botImageSession) Turn(_ context.Context, text string, images ...claude.Image) error {
	s.turns <- text
	s.images <- images
	return nil
}

func (*botImageSession) Interrupt(context.Context) error { return nil }
func (*botImageSession) SetModel(string, int) error      { return nil }
func (*botImageSession) Close() error                    { return nil }
func (*botImageSession) Events() <-chan claude.Message   { return nil }

func (s *botImageSession) BotResult(requestID int, ok bool, payload json.RawMessage, errText string) error {
	s.results <- botImageAnswer{requestID: requestID, ok: ok,
		payload: append(json.RawMessage(nil), payload...), errText: errText}
	return nil
}

// writeNoisePNG writes a picture whose random pixels barely compress, so a
// test can cross a byte budget without crossing a pixel budget.
func writeNoisePNG(t *testing.T, dir, name string, w, h int) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	rnd := rand.New(rand.NewSource(int64(w*h) + 1))
	if _, err := rnd.Read(img.Pix); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
	return path
}

func botToolImageBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestBotToolChatNewAttachesImagesToBrief checks that chat_new writes the
// pictures and the brief as one first message, in the caller's order, with
// blank entries and repeats dropped.
func TestBotToolChatNewAttachesImagesToBrief(t *testing.T) {
	f := newBotToolFixture(t)
	dir := t.TempDir()
	first := writeTestPNG(t, dir, "first.png", 2, 2)
	second := writeTestPNG(t, dir, "second.png", 3, 3)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatNew, botToolJSON(t, map[string]any{
		"title":  "看图修",
		"brief":  "按这两张图修",
		"images": []string{first, "", second, first},
	}))
	if err != nil {
		t.Fatal(err)
	}
	created := raw.(botToolChatNewResult)
	c := f.app.chatByID(created.ChatID)
	if c == nil {
		t.Fatalf("chat %q not installed", created.ChatID)
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "按这两张图修" {
		t.Fatalf("brief row %+v", c.items)
	}
	images := c.items[0].Images
	if len(images) != 2 {
		t.Fatalf("image count %d, want 2: %+v", len(images), images)
	}
	for i, path := range []string{first, second} {
		want := botToolImageBytes(t, path)
		if !bytes.Equal(images[i].Data, want) {
			t.Fatalf("image %d bytes differ from %s", i, path)
		}
		if images[i].MediaType != "image/png" {
			t.Fatalf("image %d media type %q", i, images[i].MediaType)
		}
		if images[i].Name != filepath.Base(path) {
			t.Fatalf("image %d name %q", i, images[i].Name)
		}
		if images[i].Source == nil {
			t.Fatalf("image %d has no decoded source", i)
		}
	}
}

// TestBotToolChatSendAttachesImagesToInstruction checks that chat_send writes
// the pictures and the text as one appended row and hands the same blocks to
// the chat's sidecar.
func TestBotToolChatSendAttachesImagesToInstruction(t *testing.T) {
	f := newBotToolFixture(t)
	session := newBotImageSession()
	f.work.orch = session
	path := writeTestPNG(t, t.TempDir(), "shot.png", 4, 3)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatSend, botToolJSON(t, map[string]any{
		"chat_id": f.work.meta.ID,
		"text":    "按截图改",
		"images":  []string{path},
	}))
	if err != nil {
		t.Fatal(err)
	}
	sent := raw.(botToolChatSendResult)
	if !sent.Sent || sent.ChatID != f.work.meta.ID {
		t.Fatalf("result %+v", sent)
	}
	if len(f.work.items) != 1 {
		t.Fatalf("rows %+v", f.work.items)
	}
	item := f.work.items[0]
	if item.Kind != ChatUser || item.Text != "按截图改" {
		t.Fatalf("instruction row %+v", item)
	}
	want := botToolImageBytes(t, path)
	if len(item.Images) != 1 || !bytes.Equal(item.Images[0].Data, want) ||
		item.Images[0].MediaType != "image/png" {
		t.Fatalf("instruction images %+v", item.Images)
	}

	select {
	case blocks := <-session.images:
		if len(blocks) != 1 || !bytes.Equal(blocks[0].Data, want) || blocks[0].MediaType != "image/png" {
			t.Fatalf("sidecar image blocks %+v", blocks)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the turn never reached the chat's sidecar")
	}
}

// TestBotRequestReadsImagesOffTheUIThread checks the dispatch: an image-
// carrying call does its file I/O before it lands on the UI thread, and a
// duplicate frame for the same request does not run the call twice.
func TestBotRequestReadsImagesOffTheUIThread(t *testing.T) {
	f := newBotToolFixture(t)
	session := newBotImageSession()
	f.bot.orch = session
	path := writeTestPNG(t, t.TempDir(), "shot.png", 2, 2)
	frame := claude.Message{Type: "bot_request", RequestID: 17, Op: BotOpChatNew,
		Args: botToolJSON(t, map[string]any{
			"title":  "看截图",
			"brief":  "按截图改",
			"images": []string{path},
		})}

	before := len(f.app.chats)
	f.app.onBotRequest(f.bot, frame)
	if len(f.app.chats) != before {
		t.Fatal("the call ran before its images were read")
	}
	// The same request again while the first is in flight is a duplicate,
	// not a second chat.
	f.app.onBotRequest(f.bot, frame)
	waitPost(t, f.posted)
	// Creating the chat and sending its brief legally post further UI
	// callbacks (a save, an orchestrator start). Drain them: their presence
	// is not evidence that the duplicate frame ran.
	drainPosts(t, f.posted)

	select {
	case answer := <-session.results:
		if answer.requestID != 17 || !answer.ok || answer.errText != "" {
			t.Fatalf("answer %+v", answer)
		}
		var created botToolChatNewResult
		if err := json.Unmarshal(answer.payload, &created); err != nil {
			t.Fatal(err)
		}
		if c := f.app.chatByID(created.ChatID); c == nil || len(c.items) != 1 ||
			len(c.items[0].Images) != 1 {
			t.Fatalf("created chat %+v", c)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the image-carrying request was never answered")
	}
	// The direct effects prove the duplicate was skipped before dispatch:
	// one chat was created and request 17 was answered exactly once.
	if got := len(f.app.chats); got != before+1 {
		t.Fatalf("chats %d, want %d: the duplicate frame ran the call again", got, before+1)
	}
	select {
	case extra := <-session.results:
		t.Fatalf("the duplicate frame was answered: %+v", extra)
	case <-time.After(100 * time.Millisecond):
	}
}

// TestBotToolImagesReachRemoteChatDocuments checks a chat bound to another
// host: both tools write the picture into the chat document as a blob and do
// not run anything on this machine.
func TestBotToolImagesReachRemoteChatDocuments(t *testing.T) {
	f := newBotToolFixture(t)
	svc := mustOpenLocalDocs(t, filepath.Join(t.TempDir(), "docs"))
	f.app.localDocs = svc
	const remoteHost = "remotehost01"
	writeTestProjects(t, svc, []Project{{ID: "p1", Name: "Project One",
		Path: "/srv/p1", HostID: remoteHost}})
	dir := t.TempDir()
	first := writeTestPNG(t, dir, "brief.png", 2, 2)
	second := writeTestPNG(t, dir, "extra.png", 3, 1)

	raw, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatNew, botToolJSON(t, map[string]any{
		"title": "远端的活", "brief": "看第一张图", "images": []string{first},
	}))
	if err != nil {
		t.Fatal(err)
	}
	created := raw.(botToolChatNewResult)
	c := f.app.chatByID(created.ChatID)
	if c == nil || c.meta.HostID != remoteHost || !f.app.chatIsRemote(c) {
		t.Fatalf("remote chat meta %+v", c.meta)
	}
	items, err := svc.LoadChatItems(created.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || len(items[0].Images) != 1 {
		t.Fatalf("document rows %+v", items)
	}
	if items[0].Images[0].BlobID == "" || items[0].Images[0].MediaType != "image/png" {
		t.Fatalf("document image %+v", items[0].Images[0])
	}
	blob, err := svc.Blob(items[0].Images[0].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(blob, botToolImageBytes(t, first)) {
		t.Fatal("the document blob is not the brief's picture")
	}

	raw, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatSend, botToolJSON(t, map[string]any{
		"chat_id": created.ChatID, "text": "再看第二张", "images": []string{second},
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := raw.(botToolChatSendResult); !got.Sent {
		t.Fatalf("send result %+v", got)
	}
	items, err = svc.LoadChatItems(created.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 2 {
		t.Fatalf("document rows after send %+v", items)
	}
	last := items[1]
	if last.Kind != ChatUser || last.Text != "再看第二张" || len(last.Images) != 1 {
		t.Fatalf("appended document row %+v", last)
	}
	blob, err = svc.Blob(last.Images[0].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(blob, botToolImageBytes(t, second)) {
		t.Fatal("the appended blob is not the instruction's picture")
	}
}

// TestBotToolImagesAreRefusedBeforeAnyAction checks the image rule is a
// whole-call refusal: a bad path never creates a chat and never appends a
// turn.
func TestBotToolImagesAreRefusedBeforeAnyAction(t *testing.T) {
	f := newBotToolFixture(t)
	session := newBotImageSession()
	f.work.orch = session
	dir := t.TempDir()
	tiny := func(i int) string {
		return writeTestPNG(t, dir, "tiny"+string(rune('a'+i))+".png", 1, 1)
	}
	nine := make([]string, 0, 9)
	for i := 0; i < 9; i++ {
		nine = append(nine, tiny(i))
	}
	txt := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(txt, []byte("not a picture"), 0o644); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.png")
	if err := os.WriteFile(big, make([]byte, maxImageBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	// Three pictures near 4 MB each stay under the per-image bound and
	// cross the total bound together.
	totalOne := writeNoisePNG(t, dir, "noise1.png", 1000, 1000)
	totalTwo := writeNoisePNG(t, dir, "noise2.png", 1000, 1000)
	totalThree := writeNoisePNG(t, dir, "noise3.png", 1000, 1000)

	cases := []struct {
		name   string
		images []string
		want   string
	}{
		{"relative path", []string{"relative.png"}, "absolute path"},
		{"missing file", []string{filepath.Join(dir, "missing.png")}, "cannot be read"},
		{"directory", []string{t.TempDir()}, "is a directory"},
		{"not an image", []string{txt}, "not a supported image"},
		{"over five megabytes", []string{big}, "5 MB"},
		{"over the total budget", []string{totalOne, totalTwo, totalThree}, "10 MB"},
		{"too many pictures", nine, "at most 8"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatsBefore := len(f.app.chats)
			itemsBefore := len(f.work.items)
			_, err := f.app.handleBotTool(f.bot.meta.ID, BotOpChatNew, botToolJSON(t, map[string]any{
				"title": "不该创建", "brief": "不该发", "images": tc.images,
			}))
			if !errors.Is(err, ErrBotToolPolicy) {
				t.Fatalf("chat_new error %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("chat_new error %q does not name %q", err.Error(), tc.want)
			}
			if len(f.app.chats) != chatsBefore {
				t.Fatal("chat_new created a chat despite the refused images")
			}

			_, err = f.app.handleBotTool(f.bot.meta.ID, BotOpChatSend, botToolJSON(t, map[string]any{
				"chat_id": f.work.meta.ID, "text": "不该发", "images": tc.images,
			}))
			if !errors.Is(err, ErrBotToolPolicy) {
				t.Fatalf("chat_send error %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("chat_send error %q does not name %q", err.Error(), tc.want)
			}
			if len(f.work.items) != itemsBefore {
				t.Fatal("chat_send appended a row despite the refused images")
			}
			select {
			case turn := <-session.turns:
				t.Fatalf("chat_send started a turn despite the refused images: %q", turn)
			default:
			}
		})
	}
}

// TestParseBotToolImagePathsArePure checks the cheap preflight rules: an
// optional list is trimmed, blanks and repeats drop out in order, and the
// count bound is refused before any file is touched.
func TestParseBotToolImagePathsArePure(t *testing.T) {
	paths, err := botToolImagePaths(BotOpChatSend, json.RawMessage(
		`{"chat_id":"c1","text":"x","images":[" /a.png ","","/b.png","/a.png"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) != 2 || paths[0] != "/a.png" || paths[1] != "/b.png" {
		t.Fatalf("paths %v", paths)
	}
	if paths, err := botToolImagePaths(BotOpProjectBoard, json.RawMessage(`{"images":["/a.png"]}`)); err != nil || paths != nil {
		t.Fatalf("project_board paths %v error %v", paths, err)
	}
	tooMany := make([]string, 0, botToolMaxImages+1)
	for i := 0; i <= botToolMaxImages; i++ {
		tooMany = append(tooMany, "/x"+string(rune('0'+i))+".png")
	}
	if _, err := botToolImagePaths(BotOpChatNew, botToolJSON(t, map[string]any{
		"title": "t", "brief": "b", "images": tooMany,
	})); !errors.Is(err, ErrBotToolPolicy) {
		t.Fatalf("too many paths error %v", err)
	}
}
