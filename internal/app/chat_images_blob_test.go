package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"jijm/internal/blobstore"
)

// TestChatImageResolvesFromBlobStore covers a row restored from a chat
// document: the document carries only the content address, and the desktop
// decodes the store's bytes once, then serves the cache.
func TestChatImageResolvesFromBlobStore(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	data := pngBytes(t)
	chatID := "aaaaaaaa"
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		Kind: ChatUser, Text: "pic",
		Images: []ChatImage{{Name: "shot.png", MediaType: "image/png", Data: data}},
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	items, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}
	if len(items) != 1 || len(items[0].Images) != 1 {
		t.Fatalf("restored items = %+v", items)
	}
	img := items[0].Images[0]
	wantID := blobstore.ID(data)
	if !img.Placeholder || img.BlobID != wantID || img.Source != nil {
		t.Fatalf("restored image = %+v, want a placeholder for %s", img, wantID)
	}

	a := New("")
	a.localDocs = svc
	a.post = func(fn func()) { fn() }
	oldRun := runChatBlobImageLoad
	runChatBlobImageLoad = func(fn func()) { fn() }
	t.Cleanup(func() { runChatBlobImageLoad = oldRun })
	var decodes int
	oldDecode := decodePicture
	decodePicture = func(data []byte) (ui.ImageSource, error) {
		decodes++
		return oldDecode(data)
	}
	t.Cleanup(func() { decodePicture = oldDecode })

	if src := a.chatBlobImage(img.BlobID); src != nil {
		t.Fatalf("the first ask returned a source before the load landed: %+v", src)
	}
	src := a.chatBlobImage(img.BlobID)
	if src == nil {
		t.Fatal("the stored blob did not resolve")
	}
	if w, h := ui.ImageSize(src); w != 4 || h != 3 {
		t.Fatalf("decoded size = %vx%v, want 4x3", w, h)
	}
	for i := 0; i < 3; i++ {
		again := a.chatBlobImage(img.BlobID)
		if again == nil {
			t.Fatalf("ask %d lost the cached source", i+2)
		}
		if w, h := ui.ImageSize(again); w != 4 || h != 3 {
			t.Fatalf("cached size = %vx%v, want 4x3", w, h)
		}
	}
	if decodes != 1 {
		t.Fatalf("decoded %d times, want one cache fill", decodes)
	}
}

// TestChatImageMissingThenStored covers a blob that arrives after the first
// frame. The miss is remembered instead of reread every frame; the store
// hook retries it, and so does showing the chat again.
func TestChatImageMissingThenStored(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	data := pngBytes(t)
	blobID := blobstore.ID(data)

	a := New("")
	a.localDocs = svc
	a.post = func(fn func()) { fn() }
	var loads int
	oldRun := runChatBlobImageLoad
	runChatBlobImageLoad = func(fn func()) { loads++; fn() }
	t.Cleanup(func() { runChatBlobImageLoad = oldRun })
	a.installChatBlobImageHook()

	a.activeChatID = "chat-a"
	if src := a.chatBlobImage(blobID); src != nil {
		t.Fatalf("a missing blob resolved: %+v", src)
	}
	if loads != 1 {
		t.Fatalf("loads = %d, want one read", loads)
	}
	if !a.chatBlobImageWaiting[blobID] {
		t.Fatal("the missing blob was not remembered as waiting")
	}
	if src := a.chatBlobImage(blobID); src != nil {
		t.Fatalf("a waiting blob resolved: %+v", src)
	}
	if loads != 1 {
		t.Fatalf("a waiting blob was read again every frame: loads = %d", loads)
	}

	// Showing another chat and coming back retries once.
	a.activeChatID = "chat-b"
	if src := a.chatBlobImage(blobID); src != nil {
		t.Fatalf("a still-missing blob resolved: %+v", src)
	}
	if loads != 2 {
		t.Fatalf("loads = %d, want one retry after the chat was shown again", loads)
	}

	if _, err := svc.PutBlob(data); err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if a.chatBlobImageWaiting[blobID] {
		t.Fatal("the store hook left the waiting mark behind")
	}
	if src := a.chatBlobImage(blobID); src != nil {
		t.Fatalf("the first ask after the store hook returned a source: %+v", src)
	}
	if loads != 3 {
		t.Fatalf("loads = %d, want a retry after the blob landed", loads)
	}
	src := a.chatBlobImage(blobID)
	if src == nil {
		t.Fatal("the stored blob did not resolve after its store hook")
	}
	if w, h := ui.ImageSize(src); w != 4 || h != 3 {
		t.Fatalf("decoded size = %vx%v, want 4x3", w, h)
	}
}

// TestBlobStoredHookFiresOncePerNewBlob pins the store's Put semantics: bytes
// are content-addressed, so a repeated upload of the same bytes is a no-op
// and must not notify again. A different blob still does.
func TestBlobStoredHookFiresOncePerNewBlob(t *testing.T) {
	svc := mustOpenLocalDocs(t, t.TempDir())
	var got []string
	svc.SetBlobStoredHook(func(id string) {
		// The hook must run outside the service lock, so it may call back in.
		_ = svc.DeviceID()
		got = append(got, id)
	})

	data := pngBytes(t)
	wantID := blobstore.ID(data)
	id, err := svc.PutBlob(data)
	if err != nil {
		t.Fatalf("PutBlob: %v", err)
	}
	if id != wantID {
		t.Fatalf("PutBlob id = %s, want %s", id, wantID)
	}
	if len(got) != 1 || got[0] != wantID {
		t.Fatalf("hook ids = %v, want [%s]", got, wantID)
	}

	if _, err := svc.PutBlob(data); err != nil {
		t.Fatalf("second PutBlob: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("storing the same bytes fired the hook again: %v", got)
	}

	other := []byte("a different picture")
	otherID, err := svc.PutBlob(other)
	if err != nil {
		t.Fatalf("other PutBlob: %v", err)
	}
	if len(got) != 2 || got[1] != otherID {
		t.Fatalf("hook ids = %v, want a second entry for %s", got, otherID)
	}
}
