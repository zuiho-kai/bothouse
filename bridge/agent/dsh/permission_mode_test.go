package dsh

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// A fake DSH ACP server: records the DSH_PERMISSION_MODE it was started with and each request,
// and advertises no modes (as DSH does).
func TestDSHPermissionModeProcess(t *testing.T) {
	record := os.Getenv("DSH_PERM_TEST_RECORD")
	if record == "" {
		t.Skip("helper process")
	}
	f, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(2)
	}
	f.WriteString("env=" + os.Getenv("DSH_PERMISSION_MODE") + "\n")
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if dec.Decode(&req) != nil {
			os.Exit(0)
		}
		if len(req.ID) == 0 {
			continue
		}
		f.WriteString(req.Method + "\n")
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"loadSession": true}}
		case "session/new":
			result = map[string]any{"sessionId": "perm-test"}
		case "session/load":
			if os.Getenv("DSH_PERM_TEST_FAIL_LOAD") != "" {
				enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32000, "message": "saved session unavailable"}})
				continue
			}
		case "session/prompt":
			f.WriteString(string(req.Params) + "\n")
			enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{
				"sessionId": "perm-test", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": "permission-session-answer"}},
			}})
			result = map[string]any{"stopReason": "end_turn"}
		}
		enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
}

func newPermTestAgent(t *testing.T, mode string, env map[string]any) (*Agent, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("DSH_HOME", filepath.Join(dir, "dsh-home"))
	record := filepath.Join(dir, "requests.log")
	if env == nil {
		env = map[string]any{}
	}
	env["DSH_PERM_TEST_RECORD"] = record
	opts := map[string]any{
		"cmd":         os.Args[0],
		"args":        []string{"-test.run=^TestDSHPermissionModeProcess$", "--"},
		"work_dir":    dir,
		"cc_data_dir": dir,
		"env":         env,
		"mode":        mode,
	}
	ag, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := ag.(*Agent)
	if !ok {
		t.Fatalf("New returned %T", ag)
	}
	return a, record
}

func startPermSession(t *testing.T, a *Agent) core.AgentSession {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	s, err := a.StartSession(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// recorded returns the DSH_PERMISSION_MODE of each started process and all requests.
func recorded(t *testing.T, record string) (envs []string, requests string) {
	t.Helper()
	b, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(line, "env="); ok {
			envs = append(envs, v)
		}
	}
	return envs, string(b)
}

func TestDSHPermissionMode(t *testing.T) {
	for mode, want := range map[string]string{
		"danger-full-access": dshFullAccess, "full-access": dshFullAccess,
		"read-only": dshReadOnly, "readonly": dshReadOnly, "plan": dshReadOnly,
		"default": dshWorkspaceWrite, "": dshWorkspaceWrite, "ask": dshWorkspaceWrite,
		"workspace-write": dshWorkspaceWrite, "yolo": dshWorkspaceWrite,
	} {
		if got := dshPermissionMode(mode); got != want {
			t.Errorf("dshPermissionMode(%q) = %q, want %q", mode, got, want)
		}
	}
	modes := (&Agent{}).PermissionModes()
	if len(modes) != 3 || modes[0].Key != dshWorkspaceWrite || modes[1].Key != dshReadOnly || modes[2].Key != dshFullAccess {
		t.Fatalf("PermissionModes() = %+v, want 3 DSH presets", modes)
	}
}

func TestDSHSessionEnvFollowsMode(t *testing.T) {
	for mode, want := range map[string]string{
		"danger-full-access": dshFullAccess,
		"workspace-write":    dshWorkspaceWrite,
		"default":            dshWorkspaceWrite,
		"read-only":          dshReadOnly,
		"yolo":               dshWorkspaceWrite,
	} {
		t.Run(mode, func(t *testing.T) {
			a, record := newPermTestAgent(t, mode, nil)
			s := startPermSession(t, a)
			s.Close()
			envs, requests := recorded(t, record)
			if len(envs) != 1 || envs[0] != want {
				t.Fatalf("DSH_PERMISSION_MODE = %v, want [%s]", envs, want)
			}
			if strings.Contains(requests, "session/set_mode") {
				t.Fatalf("sent session/set_mode to DSH:\n%s", requests)
			}
		})
	}
}

func TestDSHConfiguredPermissionModeKept(t *testing.T) {
	a, record := newPermTestAgent(t, "danger-full-access", map[string]any{"DSH_PERMISSION_MODE": "workspace-write"})
	s := startPermSession(t, a)
	s.Close()
	if envs, _ := recorded(t, record); len(envs) != 1 || envs[0] != "workspace-write" {
		t.Fatalf("DSH_PERMISSION_MODE = %v, want the configured workspace-write", envs)
	}
}

func TestDSHModeChangeAppliesNextSession(t *testing.T) {
	a, record := newPermTestAgent(t, "default", nil)
	s := startPermSession(t, a)
	a.SetMode("danger-full-access")
	live, ok := s.(interface{ SetLiveMode(string) bool })
	if !ok {
		t.Fatalf("session %T has no SetLiveMode", s)
	}
	if live.SetLiveMode("danger-full-access") {
		t.Fatal("SetLiveMode reported success on DSH")
	}
	s.Close()
	s2 := startPermSession(t, a)
	s2.Close()
	envs, requests := recorded(t, record)
	if strings.Contains(requests, "session/set_mode") {
		t.Fatalf("sent session/set_mode to DSH:\n%s", requests)
	}
	if len(envs) != 2 || envs[0] != dshWorkspaceWrite || envs[1] != dshFullAccess {
		t.Fatalf("DSH_PERMISSION_MODE per session = %v, want [%s %s]", envs, dshWorkspaceWrite, dshFullAccess)
	}
}
