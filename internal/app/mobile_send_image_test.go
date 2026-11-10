package app

import (
	"bytes"
	"testing"
	"time"

	"jijm/internal/claude"
	"jijm/internal/remote"
)

func TestSendWithImagesReachesOrchestrator(t *testing.T) {
	a, c := mobileTestApp(t)
	a.draft = "desktop draft"
	a.draftImages = []ChatImage{{Name: "staged.png"}}
	c.draft = "chat draft"
	orch := &fakeOrch{turns: make(chan string, 1), images: make(chan []claude.Image, 1)}
	c.orch = orch

	data := pngBytes(t)
	uploads := []remote.ChatImageUpload{{
		Name:      "phone.png",
		MediaType: "image/png",
		Data:      data,
	}}
	if err := a.Send(c.meta.ID, "from phone", "", uploads); err != nil {
		t.Fatal(err)
	}

	if a.draft != "desktop draft" || len(a.draftImages) != 1 || c.draft != "chat draft" {
		t.Fatalf("draft changed: %q %d %q", a.draft, len(a.draftImages), c.draft)
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "from phone" {
		t.Fatalf("items = %+v", c.items)
	}
	if len(c.items[0].Images) != 1 {
		t.Fatalf("row images = %+v", c.items[0].Images)
	}
	img := c.items[0].Images[0]
	if img.Name != "phone.png" || img.MediaType != "image/png" || !bytes.Equal(img.Data, data) {
		t.Fatalf("row image = %+v", img)
	}
	if img.Source != nil {
		t.Fatal("a phone upload was decoded on the UI thread")
	}

	select {
	case got := <-orch.images:
		if len(got) != 1 || got[0].MediaType != "image/png" || !bytes.Equal(got[0].Data, data) {
			t.Fatalf("orchestrator images = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the image")
	}
	select {
	case got := <-orch.turns:
		if got != "from phone" {
			t.Fatalf("turn = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the text")
	}
}

func TestMobileSendImageOnly(t *testing.T) {
	a, c := mobileTestApp(t)
	a.draft = "desktop draft"
	a.draftImages = []ChatImage{{Name: "staged.png"}}
	orch := &fakeOrch{turns: make(chan string, 1), images: make(chan []claude.Image, 1)}
	c.orch = orch

	data := pngBytes(t)
	uploads := []remote.ChatImageUpload{{
		Name:      "phone.png",
		MediaType: "image/png",
		Data:      data,
	}}
	if err := a.Send(c.meta.ID, "", "", uploads); err != nil {
		t.Fatal(err)
	}

	if a.draft != "desktop draft" || len(a.draftImages) != 1 {
		t.Fatalf("draft changed: %q %d", a.draft, len(a.draftImages))
	}
	if len(c.items) != 1 || c.items[0].Kind != ChatUser || c.items[0].Text != "" {
		t.Fatalf("items = %+v", c.items)
	}
	if len(c.items[0].Images) != 1 || !bytes.Equal(c.items[0].Images[0].Data, data) {
		t.Fatalf("row images = %+v", c.items[0].Images)
	}

	select {
	case got := <-orch.turns:
		if got != "" {
			t.Fatalf("turn = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the image-only turn")
	}
	select {
	case got := <-orch.images:
		if len(got) != 1 || !bytes.Equal(got[0].Data, data) {
			t.Fatalf("orchestrator images = %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the orchestrator never received the image")
	}
}
