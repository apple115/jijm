package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jijm/internal/doc"
)

const (
	hostRepairLocalHost = "e6963910f70c6a91"
	hostRepairLinuxHost = "9d7a82a372d11c27"
	hostRepairIPad      = "e9e8b949a49ab970"
	hostRepairIPhone    = "72a30c0e450d6910"
)

func openHostRepairDocs(t *testing.T, dir string) *localDocsService {
	t.Helper()
	_ = os.Remove(filepath.Join(dir, localHostBindingRepairMarker))
	return mustOpenLocalDocs(t, dir)
}

func runHostRepair(t *testing.T, svc *localDocsService) (hostBindingRepairCounts, error) {
	t.Helper()
	_ = os.Remove(svc.hostBindingRepairMarkerPath())
	return svc.RepairClientHostBindings()
}

func seedHostRepairDevice(t *testing.T, dir, device string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, localDocsDeviceFile), []byte(device), 0o600); err != nil {
		t.Fatalf("write device file: %v", err)
	}
}

func seedHostRepairHost(t *testing.T, svc *localDocsService, device, name, kind string, ms int64) {
	t.Helper()
	op, err := doc.NewOp("workspace", device, 1, doc.HLC{MS: ms}, "host.upsert", map[string]any{
		"id": device, "name": name, "kind": kind, "last_seen_ms": ms,
	})
	if err != nil {
		t.Fatalf("host.upsert op: %v", err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("host.upsert import: %v", err)
	}
}

func seedHostRepairBinding(t *testing.T, svc *localDocsService, kind, id, device, value string, ms int64) {
	t.Helper()
	op, err := doc.NewOp("workspace", device, 1, doc.HLC{MS: ms}, kind+".upsert", map[string]any{
		"id": id, "host_id": value,
	})
	if err != nil {
		t.Fatalf("%s.upsert op: %v", kind, err)
	}
	if err := svc.ImportWorkspaceOps([]doc.Op{op}); err != nil {
		t.Fatalf("%s.upsert import: %v", kind, err)
	}
}

func chatRowHostID(t *testing.T, svc *localDocsService, id string) string {
	t.Helper()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	if chat := svc.workspace.Chats[id]; chat != nil {
		return chat.HostID
	}
	return ""
}

func readHostRepairReport(t *testing.T, svc *localDocsService) hostBindingRepairReport {
	t.Helper()
	raw, err := os.ReadFile(svc.hostBindingRepairReportPath())
	if err != nil {
		t.Fatalf("read host binding repair report: %v", err)
	}
	var report hostBindingRepairReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("decode host binding repair report: %v", err)
	}
	return report
}

func TestHostBindingRepairRestoresLocalProjectOverIOSWrite(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	writeLocalProjects(t, svc, []Project{{
		ID: "27caa716", Name: "ai-task-sync-manager",
		Path: "/Users/u/Develop/ai-task-sync-manager", HostID: hostRepairLocalHost,
	}})
	seedHostRepairBinding(t, svc, "project", "27caa716", hostRepairIPad, hostRepairIPad,
		time.Now().Add(2*time.Minute).UnixMilli())
	ops := len(readWorkspaceOpsFile(t, dir))

	counts, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("RepairClientHostBindings: %v", err)
	}
	if counts.Repaired != 1 || counts.Unchanged != 0 || counts.NoHistory != 0 {
		t.Fatalf("counts = %+v, want one repaired project", counts)
	}
	if got := projectRowHostID(t, svc, "27caa716"); got != hostRepairLocalHost {
		t.Fatalf("project host_id = %q, want %q", got, hostRepairLocalHost)
	}
	written, ok := workspaceProjectOpFor(t, dir, "27caa716")
	if !ok || written.HostID == nil || *written.HostID != hostRepairLocalHost {
		t.Fatalf("the repair op = %+v", written)
	}
	last := readWorkspaceOpsFile(t, dir)[len(readWorkspaceOpsFile(t, dir))-1]
	if last.Device != hostRepairLocalHost {
		t.Fatalf("the repair op author = %q, want the local device", last.Device)
	}
	if got := len(readWorkspaceOpsFile(t, dir)); got != ops+1 {
		t.Fatalf("workspace ops = %d, want one repair op", got-ops)
	}

	report := readHostRepairReport(t, svc)
	if len(report.Repaired) != 1 {
		t.Fatalf("report repaired = %+v", report.Repaired)
	}
	entry := report.Repaired[0]
	if entry.Kind != "project" || entry.ID != "27caa716" || entry.Before != hostRepairIPad ||
		entry.After != hostRepairLocalHost || entry.LatestWriter != hostRepairIPad ||
		entry.RestoreSource != hostRepairLocalHost {
		t.Fatalf("report entry = %+v", entry)
	}

	again, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("second RepairClientHostBindings: %v", err)
	}
	if again.Repaired != 0 {
		t.Fatalf("second run repaired %d rows", again.Repaired)
	}
	if got := len(readWorkspaceOpsFile(t, dir)); got != ops+1 {
		t.Fatalf("the second run wrote %d ops", got-ops-1)
	}
}

func TestHostBindingRepairRestoresLocalChatOverDeliveryHost(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairLinuxHost, "linux-box", "linux", 1_000)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	writeLocalChats(t, svc, []Chat{{
		ID: "10ffba4f", Title: "macOS 端原生", HostID: hostRepairLocalHost,
	}})
	seedHostRepairBinding(t, svc, "chat", "10ffba4f", hostRepairIPad, hostRepairLinuxHost,
		time.Now().Add(2*time.Minute).UnixMilli())

	counts, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("RepairClientHostBindings: %v", err)
	}
	if counts.Repaired != 1 {
		t.Fatalf("counts = %+v, want one repaired chat", counts)
	}
	if got := chatRowHostID(t, svc, "10ffba4f"); got != hostRepairLocalHost {
		t.Fatalf("chat host_id = %q, want %q", got, hostRepairLocalHost)
	}
	written, ok := workspaceChatOpFor(t, dir, "10ffba4f")
	if !ok || written.HostID == nil || *written.HostID != hostRepairLocalHost {
		t.Fatalf("the repair op = %+v", written)
	}
	report := readHostRepairReport(t, svc)
	if len(report.Repaired) != 1 || report.Repaired[0].Before != hostRepairLinuxHost ||
		report.Repaired[0].RestoreSource != hostRepairLocalHost {
		t.Fatalf("report repaired = %+v", report.Repaired)
	}
}

func TestHostBindingRepairSkipsAChatAlreadyAtTheRemoteValue(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	writeLocalChats(t, svc, []Chat{{
		ID: "4fd84475", Title: "官网", HostID: hostRepairLinuxHost,
	}})
	seedHostRepairBinding(t, svc, "chat", "4fd84475", hostRepairIPad, hostRepairLinuxHost,
		time.Now().Add(2*time.Minute).UnixMilli())
	ops := len(readWorkspaceOpsFile(t, dir))

	counts, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("RepairClientHostBindings: %v", err)
	}
	if counts.Repaired != 0 || counts.Unchanged != 1 {
		t.Fatalf("counts = %+v, want one unchanged chat", counts)
	}
	if got := chatRowHostID(t, svc, "4fd84475"); got != hostRepairLinuxHost {
		t.Fatalf("chat host_id = %q, want %q", got, hostRepairLinuxHost)
	}
	if got := len(readWorkspaceOpsFile(t, dir)); got != ops {
		t.Fatalf("the unchanged row wrote %d ops", got-ops)
	}
	if report := readHostRepairReport(t, svc); len(report.Unchanged) != 1 {
		t.Fatalf("report unchanged = %+v", report.Unchanged)
	}
}

func TestHostBindingRepairLeavesARemoteProjectAlone(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairLinuxHost, "linux-box", "linux", 1_000)
	seedHostRepairBinding(t, svc, "project", "6af8fec1", hostRepairLinuxHost, hostRepairLinuxHost, 2_000)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	writeLocalChats(t, svc, []Chat{{ID: "42e5899b", Title: "chat", HostID: hostRepairLocalHost}})
	seedHostRepairBinding(t, svc, "chat", "42e5899b", hostRepairIPad, hostRepairLinuxHost,
		time.Now().Add(2*time.Minute).UnixMilli())
	ops := len(readWorkspaceOpsFile(t, dir))

	counts, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("RepairClientHostBindings: %v", err)
	}
	if got := projectRowHostID(t, svc, "6af8fec1"); got != hostRepairLinuxHost {
		t.Fatalf("remote project host_id = %q, want %q", got, hostRepairLinuxHost)
	}
	report := readHostRepairReport(t, svc)
	for _, entry := range report.Repaired {
		if entry.Kind == "project" && entry.ID == "6af8fec1" {
			t.Fatalf("the remote project was repaired: %+v", entry)
		}
	}
	if counts.Repaired != 1 || counts.NoHistory != 0 {
		t.Fatalf("counts = %+v, want only the chat repaired", counts)
	}
	all := readWorkspaceOpsFile(t, dir)
	if len(all) != ops+1 {
		t.Fatalf("workspace ops = %d, want one repair op", len(all)-ops)
	}
	for _, op := range all[ops:] {
		var payload localProjectUpsert
		if op.Type == "project.upsert" && json.Unmarshal(op.Payload, &payload) == nil &&
			payload.ID == "6af8fec1" {
			t.Fatal("the remote project gained a repair op")
		}
	}
}

func TestHostBindingRepairReportsARowWithOnlyClientHistory(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	seedHostRepairBinding(t, svc, "chat", "0d9758f5", hostRepairIPad, hostRepairLocalHost,
		time.Now().Add(2*time.Minute).UnixMilli())
	ops := len(readWorkspaceOpsFile(t, dir))

	counts, err := runHostRepair(t, svc)
	if err != nil {
		t.Fatalf("RepairClientHostBindings: %v", err)
	}
	if counts.Repaired != 0 || counts.NoHistory != 1 {
		t.Fatalf("counts = %+v, want one no-history row", counts)
	}
	if got := chatRowHostID(t, svc, "0d9758f5"); got != hostRepairLocalHost {
		t.Fatalf("chat host_id = %q, want %q", got, hostRepairLocalHost)
	}
	if got := len(readWorkspaceOpsFile(t, dir)); got != ops {
		t.Fatalf("the no-history row wrote %d ops", got-ops)
	}
	report := readHostRepairReport(t, svc)
	if len(report.Skipped) != 1 || report.Skipped[0].Reason != "no_non_client_history" ||
		report.Skipped[0].LatestWriter != hostRepairIPad {
		t.Fatalf("report skipped = %+v", report.Skipped)
	}
}

func TestHostBindingRepairMarkerSkipsSecondStart(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairIPhone, "iphone", "ios", 1_000)
	writeLocalChats(t, svc, []Chat{{ID: "d1196576", Title: "chat", HostID: hostRepairLocalHost}})
	seedHostRepairBinding(t, svc, "chat", "d1196576", hostRepairIPhone, hostRepairIPhone,
		time.Now().Add(2*time.Minute).UnixMilli())

	counts, err := runHostRepair(t, svc)
	if err != nil || counts.Repaired != 1 {
		t.Fatalf("first run counts = %+v, err %v", counts, err)
	}
	marker, err := os.ReadFile(svc.hostBindingRepairMarkerPath())
	if err != nil {
		t.Fatalf("read marker: %v", err)
	}
	var recorded hostBindingRepairMarker
	if err := json.Unmarshal(marker, &recorded); err != nil {
		t.Fatalf("decode marker: %v", err)
	}
	if recorded.Counts.Repaired != 1 || recorded.ReportPath != svc.hostBindingRepairReportPath() {
		t.Fatalf("marker = %+v", recorded)
	}
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	svc = mustOpenLocalDocs(t, dir)
	if got := chatRowHostID(t, svc, "d1196576"); got != hostRepairLocalHost {
		t.Fatalf("chat host_id after restart = %q, want %q", got, hostRepairLocalHost)
	}
	after, err := os.ReadFile(svc.hostBindingRepairMarkerPath())
	if err != nil {
		t.Fatalf("read marker after restart: %v", err)
	}
	if string(after) != string(marker) {
		t.Fatal("the second start rewrote the marker")
	}
	if report := readHostRepairReport(t, svc); len(report.Repaired) != 1 ||
		report.Repaired[0].ID != "d1196576" {
		t.Fatalf("the second start rewrote the report: %+v", report.Repaired)
	}
}

func TestHostBindingRepairFreshDocsWritesMarkerOnly(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := mustOpenLocalDocs(t, dir)

	if !svc.HostBindingRepairDone() {
		t.Fatal("a fresh docs dir did not write the repair marker")
	}
	report := readHostRepairReport(t, svc)
	if report.Counts != (hostBindingRepairCounts{}) {
		t.Fatalf("fresh docs counts = %+v", report.Counts)
	}
	if len(report.Repaired) != 0 || len(report.Unchanged) != 0 || len(report.Skipped) != 0 {
		t.Fatalf("fresh docs report = %+v", report)
	}
	if ops := readWorkspaceOpsFile(t, dir); len(ops) != 1 || ops[0].Type != "host.upsert" {
		t.Fatalf("fresh docs workspace ops = %+v, want only the local host row", ops)
	}
}

func TestOpenLocalDocsRunsTheHostBindingRepair(t *testing.T) {
	dir := t.TempDir()
	seedHostRepairDevice(t, dir, hostRepairLocalHost)
	svc := openHostRepairDocs(t, dir)
	seedHostRepairHost(t, svc, hostRepairIPad, "ipad", "ios", 1_000)
	writeLocalProjects(t, svc, []Project{{
		ID: "27caa716", Name: "ai-task-sync-manager",
		Path: "/Users/u/Develop/ai-task-sync-manager", HostID: hostRepairLocalHost,
	}})
	writeLocalChats(t, svc, []Chat{{ID: "10ffba4f", Title: "chat", HostID: hostRepairLocalHost}})
	seedHostRepairBinding(t, svc, "project", "27caa716", hostRepairIPad, hostRepairIPad,
		time.Now().Add(2*time.Minute).UnixMilli())
	seedHostRepairBinding(t, svc, "chat", "10ffba4f", hostRepairIPad, hostRepairLinuxHost,
		time.Now().Add(2*time.Minute).UnixMilli())
	if err := svc.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	svc = openHostRepairDocs(t, dir)
	if got := projectRowHostID(t, svc, "27caa716"); got != hostRepairLocalHost {
		t.Fatalf("project host_id after restart = %q, want %q", got, hostRepairLocalHost)
	}
	if got := chatRowHostID(t, svc, "10ffba4f"); got != hostRepairLocalHost {
		t.Fatalf("chat host_id after restart = %q, want %q", got, hostRepairLocalHost)
	}
	report := readHostRepairReport(t, svc)
	if report.Counts.Repaired != 2 {
		t.Fatalf("startup repair counts = %+v, want two rows", report.Counts)
	}
}
