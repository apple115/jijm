package app

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func testPNGBytes(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 0x20, G: 0x80, B: 0xC0, A: 0xFF})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

// TestUserImageBytesSurviveRestart covers the host's durable copy: the chat
// document stores only a content address, so the bytes must be in the blob
// store for chat.image to answer after a restart.
func TestUserImageBytesSurviveRestart(t *testing.T) {
	_, svc, c, dir := newChatDocsHarness(t)
	data := testPNGBytes(t)
	if _, err := svc.AppendChatItem(c.meta.ID, ChatItem{
		Kind: ChatUser, Text: "pic",
		Images: []ChatImage{{
			Name: "shot.png", MediaType: "image/png", Data: data,
		}},
	}); err != nil {
		t.Fatalf("AppendChatItem: %v", err)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened := mustOpenLocalDocs(t, dir)
	items := loadChatDocItems(t, reopened, c.meta.ID)
	if len(items) != 1 || len(items[0].Images) != 1 {
		t.Fatalf("restored items = %+v", items)
	}
	blobID := items[0].Images[0].BlobID
	if blobID == "" {
		t.Fatal("the restored row carries no blob id")
	}
	stored, err := reopened.Blob(blobID)
	if err != nil {
		t.Fatalf("Blob(%s): %v", blobID, err)
	}
	if !bytes.Equal(stored, data) {
		t.Fatalf("stored bytes changed: %d vs %d", len(stored), len(data))
	}
}
