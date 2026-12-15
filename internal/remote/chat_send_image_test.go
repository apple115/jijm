package remote

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

func TestServerChatSendImages(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 32)
	second := []byte{0xff, 0xd8, 0xff, 0xe0}
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"text":    "see these",
		"images": []map[string]any{
			{"name": "shot.png", "media_type": "image/png", "data": data},
			{"media_type": "image/jpeg", "data": second},
		},
	})
	if !resp.OK {
		t.Fatalf("chat.send failed: %+v", resp.Error)
	}

	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 {
		t.Fatalf("sends = %+v", sends)
	}
	sent := sends[0]
	if sent.chatID != "chat-1" || sent.text != "see these" {
		t.Fatalf("send = %+v", sent)
	}
	want := []ChatImageUpload{
		{Name: "shot.png", MediaType: "image/png", Data: data},
		{MediaType: "image/jpeg", Data: second},
	}
	if !reflect.DeepEqual(sent.images, want) {
		t.Fatalf("images = %+v, want %+v", sent.images, want)
	}
}

// TestServerChatSendImageBlobRef sends a picture by content address. The
// bytes travel through blob.put, so chat.send carries no base64 image body.
func TestServerChatSendImageBlobRef(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	id := strings.Repeat("a", 64)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"text":    "see this screenshot",
		"images": []map[string]any{
			{"blob_id": id, "name": "shot.jpg", "media_type": "image/jpeg"},
		},
	})
	if !resp.OK {
		t.Fatalf("blob-ref chat.send failed: %+v", resp.Error)
	}
	_, _, sends, _, _ := backend.calls()
	want := []ChatImageUpload{{BlobID: id, Name: "shot.jpg", MediaType: "image/jpeg"}}
	if len(sends) != 1 || !reflect.DeepEqual(sends[0].images, want) {
		t.Fatalf("sends = %+v, want image ref %+v", sends, want)
	}
}

// TestServerChatSendQueuedImageKeepsItemID covers the reconnect flush shape:
// the phone re-sends a row it queued offline under its document id, with the
// picture bytes attached, so the host can store them before executing it.
func TestServerChatSendQueuedImageKeepsItemID(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 16)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"text":    "queued picture",
		"item_id": "0123456789abcdef",
		"images": []map[string]any{
			{"name": "shot.png", "media_type": "image/png", "data": data},
		},
	})
	if !resp.OK {
		t.Fatalf("chat.send failed: %+v", resp.Error)
	}

	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 {
		t.Fatalf("sends = %+v", sends)
	}
	sent := sends[0]
	if sent.itemID != "0123456789abcdef" || sent.text != "queued picture" {
		t.Fatalf("send = %+v", sent)
	}
	want := []ChatImageUpload{{Name: "shot.png", MediaType: "image/png", Data: data}}
	if !reflect.DeepEqual(sent.images, want) {
		t.Fatalf("images = %+v, want %+v", sent.images, want)
	}
}

// TestServerChatSendImageOnlyAtBudget sends an image-only turn at the byte
// cap. The client seals the request, so a successful round trip also proves
// the base64 body fits one encrypted frame.
func TestServerChatSendImageOnlyAtBudget(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0xab}, MaxChatUploadBytes)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"images": []map[string]any{
			{"name": "big.jpg", "media_type": "image/jpeg", "data": data},
		},
	})
	if !resp.OK {
		t.Fatalf("image-only chat.send failed: %+v", resp.Error)
	}

	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 || sends[0].text != "" || len(sends[0].images) != 1 {
		t.Fatalf("sends = %+v", sends)
	}
	if !bytes.Equal(sends[0].images[0].Data, data) {
		t.Fatalf("backend received %d bytes, want %d", len(sends[0].images[0].Data), len(data))
	}
}

// TestServerChatSendImageAtBudgetWithText keeps the full image budget on a
// real prompt, proving the raised cap still leaves frame room for text and the
// request envelope.
func TestServerChatSendImageAtBudgetWithText(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0xab}, MaxChatUploadBytes)
	text := strings.Repeat("a", 32<<10)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"text":    text,
		"images": []map[string]any{
			{"name": "big.jpg", "media_type": "image/jpeg", "data": data},
		},
	})
	if !resp.OK {
		t.Fatalf("chat.send at budget with text failed: %+v", resp.Error)
	}
	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 || sends[0].text != text || len(sends[0].images) != 1 ||
		len(sends[0].images[0].Data) != MaxChatUploadBytes {
		t.Fatalf("backend did not receive the image and text intact")
	}
}

func TestServerChatSendImageRejections(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	five := make([]map[string]any, 5)
	for i := range five {
		five[i] = map[string]any{"media_type": "image/png", "data": []byte{byte(i)}}
	}
	cases := []struct {
		name    string
		params  map[string]any
		message string
	}{
		{"empty turn", map[string]any{"chat_id": "chat-1"}, "text, images or attachments required"},
		{"whitespace text", map[string]any{"chat_id": "chat-1", "text": "  "}, "text, images or attachments required"},
		{"too many images", map[string]any{"chat_id": "chat-1", "images": five}, "at most 4 images per message"},
		{"bad media type", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"media_type": "image/tiff", "data": []byte{1}}},
		}, "image 1 has unsupported media type"},
		{"empty data", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"media_type": "image/png", "data": []byte{}}},
		}, "image 1 has no data"},
		{"invalid blob id", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"blob_id": "not-a-blob", "media_type": "image/jpeg"}},
		}, "image 1 has invalid blob id"},
		{"blob id and inline data", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"blob_id": strings.Repeat("a", 64), "media_type": "image/jpeg", "data": []byte{1}}},
		}, "image 1 has both blob_id and data"},
		{"over budget", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{
				"media_type": "image/png",
				"data":       bytes.Repeat([]byte{1}, MaxChatUploadBytes+1),
			}},
		}, "images exceed 720 KiB"},
	}
	for _, tc := range cases {
		resp := client.request(t, "chat.send", tc.params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("%s response = %+v", tc.name, resp)
		}
		if resp.Error.Message != tc.message {
			t.Fatalf("%s message = %q, want %q", tc.name, resp.Error.Message, tc.message)
		}
	}
	if _, _, sends, _, _ := backend.calls(); len(sends) != 0 {
		t.Fatalf("rejected turns reached the backend: %+v", sends)
	}
}

func TestServerChatSendGenericAttachments(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	id := strings.Repeat("b", 64)
	resp := client.request(t, "chat.send", map[string]any{
		"chat_id": "chat-1",
		"text":    "看看这个文件和视频",
		"attachments": []map[string]any{
			{"blob_id": id, "name": "report.pdf", "media_type": "application/pdf", "size": 1234},
			{"blob_id": strings.Repeat("c", 64), "name": "demo.mp4", "media_type": "video/mp4"},
		},
	})
	if !resp.OK {
		t.Fatalf("attachment chat.send failed: %+v", resp.Error)
	}
	_, _, sends, _, _ := backend.calls()
	if len(sends) != 1 || len(sends[0].attachments) != 2 {
		t.Fatalf("sends = %+v", sends)
	}
	first := sends[0].attachments[0]
	if first.BlobID != id || first.Name != "report.pdf" || first.MediaType != "application/pdf" || first.Size != 1234 {
		t.Fatalf("attachment ref = %+v", first)
	}

	cases := []struct {
		name    string
		params  map[string]any
		message string
	}{
		{"invalid blob id", map[string]any{
			"chat_id":     "chat-1",
			"attachments": []map[string]any{{"blob_id": "bad", "name": "x.pdf"}},
		}, "attachment 1 has invalid blob id"},
		{"missing name", map[string]any{
			"chat_id":     "chat-1",
			"attachments": []map[string]any{{"blob_id": id, "name": " "}},
		}, "attachment 1 has no name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bad := client.request(t, "chat.send", tc.params)
			if bad.OK || bad.Error == nil || !strings.Contains(bad.Error.Message, tc.message) {
				t.Fatalf("response = %+v, want error containing %q", bad, tc.message)
			}
		})
	}
}
