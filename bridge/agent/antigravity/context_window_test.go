package antigravity

import (
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestContextWindowForModel(t *testing.T) {
	for model, want := range map[string]int{
		"gemini-4-hydrogen-medium": 1_000_000,
		"gemini-4-carbon-high":     1_000_000,
		"Gemini-4-Neon-xhigh":      1_000_000,
		"gemini-4-neon":            1_000_000,
		"gemini-4-argon-medium":    0,
		"gemini-pro-orchestrator":  0,
		"claude-opus-5-5-high":     0,
		"gemini-4-hydrogenx":       0,
		"":                         0,
	} {
		if got := contextWindowForModel(model); got != want {
			t.Errorf("%q: got %d want %d", model, got, want)
		}
	}
}

func TestSessionReportsContextWindow(t *testing.T) {
	var _ core.ContextWindowReporter = (*antigravitySession)(nil)
	var _ core.ContextWindowReporter = (*streamSession)(nil)
	if got := (&antigravitySession{model: "gemini-4-hydrogen-medium"}).ReportedContextWindow(); got != 1_000_000 {
		t.Fatalf("got %d", got)
	}
	if got := (&antigravitySession{model: "gemini-4-hydrogen-medium", extraArgs: []string{"--model", "claude-opus-5-5-high"}}).ReportedContextWindow(); got != 0 {
		t.Fatalf("cmd --model must win, got %d", got)
	}
	if got := (&antigravitySession{}).ReportedContextWindow(); got != 0 {
		t.Fatalf("no model: got %d", got)
	}
}
