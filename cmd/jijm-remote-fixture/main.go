// Command jijm-remote-fixture serves canned mobile state through the real
// internal/remote QUIC server, pairing and crypto. It is the test fixture for
// the iOS companion (spec §13.3): it never touches hc, listens on loopback,
// prints one jijm://pair URI on stdout, and answers chat.send and
// approval.resolve so the sim-use smoke test sees live state changes.
package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "golang.org/x/image/webp"

	"jijm/internal/core"
	"jijm/internal/host"
	"jijm/internal/remote"
	"jijm/internal/screencast"
)

const (
	deviceName     = "iPhone"
	stateFile      = "fixture.json"
	relayStateFile = "relay.json"
	publishEvery   = 100 * time.Millisecond
)

func main() {
	// The virtual-display helper is this same binary re-exec'd by the
	// screencast package; dispatch before flag parsing like jijm-host does.
	if len(os.Args) > 1 && os.Args[1] == "virtual-display-helper" {
		os.Exit(screencast.VirtualDisplayHelper(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	stateDir := flag.String("state", "", "directory that persists the fixture certificate and device across restarts")
	port := flag.Int("port", remote.DefaultPort, "loopback UDP port")
	relayOnly := flag.Bool("relay-only", false, "pair without direct hosts so the phone can only reach the relay")
	relayURL := flag.String("relay-url", "", "serve through this deployed relay base instead of a loopback stand-in")
	denseBoard := flag.Bool("dense-board", false, "serve the jijm board at production density for the phone layout check")
	cast := flag.Bool("cast", false, "back screen casting with the real macOS capture backend")
	terminals := flag.Bool("terminals", false, "enable interactive mock chat terminals for simulator PTY testing")
	workspaceID := flag.String("workspace", "", "optional M5 workspace id to include in pairing URI")
	hostID := flag.String("host-id", "", "optional 16-hex host document id to include in pairing URI")
	hostKind := flag.String("host-kind", "", "optional host kind (e.g. macos) to include in pairing URI")
	flag.Parse()

	certPEM, keyPEM, device, err := loadOrCreateState(*stateDir)
	if err != nil {
		log.Fatalf("jijm-remote-fixture: %v", err)
	}

	// The fixture simulates a Mac whose phone is already paired. A device it
	// creates starts as a pending QR entry with LastSeen zero; persisting that
	// value makes a restarted fixture reject the already-paired phone once
	// PendingPairingTTL has elapsed. Mark it seen so restarts stay valid.
	if device.LastSeen == 0 {
		device.LastSeen = time.Now().UnixMilli()
	}

	fixture := newFixtureBackend()
	fixture.denseBoard = *denseBoard
	fixture.enableTerminals = *terminals
	if *workspaceID != "" {
		fixture.remapChatIDsToHex()
	}
	backend := maybeCastBackend(fixture, *cast)
	config := remote.Config{
		Addr:        fmt.Sprintf("127.0.0.1:%d", *port),
		Port:        *port,
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Devices:     []remote.Device{device},
		WorkspaceID: *workspaceID,
		HostID:      *hostID,
		HostKind:    *hostKind,
	}
	if *terminals {
		config.HostAPI = host.HostAPIVersion
	}
	if *cast {
		// Cast sessions log pacing/adaptation through Logf; stderr keeps
		// stdout reserved for the pairing URI line.
		config.Logf = log.Printf
	}
	server := remote.New(config, backend, nil)
	if err := server.Start(); err != nil {
		log.Fatalf("jijm-remote-fixture: listen: %v", err)
	}
	// The loopback WS relay stands in for the Cloudflare Worker so the smoke
	// test exercises the relay handshake without a deployment. -relay-url
	// points the same client at a deployed Worker instead. A restart reuses
	// the room and host key so a paired phone reconnects.
	var relayServer *fixtureRelayServer
	if strings.TrimSpace(*relayURL) != "" {
		relayServer, err = startRemoteRelay(server, *relayURL, loadRelayIdentity(*stateDir))
	} else {
		relayServer, err = startFixtureRelay(server, loadRelayIdentity(*stateDir))
	}
	if err != nil {
		server.Stop()
		log.Fatalf("jijm-remote-fixture: relay: %v", err)
	}
	if err := saveRelayIdentity(*stateDir, fixtureRelayIdentity{
		Addr:    relayServer.Addr(),
		Room:    relayServer.Room,
		HostKey: relayServer.HostKey,
	}); err != nil {
		log.Printf("fixture relay: persist identity: %v", err)
	}
	server.SetRelay(relayServer.Base, relayServer.Room)

	var hosts []string
	if !*relayOnly {
		hosts = []string{"127.0.0.1"}
	}
	uri, err := server.PairingURI(device.ID, device.Name, hosts)
	if err != nil {
		server.Stop()
		log.Fatalf("jijm-remote-fixture: pairing uri: %v", err)
	}
	// The smoke test captures exactly this line.
	fmt.Println(uri)

	stop := make(chan struct{})
	go func() {
		ticker := time.NewTicker(publishEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				server.Publish()
			case <-stop:
				return
			}
		}
	}()

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	<-signals
	close(stop)
	relayServer.close()
	server.Stop()
}

// loadOrCreateState reuses the certificate and device recorded in stateDir so
// a fixture restart keeps the same fingerprint and PSK; the phone reconnects
// without pairing again. Without -state the identity is ephemeral.
func loadOrCreateState(dir string) ([]byte, []byte, remote.Device, error) {
	var path string
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, nil, remote.Device{}, err
		}
		path = filepath.Join(dir, stateFile)
		if data, err := os.ReadFile(path); err == nil {
			var saved fixtureState
			if err := json.Unmarshal(data, &saved); err != nil {
				return nil, nil, remote.Device{}, fmt.Errorf("read %s: %w", path, err)
			}
			if saved.CertPEM != "" && saved.KeyPEM != "" && saved.Device.ID != "" && len(saved.Device.PSK) == remote.PSKSize {
				return []byte(saved.CertPEM), []byte(saved.KeyPEM), saved.Device, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, nil, remote.Device{}, fmt.Errorf("read %s: %w", path, err)
		}
	}

	certPEM, keyPEM, err := remote.GenerateCertificate()
	if err != nil {
		return nil, nil, remote.Device{}, err
	}
	device, err := remote.NewDevice(deviceName)
	if err != nil {
		return nil, nil, remote.Device{}, err
	}
	if path != "" {
		data, err := json.MarshalIndent(fixtureState{
			CertPEM: string(certPEM),
			KeyPEM:  string(keyPEM),
			Device:  device,
		}, "", "  ")
		if err != nil {
			return nil, nil, remote.Device{}, err
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			return nil, nil, remote.Device{}, fmt.Errorf("write %s: %w", path, err)
		}
	}
	return certPEM, keyPEM, device, nil
}

type fixtureState struct {
	CertPEM string        `json:"cert_pem"`
	KeyPEM  string        `json:"key_pem"`
	Device  remote.Device `json:"device"`
}

// loadRelayIdentity reads the relay a previous run used. A missing or
// malformed file simply starts a fresh relay.
func loadRelayIdentity(dir string) fixtureRelayIdentity {
	if dir == "" {
		return fixtureRelayIdentity{}
	}
	data, err := os.ReadFile(filepath.Join(dir, relayStateFile))
	if err != nil {
		return fixtureRelayIdentity{}
	}
	var saved fixtureRelayIdentity
	if err := json.Unmarshal(data, &saved); err != nil {
		log.Printf("fixture relay: ignoring %s: %v", relayStateFile, err)
		return fixtureRelayIdentity{}
	}
	return saved
}

func saveRelayIdentity(dir string, id fixtureRelayIdentity) error {
	if dir == "" {
		return nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(id, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, relayStateFile), data, 0o600)
}

// fixtureBackend is an in-memory remote.Backend. Its content mirrors the iOS
// sample data (ids, titles, previews) so the smoke test's existing ids keep
// their meaning while every byte now travels over QUIC.
type fixtureBackend struct {
	mu sync.Mutex

	version         uint64
	nextID          int
	chats           []remote.ChatSummary
	runs            []remote.RunSummary
	projects        []remote.ProjectSummary
	items           map[string][]remote.ChatItem
	chatVersions    map[string]uint64
	terminals       map[string]string
	settings        fixtureSettings
	images          map[fixtureImageKey]remote.ChatImageResult
	shellText       string
	denseBoard      bool
	chatIDMap       map[string]string
	enableTerminals bool
	termNext        int
	chatTerms       map[string][]host.ChatTerminalInfo
	termSessions    map[string]*fixtureTermSession
}

func fixtureHexChatID(slug string) string {
	sum := sha256.Sum256([]byte(slug))
	return hex.EncodeToString(sum[:4])
}

func (b *fixtureBackend) mapChatID(id string) string {
	if b.chatIDMap == nil {
		return id
	}
	if mapped, ok := b.chatIDMap[id]; ok {
		return mapped
	}
	return id
}

func (b *fixtureBackend) remapChatIDsToHex() {
	b.mu.Lock()
	defer b.mu.Unlock()
	m := make(map[string]string, len(b.chats))
	for i := range b.chats {
		old := b.chats[i].ID
		if core.ValidChatID(old) {
			continue
		}
		mapped := fixtureHexChatID(old)
		m[old] = mapped
		b.chats[i].ID = mapped
		log.Printf("fixture hex chat id: %s -> %s", old, mapped)
	}
	b.chatIDMap = m
	for i := range b.runs {
		if mapped, ok := m[b.runs[i].ChatID]; ok {
			b.runs[i].ChatID = mapped
		}
	}
	newItems := make(map[string][]remote.ChatItem, len(b.items))
	for k, v := range b.items {
		if mapped, ok := m[k]; ok {
			k = mapped
		}
		newItems[k] = v
	}
	b.items = newItems
	newVers := make(map[string]uint64, len(b.chatVersions))
	for k, v := range b.chatVersions {
		if mapped, ok := m[k]; ok {
			k = mapped
		}
		newVers[k] = v
	}
	b.chatVersions = newVers
	newImgs := make(map[fixtureImageKey]remote.ChatImageResult, len(b.images))
	for k, v := range b.images {
		if mapped, ok := m[k.chatID]; ok {
			k.chatID = mapped
		}
		newImgs[k] = v
	}
	b.images = newImgs
}

// fixtureShellPrompt is the prompt the canned personal shell shows and
// returns to after a fixture restart.
const fixtureShellPrompt = "$ "

// fixtureImageKey identifies one servable picture, mirroring a chat.image
// request.
type fixtureImageKey struct {
	chatID string
	itemID string
	index  int
}

// fixtureSettings is the canned chat settings the setters change in memory,
// so the smoke test sees a chip change on the next push.
type fixtureSettings struct {
	model  string
	effort string
	mode   string
}

func newFixtureBackend() *fixtureBackend {
	now := time.Now()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayAt := func(hour, minute int) int64 {
		return today.Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute).UnixMilli()
	}
	yesterdayAt := func(hour, minute int) int64 {
		return today.AddDate(0, 0, -1).Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute).UnixMilli()
	}
	ms := func(t time.Time) int64 { return t.UnixMilli() }

	b := &fixtureBackend{
		version: 1,
		chats: []remote.ChatSummary{
			{
				ID: "answer-question", Title: "Answer the question",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: todayAt(15, 5), Preview: "Claude 想确认两个问题",
				Status: "running", Role: "work", BotID: "jijm",
			},
			{
				ID: "refine-workspace", Title: "Refine the workspace",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: todayAt(14, 32), Preview: "正在检查小窗口布局…",
				Status: "running", RunIDs: []string{"t7"}, Role: "work", BotID: "jijm",
			},
			{
				ID: "review-the-git-split", Title: "Review the git split",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: todayAt(13, 10), Preview: "diff 已按文件分组，待合并",
				Status: "done", RunIDs: []string{"t5"}, Role: "work", BotID: "jijm",
				Unread: true,
				ReplyAttention: &remote.ChatReplyAttention{
					Kind: core.ChatReplyReview, ItemID: "t5-reply", Summary: "diff 已按文件分组，待合并",
				},
			},
			{
				ID: "ship-preview-2", Title: "Ship preview.2",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: todayAt(11, 48), Preview: "git push origin master",
				Status: "blocked", NeedsApproval: true, RunIDs: []string{"t9"},
				Role: "work", BotID: "jijm",
			},
			{
				ID: "flaky-deploy", Title: "Flaky deploy",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: todayAt(15, 2), Preview: "worker 退出码 1",
				Status: "idle", Role: "work", BotID: "jijm", Unread: true,
			},
			{
				ID: "docs-pass", Title: "Docs pass",
				ProjectID: "jijm", ProjectName: "jijm",
				UpdatedMS: yesterdayAt(18, 6), Preview: "已更新 architecture.md",
				Status: "idle", RunIDs: []string{"t3"}, Role: "work", BotID: "jijm",
			},
			{
				ID: "sidebar-counts", Title: "Sidebar counts",
				ProjectID: "design-system", ProjectName: "design-system",
				UpdatedMS: yesterdayAt(16, 20), Preview: "已合并到 master",
				Status: "done", Role: "work", BotID: "design-system", Unread: true,
			},
			{
				ID: "icon-audit", Title: "Icon audit",
				ProjectID: "design-system", ProjectName: "design-system",
				UpdatedMS: yesterdayAt(10, 14), Preview: "26 个图标已对齐",
				Status: "idle", Role: "work", BotID: "design-system",
			},
			{
				ID: "scroll-lab", Title: "Scroll lab",
				ProjectID: "scroll-lab", ProjectName: "Scroll Lab",
				UpdatedMS: todayAt(15, 40), Preview: "96 条消息的滚动复现线程",
				Status: "idle", Role: "work", BotID: "jijm",
			},
		},
		runs: []remote.RunSummary{
			{
				ID: "t7", Terminal: "t7", Kind: "claude",
				ProjectID: "jijm", ChatID: "refine-workspace", Host: "local",
				Name: "ui-refine", Cwd: "/Users/apple115/Develop/jijm",
				State: "live", Status: "working",
				StatusMsg: "正在检查小窗口布局", Turn: 2,
				CreatedMS: ms(now.Add(-12 * time.Minute)),
			},
			{
				ID: "t9", Terminal: "t9", Kind: "claude",
				ProjectID: "jijm", ChatID: "ship-preview-2", Host: "local",
				Name: "Ship preview.2", Cwd: "/Users/apple115/Develop/jijm",
				State: "live", Status: "blocked", StatusKind: "permission",
				StatusMsg: "等待审批 git push", Turn: 1,
				CreatedMS: ms(now.Add(-3 * time.Minute)),
			},
			{
				ID: "t5", Terminal: "t5", Kind: "claude",
				ProjectID: "jijm", ChatID: "review-the-git-split", Host: "local",
				Name: "Review the git split", Cwd: "/Users/apple115/Develop/jijm",
				State: "finished", Status: "done",
				StatusMsg: "diff 已按文件分组", Turn: 3,
				CreatedMS:  ms(now.Add(-65 * time.Minute)),
				FinishedMS: ms(now.Add(-55 * time.Minute)),
			},
			{
				ID: "t3", Terminal: "t3", Kind: "claude",
				ProjectID: "jijm", ChatID: "docs-pass", Host: "local",
				Name: "Docs pass", Cwd: "/Users/apple115/Develop/jijm",
				State: "finished", Status: "done",
				StatusMsg: "architecture.md 已更新", Turn: 1,
				CreatedMS:  ms(now.Add(-20 * time.Minute)),
				FinishedMS: ms(now.Add(-2 * time.Minute)),
			},
		},
		projects: []remote.ProjectSummary{
			{ID: "jijm", Name: "jijm", Machine: "local", Path: "/Users/apple115/Develop/jijm"},
			{ID: "design-system", Name: "design-system", Machine: "local", Path: "/Users/apple115/Develop/design-system"},
			{ID: "scroll-lab", Name: "Scroll Lab", Machine: "local", Path: "/Users/apple115/Develop/scroll-lab"},
		},
		items:        map[string][]remote.ChatItem{},
		chatVersions: map[string]uint64{},
		terminals:    map[string]string{},
		settings:     fixtureSettings{model: "sonnet", effort: "high", mode: "default"},
		images:       map[fixtureImageKey]remote.ChatImageResult{},
		shellText:    fixtureShellPrompt,
	}

	b.items["refine-workspace"] = []remote.ChatItem{
		{ID: "refine-user", Kind: "user", Text: "让聊天成为主角，保留现有工具和项目工作流"},
		{ID: "refine-orchestrator", Kind: "assistant", Text: "我先看一遍现有布局和检查器，再按同一套页头收口。改动集中在留白、行高和状态层级，不动三栏结构。"},
		{
			ID: "refine-tool", Kind: "tool",
			ToolName:    "Bash",
			ToolSummary: "读取 3 个文件 · 运行 go test",
			ToolDetail:  "读取 internal/app/shell.go\n读取 internal/app/view.go\n读取 internal/app/git_panel.go\n$ go test ./...\nok   jijm/internal/app   0.42s",
			ToolDone:    true, ToolOK: true,
		},
		{
			ID: "refine-tool-2", Kind: "tool",
			ToolName:    "Bash",
			ToolSummary: "运行 go test ./internal/remote",
			ToolDetail:  "$ go test ./internal/remote/...\nok   jijm/internal/remote   0.18s",
			ToolDone:    true, ToolOK: true,
		},
		{ID: "refine-run", Kind: "run", RunID: "t7"},
		{
			ID: "refine-approval", Kind: "permission",
			Text:            "git push origin master",
			PermissionID:    1,
			PermissionState: "pending",
			PermissionNote:  "将 2 个提交推送到 origin/master",
		},
	}
	// One person message carries two pictures so the iOS smoke test can
	// exercise chat.image: the refs travel in the snapshot and the bytes are
	// served on demand.
	workspacePNG := solidPNG(96, 64, color.RGBA{R: 0x2f, G: 0x81, B: 0xf7, A: 0xff})
	diffPNG := solidPNG(96, 64, color.RGBA{R: 0xf5, G: 0x9e, B: 0x0b, A: 0xff})
	b.items["refine-workspace"] = append(b.items["refine-workspace"], remote.ChatItem{
		ID:   "refine-user-images",
		Kind: "user",
		Text: "两张界面截图",
		Images: []remote.ChatImageRef{
			{Index: 0, Name: "workspace.png", MediaType: "image/png"},
			{Index: 1, Name: "diff.png", MediaType: "image/png"},
		},
		HasImages: true,
	})
	b.images[fixtureImageKey{"refine-workspace", "refine-user-images", 0}] = remote.ChatImageResult{
		MediaType: "image/png", Width: 96, Height: 64, Data: workspacePNG,
	}
	b.images[fixtureImageKey{"refine-workspace", "refine-user-images", 1}] = remote.ChatImageResult{
		MediaType: "image/png", Width: 96, Height: 64, Data: diffPNG,
	}
	// A dedicated thread whose only card is the pending AskUserQuestion, so
	// the phone can open it without competing with the approval and image
	// cards for scroll position.
	b.items["answer-question"] = []remote.ChatItem{
		{ID: "question-user", Kind: "user", Text: "先确认两个问题再动手。"},
		{
			ID:              "question-card",
			Kind:            "permission",
			PermissionID:    1,
			PermissionState: "pending",
			Questions: []remote.ChatQuestion{
				{
					Header:   "范围",
					Question: "这次先改哪一块？",
					Options: []remote.ChatQuestionOption{
						{Label: "聊天布局", Description: "留白、行高和消息宽度"},
						{Label: "检查器", Description: "五页共用同一套页头"},
						{Label: "两者都改", Description: "一起收口，改动更大"},
					},
				},
				{
					Header:      "验证",
					Question:    "还需要补哪些验证？",
					MultiSelect: true,
					Options: []remote.ChatQuestionOption{
						{Label: "窄窗口截图", Description: "确认断点处不塌"},
						{Label: "键盘导航", Description: "焦点顺序和快捷键"},
						{Label: "单元测试", Description: "补布局投影的用例"},
					},
				},
			},
		},
	}
	b.items["review-the-git-split"] = []remote.ChatItem{
		{ID: "review-user", Kind: "user", Text: "检查 split 模式和窄窗口下的 diff"},
		{ID: "review-orchestrator", Kind: "assistant", Text: "diff 已按文件分组，合计 4 个文件。左右分栏在窄窗口下会自动收起次要栏。"},
		{ID: "review-run", Kind: "run", RunID: "t5"},
		{
			ID: "review-markdown", Kind: "assistant", Text: strings.Join([]string{
				"## 审阅结论",
				"",
				"**split 模式**已经就绪，*窄窗口*会自动收起次要栏。",
				"",
				"- `internal/app/git_panel.go`：左右分栏状态",
				"- `internal/app/view.go`：窄屏断点",
				"- 细节见 [diff 说明](https://example.com/jijm/diff)",
				"",
				"```go",
				"func split(diff string) []Hunk {",
				"\treturn parseHunks(diff)",
				"}",
				"```",
				"",
				"```mermaid",
				"flowchart TD",
				"  A[Chat] --> B{Needs answer?}",
				"  B -->|Yes| C[AskUserQuestion]",
				"  B -->|No| D[Apply patch]",
				"```",
				"",
				"### 数学检查",
				"",
				"行内公式 $\\int_0^1 x^2 \\, dx = \\frac{1}{3}$。",
				"",
				"$$",
				"\\sum_{i=1}^{n} i = \\frac{n(n+1)}{2}",
				"$$",
			}, "\n"),
		},
	}
	b.items["ship-preview-2"] = []remote.ChatItem{
		{ID: "ship-user", Kind: "user", Text: "推送 preview.2 预览版"},
		{ID: "ship-orchestrator", Kind: "assistant", Text: "改动已就绪，签名和发布检查都通过，等待推送审批。"},
		{ID: "ship-run", Kind: "run", RunID: "t9"},
		{
			ID: "ship-approval", Kind: "permission",
			Text:            "git push origin master",
			PermissionID:    2,
			PermissionState: "pending",
			PermissionNote:  "将 2 个提交推送到 origin/master",
		},
	}
	b.items["docs-pass"] = []remote.ChatItem{
		{ID: "docs-user", Kind: "user", Text: "更新架构文档"},
		{ID: "docs-orchestrator", Kind: "assistant", Text: "[README.md](README.md) 已更新，补充了 sidecar 与 capability manager 的边界。"},
		{ID: "docs-run", Kind: "run", RunID: "t3"},
	}
	b.items["sidebar-counts"] = []remote.ChatItem{
		{ID: "sidebar-user", Kind: "user", Text: "把侧栏的计数补上"},
		{ID: "sidebar-orchestrator", Kind: "assistant", Text: "计数已经和项目过滤对齐，改动已合并到 master。"},
	}
	b.items["icon-audit"] = []remote.ChatItem{
		{ID: "icon-user", Kind: "user", Text: "对齐图标和发丝线"},
		{ID: "icon-orchestrator", Kind: "assistant", Text: "26 个图标已对齐到统一的 1.6px 描边和 24px 画布。"},
	}
	scrollNotes := []string{
		"先确认滚动锚点的行为，再决定要不要改跟随策略。",
		"这条消息比上一条长一些，用来制造不同高度的消息行。",
		"键盘收起之后内容高度会变化，需要留意。",
		"从底部往上滑的时候，旧消息是逐步出现的。",
		"长对话里最容易暴露跳转问题的位置是接近底部的位置。",
	}
	scrollItems := make([]remote.ChatItem, 0, 96)
	for i := 0; i < 96; i++ {
		id := fmt.Sprintf("scroll-%03d", i)
		switch i % 6 {
		case 0, 1:
			scrollItems = append(scrollItems, remote.ChatItem{
				ID: id, Kind: "user",
				Text: fmt.Sprintf("第 %d 条：%s", i+1, scrollNotes[i%len(scrollNotes)]),
			})
		case 2:
			scrollItems = append(scrollItems, remote.ChatItem{
				ID: id, Kind: "assistant",
				Text: fmt.Sprintf("收到第 %d 条。%s", i+1, strings.Repeat("我把结论和验证步骤一起记下来，方便回看。", (i%3)+1)),
			})
		case 3:
			scrollItems = append(scrollItems, remote.ChatItem{
				ID: id, Kind: "tool", ToolName: "Bash",
				ToolSummary: fmt.Sprintf("检查第 %d 组文件", i/6+1),
				ToolDetail:  fmt.Sprintf("$ go test ./internal/...\nok   jijm/internal/remote   0.%02ds", i%90),
				ToolDone:    true, ToolOK: true,
			})
		case 4:
			scrollItems = append(scrollItems, remote.ChatItem{
				ID: id, Kind: "assistant",
				Text: strings.Join([]string{
					fmt.Sprintf("### 第 %d 段小结", i/6+1),
					"",
					"- 滚动位置保持稳定",
					"- 新消息只提示，不抢位置",
					"- `ThreadScroll` 的判定需要复核",
				}, "\n"),
			})
		case 5:
			scrollItems = append(scrollItems, remote.ChatItem{
				ID: id, Kind: "assistant",
				Text: fmt.Sprintf("长段落 %d：%s", i+1, strings.Repeat("这一行故意写长，用来制造更高的消息行和高低交错的内容高度。", (i%4)+1)),
			})
		}
	}
	scrollPNG := solidPNG(96, 64, color.RGBA{R: 0x34, G: 0xa8, B: 0x53, A: 0xff})
	scrollItems = append(scrollItems, remote.ChatItem{
		ID: "scroll-image", Kind: "user", Text: "截图",
		Images:    []remote.ChatImageRef{{Index: 0, Name: "scroll.png", MediaType: "image/png"}},
		HasImages: true,
	})
	b.images[fixtureImageKey{"scroll-lab", "scroll-image", 0}] = remote.ChatImageResult{
		MediaType: "image/png", Width: 96, Height: 64, Data: scrollPNG,
	}
	b.items["scroll-lab"] = scrollItems
	// The project bots come first in the list and sort under today, and the
	// failing chat exists so the board's 异常 group has a real jump target.
	b.chats = append(fixtureBotChats(todayAt), b.chats...)
	b.items["bot-jijm"] = []remote.ChatItem{
		{ID: "bot-jijm-summary", Kind: "assistant", Text: "看板已更新：2 个 chat 等你处理，1 个异常。"},
		{ID: "bot-jijm-report", Kind: "assistant", Text: "「整理移动端看板」已经标成完成，剩下 core 上限要复核。"},
	}
	b.items["bot-design-system"] = []remote.ChatItem{
		{ID: "bot-ds-summary", Kind: "assistant", Text: "图标审计还有一个 chat 在跑，完成后我再汇报。"},
	}
	b.items["flaky-deploy"] = []remote.ChatItem{
		{ID: "flaky-user", Kind: "user", Text: "重新部署 preview.2"},
		{ID: "flaky-orchestrator", Kind: "assistant", Text: "部署脚本在第二步退出，退出码 1；日志已留在终端。"},
		{ID: "flaky-run", Kind: "run", RunID: "t9"},
	}
	for _, chat := range b.chats {
		b.chatVersions[chat.ID] = 1
	}

	b.terminals["t7"] = strings.Join([]string{
		"✻ Welcome to Claude Code",
		"  cwd: /Users/apple115/Develop/jijm",
		"",
		"> 让聊天成为主角，保留现有工具和项目工作流",
		"",
		"● 界面调整",
		"  - 统一阅读宽度和留白",
		"  - 工具活动收成一行",
		"  - 检查器五页共用同一套页头",
		"",
		"✓ 布局检查通过",
		"✻ 正在检查小窗口布局…",
	}, "\n")
	b.terminals["t9"] = strings.Join([]string{
		"✻ Welcome to Claude Code",
		"  cwd: /Users/apple115/Develop/jijm",
		"",
		"> 推送 preview.2 预览版",
		"",
		"✓ 发布检查通过",
		"✻ 等待推送审批…",
	}, "\n")
	b.terminals["t5"] = strings.Join([]string{
		"✻ Welcome to Claude Code",
		"  cwd: /Users/apple115/Develop/jijm",
		"",
		"> 检查 git 分栏和窄窗口 diff",
		"",
		"✓ 检查完成",
	}, "\n")
	b.terminals["t3"] = strings.Join([]string{
		"✻ Welcome to Claude Code",
		"  cwd: /Users/apple115/Develop/jijm",
		"",
		"> 更新架构文档",
		"",
		"✓ docs/architecture.md 已更新",
	}, "\n")
	return b
}

// Snapshot implements remote.Backend.
func (b *fixtureBackend) Snapshot() remote.Snapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return remote.Snapshot{
		Version:  b.version,
		Chats:    append([]remote.ChatSummary(nil), b.chats...),
		Runs:     append([]remote.RunSummary(nil), b.runs...),
		Projects: append([]remote.ProjectSummary(nil), b.projects...),
	}
}

// Chat implements remote.Backend.
func (b *fixtureBackend) Chat(chatID string) (remote.ChatSnapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	items, ok := b.items[chatID]
	if !ok {
		return remote.ChatSnapshot{}, remote.ErrUnknownChat
	}
	return remote.ChatSnapshot{
		Version: b.chatVersions[chatID],
		Items:   append([]remote.ChatItem(nil), items...),
	}, nil
}

// SubscribeChat implements remote.Backend.
func (b *fixtureBackend) SubscribeChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	return nil
}

// Send implements remote.Backend: it appends the user row plus a canned
// orchestrator reply so the phone sees the round trip in the next snapshot.
// The reply stays "running" like a live turn, so the composer shows its stop
// button until chat.interrupt settles it. Uploaded pictures are kept in
// memory and served back through ChatImage, exactly like the desktop serves a
// person's own attachments.
func (b *fixtureBackend) Send(chatID, text, itemID string, uploads []remote.ChatImageUpload, attachments []remote.ChatAttachmentUpload) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	text = strings.TrimSpace(text)
	id := itemID
	if id == "" {
		id = b.itemID("sent")
	}
	item := remote.ChatItem{ID: id, Kind: "user", Text: text, ExecState: "done", ExecAttempt: 1}
	for i, upload := range uploads {
		item.Images = append(item.Images, remote.ChatImageRef{
			Index:     i,
			Name:      upload.Name,
			MediaType: upload.MediaType,
		})
		width, height := imageSize(upload.Data)
		b.images[fixtureImageKey{chatID: chatID, itemID: item.ID, index: i}] = remote.ChatImageResult{
			MediaType: upload.MediaType,
			Width:     width,
			Height:    height,
			Data:      upload.Data,
		}
	}
	item.HasImages = len(item.Images) > 0
	for i, upload := range attachments {
		item.Attachments = append(item.Attachments, remote.ChatAttachmentRef{
			Index: i, BlobID: upload.BlobID, Name: upload.Name,
			MediaType: upload.MediaType, Size: upload.Size,
		})
	}
	item.HasAttachments = len(item.Attachments) > 0
	b.items[chatID] = append(b.items[chatID], item)
	b.items[chatID] = append(b.items[chatID], remote.ChatItem{
		ID:          b.itemID("reply"),
		Kind:        "assistant",
		Text:        "收到。我会继续盯着这次运行，有变化就同步。",
		ExecState:   "running",
		ExecAttempt: 1,
	})
	b.bumpChatLocked(chatID)
	preview := text
	if preview == "" {
		preview = "图片"
	}
	if preview == "图片" && len(attachments) > 0 {
		preview = "附件"
	}
	for i := range b.chats {
		if b.chats[i].ID == chatID {
			b.chats[i].Preview = preview
			b.chats[i].UpdatedMS = time.Now().UnixMilli()
			if b.chats[i].Status == "idle" || b.chats[i].Status == "done" {
				b.chats[i].Status = "running"
			}
		}
	}
	b.version++
	if chatID == "scroll-lab" {
		go b.streamScrollLab()
	}
	return nil
}

// NewChat implements remote.Backend.
func (b *fixtureBackend) NewChat(projectID string) (string, error) {
	return b.CreateChat(remote.NewChatParams{ProjectID: projectID})
}

// CreateChat implements remote.ClientChatCreator.
func (b *fixtureBackend) CreateChat(params remote.NewChatParams) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	chatID := strings.ToLower(strings.TrimSpace(params.ChatID))
	if chatID != "" {
		for i := range b.chats {
			if b.chats[i].ID == chatID {
				if params.AutoTitle != nil && !*params.AutoTitle && strings.TrimSpace(params.Title) != "" {
					b.chats[i].Title = strings.TrimSpace(params.Title)
					b.version++
				}
				return chatID, nil
			}
		}
	} else {
		b.nextID++
		chatID = fmt.Sprintf("fixture-chat-%d", b.nextID)
	}
	title := strings.TrimSpace(params.Title)
	if title == "" {
		title = "新对话"
	}
	name := params.ProjectID
	for _, project := range b.projects {
		if project.ID == params.ProjectID {
			name = project.Name
			break
		}
	}
	b.chats = append([]remote.ChatSummary{{
		ID:          chatID,
		Title:       title,
		ProjectID:   params.ProjectID,
		ProjectName: name,
		UpdatedMS:   time.Now().UnixMilli(),
		Preview:     "新对话已就绪",
		Status:      "idle",
	}}, b.chats...)
	b.items[chatID] = []remote.ChatItem{{
		ID:   chatID + "-assistant",
		Kind: "assistant",
		Text: "新对话已就绪。",
	}}
	b.chatVersions[chatID] = 1
	b.version++
	return chatID, nil
}

// ResolveApproval implements remote.Backend. The pending item becomes
// allowed/denied and a system line is appended, matching the desktop flow.
func (b *fixtureBackend) ResolveApproval(chatID string, permissionID int, allow bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	items, ok := b.items[chatID]
	if !ok {
		return remote.ErrUnknownChat
	}
	for i := range items {
		if items[i].Kind != "permission" || items[i].PermissionID != permissionID {
			continue
		}
		if items[i].PermissionState != "" && items[i].PermissionState != "pending" {
			return remote.ErrStale
		}
		// A question card is answered through chat.answer_question; allowing
		// or denying it would drop the answers the tool waits for.
		if len(items[i].Questions) > 0 {
			return remote.ErrUnsupported
		}
		state, label := "denied", "已拒绝"
		if allow {
			state, label = "allowed", "已允许"
		}
		items[i].PermissionState = state
		b.items[chatID] = append(items, remote.ChatItem{
			ID:   b.itemID("decision"),
			Kind: "notice",
			Text: label,
		})
		b.bumpChatLocked(chatID)
		now := time.Now().UnixMilli()
		for i := range b.chats {
			if b.chats[i].ID != chatID {
				continue
			}
			b.chats[i].NeedsApproval = false
			b.chats[i].UpdatedMS = now
			if allow && b.chats[i].Status == "blocked" {
				b.chats[i].Status = "running"
			}
		}
		if allow {
			for i := range b.runs {
				if b.runs[i].ChatID == chatID && b.runs[i].Status == "blocked" {
					b.runs[i].Status = "working"
					b.runs[i].StatusKind = ""
					b.runs[i].StatusMsg = "已允许，继续执行"
				}
			}
		}
		b.version++
		return nil
	}
	return remote.ErrStale
}

// AnswerQuestion implements remote.Backend. Like the desktop, a question card
// never takes the approval path: the row becomes answered with its answers
// kept, a notice records the decision, and the chat version moves so the next
// publish pushes a delta. An incomplete or unknown-keyed map is rejected
// whole.
func (b *fixtureBackend) AnswerQuestion(chatID string, permissionID int, answers map[string]string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	items, ok := b.items[chatID]
	if !ok {
		return remote.ErrUnknownChat
	}
	for i := range items {
		if items[i].Kind != "permission" || items[i].PermissionID != permissionID {
			continue
		}
		if len(items[i].Questions) == 0 {
			return remote.ErrUnsupported
		}
		if items[i].PermissionState != "" && items[i].PermissionState != "pending" {
			return remote.ErrStale
		}
		valid, ok := fixtureQuestionAnswers(items[i].Questions, answers)
		if !ok {
			return remote.ErrStale
		}
		items[i].PermissionState = "answered"
		items[i].QuestionAnswers = valid
		b.items[chatID] = append(items, remote.ChatItem{
			ID:   b.itemID("answer"),
			Kind: "notice",
			Text: "已回答提问",
		})
		b.bumpChatLocked(chatID)
		b.version++
		return nil
	}
	return remote.ErrStale
}

// fixtureQuestionAnswers validates answers keyed by question text, trimming
// each value. Every question must be answered and no unknown key may remain.
func fixtureQuestionAnswers(questions []remote.ChatQuestion, answers map[string]string) (map[string]string, bool) {
	if len(questions) == 0 || len(answers) == 0 {
		return nil, false
	}
	out := make(map[string]string, len(questions))
	for _, question := range questions {
		answer := strings.TrimSpace(answers[question.Question])
		if answer == "" {
			return nil, false
		}
		out[question.Question] = answer
	}
	if len(out) != len(answers) {
		return nil, false
	}
	return out, true
}

// Interrupt implements remote.Backend.
func (b *fixtureBackend) Interrupt(runID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.runs {
		if b.runs[i].ID != runID {
			continue
		}
		b.runs[i].State = "finished"
		b.runs[i].Status = "done"
		b.runs[i].StatusMsg = "已中断"
		b.runs[i].FinishedMS = time.Now().UnixMilli()
		b.version++
		return nil
	}
	return remote.ErrUnknownRun
}

// SendRunKeys implements remote.Backend. The fixture's terminal text is
// canned, so there is no live worker to type the named keys into.
func (b *fixtureBackend) SendRunKeys(runID string, keys []string) error { return nil }

// InterruptChat implements remote.Backend. The fixture's only live turn is the
// running reply Send appends: interrupting settles every running row, records a
// system line, and puts the chat back to idle. Like the host, a chat with
// nothing running refuses with ErrNotReady instead of inventing a turn.
func (b *fixtureBackend) InterruptChat(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	items, ok := b.items[chatID]
	if !ok {
		return remote.ErrUnknownChat
	}
	interrupted := false
	for i := range items {
		if items[i].ExecState != "running" {
			continue
		}
		items[i].ExecState = "interrupted"
		interrupted = true
	}
	if !interrupted {
		return remote.ErrNotReady
	}
	b.items[chatID] = append(items, remote.ChatItem{
		ID:   b.itemID("interrupt"),
		Kind: "system",
		Text: "已中断这次运行。",
	})
	now := time.Now().UnixMilli()
	for i := range b.chats {
		if b.chats[i].ID != chatID {
			continue
		}
		b.chats[i].Status = "idle"
		b.chats[i].UpdatedMS = now
	}
	b.bumpChatLocked(chatID)
	b.version++
	return nil
}

// Terminal implements remote.Backend.
func (b *fixtureBackend) Terminal(runID string) (remote.TerminalText, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	text, ok := b.terminals[runID]
	if !ok {
		return remote.TerminalText{}, false
	}
	return remote.TerminalText{
		Text:     text,
		Complete: true,
		AtMS:     time.Now().UnixMilli(),
		Address:  runID,
	}, true
}

// RequestTerminal implements remote.Backend; the fixture's text is already
// in memory, so there is nothing to refresh.
func (b *fixtureBackend) RequestTerminal(runID string) {}

// fixtureShellStatus is the fixture's constant personal-shell projection.
// The fake shell is always connected, so the phone always has something to
// type into.
func fixtureShellStatus() remote.ShellStatusResult {
	return remote.ShellStatusResult{
		State:   "connected",
		Status:  "已连接",
		Host:    "local",
		Cwd:     "/Users/apple115/Develop/jijm",
		Running: true,
	}
}

// ShellState implements remote.Backend.
func (b *fixtureBackend) ShellState() remote.ShellStatusResult {
	return fixtureShellStatus()
}

// ShellText implements remote.Backend with the fixture's plain-text screen.
func (b *fixtureBackend) ShellText() remote.ShellTextResult {
	b.mu.Lock()
	defer b.mu.Unlock()
	return remote.ShellTextResult{
		ShellStatusResult: fixtureShellStatus(),
		Text:              b.shellText,
		AtMS:              time.Now().UnixMilli(),
	}
}

// ShellStart implements remote.Backend. There is nothing to start in the
// fixture, so it is always ready.
func (b *fixtureBackend) ShellStart() error { return nil }

// ShellRestart implements remote.Backend: the fake screen goes back to a
// fresh prompt so the smoke test can see the restart landed.
func (b *fixtureBackend) ShellRestart() error {
	b.mu.Lock()
	b.shellText = fixtureShellPrompt
	b.mu.Unlock()
	return nil
}

// ShellInput implements remote.Backend. Typing is appended as-is; enter
// runs a deterministic canned reply so the smoke test proves input reached
// the shell and output came back.
func (b *fixtureBackend) ShellInput(text string, enter bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.shellText += text
	if !enter {
		return nil
	}
	b.shellText += "\n"
	if cmd := strings.TrimSpace(text); cmd != "" {
		b.shellText += "ran: " + cmd + "\n"
	}
	b.shellText += fixtureShellPrompt
	return nil
}

// ShellKeys implements remote.Backend. Each named key leaves a visible
// marker in the fake screen, so a shortcut from the phone is observable.
func (b *fixtureBackend) ShellKeys(keys []string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, key := range keys {
		b.shellText += fixtureShellKeyMarker(key)
	}
	return nil
}

// fixtureShellKeyMarker renders one named key into the fixture screen.
func fixtureShellKeyMarker(key string) string {
	switch key {
	case "enter":
		return "\n" + fixtureShellPrompt
	case "esc":
		return "^["
	case "tab":
		return "^I"
	case "up":
		return "↑"
	case "down":
		return "↓"
	case "left":
		return "←"
	case "right":
		return "→"
	}
	if strings.HasPrefix(key, "ctrl+") && len(key) == len("ctrl+")+1 {
		return "^" + strings.ToUpper(key[len("ctrl+"):])
	}
	return "<" + key + ">"
}

// ChatCommandsSnapshot implements remote.Backend's optional command surface,
// so the phone's slash palette sees a loaded list without a real sidecar.
func (b *fixtureBackend) ChatCommandsSnapshot(chatID string) (remote.ChatCommandsResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ChatCommandsResult{}, remote.ErrUnknownChat
	}
	return remote.ChatCommandsResult{
		Commands: []remote.ChatCommand{
			{Name: "compact", Description: "压缩上下文，继续当前对话"},
			{Name: "review", Description: "审查当前改动", ArgumentHint: "<path>"},
			{Name: "security-review", Description: "对未提交的改动做安全审查"},
			{Name: "init", Description: "生成项目说明文件"},
			{Name: "btw", Description: "开一个不打断当前对话的侧问", Builtin: true},
		},
		Loaded:   true,
		Revision: 1,
	}, nil
}

// RefreshChatCommands implements remote.ChatCommandsBackend.
func (b *fixtureBackend) RefreshChatCommands(chatID string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	return nil
}

// ChatSettings implements remote.Backend with canned choices, so the phone
// shows all three chips loaded.
func (b *fixtureBackend) ChatSettings(chatID string) (remote.ChatSettings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ChatSettings{}, remote.ErrUnknownChat
	}
	return b.settingsLocked(), nil
}

// SetChatModel implements remote.Backend.
func (b *fixtureBackend) SetChatModel(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	b.settings.model = value
	return nil
}

// SetChatEffort implements remote.Backend.
func (b *fixtureBackend) SetChatEffort(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	b.settings.effort = value
	return nil
}

// SetChatPermission implements remote.Backend.
func (b *fixtureBackend) SetChatPermission(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	b.settings.mode = value
	return nil
}

// SetChatEngine implements remote.Backend.
func (b *fixtureBackend) SetChatEngine(chatID, value string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ErrUnknownChat
	}
	return nil
}

func (b *fixtureBackend) settingsLocked() remote.ChatSettings {
	return remote.ChatSettings{
		Model:        b.settings.model,
		ModelName:    fixtureModelName(b.settings.model),
		ModelsLoaded: true,
		Models: []remote.ChatSettingsChoice{
			{Value: "", Name: "默认"},
			{Value: "sonnet", Name: "Sonnet 4.5"},
			{Value: "opus", Name: "Opus 5.5"},
		},
		Effort:     b.settings.effort,
		EffortName: fixtureEffortName(b.settings.effort),
		Efforts: []remote.ChatSettingsChoice{
			{Value: "", Name: "继承"},
			{Value: "low", Name: "low"},
			{Value: "medium", Name: "medium"},
			{Value: "high", Name: "high"},
			{Value: "xhigh", Name: "xhigh"},
			{Value: "max", Name: "max"},
		},
		Mode:     b.settings.mode,
		ModeName: fixtureModeName(b.settings.mode),
		Modes: []remote.ChatSettingsMode{
			{Value: "dontAsk", Name: "仅 hc", Description: "未预授权的工具直接拒绝、不弹窗"},
			{Value: "default", Name: "询问", Description: "需要额外工具时在聊天里请求授权"},
			{Value: "acceptEdits", Name: "自动编辑", Description: "文件编辑自动允许、其他敏感操作仍请求授权"},
			{Value: "plan", Name: "计划", Description: "只读规划、不执行修改"},
			{Value: "auto", Name: "自动", Description: "分类器判断、无法判断时请求授权"},
		},
	}
}

func fixtureModelName(value string) string {
	switch value {
	case "":
		return "默认"
	case "sonnet":
		return "Sonnet 4.5"
	case "opus":
		return "Opus 5.5"
	default:
		return value
	}
}

func fixtureEffortName(value string) string {
	if value == "" {
		return "继承"
	}
	return value
}

func fixtureModeName(value string) string {
	switch value {
	case "default":
		return "询问"
	case "acceptEdits":
		return "自动编辑"
	case "plan":
		return "计划"
	case "auto":
		return "自动"
	default:
		return "仅 hc"
	}
}

// Host implements remote.HostBackend so the server dispatches git.*, files.*,
// dir.list and github.snapshot through the unified host method table.
func (b *fixtureBackend) Host() host.Host {
	return fixtureHost{b: b}
}

type fixtureHost struct {
	b *fixtureBackend
}

func (h fixtureHost) ID() string { return "fixture" }
func (h fixtureHost) Caps() host.Caps {
	if h.b != nil && h.b.enableTerminals {
		return host.Caps{Version: host.HostAPIVersion, Domains: host.DomainsAll}
	}
	// The fixture serves reads only; announcing the read version keeps a
	// client's write actions off, exactly as an older host build behaves.
	return host.Caps{Version: host.HostWriteAPIVersion - 1, Domains: host.DomainsAll}
}
func (h fixtureHost) Git() host.Git           { return fixtureGit{b: h.b} }
func (h fixtureHost) Files() host.Files       { return fixtureFiles{b: h.b} }
func (h fixtureHost) GitHub() host.GitHub     { return fixtureGitHub{} }
func (h fixtureHost) Terminal() host.Terminal { return fixtureTerminal{} }

type fixtureGit struct{ b *fixtureBackend }

func (g fixtureGit) CanWrite() bool { return false }

func (g fixtureGit) Repos(_ context.Context, _ host.ProjectRef) (host.ReposResult, error) {
	return host.ReposResult{}, remote.ErrUnsupported
}

func (g fixtureGit) Status(_ context.Context, project host.ProjectRef, repo string, limit int) (host.StatusResult, error) {
	if repo != "" {
		return host.StatusResult{}, remote.ErrUnsupported
	}
	return g.b.GitStatus(project.ProjectID, limit)
}

func (g fixtureGit) Worktrees(_ context.Context, _ host.ProjectRef, _ string) (host.WorktreesResult, error) {
	return host.WorktreesResult{}, remote.ErrUnsupported
}

func (g fixtureGit) Branches(_ context.Context, _ host.ProjectRef, _ string) (host.BranchesResult, error) {
	return host.BranchesResult{}, remote.ErrUnsupported
}

func (g fixtureGit) Stashes(_ context.Context, _ host.ProjectRef, _ string) ([]host.Stash, error) {
	return nil, remote.ErrUnsupported
}

func (g fixtureGit) LogSearch(_ context.Context, _ host.ProjectRef, _ string, _ host.LogQuery) ([]host.CommitSummary, error) {
	return nil, remote.ErrUnsupported
}

func (g fixtureGit) FileDiff(_ context.Context, project host.ProjectRef, repo string, entry host.Entry, _ int) (host.FileDiffResult, error) {
	if repo != "" {
		return host.FileDiffResult{}, remote.ErrUnsupported
	}
	return g.b.GitDiff(project.ProjectID, entry)
}

func (g fixtureGit) CommitDiff(_ context.Context, project host.ProjectRef, repo, hash string, contextLines int) (host.DiffResult, error) {
	res, err := g.b.GitCommit(project.ProjectID, repo, hash, contextLines)
	if err != nil {
		return host.DiffResult{}, err
	}
	return host.DiffResult{
		Text:      res.Patch.Text,
		Truncated: res.Patch.Truncated,
		Note:      res.Patch.Note,
		Error:     res.Error,
	}, nil
}

func (g fixtureGit) WorktreeDiff(_ context.Context, _ host.ProjectRef, _ string, _ int) (host.FileDiffResult, error) {
	return host.FileDiffResult{}, remote.ErrUnsupported
}

func (g fixtureGit) Write(_ context.Context, _ host.ProjectRef, _ string, _ host.WriteOp) (host.WriteResult, error) {
	return host.WriteResult{}, remote.ErrUnsupported
}

type fixtureFiles struct{ b *fixtureBackend }

func (f fixtureFiles) CanWrite() bool { return false }

func (f fixtureFiles) List(_ context.Context, project host.ProjectRef, dir string) (host.FilesListResult, error) {
	return f.b.FilesList(project.ProjectID, dir)
}

func (f fixtureFiles) Read(_ context.Context, project host.ProjectRef, path string) (host.FilesReadResult, error) {
	return f.b.FilesRead(project.ProjectID, path)
}

func (f fixtureFiles) Save(_ context.Context, _ host.ProjectRef, _, _, _ string) (host.FilesSaveResult, error) {
	return host.FilesSaveResult{}, remote.ErrUnsupported
}

func (f fixtureFiles) DirList(_ context.Context, _ string) (host.DirListResult, error) {
	return host.DirListResult{}, remote.ErrUnsupported
}

type fixtureGitHub struct{}

func (fixtureGitHub) Snapshot(_ context.Context, _ host.ProjectRef, _ string) (host.GitHubSnapshotResult, error) {
	return host.GitHubSnapshotResult{}, remote.ErrUnsupported
}

func (fixtureGitHub) SearchPullRequests(context.Context, host.ProjectRef, string, host.PullRequestQuery) ([]host.GitHubPullRequest, error) {
	return nil, remote.ErrUnsupported
}

func (fixtureGitHub) PullRequestChecks(context.Context, host.ProjectRef, string, int) ([]host.GitHubCheck, error) {
	return nil, remote.ErrUnsupported
}

func (fixtureGitHub) PullRequestForCommit(context.Context, host.ProjectRef, string, string) (*host.GitHubPullRequest, error) {
	return nil, remote.ErrUnsupported
}

func (fixtureGitHub) PullRequestActivity(context.Context, host.ProjectRef, string, int) (host.GitHubActivity, error) {
	return host.GitHubActivity{}, remote.ErrUnsupported
}

type fixtureTerminal struct{}

func (fixtureTerminal) Attach(_ context.Context, _ host.ProjectRef, _, _ int) (host.Conn, error) {
	return nil, remote.ErrUnsupported
}

// GitStatus returns a canned working tree that
// matches the design's mobile Git rows.
func (b *fixtureBackend) GitStatus(projectID string, limit int) (remote.GitStatusResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasProjectLocked(projectID) {
		return remote.GitStatusResult{}, remote.ErrUnknownProject
	}
	now := time.Now()
	commits := []remote.GitCommitSummary{
		{
			Hash: "9f2c1ab7d3e4f5061728394a5b6c7d8e9f0a1b2c", Short: "9f2c1ab",
			Subject: "feat(mobile): sync open chats with deltas and a local cache",
			Author:  "apple115", TimeMS: now.Add(-90 * time.Minute).UnixMilli(),
		},
		{
			Hash: "07c7db21c3d4e5f60718293a4b5c6d7e8f901234", Short: "07c7db2",
			Subject: "feat(ios): send shortcut keys from the full-screen terminal",
			Author:  "apple115", TimeMS: now.Add(-4 * time.Hour).UnixMilli(),
		},
	}
	// The page follows the client's limit the way the host clamps it.
	if limit <= 0 {
		limit = 20
	}
	if limit < len(commits) {
		commits = commits[:limit]
	}
	return remote.GitStatusResult{
		ProjectID: projectID,
		Branch:    "feat/mobile-delta",
		Upstream:  "origin/feat/mobile-delta",
		Ahead:     2,
		Changed:   3,
		Entries: []remote.GitEntry{
			{X: " ", Y: "M", Path: "internal/remote/server.go"},
			{X: " ", Y: "M", Path: "internal/remote/proto.go"},
			{X: "A", Y: " ", Path: "ios/JijmMobile/Model/LocalCache.swift"},
			{X: " ", Y: "M", Path: "ios/JijmMobile/Views/ChatView.swift"},
		},
		Stat: remote.GitText{Text: strings.Join([]string{
			" internal/remote/proto.go              | 44 ++++++++++++++",
			" internal/remote/server.go             | 98 ++++++++++++++++++++++++++--",
			" ios/JijmMobile/Model/LocalCache.swift | 18 +++++",
			" ios/JijmMobile/Views/ChatView.swift   | 11 ++--",
			" 4 files changed, 158 insertions(+), 13 deletions(-)",
		}, "\n") + "\n"},
		Log: commits,
	}, nil
}

// GitCommit implements remote.Backend: the fixture commits carry a small
// plausible patch, so a remote history row expands like a local one.
func (b *fixtureBackend) GitCommit(projectID, repo, hash string, context int) (remote.GitCommitResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasProjectLocked(projectID) {
		return remote.GitCommitResult{}, remote.ErrUnknownProject
	}
	path := "internal/remote/proto.go"
	if strings.HasPrefix(hash, "07c7db2") {
		path = "ios/JijmMobile/Views/TerminalView.swift"
	}
	return remote.GitCommitResult{
		ProjectID: projectID,
		Hash:      hash,
		Patch: remote.GitText{Text: strings.Join([]string{
			"diff --git a/" + path + " b/" + path,
			"--- a/" + path,
			"+++ b/" + path,
			"@@ -1,4 +1,6 @@",
			" package fixture",
			" ",
			`-import "fmt"`,
			"+import (",
			`+\t"fmt"`,
			`+\t"strings"`,
			"+)",
		}, "\n") + "\n"},
	}, nil
}

// GitDiff implements remote.Backend with a small plausible patch for the
// requested path.
func (b *fixtureBackend) GitDiff(projectID string, entry remote.GitEntry) (remote.GitFileDiffResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasProjectLocked(projectID) {
		return remote.GitFileDiffResult{}, remote.ErrUnknownProject
	}
	path := entry.Path
	result := remote.GitFileDiffResult{Path: path}
	patch := strings.Join([]string{
		"diff --git a/" + path + " b/" + path,
		"--- a/" + path,
		"+++ b/" + path,
		"@@ -1,4 +1,6 @@",
		" package fixture",
		" ",
		`-import "fmt"`,
		"+import (",
		`+	"fmt"`,
		"+	\"strings\"",
		"+)",
	}, "\n") + "\n"
	if entry.X == "?" && entry.Y == "?" {
		result.Untracked = true
		result.Staged = remote.GitText{Text: strings.Join([]string{
			"diff --git a/" + path + " b/" + path,
			"new file mode 100644",
			"--- /dev/null",
			"+++ b/" + path,
			"@@ -0,0 +1,3 @@",
			"+package fixture",
			"+",
			"+// new file",
		}, "\n") + "\n"}
		return result, nil
	}
	if entry.X != " " {
		result.Staged = remote.GitText{Text: patch}
	}
	if entry.Y != " " {
		result.Work = remote.GitText{Text: patch}
	}
	return result, nil
}

// The fixture's read-only project tree, served by files.list and files.read.
// It stays in memory so the smoke test exercises the real encrypted frames
// without depending on this repository's working tree.
const (
	fixtureReadmeText = "# jijm fixture\n\nThis README is served by the fixture's files.read.\n"
	fixtureMainGoText = "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hello from the fixture\")\n}\n"
)

var fixtureFileTexts = map[string]string{
	"README.md":   fixtureReadmeText,
	"src/main.go": fixtureMainGoText,
}

// FilesList implements remote.FilesBackend with a small deterministic tree:
// the project root holds README.md and src/, and src/ holds main.go.
func (b *fixtureBackend) FilesList(projectID, dir string) (remote.FilesListResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasProjectLocked(projectID) {
		return remote.FilesListResult{}, remote.ErrUnknownProject
	}
	if strings.Contains(dir, "..") {
		return remote.FilesListResult{}, remote.ErrFileInvalid
	}
	switch strings.Trim(strings.TrimSpace(dir), "/") {
	case "":
		return remote.FilesListResult{
			Path: "",
			Entries: []remote.FileEntry{
				{Name: "src", Path: "src", Dir: true},
				{Name: "README.md", Path: "README.md", Size: int64(len(fixtureReadmeText))},
			},
		}, nil
	case "src":
		return remote.FilesListResult{
			Path: "src",
			Entries: []remote.FileEntry{
				{Name: "main.go", Path: "src/main.go", Size: int64(len(fixtureMainGoText))},
			},
		}, nil
	default:
		return remote.FilesListResult{}, remote.ErrFileInvalid
	}
}

// FilesRead implements remote.FilesBackend from the same in-memory tree.
func (b *fixtureBackend) FilesRead(projectID, filePath string) (remote.FilesReadResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.hasProjectLocked(projectID) {
		return remote.FilesReadResult{}, remote.ErrUnknownProject
	}
	if strings.Contains(filePath, "..") {
		return remote.FilesReadResult{}, remote.ErrFileInvalid
	}
	rel := strings.Trim(strings.TrimSpace(filePath), "/")
	text, ok := fixtureFileTexts[rel]
	if !ok {
		return remote.FilesReadResult{}, remote.ErrFileInvalid
	}
	return remote.FilesReadResult{
		Path: rel,
		Size: int64(len(text)),
		Text: text,
	}, nil
}

// ChatImage implements remote.Backend: the fixture's pictures are generated
// in memory, so there is no file to read or re-encode.
func (b *fixtureBackend) ChatImage(chatID, itemID string, index int) (remote.ChatImageResult, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.items[chatID]; !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownChat
	}
	result, ok := b.images[fixtureImageKey{chatID: chatID, itemID: itemID, index: index}]
	if !ok {
		return remote.ChatImageResult{}, remote.ErrUnknownImage
	}
	return result, nil
}

// imageSize reads an uploaded picture's dimensions. The fixture accepts any
// bytes the protocol validated; an undecodable file still serves back with
// zero dimensions, which the phone treats as unknown.
func imageSize(data []byte) (int, int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// solidPNG returns a small valid PNG of one color.
func solidPNG(w, h int, c color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	draw.Draw(img, img.Bounds(), &image.Uniform{C: c}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

func (b *fixtureBackend) hasProjectLocked(projectID string) bool {
	for _, project := range b.projects {
		if project.ID == projectID {
			return true
		}
	}
	return false
}

func (b *fixtureBackend) itemID(kind string) string {
	b.nextID++
	return fmt.Sprintf("fixture-%s-%d", kind, b.nextID)
}

func (b *fixtureBackend) bumpChatLocked(chatID string) {
	b.chatVersions[chatID]++
}

func (b *fixtureBackend) streamScrollLab() {
	b.mu.Lock()
	reply := -1
	for i := range b.items["scroll-lab"] {
		item := b.items["scroll-lab"][i]
		if item.Kind == "assistant" && item.ExecState == "running" {
			reply = i
		}
	}
	b.mu.Unlock()
	chunks := []string{"正在", "同步", "运行", "状态", "…", "已确认", "第", "一", "批", "更新", "。", "\n"}
	for step := 0; step < 240; step++ {
		time.Sleep(50 * time.Millisecond)
		b.mu.Lock()
		if reply >= 0 && reply < len(b.items["scroll-lab"]) {
			b.items["scroll-lab"][reply].Text += chunks[step%len(chunks)]
		}
		b.bumpChatLocked("scroll-lab")
		b.version++
		b.mu.Unlock()
	}
	b.mu.Lock()
	if reply >= 0 && reply < len(b.items["scroll-lab"]) {
		b.items["scroll-lab"][reply].ExecState = "done"
	}
	for i := range b.chats {
		if b.chats[i].ID == "scroll-lab" {
			b.chats[i].Status = "done"
			b.chats[i].UpdatedMS = time.Now().UnixMilli()
		}
	}
	b.bumpChatLocked("scroll-lab")
	b.version++
	b.mu.Unlock()
}
