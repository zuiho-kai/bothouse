package codex

import (
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

func TestScopeToolArgsExcludeComputerForCodex(t *testing.T) {
	if got := (&Agent{}).Name(); got != agentName {
		t.Fatalf("Agent.Name() = %q, want %q", got, agentName)
	}
	for _, tl := range core.TapToolsFor(agentName, true) {
		if strings.HasPrefix(tl.Name, "bothouse_computer_") {
			t.Fatalf("unexpected computer tool %s for %s", tl.Name, agentName)
		}
	}
	if got := scopeToolArgs(scope.Scope{WorkDir: "/w"}); got != nil {
		t.Fatalf("codex non-desktop outside channel should have nil tool args, got %v", got)
	}
}
