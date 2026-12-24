package app

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"jijm/internal/blobstore"
)

// The lazy chat document layer (spec 2026-11-13-memory-lazy-docs-design.md 7).
// These tests read the service's private state under its lock, like the other
// document tests.

// loadedChatIDs lists the chat documents currently resident in the service.
func loadedChatIDs(svc *localDocsService) []string {
	return svc.LoadedChatIDs()
}

// lazyChatRow is one live workspace chat row bound to this device.
func lazyChatRow(id string) Chat {
	return Chat{ID: id, Title: "chat " + id, Created: 1762764000, Updated: 1762764000000}
}

// lazyPhoneDevice authors the rows a phone synced, so the executor may run
// them: a row this device authored is never a queued item.
const lazyPhoneDevice = "ffffffffffffffff"

// appendLazyPhoneItem writes one remote-authored user item into a chat
// document.
func appendLazyPhoneItem(t *testing.T, svc *localDocsService, chatID, itemID, text string) {
	t.Helper()
	err := svc.AppendChatOp(chatID, "item.add", chatItemAdd{
		ID: itemID, Kind: string(ChatUser), Author: lazyPhoneDevice,
		CreatedMS: time.Now().UnixMilli(),
	})
	if err != nil {
		t.Fatalf("append phone item %s: %v", itemID, err)
	}
	if text != "" {
		err = svc.AppendChatOp(chatID, "item.text", chatTextChunk{
			ID: itemID, Device: lazyPhoneDevice, Seq: 1, Text: text,
		})
		if err != nil {
			t.Fatalf("append phone text %s: %v", itemID, err)
		}
	}
}

// TestLazyChatDocsStayBounded covers design 5.2/5.4: opening the service
// keeps no chat document resident, and accessing more chats than the limit
// keeps only the most recently used ones.
func TestLazyChatDocsStayBounded(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ids := []string{"aaaaaaaa", "bbbbbbbb", "cccccccc", "dddddddd", "eeeeeeee"}
	for _, id := range ids {
		appendChatText(t, svc, id, id, ChatUser, "text "+id)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	if got := loadedChatIDs(reopened); len(got) != 0 {
		t.Fatalf("open loaded chat documents: %v", got)
	}
	for _, id := range ids {
		items, err := reopened.LoadChatItems(id)
		if err != nil {
			t.Fatalf("LoadChatItems(%s): %v", id, err)
		}
		if len(items) != 1 || items[0].Text != "text "+id {
			t.Fatalf("chat %s items = %+v", id, items)
		}
		if got := loadedChatIDs(reopened); len(got) > maxLoadedChatDocs {
			t.Fatalf("after %s %d chat documents are resident, want at most %d: %v",
				id, len(got), maxLoadedChatDocs, got)
		}
	}
	got := loadedChatIDs(reopened)
	if !reflect.DeepEqual(got, ids[len(ids)-maxLoadedChatDocs:]) {
		t.Fatalf("resident chat documents = %v, want the %d most recent %v",
			got, maxLoadedChatDocs, ids[len(ids)-maxLoadedChatDocs:])
	}
}

// TestActiveChatDocIsPinned covers design 5.4: the shown chat is never
// evicted, however many other documents are touched.
func TestActiveChatDocIsPinned(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	ids := []string{"aaaaaaaa", "bbbbbbbb", "cccccccc", "dddddddd", "eeeeeeee"}
	for _, id := range ids {
		appendChatText(t, svc, id, id, ChatUser, "text "+id)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}

	svc.SetActiveChatDoc(ids[0])
	for _, id := range ids {
		if _, err := svc.LoadChatItems(id); err != nil {
			t.Fatalf("LoadChatItems(%s): %v", id, err)
		}
	}
	pinned := svc.ChatDocLoaded(ids[0])
	if !pinned {
		t.Fatalf("the active chat %s was evicted: %v", ids[0], loadedChatIDs(svc))
	}

	// Moving the pin lets the old chat go and keeps the new one.
	svc.SetActiveChatDoc(ids[4])
	if _, err := svc.LoadChatItems(ids[1]); err != nil {
		t.Fatalf("LoadChatItems(%s): %v", ids[1], err)
	}
	activeLoaded := svc.ChatDocLoaded(ids[4])
	if !activeLoaded {
		t.Fatalf("the new active chat %s was evicted: %v", ids[4], loadedChatIDs(svc))
	}
	if got := loadedChatIDs(svc); len(got) > maxLoadedChatDocs {
		t.Fatalf("%d chat documents are resident, want at most %d: %v", len(got), maxLoadedChatDocs, got)
	}
}

// TestEvictedChatReadsAndWritesStayCorrect covers design 5.4 and the
// local-first invariant: a re-read after eviction sees the durable log, and a
// write through the reloaded document is readable again later.
func TestEvictedChatReadsAndWritesStayCorrect(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "aaaaaaaa"
	itemID, err := svc.AppendChatItem(chatID, ChatItem{DocID: "1111111111111111", Kind: ChatUser, Text: "kept"})
	if err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	before, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("LoadChatItems: %v", err)
	}

	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	for _, id := range []string{"bbbbbbbb", "cccccccc", "dddddddd"} {
		if _, err := svc.LoadChatItems(id); err != nil {
			t.Fatalf("LoadChatItems(%s): %v", id, err)
		}
	}
	loaded := svc.ChatDocLoaded(chatID)
	if loaded {
		t.Fatalf("chat %s was not evicted: %v", chatID, loadedChatIDs(svc))
	}

	after, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("re-read after eviction: %v", err)
	}
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("re-read items = %+v, want %+v", after, before)
	}
	if err := svc.SetChatItemText(chatID, itemID, "kept and changed"); err != nil {
		t.Fatalf("SetChatItemText: %v", err)
	}

	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	for _, id := range []string{"bbbbbbbb", "cccccccc", "dddddddd"} {
		if _, err := svc.LoadChatItems(id); err != nil {
			t.Fatalf("LoadChatItems(%s): %v", id, err)
		}
	}
	again, err := svc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("second re-read: %v", err)
	}
	if len(again) != 1 || again[0].Text != "kept and changed" {
		t.Fatalf("items after the evicted write = %+v", again)
	}
}

// TestStartupChatExecScanCoversEveryDocument covers design 5.3: the scan
// visits every chat document, recovers running items on this host, leaves
// another host's chat alone, and returns the chats the executor should pump.
func TestStartupChatExecScanCoversEveryDocument(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const (
		localChat  = "aaaaaaaa"
		remoteChat = "bbbbbbbb"
		plainChat  = "cccccccc"
	)
	writeLocalChats(t, svc, []Chat{
		lazyChatRow(localChat),
		{ID: remoteChat, Title: "remote", Created: 1762764000, Updated: 1762764000000,
			HostID: "9999999999999999"},
		lazyChatRow(plainChat),
	})
	appendLazyPhoneItem(t, svc, localChat, "1111111111111111", "crashed")
	appendLazyPhoneItem(t, svc, localChat, "2222222222222222", "waiting here")
	appendLazyPhoneItem(t, svc, remoteChat, "3333333333333333", "other host")
	appendLazyPhoneItem(t, svc, plainChat, "4444444444444444", "never queued")

	if err := svc.SetChatItemExec(localChat, "1111111111111111", "running", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set running: %v", err)
	}
	if err := svc.SetChatItemExec(localChat, "2222222222222222", "queued", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set queued: %v", err)
	}
	if err := svc.SetChatItemExec(remoteChat, "3333333333333333", "running", "9999999999999999", 1, ""); err != nil {
		t.Fatalf("set remote running: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	candidates, err := reopened.StartupChatExecScan()
	if err != nil {
		t.Fatalf("StartupChatExecScan: %v", err)
	}
	// plainChat's row carries no exec state: under the single sending
	// semantics it is history, not a stranded deposit, so the scan
	// does not return it.
	if want := []string{localChat}; !reflect.DeepEqual(candidates, want) {
		t.Fatalf("candidates = %v, want %v", candidates, want)
	}
	if state, _, _ := chatItemExecForTest(t, reopened, localChat, "1111111111111111"); state != "interrupted" {
		t.Fatalf("crashed item = %q, want interrupted", state)
	}
	if state, _, _ := chatItemExecForTest(t, reopened, localChat, "2222222222222222"); state != "queued" {
		t.Fatalf("queued item = %q, want queued", state)
	}
	if state, _, _ := chatItemExecForTest(t, reopened, remoteChat, "3333333333333333"); state != "running" {
		t.Fatalf("another host's running item = %q, want running", state)
	}

	// MarkRunningItemsInterrupted keeps its old contract: it recovers and
	// reports write errors.
	if err := reopened.SetChatItemExec(localChat, "1111111111111111", "running", reopened.DeviceID(), 2, ""); err != nil {
		t.Fatalf("set running again: %v", err)
	}
	if err := reopened.MarkRunningItemsInterrupted(); err != nil {
		t.Fatalf("MarkRunningItemsInterrupted: %v", err)
	}
	if state, _, _ := chatItemExecForTest(t, reopened, localChat, "1111111111111111"); state != "interrupted" {
		t.Fatalf("item after MarkRunningItemsInterrupted = %q, want interrupted", state)
	}
}

// TestStartupChatExecScanReturnsEmptySlice covers the contract that a scan
// with no runnable item reports an empty, non-nil candidate slice.
func TestStartupChatExecScanReturnsEmptySlice(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	candidates, err := svc.StartupChatExecScan()
	if err != nil {
		t.Fatalf("StartupChatExecScan: %v", err)
	}
	if candidates == nil || len(candidates) != 0 {
		t.Fatalf("candidates = %#v, want an empty non-nil slice", candidates)
	}
}

// TestStartupChatExecScanReportsCorruptChat covers design 5.3 and 7.6: one
// corrupt document is reported through LoadWarning, and the remaining
// documents are still scanned.
func TestStartupChatExecScanReportsCorruptChat(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const healthyChat = "aaaaaaaa"
	writeLocalChats(t, svc, []Chat{lazyChatRow(healthyChat)})
	appendLazyPhoneItem(t, svc, healthyChat, "1111111111111111", "crashed")
	if err := svc.SetChatItemExec(healthyChat, "1111111111111111", "running", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set running: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "chat-bbbbbbbb.snapshot.json"), []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	if reopened.LoadWarning() != nil {
		t.Fatalf("open reported a load warning before the scan: %v", reopened.LoadWarning())
	}
	if _, err := reopened.StartupChatExecScan(); err != nil {
		t.Fatalf("StartupChatExecScan: %v", err)
	}
	if reopened.LoadWarning() == nil {
		t.Fatal("the corrupt chat document was not reported")
	}
	if state, _, _ := chatItemExecForTest(t, reopened, healthyChat, "1111111111111111"); state != "interrupted" {
		t.Fatalf("healthy chat item = %q, want interrupted", state)
	}
	if _, err := reopened.LoadChatItems("bbbbbbbb"); err == nil {
		t.Fatal("the corrupt chat loaded as an empty document")
	}
}

// TestBlobWaitersSurviveEviction covers design 5.5: the waiting index still
// names an evicted chat, and leaving waiting_blob removes it.
func TestBlobWaitersSurviveEviction(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	const chatID = "aaaaaaaa"
	const itemID = "1111111111111111"
	picture := []byte("waiting picture bytes")
	if _, err := svc.AppendChatItem(chatID, ChatItem{
		DocID: itemID, Kind: ChatUser, Text: "picture",
		Images: []ChatImage{{Name: "p.png", MediaType: "image/png", Data: picture}},
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.SetChatItemExec(chatID, itemID, "waiting_blob", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set waiting_blob: %v", err)
	}
	blobID := blobstore.ID(picture)
	if got := svc.ChatsReferencingBlob(blobID); !reflect.DeepEqual(got, []string{chatID}) {
		t.Fatalf("ChatsReferencingBlob = %v, want %v", got, []string{chatID})
	}

	if err := svc.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	for _, id := range []string{"bbbbbbbb", "cccccccc", "dddddddd"} {
		if _, err := svc.LoadChatItems(id); err != nil {
			t.Fatalf("LoadChatItems(%s): %v", id, err)
		}
	}
	loaded := svc.ChatDocLoaded(chatID)
	if loaded {
		t.Fatalf("chat %s was not evicted: %v", chatID, loadedChatIDs(svc))
	}
	if got := svc.ChatsReferencingBlob(blobID); !reflect.DeepEqual(got, []string{chatID}) {
		t.Fatalf("ChatsReferencingBlob after eviction = %v, want %v", got, []string{chatID})
	}

	if err := svc.SetChatItemExec(chatID, itemID, "done", svc.DeviceID(), 1, ""); err != nil {
		t.Fatalf("set done: %v", err)
	}
	if got := svc.ChatsReferencingBlob(blobID); len(got) != 0 {
		t.Fatalf("ChatsReferencingBlob after done = %v, want none", got)
	}
}

// TestReleaseChatImageCaches covers design 6: a chat switch frees both
// decoded caches, keeps the failure throttle, and a load started before the
// switch cannot install its result.
func TestReleaseChatImageCaches(t *testing.T) {
	if chatImageCacheMaxBytes != 128<<20 {
		t.Fatalf("chatImageCacheMaxBytes = %d, want 128 MiB", chatImageCacheMaxBytes)
	}
	if chatBlobImageCacheMaxBytes != 32<<20 {
		t.Fatalf("chatBlobImageCacheMaxBytes = %d, want 32 MiB", chatBlobImageCacheMaxBytes)
	}

	a := New("")
	a.chatImageCache = map[string]chatImageEntry{"a.png": {bytes: 10}}
	a.chatImageOrder = []string{"a.png"}
	a.chatImageBytes = 10
	a.chatImageLoading = map[string]bool{"b.png": true}
	a.chatBlobImages = map[string]chatBlobImageEntry{"blob": {bytes: 20}}
	a.chatBlobImageOrder = []string{"blob"}
	a.chatBlobImageBytes = 20
	a.chatBlobImageLoading = map[string]bool{"other": true}
	a.chatBlobImageWaiting = map[string]bool{"missing": true}
	a.chatBlobImageFailed = map[string]bool{"broken": true}
	imageGen, blobGen := a.chatImageGen, a.chatBlobImageGen

	a.releaseChatImageCaches()

	if len(a.chatImageCache) != 0 || len(a.chatImageOrder) != 0 || a.chatImageBytes != 0 || len(a.chatImageLoading) != 0 {
		t.Fatalf("local cache survived the release: cache=%v order=%v bytes=%d loading=%v",
			a.chatImageCache, a.chatImageOrder, a.chatImageBytes, a.chatImageLoading)
	}
	if len(a.chatBlobImages) != 0 || len(a.chatBlobImageOrder) != 0 || a.chatBlobImageBytes != 0 ||
		len(a.chatBlobImageLoading) != 0 || len(a.chatBlobImageWaiting) != 0 {
		t.Fatalf("blob cache survived the release: cache=%v order=%v bytes=%d loading=%v waiting=%v",
			a.chatBlobImages, a.chatBlobImageOrder, a.chatBlobImageBytes,
			a.chatBlobImageLoading, a.chatBlobImageWaiting)
	}
	if !a.chatBlobImageFailed["broken"] {
		t.Fatal("the failure throttle was cleared by the release")
	}
	if a.chatImageGen == imageGen || a.chatBlobImageGen == blobGen {
		t.Fatalf("generations did not move: image %d->%d blob %d->%d",
			imageGen, a.chatImageGen, blobGen, a.chatBlobImageGen)
	}

	// A decode started before the release must not refill the cache.
	a.installChatImageLoad("a.png", imageGen, chatImageEntry{bytes: 10})
	if _, ok := a.chatImageCache["a.png"]; ok {
		t.Fatal("a stale decode installed after the release")
	}
	a.installChatImageLoad("a.png", a.chatImageGen, chatImageEntry{bytes: 10})
	if entry, ok := a.chatImageCache["a.png"]; !ok || entry.bytes != 10 {
		t.Fatalf("a current decode did not install: %+v", a.chatImageCache)
	}
}

// TestSwitchChatReleasesImageCaches covers design 6.5: switching the shown
// chat releases the caches, while re-showing the same chat does not.
func TestSwitchChatReleasesImageCaches(t *testing.T) {
	dir := t.TempDir()
	svc := mustOpenLocalDocs(t, dir)
	a := New("")
	a.localDocs = svc
	first := &chatState{meta: Chat{ID: "aaaaaaaa"}}
	second := &chatState{meta: Chat{ID: "bbbbbbbb"}}
	a.chats = []*chatState{first, second}
	a.activeChatID = first.meta.ID

	a.loadActiveMirror(second)
	if len(a.chatImageCache) != 0 || len(a.chatBlobImages) != 0 {
		t.Fatalf("switching left caches behind: %v %v", a.chatImageCache, a.chatBlobImages)
	}
	gen := a.chatImageGen
	a.chatImageCache["c.png"] = chatImageEntry{bytes: 1}
	a.loadActiveMirror(second)
	if _, ok := a.chatImageCache["c.png"]; !ok || a.chatImageGen != gen {
		t.Fatal("re-showing the same chat released the caches")
	}
}
