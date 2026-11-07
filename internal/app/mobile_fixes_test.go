package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"jijm/internal/hc"
	"jijm/internal/remote"
)

// mobileChatFrame is the wire shape chat.open and Publish send, used to
// measure the real encoded event rather than just its items.
type mobileChatFrame struct {
	Event string `json:"event"`
	Data  struct {
		ChatID    string            `json:"chat_id"`
		Version   uint64            `json:"version"`
		Items     []remote.ChatItem `json:"items"`
		Truncated bool              `json:"truncated"`
	} `json:"data"`
}

type mobileChatsFrame struct {
	Event string `json:"event"`
	Data  struct {
		Version uint64               `json:"version"`
		Chats   []remote.ChatSummary `json:"chats"`
	} `json:"data"`
}

func TestMobileChatProjectionFitsFrameBudget(t *testing.T) {
	a, c := mobileTestApp(t)
	text := strings.Repeat("x", remoteChatTextLimit)
	for i := 0; i < remoteChatItems; i++ {
		c.items = append(c.items, ChatItem{
			ID:   fmt.Sprintf("item-%03d", i),
			Kind: ChatAssistant,
			Text: text,
		})
	}

	snapshot, err := a.Chat(c.meta.ID)
	if err != nil {
		t.Fatalf("chat: %v", err)
	}
	if !snapshot.Truncated {
		t.Fatal("oversize chat snapshot did not report truncated")
	}
	if len(snapshot.Items) == 0 {
		t.Fatal("chat snapshot dropped every item")
	}
	newest := snapshot.Items[len(snapshot.Items)-1]
	if newest.ID != fmt.Sprintf("item-%03d", remoteChatItems-1) {
		t.Fatalf("newest item = %q, want the last appended item", newest.ID)
	}

	frame := mobileChatFrame{Event: "chat"}
	frame.Data.ChatID = c.meta.ID
	frame.Data.Version = snapshot.Version
	frame.Data.Items = snapshot.Items
	frame.Data.Truncated = snapshot.Truncated
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal chat event: %v", err)
	}
	if len(raw) >= remote.MaxFrameSize {
		t.Fatalf("chat event = %d bytes, max frame is %d", len(raw), remote.MaxFrameSize)
	}
}

func TestMobileSnapshotListFitsFrameBudget(t *testing.T) {
	a := New("")
	title := strings.Repeat("聊", 120)
	const chats = 5000
	for i := 0; i < chats; i++ {
		c := newChatState(title, "")
		c.meta.ID = fmt.Sprintf("chat-%05d", i)
		c.meta.Title = title
		a.chats = append(a.chats, c)
	}

	snapshot := a.Snapshot()
	if len(snapshot.Chats) >= chats {
		t.Fatalf("chat list was not bounded: %d entries", len(snapshot.Chats))
	}
	newest := a.chats[len(a.chats)-1].meta.ID
	if got := snapshot.Chats[len(snapshot.Chats)-1].ID; got != newest {
		t.Fatalf("newest chat = %q, want %q", got, newest)
	}

	frame := mobileChatsFrame{Event: "chats"}
	frame.Data.Version = snapshot.Version
	frame.Data.Chats = snapshot.Chats
	raw, err := json.Marshal(frame)
	if err != nil {
		t.Fatalf("marshal chats event: %v", err)
	}
	if len(raw) >= remote.MaxFrameSize {
		t.Fatalf("chats event = %d bytes, max frame is %d", len(raw), remote.MaxFrameSize)
	}
}

func TestMobileInterruptFailureNotice(t *testing.T) {
	cases := []struct {
		name   string
		result hc.InterruptResult
		err    error
	}{
		{name: "error", err: errors.New("boom")},
		{name: "still working", result: hc.InterruptResult{Outcome: "still_working"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
			a, _, _ := workerTestApp(t, term)
			a.post = func(func()) {}
			mobile := &fakeMobileServer{}
			a.mobileServer = mobile

			a.finishInterruptRun(a.runs[0].ID, term.Address, tc.result, tc.err)

			notices := mobile.noticeCalls()
			if len(notices) != 1 {
				t.Fatalf("notices = %d, want 1", len(notices))
			}
			if !notices[0].isError || notices[0].text == "" {
				t.Fatalf("notice = %+v, want a non-empty error", notices[0])
			}
		})
	}
}

func TestMobileInterruptBusyNotice(t *testing.T) {
	term := workingTerminal("t7", "fix-auth", "claude", "0123456789abcdef")
	a, _, _ := workerTestApp(t, term)
	a.post = func(func()) {}
	mobile := &fakeMobileServer{}
	a.mobileServer = mobile
	a.worker.busy = map[string]bool{a.runs[0].ID: true}

	if err := a.Interrupt(a.runs[0].ID); err != nil {
		t.Fatalf("busy interrupt returned %v", err)
	}
	notices := mobile.noticeCalls()
	if len(notices) != 1 || notices[0].text == "" {
		t.Fatalf("notices = %+v, want one explanation", notices)
	}
}

func TestMobilePairingRefreshRejectsExpiredPending(t *testing.T) {
	mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.PairedAt = time.Now().Add(-remote.PendingPairingTTL - time.Minute).UnixMilli()

	fake := &fakeMobileServer{cfg: remote.Config{Port: remote.DefaultPort}, devices: []remote.Device{device}}
	a := New("")
	a.mobile = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileServer = fake
	a.mobilePairing = mobilePairingState{open: true, deviceID: device.ID, deviceName: device.Name}

	a.refreshMobilePairing()

	if a.mobilePairing.err == "" {
		t.Fatal("expired pending device produced no pairing error")
	}
	if a.mobilePairing.uri != "" || a.mobilePairing.qr != nil {
		t.Fatalf("expired pending device kept a link: uri=%q qr=%v",
			a.mobilePairing.uri, a.mobilePairing.qr)
	}
}

func TestMobilePairingOpenPrunesExpiredPending(t *testing.T) {
	mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	device.PairedAt = time.Now().Add(-remote.PendingPairingTTL - time.Minute).UnixMilli()

	fake := &fakeMobileServer{cfg: remote.Config{Port: remote.DefaultPort}, devices: []remote.Device{device}}
	a := New("")
	a.mobile = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileServer = fake

	a.openMobilePairing()

	if len(a.mobile.Devices) != 0 {
		t.Fatalf("devices after prune = %+v", a.mobile.Devices)
	}
	if got := fake.Devices(); len(got) != 0 {
		t.Fatalf("server devices after prune = %+v", got)
	}
}

func TestMobileLastSeenPersists(t *testing.T) {
	path := mobileConfigFile(t)
	device, err := remote.NewDevice("iPhone")
	if err != nil {
		t.Fatalf("new device: %v", err)
	}
	seen := time.Now().UnixMilli()
	fake := &fakeMobileServer{devices: []remote.Device{{ID: device.ID, Name: device.Name, PSK: device.PSK, PairedAt: device.PairedAt, LastSeen: seen}}}
	a := New("")
	a.mobile = mobileConfig{Port: remote.DefaultPort, Devices: []remote.Device{device}}
	a.mobileServer = fake

	a.syncMobileLastSeen()

	if got := a.mobile.Devices[0].LastSeen; got != seen {
		t.Fatalf("app last_seen = %d, want %d", got, seen)
	}
	cfg := readMobileConfigFile(t, path)
	if len(cfg.Devices) != 1 || cfg.Devices[0].LastSeen != seen {
		t.Fatalf("mobile.json devices = %+v", cfg.Devices)
	}
}
