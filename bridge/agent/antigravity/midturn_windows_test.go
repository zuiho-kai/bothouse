//go:build windows

package antigravity

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
)

func TestInboxHookWindowsCommandExec(t *testing.T) {
	tmp := t.TempDir()
	// Put spaces and parentheses in paths to verify cmd.exe quoting.
	binDir := filepath.Join(tmp, "bin (test)")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeExe := filepath.Join(binDir, "fake-bothouse.cmd")
	if err := os.WriteFile(fakeExe, []byte("@echo off\r\necho {\"invoked\":\"%~1 %~2\"}\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	inboxDir := filepath.Join(tmp, "inbox dir")
	if err := os.MkdirAll(inboxDir, 0o755); err != nil {
		t.Fatal(err)
	}

	spec := inboxHookSpecForOS(fakeExe, "windows")
	preCmd := hookCommandFromSpec(t, spec, "PreInvocation")
	stopCmd := hookCommandFromSpec(t, spec, "Stop")

	runCmd := func(command, inbox string) string {
		t.Helper()
		c := exec.Command("cmd.exe")
		// Pass raw command line the way Windows shells (cmd.exe /c) receive hooks.json commands,
		// without Go's argv quote-escaping turning `"` into `\"`.
		c.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd.exe /c " + command}
		env := []string{}
		for _, kv := range os.Environ() {
			if !strings.HasPrefix(strings.ToUpper(kv), strings.ToUpper(antigravityhook.EnvInbox)+"=") {
				env = append(env, kv)
			}
		}
		if inbox != "" {
			env = append(env, antigravityhook.EnvInbox+"="+inbox)
		}
		c.Env = env
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("cmd /c %s failed: %v\noutput: %s", command, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	// 1. EnvInbox unset: fast-path pass without invoking exe.
	if got := runCmd(preCmd, ""); got != `{}` {
		t.Fatalf("unset PreInvocation = %q, want {}", got)
	}
	if got := runCmd(stopCmd, ""); got != `{"decision":"allow"}` {
		t.Fatalf("unset Stop = %q, want allow", got)
	}

	// 2. Missing executable: fast-path pass.
	missingSpec := inboxHookSpecForOS(filepath.Join(tmp, "missing.exe"), "windows")
	if got := runCmd(hookCommandFromSpec(t, missingSpec, "PreInvocation"), inboxDir); got != `{}` {
		t.Fatalf("missing exe PreInvocation = %q, want {}", got)
	}
	if got := runCmd(hookCommandFromSpec(t, missingSpec, "Stop"), inboxDir); got != `{"decision":"allow"}` {
		t.Fatalf("missing exe Stop = %q, want allow", got)
	}

	// 3. Empty inbox: PreInvocation skips exe, Stop invokes exe to close inbox.
	if got := runCmd(preCmd, inboxDir); got != `{}` {
		t.Fatalf("empty inbox PreInvocation = %q, want {}", got)
	}
	if got := runCmd(stopCmd, inboxDir); got != `{"invoked":"`+antigravityhook.InboxHookArg+` Stop"}` {
		t.Fatalf("empty inbox Stop = %q, want invoked Stop", got)
	}

	// 4. Non-empty inbox: PreInvocation invokes exe.
	if err := os.WriteFile(filepath.Join(inboxDir, "0001.msg"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runCmd(preCmd, inboxDir); got != `{"invoked":"`+antigravityhook.InboxHookArg+` PreInvocation"}` {
		t.Fatalf("non-empty inbox PreInvocation = %q, want invoked PreInvocation", got)
	}
}
