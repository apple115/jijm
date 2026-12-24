package app

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/remote"
)

// TestMobileQueuedImageBlobReachesPairedHost is the phone-blobs end-to-end:
// a message with an in-memory picture is queued offline-style into the
// phone document library (the blob bytes land in the local blob store and
// the row carries the blob reference), and after a sync session against
// the real paired server the host library holds the same blob id with the
// same bytes.
func TestMobileQueuedImageBlobReachesPairedHost(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	hostID := hostSvc.DeviceID()
	const (
		projectID = "aa11bb22"
		chatID    = "5a6d2c91"
	)
	writeLocalProjects(t, hostSvc, []Project{{
		ID: projectID, Name: "blob-proj", Path: "/tmp/blob-proj", HostID: hostID, Created: 1762764000,
	}})
	writeLocalChats(t, hostSvc, []Chat{{
		ID: chatID, Title: "blob chat", ProjectID: projectID, HostID: hostID,
		Created: 1762764001, Updated: 1762764001000,
	}})
	if _, err := hostSvc.AppendChatItem(chatID, ChatItem{
		DocID: "1111111111111111", Kind: ChatUser, Text: "seed",
		Time: time.UnixMilli(1762764002000),
	}); err != nil {
		t.Fatalf("seed AppendChatItem: %v", err)
	}
	flushLocalDocs(t, hostSvc)

	device, err := remote.NewDevice("phone blob test")
	if err != nil {
		t.Fatalf("NewDevice: %v", err)
	}
	srv, _, certPEM := startRemoteHostTestServerAt(t, hostSvc, device, "127.0.0.1:0")
	defer srv.Stop()
	uri := remoteHostURIForServer(t, srv, certPEM, hostSvc, device)

	a, loop := startMobileTestApp(t, filepath.Join(t.TempDir(), "gui-cache"))
	loop.do(t, func() { a.HandleIncomingPairingURL(uri) })
	var pairErr string
	loop.do(t, func() { pairErr = a.mobileUI.pairErr })
	if pairErr != "" {
		t.Fatalf("HandleIncomingPairingURL: %s", pairErr)
	}
	waitFor(t, "the phone sync session to finish", 15*time.Second, func() bool {
		state := a.remoteHosts.stateFor(hostID)
		return state.Connected && !state.LastSync.IsZero()
	})
	var c *chatState
	waitFor(t, "the synced chat to appear on the phone", 10*time.Second, func() bool {
		var ok bool
		loop.do(t, func() {
			if loaded := a.chatByID(chatID); loaded != nil {
				c = loaded
				a.activeChatID = c.meta.ID
				ok = true
			}
		})
		return ok
	})
	if c.meta.HostID != hostID {
		t.Fatalf("phone chat HostID = %q, want synced binding %q", c.meta.HostID, hostID)
	}

	// Queue a picture message into the phone library: the row must carry a
	// blob reference and the bytes must be readable back locally.
	png := []byte("\x89PNG\r\n\x1a\nmobile-blob-e2e-bytes")
	loop.do(t, func() {
		a.sendRemoteTurn(c, "with a picture", []ChatImage{{
			Name: "shot.png", MediaType: "image/png", Data: png,
		}}, nil)
	})
	items, err := a.localDocs.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("phone LoadChatItems: %v", err)
	}
	var blobID string
	for _, item := range items {
		if item.Text == "with a picture" && len(item.Images) > 0 {
			blobID = item.Images[0].BlobID
		}
	}
	if blobID == "" {
		t.Fatalf("queued phone row carries no blob reference: %+v", items)
	}
	got, total, ok, err := a.localDocs.BlobRange(blobID, 0, int64(len(png)))
	if err != nil || !ok || total != int64(len(png)) || !bytes.Equal(got, png) {
		t.Fatalf("phone BlobRange(%s) = %d bytes total=%d ok=%v err=%v, want the queued picture", blobID, len(got), total, ok, err)
	}
	if hostSvc.HasBlob(blobID) {
		t.Fatal("host already holds the blob before any post-queue sync; the test would prove nothing")
	}

	// Wake the sync worker: the document delta and the blob transfer ride
	// the paired session to the host.
	if err := a.remoteHosts.syncNow(hostID); err != nil {
		t.Fatalf("syncNow: %v", err)
	}
	waitFor(t, "the host library to hold the phone blob", 15*time.Second, func() bool {
		return hostSvc.HasBlob(blobID)
	})
	size, err := hostSvc.BlobSize(blobID)
	if err != nil || size != int64(len(png)) {
		t.Fatalf("host BlobSize(%s) = %d err=%v, want %d", blobID, size, err, len(png))
	}
	hostBytes, _, hostOK, err := hostSvc.BlobRange(blobID, 0, int64(len(png)))
	if err != nil || !hostOK || !bytes.Equal(hostBytes, png) {
		t.Fatalf("host BlobRange(%s) ok=%v err=%v bytes=%q, want the phone picture", blobID, hostOK, err, hostBytes)
	}
	hostItems, err := hostSvc.LoadChatItems(chatID)
	if err != nil {
		t.Fatalf("host LoadChatItems: %v", err)
	}
	found := false
	for _, item := range hostItems {
		if item.Text == "with a picture" && len(item.Images) > 0 && item.Images[0].BlobID == blobID {
			found = true
		}
	}
	if !found {
		t.Fatalf("host chat document lacks the queued picture row: %+v", hostItems)
	}
}
