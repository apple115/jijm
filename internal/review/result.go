package review

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

const ResultSchemaVersion = 1
const MaxResultBytes = 1 << 20

// Result is analysis of one immutable snapshot, never a verdict on live files.
// Task is assigned by the host; a model cannot choose its destination.
type Result struct {
	SchemaVersion int              `json:"schemaVersion"`
	SnapshotID    string           `json:"snapshotID,omitempty"`
	Task          Task             `json:"task"`
	Explanations  []Explanation    `json:"explanations"`
	Findings      []Finding        `json:"findings"`
	Evidence      []ResultEvidence `json:"evidence"`
	Coverage      ResultCoverage   `json:"coverage"`
	Errors        []AnalysisError  `json:"errors"`
	Limitations   []string         `json:"limitations"`
}

type Explanation struct {
	ID          string   `json:"id"`
	Title       string   `json:"title"`
	Before      string   `json:"before"`
	After       string   `json:"after"`
	EvidenceIDs []string `json:"evidenceIDs"`
}

type Finding struct {
	ID           string   `json:"id"`
	Severity     string   `json:"severity"` // critical / high / medium / low
	Claim        string   `json:"claim"`
	Trigger      string   `json:"trigger"`
	Impact       string   `json:"impact"`
	EvidenceIDs  []string `json:"evidenceIDs"`
	Verification string   `json:"verification"` // unverified: this runner never executes tests
}

// Hunk is a zero-based index in File.Hunks; -1 denotes captured source outside
// a displayed hunk. Path is the selected side's path, including old rename paths.
type ResultEvidence struct {
	EvidenceRef
	Path string `json:"path"`
	Hunk int    `json:"hunk"`
}

type ResultCoverage struct {
	Complete        bool       `json:"complete"`
	ReviewedFileIDs []string   `json:"reviewedFileIDs"`
	Omitted         []Omission `json:"omitted"`
}

type AnalysisError struct {
	Code    string `json:"code"`
	FileID  string `json:"fileID,omitempty"`
	Message string `json:"message"`
}

// DecodeResult rejects trailing output, unknown fields, and oversized frames.
// Evidence and task checks still require ValidateResult and the expected task.
func DecodeResult(raw []byte) (Result, error) {
	var result Result
	if len(raw) > MaxResultBytes {
		return result, fmt.Errorf("review result exceeds %d bytes", MaxResultBytes)
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return result, fmt.Errorf("invalid review result: %w", err)
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return result, fmt.Errorf("review result has trailing data")
	}
	return result, nil
}

// ValidateResult rejects the whole result on invalid evidence. It never turns
// unlocated model claims into findings or repairs cross-snapshot references.
func ValidateResult(snapshot ReviewSnapshot, result Result) error {
	if result.SchemaVersion != ResultSchemaVersion {
		return fmt.Errorf("unsupported review result schema")
	}
	if result.Task.ID == "" || result.Task.SnapshotID != snapshot.ID || result.Task.Owner != snapshot.Request.Owner || result.Task.Generation < 0 {
		return fmt.Errorf("review result belongs to another task or snapshot owner")
	}
	if result.Explanations == nil || result.Findings == nil || result.Evidence == nil || result.Coverage.ReviewedFileIDs == nil || result.Coverage.Omitted == nil || result.Errors == nil || result.Limitations == nil {
		return fmt.Errorf("review result must include explanations, findings, evidence, coverage, errors and limitations arrays")
	}
	if len(result.Explanations)+len(result.Findings) > 256 || len(result.Evidence) > 1024 || len(result.Errors)+len(result.Limitations) > 256 {
		return fmt.Errorf("review result has too many entries")
	}
	files := make(map[string]File, len(snapshot.Files))
	for _, file := range snapshot.Files {
		if file.ID == "" {
			return fmt.Errorf("snapshot file has no identity")
		}
		if _, exists := files[file.ID]; exists {
			return fmt.Errorf("snapshot has duplicate file identities")
		}
		files[file.ID] = file
	}
	evidence := make(map[string]bool, len(result.Evidence))
	for _, ref := range result.Evidence {
		if ref.ID == "" || evidence[ref.ID] {
			return fmt.Errorf("review evidence has missing or duplicate identity")
		}
		if err := snapshot.ValidateEvidence(ref.EvidenceRef); err != nil {
			return fmt.Errorf("evidence %s: %w", ref.ID, err)
		}
		file := files[ref.FileID]
		version := file.New
		if ref.Side == Old {
			version = file.Old
		}
		if ref.Path != version.Path {
			return fmt.Errorf("evidence %s path differs from its snapshot side", ref.ID)
		}
		if ref.Hunk < -1 || ref.Hunk >= len(file.Hunks) {
			return fmt.Errorf("evidence %s has an invalid hunk", ref.ID)
		}
		if ref.Hunk >= 0 {
			hunk := file.Hunks[ref.Hunk]
			start, count := hunk.NewStart, hunk.NewLines
			if ref.Side == Old {
				start, count = hunk.OldStart, hunk.OldLines
			}
			if count <= 0 || ref.StartLine < start || ref.EndLine-start >= count {
				return fmt.Errorf("evidence %s lines are outside the hunk", ref.ID)
			}
		}
		evidence[ref.ID] = true
	}
	itemIDs := make(map[string]bool)
	checkItem := func(id string, refs []string) error {
		if strings.TrimSpace(id) == "" || itemIDs[id] {
			return fmt.Errorf("review entry has missing or duplicate identity")
		}
		itemIDs[id] = true
		if len(refs) == 0 {
			return fmt.Errorf("review entry %s has no evidence", id)
		}
		seen := make(map[string]bool)
		for _, ref := range refs {
			if !evidence[ref] || seen[ref] {
				return fmt.Errorf("review entry %s has unknown or duplicate evidence", id)
			}
			seen[ref] = true
		}
		return nil
	}
	for _, item := range result.Explanations {
		if strings.TrimSpace(item.Title) == "" || strings.TrimSpace(item.Before) == "" || strings.TrimSpace(item.After) == "" {
			return fmt.Errorf("explanation must describe before and after behavior")
		}
		if err := checkItem(item.ID, item.EvidenceIDs); err != nil {
			return err
		}
	}
	for _, item := range result.Findings {
		switch item.Severity {
		case "critical", "high", "medium", "low":
		default:
			return fmt.Errorf("finding has invalid severity")
		}
		if strings.TrimSpace(item.Claim) == "" || strings.TrimSpace(item.Trigger) == "" || strings.TrimSpace(item.Impact) == "" {
			return fmt.Errorf("finding must describe a claim, trigger and impact")
		}
		if item.Verification != "unverified" {
			return fmt.Errorf("review analysis cannot claim test execution or verification")
		}
		if err := checkItem(item.ID, item.EvidenceIDs); err != nil {
			return err
		}
	}
	covered := make(map[string]bool)
	for _, id := range result.Coverage.ReviewedFileIDs {
		file, exists := files[id]
		if !exists || covered[id] || !file.Covered() {
			return fmt.Errorf("coverage claims an unknown, duplicate or incompletely captured file")
		}
		covered[id] = true
	}
	omitted := make(map[string]bool)
	globalOmission := false
	for _, omission := range result.Coverage.Omitted {
		if strings.TrimSpace(omission.Reason) == "" {
			return fmt.Errorf("coverage omission has no reason")
		}
		if omission.FileID == "" {
			globalOmission = true
			continue
		}
		if _, exists := files[omission.FileID]; !exists || covered[omission.FileID] || omitted[omission.FileID] {
			return fmt.Errorf("coverage omission is unknown, duplicated or also reviewed")
		}
		omitted[omission.FileID] = true
	}
	for id := range files {
		if !covered[id] && !omitted[id] {
			return fmt.Errorf("coverage does not account for snapshot file %s", id)
		}
	}
	for _, omission := range snapshot.Coverage.Omitted {
		if omission.FileID == "" {
			if !globalOmission {
				return fmt.Errorf("coverage loses snapshot collection limits")
			}
		} else if !omitted[omission.FileID] {
			return fmt.Errorf("coverage loses a snapshot omission")
		}
	}
	for _, failure := range result.Errors {
		if failure.Code == "" || strings.TrimSpace(failure.Message) == "" {
			return fmt.Errorf("analysis error lacks a code or message")
		}
		if failure.FileID != "" {
			if _, exists := files[failure.FileID]; !exists {
				return fmt.Errorf("analysis error refers to another file")
			}
		}
	}
	if result.Coverage.Complete && (!snapshot.Coverage.Complete || len(result.Coverage.Omitted) != 0 || len(result.Errors) != 0 || len(covered) != len(files)) {
		return fmt.Errorf("analysis cannot claim complete coverage")
	}
	return nil
}
