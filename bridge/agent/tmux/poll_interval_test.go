package tmux

import "testing"

// A fractional poll_interval_ms below 1 (e.g. 0.5 from YAML/JSON) passed the
// v > 0 check but truncated to 0, so poll() later panicked in
// time.NewTicker(0) and divided by zero computing idleN.
func TestNewSubMillisecondPollIntervalKeepsPositive(t *testing.T) {
	requireTmux(t)
	a, err := New(map[string]any{"session": "claude-work", "poll_interval_ms": 0.5})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := a.(*Agent).pollMs; got <= 0 {
		t.Fatalf("pollMs = %d, want > 0 (NewTicker panics on 0)", got)
	}
}
