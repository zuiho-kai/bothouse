package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestPlanCLIInstallNPMUnixAndWindows(t *testing.T) {
	p := planCLIInstall("codex", "npm i -g @openai/codex", "darwin", "/opt/node/bin/npm")
	if p.Name != "/opt/node/bin/npm" || strings.Join(p.Args, " ") != "i -g @openai/codex --no-fund --no-audit --loglevel=http" {
		t.Fatalf("unix plan = %+v", p)
	}
	w := planCLIInstall("dsh", "npm i -g @deepseek-ai/dsh@latest @deepseek-ai/dsh-hooks-claude-code", "windows", `C:\Program Files\nodejs\npm.cmd`)
	want := `cmd.exe /d /s /c ""C:\Program Files\nodejs\npm.cmd" i -g @deepseek-ai/dsh@latest @deepseek-ai/dsh-hooks-claude-code --no-fund --no-audit --loglevel=http"`
	if w.Name != "cmd.exe" || w.CmdLine != want {
		t.Fatalf("windows plan = %+v\nwant cmdline %s", w, want)
	}
	if p := planCLIInstall("claudecode", "npm i -g @anthropic-ai/claude-code", "darwin", ""); !strings.Contains(p.Err, "npm") {
		t.Fatalf("no npm must say so, got %+v", p)
	}
}

func TestPlanCLIInstallAntigravityAndScripts(t *testing.T) {
	line := "curl -fsSL https://antigravity.google/cli/install.sh | bash"
	if p := planCLIInstall("antigravity", line, "darwin", ""); p.Name != "/bin/bash" || p.Args[1] != line {
		t.Fatalf("mac antigravity = %+v", p)
	}
	p := planCLIInstall("antigravity", line, "windows", "")
	if p.Name != "winget" || strings.Join(p.Args, " ") != agyWingetArgs {
		t.Fatalf("windows antigravity = %+v", p)
	}
	if got := typedCLIInstall("antigravity", line, "windows"); got != "winget "+agyWingetArgs {
		t.Fatalf("typed on windows = %q", got)
	}
	for _, a := range []string{"cursor", "devin"} { // #2907: Windows users get the PowerShell line, not a bash one
		if got := typedCLIInstall(a, "curl x | bash", "windows"); !strings.HasPrefix(got, "powershell ") {
			t.Fatalf("%s typed on windows = %q", a, got)
		}
	}
	if got := typedCLIInstall("antigravity", line, "darwin"); got != line {
		t.Fatalf("typed on mac = %q", got)
	}
	if p := planCLIInstall("cursor", "curl https://cursor.com/install -fsS | bash", "windows", ""); !strings.Contains(p.Err, "Windows") {
		t.Fatalf("a bash script on windows = %+v", p)
	}
}

func TestWhyCLIInstallFailed(t *testing.T) {
	npm := []string{"npm http fetch GET 200 x", "npm error code EACCES", "npm error syscall mkdir", "npm error A complete log of this run can be found in: /x.log"}
	if got := whyCLIInstallFailed(npm); got != "npm error code EACCES" {
		t.Fatalf("got %q", got)
	}
	if got := whyCLIInstallFailed([]string{"npm error code ENOTFOUND", "npm error A complete log of this run can be found in: /x"}); !strings.Contains(got, "ENOTFOUND") {
		t.Fatalf("got %q", got)
	}
	if got := whyCLIInstallFailed([]string{"[ERROR] Download failed"}); got != "[ERROR] Download failed" {
		t.Fatalf("got %q", got)
	}
	if got := whyCLIInstallFailed([]string{"a", "last"}); got != "last" {
		t.Fatalf("got %q", got)
	}
}

func fakeInstaller(run func(ctx context.Context, p cliInstallPlan, sink io.Writer) error) *cliInstaller {
	c := newCLIInstaller()
	c.goos, c.findNPM, c.run = "darwin", func() string { return "/n/npm" }, run
	c.getenv = func(string) string { return "" }
	return c
}

func waitState(t *testing.T, c *cliInstaller, agent, install string) cliInstallView {
	t.Helper()
	for i := 0; i < 200; i++ {
		if v := c.view(agent, install); v.State != "running" {
			return v
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("install still running")
	return cliInstallView{}
}

func TestCLIInstallerFailedShowsReasonLineAndTyped(t *testing.T) {
	const install = "npm i -g @anthropic-ai/claude-code"
	release := make(chan struct{})
	c := fakeInstaller(func(ctx context.Context, p cliInstallPlan, sink io.Writer) error {
		io.WriteString(sink, "\x1b[1mnpm http fetch GET 200 x\x1b[0m\r\nnpm error code EACCES\nnpm error A complete log of this run can be found in: /x.log\n")
		<-release
		return errors.New("exit status 243")
	})
	if v := c.view("claudecode", install); v.State != "idle" || v.Typed != install {
		t.Fatalf("idle view = %+v", v)
	}
	if v := c.start("claudecode", install); v.State != "running" {
		t.Fatalf("start = %+v", v)
	}
	time.Sleep(50 * time.Millisecond)
	v := c.start("claudecode", install) // a second click returns the running one
	if v.State != "running" || !strings.HasPrefix(v.Line, "npm error A complete log") {
		t.Fatalf("running view = %+v", v)
	}
	close(release)
	v = waitState(t, c, "claudecode", install)
	if v.State != "failed" || v.Error != "npm error code EACCES" || v.Typed != install {
		t.Fatalf("failed view = %+v", v)
	}
}

func TestCLIInstallerNoNPMAndMissingCommandFailAtOnce(t *testing.T) {
	c := fakeInstaller(nil)
	c.findNPM = func() string { return "" }
	if v := c.start("gemini", "npm i -g @google/gemini-cli"); v.State != "failed" || !strings.Contains(v.Error, "npm") {
		t.Fatalf("no npm = %+v", v)
	}
	c = fakeInstaller(func(ctx context.Context, p cliInstallPlan, sink io.Writer) error { return exec.ErrNotFound })
	c.goos = "windows"
	c.start("antigravity", "curl -fsSL https://antigravity.google/cli/install.sh | bash")
	if v := waitState(t, c, "antigravity", ""); v.State != "failed" || !strings.Contains(v.Error, "winget") {
		t.Fatalf("missing winget = %+v", v)
	}
}

// #2366: a bridge running inside Codex's Windows sandbox (SBX_NONET_ACTIVE=1) does not start npm or winget, which can
// only fail there (ENOTCACHED, EPERM, 0x8a150001); the reason names the sandbox and what to do.
func TestCLIInstallerInsideCodexSandboxFailsAtOnce(t *testing.T) {
	ran := false
	c := fakeInstaller(func(ctx context.Context, p cliInstallPlan, sink io.Writer) error { ran = true; return nil })
	c.goos = "windows"
	c.getenv = func(k string) string {
		if k == "SBX_NONET_ACTIVE" {
			return "1"
		}
		return ""
	}
	for agent, install := range map[string]string{"codex": "npm i -g @openai/codex", "antigravity": "curl -fsSL https://antigravity.google/cli/install.sh | bash"} {
		if v := c.start(agent, install); v.State != "failed" || !strings.Contains(v.Error, "Codex 的沙箱") {
			t.Fatalf("%s in sandbox = %+v", agent, v)
		}
	}
	if ran {
		t.Fatal("an install ran inside the sandbox")
	}
}

func TestCLIInstallerDone(t *testing.T) {
	c := fakeInstaller(func(ctx context.Context, p cliInstallPlan, sink io.Writer) error {
		io.WriteString(sink, "added 1 package")
		return nil
	})
	c.start("codex", "npm i -g @openai/codex")
	if v := waitState(t, c, "codex", "npm i -g @openai/codex"); v.State != "done" || v.Line != "added 1 package" {
		t.Fatalf("done = %+v", v)
	}
}

func TestSetupCLIInstallEndpointRejectsUnknownCLI(t *testing.T) {
	m := &ManagementServer{}
	req := httptest.NewRequest(http.MethodGet, "/setup/cli/install?agent_type=nope", nil)
	w := httptest.NewRecorder()
	m.handleSetupCLIInstall(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d", w.Code)
	}
	req = httptest.NewRequest(http.MethodGet, "/setup/cli/install?agent_type=antigravity", nil)
	w = httptest.NewRecorder()
	m.handleSetupCLIInstall(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"idle"`) {
		t.Fatalf("known cli = %d %s", w.Code, w.Body.String())
	}
}

// #2373: both of Codex's no-network markers count (Windows SBX_NONET_ACTIVE, macOS / Linux CODEX_SANDBOX_NETWORK_DISABLED);
// the start refusal tells the agent to rerun outside the sandbox.
func TestCodexSandboxNoNetwork(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	if m := CodexSandboxNoNetwork(env(nil)); m != "" {
		t.Fatalf("no marker = %q", m)
	}
	if m := CodexSandboxNoNetwork(env(map[string]string{"CODEX_SANDBOX_NETWORK_DISABLED": "1"})); m != "CODEX_SANDBOX_NETWORK_DISABLED" {
		t.Fatalf("mac marker = %q", m)
	}
	if m := CodexSandboxNoNetwork(env(map[string]string{"SBX_NONET_ACTIVE": "1"})); m != "SBX_NONET_ACTIVE" {
		t.Fatalf("windows marker = %q", m)
	}
	if s := SandboxStartRefusal("SBX_NONET_ACTIVE"); !strings.Contains(s, "require_escalated") || !strings.Contains(s, "新开的终端") {
		t.Fatalf("refusal = %q", s)
	}
}
