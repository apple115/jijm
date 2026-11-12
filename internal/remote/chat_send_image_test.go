package remote

import (
	"bytes"
	"reflect"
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
		{"empty turn", map[string]any{"chat_id": "chat-1"}, "text or images required"},
		{"whitespace text", map[string]any{"chat_id": "chat-1", "text": "  "}, "text or images required"},
		{"too many images", map[string]any{"chat_id": "chat-1", "images": five}, "at most 4 images per message"},
		{"bad media type", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"media_type": "image/tiff", "data": []byte{1}}},
		}, "image 1 has unsupported media type"},
		{"empty data", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{"media_type": "image/png", "data": []byte{}}},
		}, "image 1 has no data"},
		{"over budget", map[string]any{
			"chat_id": "chat-1", "text": "x",
			"images": []map[string]any{{
				"media_type": "image/png",
				"data":       bytes.Repeat([]byte{1}, MaxChatUploadBytes+1),
			}},
		}, "images exceed 600 KiB"},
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
