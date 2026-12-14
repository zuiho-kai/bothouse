package core

import (
	"testing"
	"time"
)

func TestQuotaResetTime_Spaced12HourClock(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	now := time.Date(2026, 12, 4, 16, 23, 8, 0, loc)

	cases := []struct {
		raw  string
		want time.Time
	}{
		{"5:11 PM", time.Date(2026, 12, 4, 17, 11, 0, 0, loc)},
		{"5:11 pm", time.Date(2026, 12, 4, 17, 11, 0, 0, loc)},
		{"6 PM", time.Date(2026, 12, 4, 18, 0, 0, 0, loc)},
		{"12:30 AM", time.Date(2026, 12, 5, 0, 30, 0, 0, loc)},
		{"Dec 10, 3:41 PM", time.Date(2026, 12, 10, 15, 41, 0, 0, loc)},
		{"Dec 10 at 3:41 PM", time.Date(2026, 12, 10, 15, 41, 0, 0, loc)},
	}
	for _, tc := range cases {
		got, ok := quotaResetTime(tc.raw, now)
		if !ok {
			t.Fatalf("quotaResetTime(%q) returned ok=false", tc.raw)
		}
		if !got.Equal(tc.want) {
			t.Fatalf("quotaResetTime(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
