package codex

import (
	"context"
	"slices"
	"strings"
	"testing"

	_ "github.com/chenhg5/cc-connect/agent/claudecode"
	"github.com/chenhg5/cc-connect/core"
)

func TestNextWorker(t *testing.T) {
	original, err := New(map[string]any{"mode": "yolo", "model": "api-model", "backend": "app_server", "codex_home": t.TempDir(), "cmd": []any{"codex", "--dangerously-bypass-approvals-and-sandbox"}, "env": map[string]any{"ISOLATED_ROLE": "yes"}})
	if err != nil {
		t.Fatal(err)
	}
	a := original.(*Agent)
	if names := a.NextWorkerNames(); !slices.Equal(names, []string{"codex", "claudecode"}) {
		t.Fatalf("names=%v", names)
	}
	dir := t.TempDir()
	for review, want := range map[bool]string{true: "read-only", false: "workspace-write"} {
		worker, err := a.NewNextWorker("codex", dir, review)
		if err != nil {
			t.Fatal(err)
		}
		ctx := core.WithSessionSettings(context.Background(), core.SessionSettings{Mode: "yolo"})
		session, err := worker.StartSession(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		cs := session.(*codexSession)
		args := strings.Join(append(cs.cliExtraArgs, cs.buildExecArgs("", nil)...), " ")
		if cs.workDir != dir || cs.model != "api-model" || !slices.Contains(cs.extraEnv, "ISOLATED_ROLE=yes") || !slices.Contains(cs.extraEnv, "CODEX_HOME="+a.codexHome) || !strings.Contains(args, "--sandbox "+want) || strings.Contains(args, "dangerously") || strings.Contains(args, "mcp_servers.") {
			t.Fatal("worker did not keep isolated workspace, identity and sandbox", args)
		}
		cs.handleItemCompleted(map[string]any{"item": map[string]any{
			"type": "command_execution", "status": "completed", "exit_code": float64(0),
			"command": "python3 -B check.py", "aggregated_output": "verified",
		}})
		if ev := <-cs.events; ev.ToolInput != "python3 -B check.py" || ev.ToolResult != "verified" || ev.ToolExitCode == nil || *ev.ToolExitCode != 0 || !*ev.ToolSuccess {
			t.Fatal("worker dropped completed command evidence")
		}
		session.Close()
	}
	other, err := a.NewNextWorker("claudecode", dir, true)
	if err != nil {
		t.Fatal(err)
	}
	opts := other.(core.WorkspaceAgentOptionSnapshotter).WorkspaceAgentOptions()
	if opts["model"] != nil || opts["env"] != nil || opts["mode"] != "dontAsk" {
		t.Fatal("wrong cross-role settings")
	}
	if a.mode != "yolo" || a.backend != "app_server" {
		t.Fatal("base agent changed")
	}
	for _, opts := range []map[string]any{{"mode": "suggest"}, {"mode": "full-auto", "run_as_user": "other"}, {"mode": "full-auto", "permission_profile": "custom"}} {
		x, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = x.(*Agent).NewNextWorker("claudecode", dir, false); err == nil {
			t.Fatalf("allowed restricted options %v", opts)
		}
	}
}

func TestNextMissingExitIsNotZero(t *testing.T) {
	cs := &codexSession{events: make(chan core.Event, 1), ctx: context.Background()}
	cs.handleItemCompleted(map[string]any{"item": map[string]any{"type": "command_execution", "status": "failed"}})
	if ev := <-cs.events; ev.ToolExitCode != nil || *ev.ToolSuccess {
		t.Fatal("missing exit became success")
	}
}
