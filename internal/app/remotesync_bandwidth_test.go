package app

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"jijm/internal/doc"
	"jijm/internal/localstore"
	"jijm/internal/localsync"
	"jijm/internal/mobilehost"
	"jijm/internal/remote"
)

type meteredSyncBackend struct {
	*remoteHostTestBackend
	txRawBytes  atomic.Int64 // uncompressed client -> host sync messages JSON bytes
	txWireBytes atomic.Int64 // actual wire bytes (after zstd+base64 when applied)
	rxRawBytes  atomic.Int64 // uncompressed host -> client sync replies JSON bytes
	rxWireBytes atomic.Int64 // actual wire bytes (after zstd+base64 when applied)
	rpcs        atomic.Int64
}

func wireEncodedLen(messages []localsync.Message) (rawLen, wireLen int64) {
	raw, err := json.Marshal(messages)
	if err != nil {
		return 0, 0
	}
	rawLen = int64(len(raw))
	if compressed, ok, err := remote.EncodeSyncMessagesZstd(messages); err == nil && ok {
		return rawLen, int64(((len(compressed)+2)/3)*4 + 32)
	}
	return rawLen, rawLen
}

func (m *meteredSyncBackend) Sync(deviceID string, messages []localsync.Message) ([]localsync.Message, error) {
	rawTx, wireTx := wireEncodedLen(messages)
	m.txRawBytes.Add(rawTx)
	m.txWireBytes.Add(wireTx)
	m.rpcs.Add(1)
	replies, err := m.remoteHostTestBackend.Sync(deviceID, messages)
	if err == nil {
		rawRx, wireRx := wireEncodedLen(replies)
		m.rxRawBytes.Add(rawRx)
		m.rxWireBytes.Add(wireRx)
	}
	return replies, err
}

func (m *meteredSyncBackend) reset() {
	m.txRawBytes.Store(0)
	m.txWireBytes.Store(0)
	m.rxRawBytes.Store(0)
	m.rxWireBytes.Store(0)
	m.rpcs.Store(0)
}

func TestChatSyncBandwidthReport(t *testing.T) {
	hostSvc := mustOpenLocalDocs(t, t.TempDir())
	clientSvc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, clientSvc, hostSvc.WorkspaceID())

	// Seed 50 historical chats on host.
	const historyChats = 50
	for i := 0; i < historyChats; i++ {
		id := fmt.Sprintf("c%02d", i)
		meta := Chat{ID: id, Title: "chat " + id, HostID: hostSvc.DeviceID(), Created: 1000, Updated: 1000}
		if err := hostSvc.CreateChatRow(meta); err != nil {
			t.Fatalf("CreateChatRow %s: %v", id, err)
		}
		if _, err := hostSvc.AppendChatItem(id, ChatItem{
			Kind: ChatUser, Text: "historical message " + id, Time: time.UnixMilli(1000),
		}); err != nil {
			t.Fatalf("AppendChatItem %s: %v", id, err)
		}
	}

	device := remote.Device{
		ID:       "0d1e2f3a-4455-4678-9abc-def012345678",
		Name:     "iOS client",
		PSK:      testRemoteHostPSK(11),
		PairedAt: time.Now().UnixMilli(),
	}
	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		t.Fatalf("GenerateCertificate: %v", err)
	}
	baseBackend := newRemoteHostTestBackend(hostSvc)
	metered := &meteredSyncBackend{remoteHostTestBackend: baseBackend}
	srv := remote.New(remote.Config{
		Addr:        "127.0.0.1:0",
		Port:        remote.DefaultPort,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: hostSvc.WorkspaceID(),
		HostID:      hostSvc.DeviceID(),
		HostKind:    "macos",
	}, metered, func(fn func()) { fn() })
	if err := srv.Start(); err != nil {
		t.Fatalf("server start: %v", err)
	}
	t.Cleanup(srv.Stop)

	fp, err := remote.CertificateFingerprint(certPEM)
	if err != nil {
		t.Fatalf("CertificateFingerprint: %v", err)
	}
	client, err := remote.Dial(context.Background(), remote.ClientConfig{
		Addrs:           []string{srv.Addr().String()},
		CertFingerprint: fp,
		DeviceID:        device.ID,
		DeviceName:      device.Name,
		PSK:             device.PSK,
	})
	if err != nil {
		t.Fatalf("remote.Dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	clientStore := localstore.NewClientSyncStore(clientSvc, hostSvc.DeviceID(), nil, nil)
	clientEngine := localsync.New(clientStore, clientSvc.WorkspaceID(), clientSvc.DeviceID())
	knownHostVV := make(map[string]doc.VV)

	// Warmup: initial full sync of 50 chats.
	initSess := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	initSess.SetKnownHostVV(knownHostVV)
	if _, err := initSess.Run(context.Background()); err != nil {
		t.Fatalf("initial Run: %v", err)
	}

	// Scenario 1: Single short message ("你好") via PushDirty fast path (50 chats in workspace).
	metered.reset()
	const shortRuns = 20
	start := time.Now()
	for i := 0; i < shortRuns; i++ {
		if _, err := clientSvc.AppendChatItem("c49", ChatItem{
			Kind: ChatUser, Text: "你好", Time: time.UnixMilli(2000 + int64(i)),
		}); err != nil {
			t.Fatalf("AppendChatItem short: %v", err)
		}
		s := mobilehost.NewSyncSession(client, clientEngine, clientStore)
		s.SetKnownHostVV(knownHostVV)
		if _, err := s.PushDirty(context.Background(), []string{"chat-c49"}); err != nil {
			t.Fatalf("PushDirty short: %v", err)
		}
	}
	shortElapsed := time.Since(start)
	t.Logf("[1. 单句热推 PushDirty x%d (50历史聊天)] avg=%v, rpcs=%d (%.1f/msg), tx_wire=%d B (%.0f B/msg), rx_wire=%d B (%.0f B/msg)",
		shortRuns, shortElapsed/shortRuns, metered.rpcs.Load(), float64(metered.rpcs.Load())/shortRuns,
		metered.txWireBytes.Load(), float64(metered.txWireBytes.Load())/shortRuns,
		metered.rxWireBytes.Load(), float64(metered.rxWireBytes.Load())/shortRuns)

	// Scenario 2: Full Run() with 50 chats where only 1 chat changed.
	if _, err := clientSvc.AppendChatItem("c49", ChatItem{
		Kind: ChatUser, Text: "你好", Time: time.UnixMilli(3000),
	}); err != nil {
		t.Fatalf("AppendChatItem full: %v", err)
	}
	metered.reset()
	start = time.Now()
	sFull := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	sFull.SetKnownHostVV(knownHostVV)
	if _, err := sFull.Run(context.Background()); err != nil {
		t.Fatalf("Run 50 chats: %v", err)
	}
	fullElapsed := time.Since(start)
	t.Logf("[2. 全量对账 Run (50聊天仅改1个)] elapsed=%v, rpcs=%d, tx_raw=%d B -> tx_wire=%d B, rx_raw=%d B -> rx_wire=%d B",
		fullElapsed, metered.rpcs.Load(), metered.txRawBytes.Load(), metered.txWireBytes.Load(),
		metered.rxRawBytes.Load(), metered.rxWireBytes.Load())

	// Scenario 3: Large chat sync (2 MiB of realistic mixed code/Chinese chat text pushed client -> host).
	bigChatID := "big1"
	if err := clientSvc.CreateChatRow(Chat{
		ID: bigChatID, Title: "big chat", HostID: hostSvc.DeviceID(), Created: 4000, Updated: 4000,
	}); err != nil {
		t.Fatalf("CreateChatRow big: %v", err)
	}
	// 200 messages x ~10 KiB of varied realistic code + Chinese discussion = ~2 MiB raw text.
	const bigMsgs = 200
	for i := 0; i < bigMsgs; i++ {
		var sb strings.Builder
		for line := 0; line < 80; line++ {
			fmt.Fprintf(&sb, "// turn=%d line=%d: 处理本地优先 CRDT 同步与版本向量比对 func syncDoc_%d_%d(vv map[string]uint64) error { return nil }\n", i, line, i, line)
		}
		if _, err := clientSvc.AppendChatItem(bigChatID, ChatItem{
			Kind: ChatUser, Text: sb.String(), Time: time.UnixMilli(4000 + int64(i)),
		}); err != nil {
			t.Fatalf("AppendChatItem big %d: %v", i, err)
		}
	}
	rawSnap, _, err := clientSvc.SyncSnapshot("chat-" + bigChatID)
	if err != nil {
		t.Fatalf("SyncSnapshot big: %v", err)
	}
	metered.reset()
	start = time.Now()
	sBig := mobilehost.NewSyncSession(client, clientEngine, clientStore)
	sBig.SetKnownHostVV(knownHostVV)
	if _, err := sBig.PushDirty(context.Background(), []string{localstore.SyncWorkspaceDoc, "chat-" + bigChatID}); err != nil {
		t.Fatalf("PushDirty big: %v", err)
	}
	bigElapsed := time.Since(start)
	txRawMB := float64(metered.txRawBytes.Load()) / (1024 * 1024)
	txWireKB := float64(metered.txWireBytes.Load()) / 1024
	rawMB := float64(len(rawSnap)) / (1024 * 1024)
	t.Logf("[3. 大聊天上传 Client->Host (2MiB代码/中文, 200条)] raw_snap=%.2f MiB, uncomp_tx=%.2f MiB -> zstd_wire=%.1f KiB (压缩比=%.1fx), elapsed=%v, 有效吞吐=%.2f MiB/s, rpcs=%d",
		rawMB, txRawMB, txWireKB, float64(metered.txRawBytes.Load())/float64(metered.txWireBytes.Load()), bigElapsed, rawMB/bigElapsed.Seconds(), metered.rpcs.Load())

	// Scenario 4: Large chat pull (Host -> Client, 50 chats + 2 MiB big chat pulled fresh onto a clean client with P2 batch pull + zstd).
	client2Svc := mustOpenLocalDocs(t, t.TempDir())
	adoptWorkspaceID(t, client2Svc, hostSvc.WorkspaceID())
	client2Store := localstore.NewClientSyncStore(client2Svc, hostSvc.DeviceID(), nil, nil)
	client2Engine := localsync.New(client2Store, client2Svc.WorkspaceID(), client2Svc.DeviceID())

	metered.reset()
	start = time.Now()
	s2 := mobilehost.NewSyncSession(client, client2Engine, client2Store)
	if _, err := s2.Run(context.Background()); err != nil {
		t.Fatalf("client2 Run: %v", err)
	}
	pullElapsed := time.Since(start)
	rxRawMB := float64(metered.rxRawBytes.Load()) / (1024 * 1024)
	rxWireKB := float64(metered.rxWireBytes.Load()) / 1024
	t.Logf("[4. 冷启动全量拉取 Host->Client (50聊天+2MiB大聊天, P2批量+zstd)] uncomp_rx=%.2f MiB -> zstd_wire=%.1f KiB (压缩比=%.1fx), elapsed=%v, 有效吞吐=%.2f MiB/s, rpcs=%d",
		rxRawMB, rxWireKB, float64(metered.rxRawBytes.Load())/float64(metered.rxWireBytes.Load()), pullElapsed, rxRawMB/pullElapsed.Seconds(), metered.rpcs.Load())
}
