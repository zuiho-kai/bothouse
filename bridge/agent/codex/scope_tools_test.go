package codex

import (
	"testing"

	"github.com/chenhg5/cc-connect/scope"
)

func TestScopeToolArgsExcludeComputerForCodex(t *testing.T) {
	if got := scopeToolArgs(scope.Scope{WorkDir: "/w"}); got != nil {
		t.Fatalf("codex outside channel should have nil tool args, got %v", got)
	}
}
