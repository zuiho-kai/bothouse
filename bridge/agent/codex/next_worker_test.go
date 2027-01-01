package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	_ "github.com/chenhg5/cc-connect/agent/claudecode"
	"github.com/chenhg5/cc-connect/core"
)

func TestNextWorker(t *testing.T) {
	original, err := New(map[string]any{"mode": "yolo", "model": "api-model", "reasoning_effort": "high", "backend": "app_server", "codex_home": t.TempDir(), "cmd": []any{"codex", "--dangerously-bypass-approvals-and-sandbox"}, "env": map[string]any{"ISOLATED_ROLE": "yes"}})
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
		if cs.GetModel() != "api-model" || cs.GetReasoningEffort() != "high" || !strings.Contains(args, `--model api-model -c model_reasoning_effort="high"`) {
			t.Fatal("worker lost explicit model settings", args)
		}
		if cs.workDir != dir || !slices.Contains(cs.extraEnv, "ISOLATED_ROLE=yes") || !slices.Contains(cs.extraEnv, "CODEX_HOME="+a.codexHome) || !strings.Contains(args, "--sandbox "+want) || strings.Contains(args, "dangerously") || strings.Contains(args, "mcp_servers.") {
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

func TestNextWorkerSkipsPersistentSessionProbes(t *testing.T) {
	agent, err := New(map[string]any{"next_worker": true, "work_dir": t.TempDir(), "codex_home": t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := agent.StartSession(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	cs := session.(*codexSession)
	// An implicit worker model must not trigger an app-server config/read.
	cs.cmd = filepath.Join(t.TempDir(), "missing-codex")
	if cs.GetModel() != "" || cs.GetReasoningEffort() != "" || cs.runtimeCfgFetchErr != nil {
		t.Error("worker consulted a user configuration ignored by exec")
	}

	// Ephemeral jobs get their bill from the event, never a saved chat.
	cs.threadID.Store("worker")
	cs.sessionFile = filepath.Join(t.TempDir(), "chat.jsonl")
	line := `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":999},"model_context_window":258400}}}`
	if err := os.WriteFile(cs.sessionFile, []byte(line+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cs.handleEvent(map[string]any{"type": "turn.completed", "usage": map[string]any{"input_tokens": 40, "cached_input_tokens": 25, "cache_write_input_tokens": 4, "output_tokens": 7, "reasoning_output_tokens": 3}})
	if cs.GetContextUsage() != nil {
		t.Error("ephemeral worker read a saved chat")
	}
	if ev := <-cs.events; !ev.UsageKnown || ev.InputTokens != 11 || ev.CacheReadInputTokens != 25 || ev.CacheCreationInputTokens != 4 || ev.OutputTokens != 7 || ev.ReasoningOutputTokens != 3 {
		t.Fatalf("worker lost turn usage: %+v", ev)
	}
}
