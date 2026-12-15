package hostcore

import "testing"

func TestSanitizeAttachmentNameKeepsBasename(t *testing.T) {
	cases := map[string]string{
		"../../secret/report.pdf": "report.pdf",
		`C:\\tmp\\sheet.xlsx`:     "sheet.xlsx",
		"..":                      "attachment",
		"a\\nb.pdf":               "nb.pdf",
	}
	for raw, want := range cases {
		if got := sanitizeAttachmentName(raw); got != want {
			t.Fatalf("sanitizeAttachmentName(%q) = %q, want %q", raw, got, want)
		}
	}
}
