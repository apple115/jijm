package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"jijm/internal/core"
	"jijm/internal/hostcore"
	"jijm/internal/localstore"
	"jijm/internal/remote"
)

func freeUDPPort(t *testing.T) int {
	t.Helper()
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatalf("reserve UDP port: %v", err)
	}
	port := conn.LocalAddr().(*net.UDPAddr).Port
	if err := conn.Close(); err != nil {
		t.Fatalf("release UDP port: %v", err)
	}
	return port
}

func writeMobileFile(t *testing.T, path string, enabled bool, port int) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"enabled": enabled, "port": port})
	if err != nil {
		t.Fatalf("marshal mobile.json: %v", err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatalf("write mobile.json: %v", err)
	}
}

func readMobileFile(t *testing.T, path string) struct {
	Enabled bool            `json:"enabled"`
	Port    int             `json:"port"`
	Devices []remote.Device `json:"devices"`
} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mobile.json: %v", err)
	}
	var cfg struct {
		Enabled bool            `json:"enabled"`
		Port    int             `json:"port"`
		Devices []remote.Device `json:"devices"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mobile.json: %v", err)
	}
	return cfg
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForText(t *testing.T, b *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %q in stderr; got %q", want, b.String())
}

func tempHostPaths(t *testing.T) (settings, mobile string) {
	t.Helper()
	dir := t.TempDir()
	settings = filepath.Join(dir, "settings.json")
	mobile = filepath.Join(dir, "mobile.json")
	t.Setenv("JIJM_SETTINGS", settings)
	t.Setenv("JIJM_MOBILE", mobile)
	t.Setenv("JIJM_DOCS", filepath.Join(dir, "docs"))
	t.Setenv("JIJM_HOSTS", filepath.Join(dir, "hosts.json"))

	t.Setenv("JIJM_HC", filepath.Join(dir, "missing-hc"))
	return settings, mobile
}

func TestPairPrintsOneURIAndStatusReportsIt(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile, "--name", "iPhone",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("pair exit = %d, stderr = %q", code, stderr.String())
	}

	uri := strings.TrimSpace(stdout.String())
	if uri == "" {
		t.Fatalf("pair printed no URI; stderr = %q", stderr.String())
	}
	if strings.ContainsAny(uri, " \t\n") {
		t.Fatalf("stdout is not exactly one URI: %q", uri)
	}
	pairing, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatalf("parse printed pairing uri: %v", err)
	}
	if pairing.DeviceName != "iPhone" {
		t.Fatalf("pairing device name = %q, want iPhone", pairing.DeviceName)
	}
	if pairing.Port != port {
		t.Fatalf("pairing port = %d, want %d", pairing.Port, port)
	}
	if len(pairing.PSK) != remote.PSKSize {
		t.Fatalf("pairing psk is %d bytes, want %d", len(pairing.PSK), remote.PSKSize)
	}

	cfg := readMobileFile(t, mobile)
	if !cfg.Enabled {
		t.Fatalf("mobile.json enabled = false after pair")
	}
	if cfg.Port != port {
		t.Fatalf("mobile.json port = %d, want %d", cfg.Port, port)
	}
	if len(cfg.Devices) != 1 || cfg.Devices[0].Name != "iPhone" {
		t.Fatalf("mobile.json devices = %+v, want one iPhone", cfg.Devices)
	}
	if !bytes.Equal(cfg.Devices[0].PSK, pairing.PSK) {
		t.Fatalf("mobile.json psk does not match the printed URI")
	}

	stdout.Reset()
	stderr.Reset()
	code = run(context.Background(), []string{
		"status", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"enabled: true", fmt.Sprintf("port: %d", port), "iPhone"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output %q does not contain %q", text, want)
		}
	}
	if strings.Contains(text, "psk") || strings.Contains(text, uri) {
		t.Fatalf("status leaked the pairing URI or psk: %q", text)
	}
}

func TestPairDoesNotWriteConfigWhenTheSavedRelayCannotBePaired(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	t.Setenv("JIJM_DOCS", filepath.Join(filepath.Dir(settings), "docs"))
	previous := []byte(`{"enabled":false,"relay":{"enabled":true,"url":"https://relay.example","room":"invalid","host_key":"key"}}`)
	if err := os.WriteFile(mobile, previous, 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"pair", "--no-qr"}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "pairing relay room") {
		t.Fatalf("pair exit=%d, stdout bytes=%d, stderr=%q", code, stdout.Len(), stderr.String())
	}
	saved, err := os.ReadFile(mobile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(saved, previous) {
		t.Fatal("failed pairing rewrote mobile.json")
	}
}

func TestPairPrintsQRToStderr(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("pair exit = %d, stderr = %q", code, stderr.String())
	}

	uri := strings.TrimSpace(stdout.String())
	if _, err := remote.ParsePairingURI(uri); err != nil {
		t.Fatalf("parse printed pairing uri: %v", err)
	}
	if got := strings.Count(strings.TrimSuffix(stdout.String(), "\n"), "\n"); got != 0 {
		t.Fatalf("stdout has %d extra lines, want exactly one URI: %q", got, stdout.String())
	}

	wantQR, err := terminalQR(uri)
	if err != nil {
		t.Fatalf("render expected QR: %v", err)
	}
	if !strings.Contains(stderr.String(), wantQR) {
		t.Fatalf("stderr does not contain a QR of the printed URI")
	}
	if !strings.Contains(stderr.String(), "scan") {
		t.Fatalf("stderr QR has no scanning hint: %q", stderr.String())
	}
}

func TestPairNoQRSuppressesQR(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile, "--no-qr",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("pair exit = %d, stderr = %q", code, stderr.String())
	}

	uri := strings.TrimSpace(stdout.String())
	if _, err := remote.ParsePairingURI(uri); err != nil {
		t.Fatalf("parse printed pairing uri: %v", err)
	}
	for _, marker := range []string{"\x1b[", "▀", "▄", "scan"} {
		if strings.Contains(stderr.String(), marker) {
			t.Fatalf("stderr still contains QR marker %q: %q", marker, stderr.String())
		}
	}
}

func readRelayConfig(t *testing.T, path string) struct {
	Enabled bool   `json:"enabled"`
	Only    bool   `json:"only"`
	URL     string `json:"url"`
	Room    string `json:"room"`
	HostKey string `json:"host_key"`
} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read mobile.json: %v", err)
	}
	var cfg struct {
		Relay struct {
			Enabled bool   `json:"enabled"`
			Only    bool   `json:"only"`
			URL     string `json:"url"`
			Room    string `json:"room"`
			HostKey string `json:"host_key"`
		} `json:"relay"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("parse mobile.json: %v", err)
	}
	return cfg.Relay
}

func TestRelayCommandAndPairRelayOnlyEndToEnd(t *testing.T) {
	settings, mobile := tempHostPaths(t)

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"relay", "--settings", settings, "--mobile", mobile,
		"--url", "https://relay.example.workers.dev", "--enable", "--only",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("relay exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "enabled=true only=true") {
		t.Fatalf("relay output %q does not report the enabled relay-only state", stdout.String())
	}
	relay := readRelayConfig(t, mobile)
	if !relay.Enabled || !relay.Only || relay.URL != "https://relay.example.workers.dev" {
		t.Fatalf("saved relay = %+v, want enabled relay-only at the given URL", relay)
	}
	if relay.Room == "" || relay.HostKey == "" {
		t.Fatalf("relay room/host_key were not generated: %+v", relay)
	}
	if strings.Contains(stdout.String(), relay.HostKey) || strings.Contains(stdout.String(), relay.Room) {
		t.Fatal("relay output leaked the room or host key")
	}

	// Pairing after enabling relay-only (no flag needed now) carries no
	// direct addresses and names the relay.
	stdout.Reset()
	stderr.Reset()
	code = run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile, "--no-qr",
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("pair exit = %d, stderr = %q", code, stderr.String())
	}
	pairing, err := remote.ParsePairingURI(strings.TrimSpace(stdout.String()))
	if err != nil {
		t.Fatalf("parse printed pairing uri: %v", err)
	}
	if len(pairing.Hosts) != 0 {
		t.Fatalf("pairing hosts = %v, want none in relay-only mode", pairing.Hosts)
	}
	// PairingURI canonicalizes https:// to wss://.
	if pairing.Relay != "wss://"+strings.TrimPrefix(relay.URL, "https://") || pairing.Room != relay.Room {
		t.Fatalf("pairing relay/room = %q/%q, want the configured relay", pairing.Relay, pairing.Room)
	}
}

func TestPairRelayOnlyWithoutRelayFails(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	writeMobileFile(t, mobile, false, freeUDPPort(t))

	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"pair", "--settings", settings, "--mobile", mobile, "--no-qr", "--relay-only",
	}, &stdout, &stderr)
	if code != 1 || stdout.Len() != 0 {
		t.Fatalf("pair exit=%d, stdout bytes=%d, stderr=%q", code, stdout.Len(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "仅中转模式") {
		t.Fatalf("stderr %q does not explain relay-only needs a relay", stderr.String())
	}
	if relay := readRelayConfig(t, mobile); relay.Only {
		t.Fatal("failed relay-only pairing latched relay.only")
	}
}

func TestStatusWithoutConfigIsQuiet(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{
		"status", "--settings", settings, "--mobile", mobile,
	}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("status exit = %d, stderr = %q", code, stderr.String())
	}
	text := stdout.String()
	for _, want := range []string{"enabled: false", fmt.Sprintf("port: %d", remote.DefaultPort), "listening: false"} {
		if !strings.Contains(text, want) {
			t.Fatalf("status output %q does not contain %q", text, want)
		}
	}
	if !strings.Contains(text, "devices: 0") {
		t.Fatalf("fresh status output %q does not report zero devices", text)
	}
}

func TestRunExitsOnCancel(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, true, port)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"run", "--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	}()

	waitForText(t, &stderr, "listening on UDP")
	cancel()

	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("run did not exit after cancel; stderr = %q", stderr.String())
	}

	text := stderr.String()
	if !strings.Contains(text, fmt.Sprintf(":%d", port)) {
		t.Fatalf("run status line %q does not name port %d", text, port)
	}
	if !strings.Contains(text, "0 paired") {
		t.Fatalf("run status line %q does not name the paired count", text)
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{Port: port})
	if err != nil {
		t.Fatalf("port %d still bound after run exited: %v", port, err)
	}
	_ = conn.Close()
}

func TestRunServesAndPersistsPairedWorkspace(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	claudePath := filepath.Join(filepath.Dir(settings), "claude-fixture")
	if err := os.WriteFile(claudePath, []byte(`#!/bin/sh
while IFS= read -r request; do
  case "$request" in
    *'Check the project tools'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"bot-fixture"}'
      printf '%s\n' '{"type":"result","subtype":"success","result":"{\"calls\":[{\"tool\":\"project_board\",\"args\":{}},{\"tool\":\"chat_new\",\"args\":{\"title\":\"Delegated work\",\"brief\":\"Complete the fixture task\"}}],\"reply\":\"\"}"}'
      ;;
    *'Tool results (JSON)'*)
      reply='Missing project tool results'
      case "$request" in
        *'Bot fixture project'*'Delegated work'*) reply='Project tools completed' ;;
      esac
      printf '{"type":"result","subtype":"success","result":"{\\"calls\\":[],\\"reply\\":\\"%s\\"}"}\n' "$reply"
      ;;
    *'Complete the fixture task'*)
      printf '%s\n' '{"type":"system","subtype":"init","session_id":"work-fixture"}'
      printf '%s\n' '{"type":"assistant","message":{"content":[{"type":"text","text":"Delegated task completed"}]}}'
      printf '%s\n' '{"type":"result","subtype":"success","result":"Delegated task completed"}'
      ;;
    *)
      printf '%s\n' '{"type":"result","subtype":"success","result":"{\"calls\":[],\"reply\":\"\"}"}'
      ;;
  esac
done
`), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("JIJM_CLAUDE", claudePath)
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, true, port)
	uri, err := pairMobileDevice("iPhone", false)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := remote.ParsePairingURI(uri)
	if err != nil {
		t.Fatal("the host produced an invalid pairing URI")
	}
	docs, err := localstore.OpenService(core.LocalDocsDir())
	if err != nil {
		t.Fatal(err)
	}
	project := core.Project{ID: "91dd6eaf", Name: "Project", Path: t.TempDir()}
	if err := docs.UpsertProject(project); err != nil {
		_ = docs.Close()
		t.Fatal(err)
	}
	if err := docs.Close(); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var stderr lockedBuffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"run"}, &bytes.Buffer{}, &stderr) }()
	waitForText(t, &stderr, "listening on UDP")
	client, err := remote.Dial(ctx, remote.ClientConfig{
		Addrs: []string{fmt.Sprintf("127.0.0.1:%d", port)}, CertFingerprint: pair.CertFingerprint,
		DeviceID: pair.DeviceID, DeviceName: pair.DeviceName, PSK: pair.PSK,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	var created struct {
		ChatID string `json:"chat_id"`
	}
	if err := client.Call(ctx, "chat.new", map[string]string{"project_id": project.ID}, &created); err != nil {
		t.Fatal(err)
	}
	if created.ChatID == "" {
		t.Fatal("chat.new returned no chat id")
	}
	if err := client.Call(ctx, "chat.open", map[string]string{"chat_id": created.ChatID}, nil); err != nil {
		t.Fatal(err)
	}
	var independent remote.BotCreateResult
	if err := client.Call(ctx, "bot.create", map[string]string{"name": "Helper"}, &independent); err != nil {
		t.Fatal(err)
	}
	botChatID := independent.ChatID
	if independent.ProjectID == project.ID || botChatID != hostcore.BotChatID(independent.ProjectID, independent.BotID) {
		t.Fatalf("independent bot = %+v", independent)
	}
	var owner remote.BotOwnerResult
	if err := client.Call(ctx, "bot.owner", map[string]string{"project_id": project.ID, "home_id": independent.ProjectID, "bot_id": independent.BotID}, &owner); err != nil {
		t.Fatal(err)
	}
	if owner.HomeID != independent.ProjectID || owner.BotID != independent.BotID {
		t.Fatalf("owner = %+v", owner)
	}
	write := map[string]any{"home_id": independent.ProjectID, "bot_id": independent.BotID, "kind": "instruction", "body": "Short answers"}
	var saved struct {
		ID string `json:"id"`
	}
	if err := client.Call(ctx, "bot.memory.save", write, &saved); err != nil || saved.ID == "" {
		t.Fatalf("save memory: %+v %v", saved, err)
	}
	readMemory := func() remote.BotMemoryResult {
		t.Helper()
		var view remote.BotMemoryResult
		if err := client.Call(ctx, "bot.memory", map[string]string{"project_id": independent.ProjectID}, &view); err != nil {
			t.Fatal(err)
		}
		return view
	}
	if got := readMemory(); len(got.Entries) != 1 || got.Entries[0].Scope != "bot" || got.Entries[0].Body != "Short answers" {
		t.Fatalf("saved = %+v", got)
	}
	write["id"] = saved.ID
	write["body"] = "Short paragraphs"
	if err := client.Call(ctx, "bot.memory.save", write, &saved); err != nil {
		t.Fatal(err)
	}
	if got := readMemory(); len(got.Entries) != 1 || got.Entries[0].Body != "Short paragraphs" {
		t.Fatalf("edit = %+v", got)
	}
	if err := client.Call(ctx, "bot.memory.delete", write, nil); err != nil {
		t.Fatal(err)
	}
	if got := readMemory(); len(got.Entries) != 0 || len(got.Tombstones) != 1 || got.Tombstones[0].ID != saved.ID {
		t.Fatalf("delete = %+v", got)
	}
	var bot remote.BotRenameResult
	if err := client.Call(ctx, "bot.rename", map[string]string{"chat_id": botChatID, "name": "Project helper"}, &bot); err != nil {
		t.Fatal(err)
	}
	if bot.ChatID != botChatID || bot.Name != "Project helper" {
		t.Fatalf("renamed bot = %+v", bot)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("run exit = %d, stderr = %q", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not close with the paired client connected")
	}
	docs, err = localstore.OpenService(core.LocalDocsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer docs.Close()
	if chat, ok := docs.ChatMeta(created.ChatID); !ok || chat.ProjectID != project.ID || chat.HostID != docs.DeviceID() {
		t.Fatalf("persisted chat = %+v, found = %v", chat, ok)
	}
	if chat, ok := docs.ChatMeta(bot.ChatID); !ok || chat.Title != bot.Name || core.ChatRoleOf(chat) != core.ChatRoleBot {
		t.Fatalf("persisted bot chat = %+v, found = %v", chat, ok)
	}
	if seen := readMobileFile(t, mobile).Devices[0].LastSeen; seen == 0 {
		t.Fatal("the authenticated device's last-seen time was not persisted")
	}
}

func TestRunExitsOneWhenTheListenerCannotBind(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, true, port)
	conn, err := net.ListenPacket("udp", fmt.Sprintf(":%d", port))
	if err != nil {
		t.Fatalf("occupy UDP port %d: %v", port, err)
	}
	defer conn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var stdout, stderr lockedBuffer
	done := make(chan int, 1)
	go func() {
		done <- run(ctx, []string{"run", "--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	}()

	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("run exit = %d, want 1; stderr = %q", code, stderr.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("run kept waiting after a bind failure; stderr = %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "mobile listener failed") {
		t.Fatalf("stderr = %q, want the listener failure", stderr.String())
	}
}

func TestRunIsTheDefaultCommand(t *testing.T) {
	settings, mobile := tempHostPaths(t)
	port := freeUDPPort(t)
	writeMobileFile(t, mobile, false, port)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	code := run(ctx, []string{"--settings", settings, "--mobile", mobile}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("default run exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "not listening") {
		t.Fatalf("default run status = %q, want it to say not listening", stderr.String())
	}
}

func TestEnvCommandSetListUnsetNeverPrintsValues(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine-env.json")
	setArgs := []string{"set", "--engine-env", path}
	listArgs := []string{"list", "--engine-env", path}

	var stdout, stderr bytes.Buffer
	code := runEnvCommand(strings.NewReader("oc-secret-value\n"), append(append([]string{}, setArgs...), "OPENCODE_API_KEY"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("env set exit = %d, stderr = %q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "oc-secret-value") {
		t.Fatal("env set printed the secret value")
	}
	entries, err := core.LoadEngineEnvStore(path)
	if err != nil {
		t.Fatal(err)
	}
	entry, ok := core.FindEngineEnvEntry(entries, "OPENCODE_API_KEY")
	if !ok || entry.Value != "oc-secret-value" || !entry.Enabled {
		t.Fatalf("stored entry = %+v ok=%v, want enabled secret", entry, ok)
	}

	stdout.Reset()
	stderr.Reset()
	code = runEnvCommand(strings.NewReader(""), listArgs, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "OPENCODE_API_KEY enabled") {
		t.Fatalf("env list exit=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
	if strings.Contains(stdout.String(), "oc-secret-value") {
		t.Fatal("env list leaked the secret value")
	}

	// Disable hides it from application; enable brings it back.
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader(""), []string{"disable", "--engine-env", path, "OPENCODE_API_KEY"}, &stdout, &stderr); code != 0 {
		t.Fatalf("env disable exit=%d stderr=%q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader(""), listArgs, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "OPENCODE_API_KEY disabled") {
		t.Fatalf("env list after disable exit=%d stdout=%q", code, stdout.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader(""), []string{"enable", "--engine-env", path, "OPENCODE_API_KEY"}, &stdout, &stderr); code != 0 {
		t.Fatalf("env enable exit=%d stderr=%q", code, stderr.String())
	}

	// KEY=VALUE form.
	stdout.Reset()
	stderr.Reset()
	code = runEnvCommand(strings.NewReader(""), append(append([]string{}, setArgs...), "ANTHROPIC_API_KEY=sk-ant-123"), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("env set KEY=VALUE exit = %d, stderr = %q", code, stderr.String())
	}

	for _, key := range []string{"OPENCODE_API_KEY", "ANTHROPIC_API_KEY"} {
		stdout.Reset()
		stderr.Reset()
		code = runEnvCommand(strings.NewReader(""), []string{"unset", "--engine-env", path, key}, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("env unset %s exit = %d, stderr = %q", key, code, stderr.String())
		}
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("engine-env.json should be removed after removing the last key, stat err = %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	code = runEnvCommand(strings.NewReader(""), listArgs, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "not configured") {
		t.Fatalf("env list after unset exit=%d stdout=%q", code, stdout.String())
	}
}

func TestEnvCommandRejectsBadUsage(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine-env.json")

	var stdout, stderr bytes.Buffer
	if code := runEnvCommand(strings.NewReader(""), []string{"set", "--engine-env", path, "1BAD=x"}, &stdout, &stderr); code != 1 {
		t.Fatalf("env set invalid key exit = %d, want 1 (stderr=%q)", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader("  \n"), []string{"set", "--engine-env", path, "OPENCODE_API_KEY"}, &stdout, &stderr); code != 1 {
		t.Fatalf("env set empty stdin exit = %d, want 1", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader(""), []string{"bogus", "--engine-env", path}, &stdout, &stderr); code != 2 {
		t.Fatalf("env bogus exit = %d, want 2", code)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("rejected env commands must not create the file")
	}
}

func TestEnvCommandLoadAndShowText(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "engine-env.json")

	var stdout, stderr bytes.Buffer
	text := "[pi]\nexport OPENCODE_API_KEY=loaded-secret\n"
	code := runEnvCommand(strings.NewReader(text), []string{"load", "--engine-env", path}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("env load exit = %d, stderr = %q", code, stderr.String())
	}
	if strings.Contains(stdout.String(), "loaded-secret") {
		t.Fatal("env load printed the secret value")
	}

	stdout.Reset()
	stderr.Reset()
	code = runEnvCommand(strings.NewReader(""), []string{"show", "--engine-env", path}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("env show exit = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[pi]") || !strings.Contains(stdout.String(), "export OPENCODE_API_KEY=loaded-secret") {
		t.Fatalf("env show output = %q", stdout.String())
	}

	// Bad input is rejected and leaves the store unchanged.
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader("garbage line\n"), []string{"load", "--engine-env", path}, &stdout, &stderr); code != 1 {
		t.Fatalf("env load bad exit = %d, want 1", code)
	}
	stdout.Reset()
	stderr.Reset()
	if code := runEnvCommand(strings.NewReader(""), []string{"show", "--engine-env", path}, &stdout, &stderr); code != 0 || !strings.Contains(stdout.String(), "loaded-secret") {
		t.Fatalf("store changed after rejected load: exit=%d stdout=%q", code, stdout.String())
	}
}
