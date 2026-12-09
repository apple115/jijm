package localstore

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"jijm/internal/doc"
)

const (
	localHostBindingRepairMarker = "host-binding-repair.done"
	HostBindingRepairReportName  = "host-binding-repair.report.json"
)

type hostBindingRepairEntry struct {
	Kind          string `json:"kind"`
	ID            string `json:"id"`
	Before        string `json:"before"`
	After         string `json:"after"`
	LatestWriter  string `json:"latest_writer_device"`
	RestoreSource string `json:"restore_source_device"`
}

type hostBindingRepairSkip struct {
	Kind         string `json:"kind"`
	ID           string `json:"id"`
	Current      string `json:"current_host_id"`
	LatestWriter string `json:"latest_writer_device"`
	Reason       string `json:"reason"`
}

type HostBindingRepairCounts struct {
	Repaired  int `json:"repaired"`
	Unchanged int `json:"unchanged"`
	NoHistory int `json:"no_history"`
	Skipped   int `json:"skipped"`
}

type HostBindingRepairReport struct {
	CompletedAtMS int64                    `json:"completed_at_ms"`
	Counts        HostBindingRepairCounts  `json:"counts"`
	Repaired      []hostBindingRepairEntry `json:"repaired"`
	Unchanged     []hostBindingRepairEntry `json:"unchanged"`
	Skipped       []hostBindingRepairSkip  `json:"skipped"`
}

type hostBindingRepairMarker struct {
	CompletedAtMS int64                   `json:"completed_at_ms"`
	Counts        HostBindingRepairCounts `json:"counts"`
	ReportPath    string                  `json:"report_path"`
}

type hostBindingRowKey struct {
	kind string
	id   string
}

type hostBindingWrite struct {
	hlc    doc.HLC
	device string
	value  string
}

func hostBindingWriteAfter(a, b hostBindingWrite) bool {
	return doc.Stamp{HLC: a.hlc, Device: a.device}.After(doc.Stamp{HLC: b.hlc, Device: b.device})
}

func latestHostBindingWrite(writes []hostBindingWrite) hostBindingWrite {
	best := writes[0]
	for _, write := range writes[1:] {
		if hostBindingWriteAfter(write, best) {
			best = write
		}
	}
	return best
}

func (s *Service) hostBindingRepairMarkerPath() string {
	return filepath.Join(s.dir, localHostBindingRepairMarker)
}

func (s *Service) HostBindingRepairReportPath() string {
	return filepath.Join(filepath.Dir(s.dir), HostBindingRepairReportName)
}

func (s *Service) HostBindingRepairDone() bool {
	_, err := os.Stat(s.hostBindingRepairMarkerPath())
	return err == nil
}

func (s *Service) MarkHostBindingRepairDone(counts HostBindingRepairCounts, reportPath string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrClosed
	}
	return s.markHostBindingRepairDoneLocked(counts, reportPath)
}

func (s *Service) markHostBindingRepairDoneLocked(counts HostBindingRepairCounts, reportPath string) error {
	raw, err := json.Marshal(hostBindingRepairMarker{
		CompletedAtMS: time.Now().UnixMilli(),
		Counts:        counts,
		ReportPath:    reportPath,
	})
	if err != nil {
		return fmt.Errorf("app: marshal host binding repair marker: %w", err)
	}
	if err := writeLocalFileAtomic(s.hostBindingRepairMarkerPath(), raw); err != nil {
		return fmt.Errorf("app: write host binding repair marker: %w", err)
	}
	return nil
}

func (s *Service) RepairClientHostBindings() (HostBindingRepairCounts, error) {
	if s.writer != nil && s.writer.HasAnyPending() {
		_ = s.writer.Flush(context.Background())
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return HostBindingRepairCounts{}, ErrClosed
	}
	if s.HostBindingRepairDone() {
		s.mu.Unlock()
		return HostBindingRepairCounts{}, nil
	}
	counts, report, err := s.repairClientHostBindingsLocked()
	if err != nil {
		s.mu.Unlock()
		return counts, err
	}
	reportPath := s.HostBindingRepairReportPath()
	writer := s.writer
	s.mu.Unlock()
	if counts.Repaired > 0 && writer != nil {
		if err := writer.Flush(context.Background()); err != nil {
			return counts, fmt.Errorf("app: flush host binding repair ops: %w", err)
		}
	}
	raw, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return counts, fmt.Errorf("app: marshal host binding repair report: %w", err)
	}
	if err := writeLocalFileAtomic(reportPath, append(raw, '\n')); err != nil {
		return counts, fmt.Errorf("app: write host binding repair report: %w", err)
	}
	if err := s.MarkHostBindingRepairDone(counts, reportPath); err != nil {
		return counts, err
	}
	log.Printf("jijm host bindings: repaired %d, unchanged %d, no-history %d, skipped %d; report %s",
		counts.Repaired, counts.Unchanged, counts.NoHistory, counts.Skipped, reportPath)
	if counts.Repaired > 0 {
		s.docChanged("workspace")
	}
	return counts, nil
}

func (s *Service) repairClientHostBindingsLocked() (HostBindingRepairCounts, HostBindingRepairReport, error) {
	counts := HostBindingRepairCounts{}
	report := HostBindingRepairReport{
		Repaired:  []hostBindingRepairEntry{},
		Unchanged: []hostBindingRepairEntry{},
		Skipped:   []hostBindingRepairSkip{},
	}
	history, err := s.hostBindingHistoryLocked()
	if err != nil {
		return counts, report, err
	}

	keys := make([]hostBindingRowKey, 0, len(history))
	for key := range history {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].kind != keys[j].kind {
			return keys[i].kind < keys[j].kind
		}
		return keys[i].id < keys[j].id
	})

	for _, key := range keys {
		writes := history[key]
		latest := latestHostBindingWrite(writes)
		if !s.clientHostDeviceLocked(latest.device) {
			continue
		}
		current, deleted, ok := s.hostBindingRowLocked(key)
		if !ok {
			continue
		}
		if deleted {
			counts.Skipped++
			report.Skipped = append(report.Skipped, hostBindingRepairSkip{
				Kind: key.kind, ID: key.id, Current: current,
				LatestWriter: latest.device, Reason: "deleted",
			})
			continue
		}
		source, ok := latestNonClientHostBindingWrite(writes, s.clientHostDeviceLocked)
		if !ok {
			counts.NoHistory++
			report.Skipped = append(report.Skipped, hostBindingRepairSkip{
				Kind: key.kind, ID: key.id, Current: current,
				LatestWriter: latest.device, Reason: "no_non_client_history",
			})
			continue
		}
		entry := hostBindingRepairEntry{
			Kind: key.kind, ID: key.id, Before: current, After: source.value,
			LatestWriter: latest.device, RestoreSource: source.device,
		}
		if current == source.value {
			counts.Unchanged++
			report.Unchanged = append(report.Unchanged, entry)
			continue
		}
		if err := s.writeHostBindingLocked(key, source.value); err != nil {
			return counts, report, err
		}
		counts.Repaired++
		report.Repaired = append(report.Repaired, entry)
	}
	report.Counts = counts
	report.CompletedAtMS = time.Now().UnixMilli()
	return counts, report, nil
}

func (s *Service) hostBindingHistoryLocked() (map[hostBindingRowKey][]hostBindingWrite, error) {
	history := make(map[hostBindingRowKey][]hostBindingWrite)
	add := func(key hostBindingRowKey, write hostBindingWrite) {
		history[key] = append(history[key], write)
	}
	for id, project := range s.workspace.Projects {
		if project == nil {
			continue
		}
		if stamp, ok := project.Fields["host_id"]; ok {
			add(hostBindingRowKey{"project", id}, hostBindingWrite{
				hlc: stamp.HLC, device: stamp.Device, value: project.HostID,
			})
		}
	}
	for id, chat := range s.workspace.Chats {
		if chat == nil {
			continue
		}
		if stamp, ok := chat.Fields["host_id"]; ok {
			add(hostBindingRowKey{"chat", id}, hostBindingWrite{
				hlc: stamp.HLC, device: stamp.Device, value: chat.HostID,
			})
		}
	}
	ops, err := s.store.ReadWorkspaceOps()
	if err != nil {
		return nil, fmt.Errorf("app: read workspace history: %w", err)
	}
	for _, op := range ops {
		switch op.Type {
		case "project.upsert":
			var payload LocalProjectUpsert
			if err := json.Unmarshal(op.Payload, &payload); err != nil || payload.HostID == nil {
				continue
			}
			add(hostBindingRowKey{"project", payload.ID}, hostBindingWrite{
				hlc: op.HLC, device: op.Device, value: *payload.HostID,
			})
		case "chat.upsert":
			var payload LocalChatUpsert
			if err := json.Unmarshal(op.Payload, &payload); err != nil || payload.HostID == nil {
				continue
			}
			add(hostBindingRowKey{"chat", payload.ID}, hostBindingWrite{
				hlc: op.HLC, device: op.Device, value: *payload.HostID,
			})
		}
	}
	return history, nil
}

func latestNonClientHostBindingWrite(writes []hostBindingWrite, client func(string) bool) (hostBindingWrite, bool) {
	found := false
	var best hostBindingWrite
	for _, write := range writes {
		if client(write.device) {
			continue
		}
		if !found || hostBindingWriteAfter(write, best) {
			best = write
			found = true
		}
	}
	return best, found
}

func (s *Service) clientHostDeviceLocked(device string) bool {
	host := s.workspace.Hosts[device]
	if host == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(host.Kind), "ios")
}

func (s *Service) hostBindingRowLocked(key hostBindingRowKey) (string, bool, bool) {
	if key.kind == "project" {
		project := s.workspace.Projects[key.id]
		if project == nil {
			return "", false, false
		}
		return project.HostID, project.Deleted, true
	}
	chat := s.workspace.Chats[key.id]
	if chat == nil {
		return "", false, false
	}
	return chat.HostID, chat.Deleted, true
}

func (s *Service) writeHostBindingLocked(key hostBindingRowKey, value string) error {
	hostID := value
	if key.kind == "project" {
		return s.appendWorkspaceOpLocked("project.upsert", LocalProjectUpsert{
			ID: key.id, HostID: &hostID,
		})
	}
	return s.appendWorkspaceOpLocked("chat.upsert", LocalChatUpsert{
		ID: key.id, HostID: &hostID,
	})
}
