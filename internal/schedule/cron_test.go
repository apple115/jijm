package schedule

import (
	"testing"
	"time"
)

func TestCronCalendarAndDST(t *testing.T) {
	for _, tc := range []struct {
		label, expr, zone, after, next string
	}{
		{"step", "*/15 * * * *", "UTC", "2026-11-30T08:15:00Z", "2026-11-30T08:30:00Z"},
		{"weekly", "0 9 * * MON", "Asia/Shanghai", "2026-11-30T00:59:59Z", "2026-11-30T01:00:00Z"},
		{"either day", "0 9 15 * 1", "UTC", "2026-12-13T00:00:00Z", "2026-12-14T09:00:00Z"},
		{"sunday alias", "0 9 * * 7", "UTC", "2026-12-12T23:59:59Z", "2026-12-13T09:00:00Z"},
		{"leap day", "0 9 29 FEB *", "UTC", "2096-03-01T00:00:00Z", "2104-02-29T09:00:00Z"},
		{"missing minute", "30 2 * * *", "America/New_York", "2026-03-08T05:00:00Z", "2026-03-09T06:30:00Z"},
		{"repeated minute first occurrence", "30 1 * * *", "America/New_York", "2026-11-01T04:59:59Z", "2026-11-01T05:30:00Z"},
		{"repeated minute skipped", "30 1 * * *", "America/New_York", "2026-11-01T05:30:00Z", "2026-11-02T06:30:00Z"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			cron, err := Parse(tc.expr, tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			after, err := time.Parse(time.RFC3339, tc.after)
			if err != nil {
				t.Fatal(err)
			}
			if got := cron.Next(after).Format(time.RFC3339); got != tc.next {
				t.Fatalf("next = %s, want %s", got, tc.next)
			}
		})
	}
}
