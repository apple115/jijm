package review

import "testing"

func TestReviewOmittedEvidenceRejected(t *testing.T) {
	for _, scope := range []string{"file", "version"} {
		t.Run(scope, func(t *testing.T) {
			snapshot, result := resultFixture(t)
			if scope == "file" {
				snapshot.Files[0].Omission = "conflict excluded"
			} else {
				snapshot.Files[0].Old.Omission = "version excluded"
			}
			snapshot.Coverage = Coverage{Omitted: []Omission{{FileID: "file", Reason: "excluded"}}}
			result.Coverage = ResultCoverage{ReviewedFileIDs: []string{}, Omitted: snapshot.Coverage.Omitted}
			if snapshot.Files[0].Covered() {
				t.Fatal("omitted input claimed as covered")
			}
			if err := snapshot.ValidateEvidence(result.Evidence[0].EvidenceRef); err == nil {
				t.Fatal("omitted input accepted as evidence")
			}
			if err := ValidateResult(snapshot, result); err == nil {
				t.Fatal("honest partial coverage did not reject a finding on omitted input")
			}
		})
	}
}

func TestReviewCompleteSourceSurvivesPatchDisplayLimit(t *testing.T) {
	snapshot, result := resultFixture(t)
	f := &snapshot.Files[0]
	f.PatchComplete, f.PatchOmission = false, "patch display truncated"
	if !f.Covered() {
		t.Fatal("display-truncated patch hid complete frozen source")
	}
	if err := snapshot.ValidateEvidence(result.Evidence[0].EvidenceRef); err != nil {
		t.Fatalf("complete source evidence rejected: %v", err)
	}
}
