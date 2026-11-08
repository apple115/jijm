package remote

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestServerChatImage(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0x89, 0x50, 0x4e, 0x47}, 64)
	backend.mu.Lock()
	backend.chatImage = ChatImageResult{MediaType: "image/png", Width: 96, Height: 64, Data: data}
	backend.mu.Unlock()

	resp := client.request(t, "chat.image", map[string]any{
		"chat_id": "chat-1", "item_id": "item-1", "index": 1,
	})
	if !resp.OK {
		t.Fatalf("chat.image failed: %+v", resp.Error)
	}
	var result ChatImageResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.MediaType != "image/png" || result.Width != 96 || result.Height != 64 {
		t.Fatalf("result = %+v", result)
	}
	if !bytes.Equal(result.Data, data) {
		t.Fatalf("data is %d bytes, want %d", len(result.Data), len(data))
	}

	backend.mu.Lock()
	calls := append([]chatImageCall(nil), backend.chatImageCalls...)
	backend.mu.Unlock()
	want := chatImageCall{chatID: "chat-1", itemID: "item-1", index: 1}
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
}

// TestServerChatImageFitsOneFrame sends the largest payload the app may
// produce. The client read path rejects a frame over MaxFrameSize, so a
// successful response proves the sealed frame stayed under the cap.
func TestServerChatImageFitsOneFrame(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	data := bytes.Repeat([]byte{0xab}, MaxChatImageBytes)
	backend.mu.Lock()
	backend.chatImage = ChatImageResult{MediaType: "image/jpeg", Width: 1600, Height: 900, Data: data}
	backend.mu.Unlock()

	resp := client.request(t, "chat.image", map[string]any{
		"chat_id": "chat-1", "item_id": "item-1", "index": 0,
	})
	if !resp.OK {
		t.Fatalf("chat.image failed: %+v", resp.Error)
	}
	var result ChatImageResult
	if err := json.Unmarshal(resp.Result, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Data) != MaxChatImageBytes {
		t.Fatalf("data = %d bytes, want %d", len(result.Data), MaxChatImageBytes)
	}
	// The response itself must remain sealable: plaintext plus the AEAD tag
	// has to fit one frame.
	raw, err := json.Marshal(response{ID: 1, OK: true, Result: result})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw)+aeadTagSize > MaxFrameSize {
		t.Fatalf("response is %d bytes, frame cap %d", len(raw)+aeadTagSize, MaxFrameSize)
	}
}

func TestServerChatImageErrors(t *testing.T) {
	srv, backend, device, certPEM := newTestServer(t)
	client := dialTestClient(t, srv.Addr().String(), certPEM, device)

	backend.mu.Lock()
	backend.chatImageErr = ErrUnknownImage
	backend.mu.Unlock()
	resp := client.request(t, "chat.image", map[string]any{
		"chat_id": "chat-1", "item_id": "missing", "index": 0,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unknown_image" {
		t.Fatalf("unknown image response = %+v", resp)
	}

	// A backend that ignores the byte budget must not produce a frame Seal
	// would drop.
	backend.mu.Lock()
	backend.chatImageErr = nil
	backend.chatImage = ChatImageResult{Data: make([]byte, MaxChatImageBytes+1)}
	backend.mu.Unlock()
	resp = client.request(t, "chat.image", map[string]any{
		"chat_id": "chat-1", "item_id": "item-1", "index": 0,
	})
	if resp.OK || resp.Error == nil || resp.Error.Code != "unsupported" {
		t.Fatalf("oversize response = %+v", resp)
	}

	for _, params := range []map[string]any{
		{"chat_id": "chat-1", "item_id": "item-1", "index": -1},
		{"chat_id": "chat-1", "index": 0},
		{"item_id": "item-1", "index": 0},
	} {
		resp = client.request(t, "chat.image", params)
		if resp.OK || resp.Error == nil || resp.Error.Code != "bad_request" {
			t.Fatalf("params %+v response = %+v", params, resp)
		}
	}
}
