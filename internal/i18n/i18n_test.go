package i18n

import "testing"

func TestNormalizeSupportsOnlyZHCNAndEN(t *testing.T) {
	cases := []struct {
		in   string
		want Lang
	}{
		{"zh-CN", LangZHCN},
		{"zh_CN.UTF-8", LangZHCN},
		{"zh-Hans", LangZHCN},
		{"zh-Hans-CN", LangZHCN},
		{"en", LangEN},
		{"en-US", LangEN},
		{"ja-JP", LangEN},
		{"fr-FR", LangEN},
		{"", LangEN},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestSetAndT(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	Set(LangEN)
	if got := T("Appearance", "外观"); got != "Appearance" {
		t.Fatalf("en T = %q, want Appearance", got)
	}
	if got := Tf("%d projects", "%d 个项目", 3); got != "3 projects" {
		t.Fatalf("en Tf = %q, want 3 projects", got)
	}

	Set(LangZHCN)
	if got := T("Appearance", "外观"); got != "外观" {
		t.Fatalf("zh-CN T = %q, want 外观", got)
	}
	if got := Tf("%d projects", "%d 个项目", 3); got != "3 个项目" {
		t.Fatalf("zh-CN Tf = %q, want 3 个项目", got)
	}
}
