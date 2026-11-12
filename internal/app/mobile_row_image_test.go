package app

import (
	"bytes"
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/blobstore"
	"jijm/internal/remote"
)

// postedUI collects submit work so the test goroutine, standing in for the
// UI thread, runs it. A turn's sidecar goroutine posts callbacks; executing
// them inline would run UI-only state off-thread and race the test.
type postedUI chan func()

// useInlineChatBlobImages makes the document-picture resolver synchronous so
// a test can read the next frame's answer without sleeping. Production runs
// the store read on another goroutine and installs it through submit.
func useInlineChatBlobImages(t *testing.T, a *App) postedUI {
	t.Helper()
	posted := make(postedUI, 64)
	a.post = func(fn func()) { posted <- fn }
	old := runChatBlobImageLoad
	runChatBlobImageLoad = func(fn func()) { fn() }
	t.Cleanup(func() { runChatBlobImageLoad = old })
	return posted
}

// drain runs every callback posted so far on the test goroutine.
func (p postedUI) drain() {
	for {
		select {
		case fn := <-p:
			fn()
		default:
			return
		}
	}
}

// resolveChatRowImage asks for one row's picture exactly as messageImageThumb
// does. The first ask starts the background load; the next frame reads the
// installed cache.
func resolveChatRowImage(t *testing.T, a *App, posted postedUI, img *ChatImage) ui.ImageSource {
	t.Helper()
	if src := a.chatImageSource(img); src != nil {
		return src
	}
	posted.drain()
	return a.chatImageSource(img)
}

// chatImageWhileDraining calls ChatImage, which posts its row lookup to the
// UI thread and waits for the answer, while this goroutine runs the posted
// work.
func chatImageWhileDraining(t *testing.T, a *App, posted postedUI, chatID, itemID string, index int) (remote.ChatImageResult, error) {
	t.Helper()
	type reply struct {
		res remote.ChatImageResult
		err error
	}
	ch := make(chan reply, 1)
	go func() {
		res, err := a.ChatImage(chatID, itemID, index)
		ch <- reply{res: res, err: err}
	}()
	for {
		select {
		case fn := <-posted:
			fn()
		case got := <-ch:
			return got.res, got.err
		}
	}
}

// TestPhoneOnlinePictureRowResolves covers the live delivery path: a phone
// chat.send with no document id appends the row on the host, and the desktop
// bubble must draw the uploaded bytes. The row is shared with the turn, so it
// keeps Data, and the document write must also give it the blob address the
// view resolves after the UI-thread decode was removed.
func TestPhoneOnlinePictureRowResolves(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := useInlineChatBlobImages(t, a)
	c.orch = &fakeOrch{turns: make(chan string, 1)}

	data := pngBytes(t)
	if err := a.Send(c.meta.ID, "from the phone", "", []remote.ChatImageUpload{{
		Name: "shot.png", MediaType: "image/png", Data: data,
	}}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || len(c.items[0].Images) != 1 {
		t.Fatalf("projected rows = %+v", c.items)
	}
	row := &c.items[0]
	img := &row.Images[0]
	if !bytes.Equal(img.Data, data) {
		t.Fatal("the turn lost the uploaded bytes")
	}
	if img.BlobID == "" {
		t.Fatalf("the live row carries no content address: %+v", img)
	}
	stored, err := svc.Blob(img.BlobID)
	if err != nil || !bytes.Equal(stored, data) {
		t.Fatalf("Blob(%s) = %d bytes, %v; want the uploaded bytes", img.BlobID, len(stored), err)
	}
	src := resolveChatRowImage(t, a, posted, img)
	if src == nil {
		t.Fatal("the desktop bubble cannot draw the phone's picture")
	}
	if w, h := ui.ImageSize(src); w != 4 || h != 3 {
		t.Fatalf("picture size = %vx%v, want 4x3", w, h)
	}
	// The phone fetches the picture back under the document id it received on
	// the wire, not the host's in-process row id.
	if row.DocID == "" {
		t.Fatal("the projected row has no document id")
	}
	got, err := chatImageWhileDraining(t, a, posted, c.meta.ID, row.DocID, 0)
	if err != nil || !bytes.Equal(got.Data, data) {
		t.Fatalf("chat.image(%s) = %d bytes, %v; want the upload", row.DocID, len(got.Data), err)
	}
}

// TestPhonePictureRowSurvivesRestart covers history restore: the document
// keeps only the content address, and the desktop must resolve the picture
// from the blob store after the process comes back.
func TestPhonePictureRowSurvivesRestart(t *testing.T) {
	a, svc, c, dir := newChatDocsHarness(t)
	c.orch = &fakeOrch{turns: make(chan string, 1)}

	data := pngBytes(t)
	if err := a.Send(c.meta.ID, "a picture", "", []remote.ChatImageUpload{{
		Name: "shot.png", MediaType: "image/png", Data: data,
	}}); err != nil {
		t.Fatalf("Send: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	items := loadChatDocItems(t, reopened, c.meta.ID)
	if len(items) != 1 || len(items[0].Images) != 1 {
		t.Fatalf("restored rows = %+v", items)
	}
	img := &items[0].Images[0]
	if !img.Placeholder || img.BlobID != blobstore.ID(data) {
		t.Fatalf("restored image = %+v, want a placeholder for %s",
			img, blobstore.ID(data))
	}

	a2 := New("")
	a2.localDocs = reopened
	a2.chats = []*chatState{{meta: Chat{ID: c.meta.ID}}}
	a2.activeChatID = c.meta.ID
	a2.chats[0].items = items
	posted2 := useInlineChatBlobImages(t, a2)
	src := resolveChatRowImage(t, a2, posted2, img)
	if src == nil {
		t.Fatal("the restored row never resolves its picture")
	}
	if w, h := ui.ImageSize(src); w != 4 || h != 3 {
		t.Fatalf("picture size = %vx%v, want 4x3", w, h)
	}
	// A phone that outlived the host asks for the picture by document id.
	got, err := chatImageWhileDraining(t, a2, posted2, c.meta.ID, items[0].DocID, 0)
	if err != nil || !bytes.Equal(got.Data, data) {
		t.Fatalf("chat.image(%s) after restart = %d bytes, %v; want the upload",
			items[0].DocID, len(got.Data), err)
	}
}

// TestPhoneQueuedPictureFlushResolves covers the offline path: the row arrives
// through document sync as a placeholder with a content address, the desktop
// frame records the miss, and the reconnect's chat.send carries the bytes.
// Storing them must clear the miss so the visible row repaints from the blob
// store instead of keeping the muted icon.
func TestPhoneQueuedPictureFlushResolves(t *testing.T) {
	a, svc, c, _ := newChatDocsHarness(t)
	posted := useInlineChatBlobImages(t, a)
	a.installChatBlobImageHook()
	c.orch = &fakeOrch{turns: make(chan string, 1)}
	writeLocalChats(t, svc, []Chat{c.meta})

	phone := mustOpenLocalDocs(t, t.TempDir())
	writeLocalChats(t, phone, []Chat{c.meta})
	const phoneID = "0123456789abcdef"
	data := pngBytes(t)
	if _, err := phone.AppendChatItem(c.meta.ID, ChatItem{
		DocID: phoneID, Kind: ChatUser, Text: "offline picture",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: data}},
	}); err != nil {
		t.Fatalf("phone AppendChatItem: %v", err)
	}
	// Document sync carries the row and its content address, not the bytes.
	syncPhoneChat(t, svc, phone, c.meta.ID)
	blobID := blobstore.ID(data)
	if svc.hasBlob(blobID) {
		t.Fatal("setup: document sync carried the picture bytes")
	}
	c.items = loadChatDocItems(t, svc, c.meta.ID)
	if len(c.items) != 1 || len(c.items[0].Images) != 1 {
		t.Fatalf("restored rows = %+v", c.items)
	}
	img := &c.items[0].Images[0]
	if img.BlobID != blobID {
		t.Fatalf("restored image = %+v, want blob %s", img, blobID)
	}
	// The frame drawn before the flush asks for the picture and records the
	// miss, which is exactly what a person looking at the chat produces.
	if src := a.chatImageSource(img); src != nil {
		t.Fatalf("a picture with no stored bytes resolved: %+v", src)
	}
	posted.drain()
	if !a.chatBlobImageWaiting[blobID] {
		t.Fatal("the miss was not remembered as waiting")
	}

	uploads := []remote.ChatImageUpload{{
		Name: "shot.png", MediaType: "image/png", Data: data,
	}}
	if err := a.Send(c.meta.ID, "offline picture", phoneID, uploads); err != nil {
		t.Fatalf("Send after reconnect: %v", err)
	}
	posted.drain()
	if a.chatBlobImageWaiting[blobID] {
		t.Fatal("the bytes arrived but the waiting mark stayed; the row cannot repaint")
	}
	src := resolveChatRowImage(t, a, posted, img)
	if src == nil {
		t.Fatal("the queued row never resolves its picture after the flush")
	}
	if w, h := ui.ImageSize(src); w != 4 || h != 3 {
		t.Fatalf("picture size = %vx%v, want 4x3", w, h)
	}
	// The phone fetches the queued picture back from the document address.
	got, err := chatImageWhileDraining(t, a, posted, c.meta.ID, phoneID, 0)
	if err != nil || !bytes.Equal(got.Data, data) {
		t.Fatalf("chat.image = %d bytes, %v; want the upload", len(got.Data), err)
	}
}
