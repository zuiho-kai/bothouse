package claudecode

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"
)

func TestNextToolIdentity(t *testing.T) {
	cs := &claudeSession{workerTools: make(map[string]core.Event), events: make(chan core.Event, 4), ctx: context.Background()}
	wrap := func(fields map[string]any) map[string]any {
		return map[string]any{"message": map[string]any{"content": []any{fields}}}
	}
	cs.handleAssistant(wrap(map[string]any{"type": "tool_use", "id": "1", "name": "Bash", "input": map[string]any{"command": "python3 -V"}}))
	cs.handleAssistant(wrap(map[string]any{"type": "tool_use", "id": "2", "name": "Read"}))
	<-cs.events
	<-cs.events
	cs.handleUser(wrap(map[string]any{"type": "tool_result", "tool_use_id": "1", "content": "passed"}))
	cs.handleUser(wrap(map[string]any{"type": "tool_result", "tool_use_id": "2", "is_error": true}))
	if e := <-cs.events; e.ToolInput != "python3 -V" || e.ToolName != "Bash" || !*e.ToolSuccess || *e.ToolExitCode != 0 {
		t.Fatal("missing independent execution evidence")
	}
	if e := <-cs.events; e.ToolName != "Read" || *e.ToolSuccess {
		t.Fatal("Read misattributed to Bash")
	}
}

func TestNextClaudeWorkerPreservesOwnAccount(t *testing.T) {
	home := t.TempDir()
	original, err := New(map[string]any{
		"account_home": home, "mode": "yolo", "model": "test-model",
		"env":           map[string]string{"TEST_ROLE": "yes"},
		"allowed_tools": []any{"Bash"}, "disallowed_tools": []any{"WebFetch"},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := original.(*Agent)
	a.SetProviders([]core.ProviderConfig{{Name: "remote", Model: "remote-model"}})
	a.SetActiveProvider("remote")
	for _, review := range []bool{true, false} {
		dir := t.TempDir()
		worker, err := a.NewNextWorker("claudecode", dir, review)
		if err != nil {
			t.Fatal(err)
		}
		w := worker.(*Agent)
		if w.GetWorkDir() != dir || w.GetMode() == "bypassPermissions" || w.AccountHome() != home || w.GetActiveProvider().Model != "remote-model" || !slices.Contains(w.configEnv, "TEST_ROLE=yes") {
			t.Fatal("worker lost workspace or account")
		}
		if len(w.allowedTools) > 0 || !slices.Contains(w.disallowedTools, "WebFetch") || len(w.NextWorkerNames()) > 0 {
			t.Fatal("permissions were expanded")
		}
		args := nextClaudeArgs(dir, review)
		tools := args[len(args)-1]
		if !slices.Contains(args, "--restricted") || strings.Contains(tools, "Write") == review || strings.Contains(tools, "Bash") != (review && scope.ShellFence(agentName)) {
			t.Fatal(args)
		}
	}
	for _, mode := range []string{"plan", "default", "dontAsk"} {
		a.SetMode(mode)
		if len(a.NextWorkerNames()) > 0 {
			t.Fatalf("mode %s may not grant development access", mode)
		}
	}
}
