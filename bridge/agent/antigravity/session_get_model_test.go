package antigravity

import (
	"context"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// #2819: the session reports the model it was started on, not the Agent's default.
func TestClassicSessionReportsItsOwnModel(t *testing.T) {
	a := &Agent{cmd: "unused", model: "claude-fixture", activeIdx: -1}
	a.cloudQuota.homeDir = t.TempDir()
	ctx := core.WithSessionSettings(context.Background(), core.SessionSettings{Model: "gemini-fixture"})
	s, err := a.StartSession(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	getter, ok := s.(interface{ GetModel() string })
	if !ok || getter.GetModel() != "gemini-fixture" {
		t.Fatalf("session does not report its own model (reports one: %v)", ok)
	}
}
