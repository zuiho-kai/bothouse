package antigravity

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
)

func hookCommandFromSpec(t *testing.T, spec map[string]any, event string) string {
	t.Helper()
	list, ok := spec[event].([]any)
	if !ok || len(list) == 0 {
		t.Fatalf("%s missing from spec: %#v", event, spec)
	}
	entry, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("%s[0] unexpected type: %#v", event, list[0])
	}
	cmd, _ := entry["command"].(string)
	if cmd == "" {
		t.Fatalf("%s command empty: %#v", event, entry)
	}
	return cmd
}

func TestInboxHookSpecForOS(t *testing.T) {
	unixSpec := inboxHookSpecForOS("/opt/bothouse/bothouse", "darwin")
	unixPre := hookCommandFromSpec(t, unixSpec, "PreInvocation")
	unixStop := hookCommandFromSpec(t, unixSpec, "Stop")
	if !strings.Contains(unixPre, "exec '/opt/bothouse/bothouse' "+antigravityhook.InboxHookArg+" PreInvocation") {
		t.Fatalf("unexpected unix PreInvocation command: %s", unixPre)
	}
	if !strings.Contains(unixStop, "exec '/opt/bothouse/bothouse' "+antigravityhook.InboxHookArg+" Stop") {
		t.Fatalf("unexpected unix Stop command: %s", unixStop)
	}

	winSpec := inboxHookSpecForOS(`C:\Program Files\bothouse\bothouse.exe`, "windows")
	winPre := hookCommandFromSpec(t, winSpec, "PreInvocation")
	winStop := hookCommandFromSpec(t, winSpec, "Stop")
	for _, cmd := range []string{winPre, winStop} {
		if strings.Contains(cmd, "exec ") || strings.Contains(cmd, "[ -n ") {
			t.Fatalf("windows hook command must not use POSIX shell syntax: %s", cmd)
		}
		if !strings.Contains(cmd, `"C:\Program Files\bothouse\bothouse.exe"`) {
			t.Fatalf("windows hook command missing quoted exe: %s", cmd)
		}
	}
	if !strings.Contains(winPre, `"%`+antigravityhook.EnvInbox+`%\*.msg"`) {
		t.Fatalf("windows PreInvocation missing *.msg fast-path check: %s", winPre)
	}
	if !strings.Contains(winStop, `{"decision":"allow"}`) {
		t.Fatalf("windows Stop missing allow fallback: %s", winStop)
	}
}

func TestEnsureInboxHookPreservesExistingHooks(t *testing.T) {
	wd := t.TempDir()
	path := inboxHookFile(wd)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	existing := `{"bothouse":{"PreToolUse":[{"matcher":"run_command","hooks":[{"type":"command","command":"guard","timeout":10}]}]}}`
	if err := os.WriteFile(path, []byte(existing), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := ensureInboxHook(wd, filepath.Join(wd, "bothouse.exe")); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var hooks map[string]json.RawMessage
	if err := json.Unmarshal(raw, &hooks); err != nil {
		t.Fatal(err)
	}
	if _, ok := hooks["bothouse"]; !ok {
		t.Fatalf("existing bothouse hook was lost: %s", string(raw))
	}
	if _, ok := hooks[antigravityhook.InboxHookName]; !ok {
		t.Fatalf("bothouse-inbox hook was not written: %s", string(raw))
	}
}
