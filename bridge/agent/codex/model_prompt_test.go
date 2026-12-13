package codex

import (
	"os"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// #2907: the preamble carries a one-line pointer to the shared model skill file, which holds the skill.
func TestDefaultPreambleIncludesModelSkill(t *testing.T) {
	got := prependCodexPromptPreamble("hello", buildCodexPromptPreamble("", ""))
	if !strings.Contains(got, core.ModelGuidePath()) || !strings.HasSuffix(got, "hello") {
		t.Fatalf("default CLI/app-server preamble missing the model skill pointer: %s", got)
	}
	full, err := os.ReadFile(core.ModelGuidePath())
	if err != nil {
		t.Fatalf("model skill file the preamble points at: %v", err)
	}
	if !strings.Contains(string(full), "model list --json") {
		t.Fatalf("model skill file lacks the skill: %s", full)
	}
}
