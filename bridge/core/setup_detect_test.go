package core

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// #2351: the channel page lists the CLIs bothouse supports from cliSpecs; a CLI with an agent type is listed once,
// in cliSpecs order, and one with no adapter (WorkBuddy) is not.
func TestSupportedCLIsComeFromCLISpecs(t *testing.T) {
	got := SupportedCLIs()
	var want []string
	for _, s := range cliSpecs {
		if s.agentType != "" {
			want = append(want, s.agentType)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("got %d CLIs, want %d", len(got), len(want))
	}
	for i, c := range got {
		if c.AgentType != want[i] || c.Label == "" || len(c.Bins) == 0 {
			t.Fatalf("entry %d = %+v, want agent type %s with a label and a binary", i, c, want[i])
		}
		if c.AgentType == "dsh" && c.Install != DSHInstallHint {
			t.Fatalf("dsh install = %q, want %q", c.Install, DSHInstallHint)
		}
	}
}

// #2353: the admin wizard's 安装 runs the same line the channel page shows (plans: setup_cli_install_test.go).
func TestCLIInstallPlan(t *testing.T) {
	if p := planCLIInstall("cursor", "curl https://x/install | bash", "darwin", ""); p.Err != "" {
		t.Fatalf("curl|bash plan = %+v", p)
	}
	if p := planCLIInstall("cursor", "", "darwin", ""); p.Err == "" {
		t.Fatal("an empty install line must not plan a command")
	}
	if p := planCLIInstall("workbuddy", "WorkBuddy 没有适配器", "darwin", ""); p.Err == "" {
		t.Fatal("a note is not a command")
	}
	for _, c := range SupportedCLIs() {
		if c.AgentType == "codex" && c.Login != "codex login" {
			t.Fatalf("codex login = %q", c.Login)
		}
	}
}

// #2353: the channel page's roster.mjs CLI_NAMES and the admin pages read the same display names.
func TestSupportedCLIDisplayNames(t *testing.T) {
	want := map[string]string{"claudecode": "Claude Code", "codex": "Codex CLI", "gemini": "Gemini CLI",
		"antigravity": "Antigravity CLI", "opencode": "OpenCode", "dsh": "DSH CLI"}
	for _, c := range SupportedCLIs() {
		if w, ok := want[c.AgentType]; ok && c.Display != w {
			t.Fatalf("%s display = %q, want %q", c.AgentType, c.Display, w)
		}
		if c.Display == "" {
			t.Fatalf("%s has no display name", c.AgentType)
		}
	}
}

// #2539: the short launchd default PATH gets the usual install dirs; what was there keeps its place.
func TestCompleteProcessPATH(t *testing.T) {
	t.Setenv("PATH", "/usr/bin:/bin:/usr/sbin:/sbin")
	CompleteProcessPATH()
	got := strings.Split(os.Getenv("PATH"), string(filepath.ListSeparator))
	if runtime.GOOS != "windows" && (len(got) < 5 || got[0] != "/usr/bin" || got[3] != "/sbin") {
		t.Fatalf("existing entries moved: %v", got)
	}
	home, _ := os.UserHomeDir()
	want := filepath.Join(home, ".local", "bin")
	found := false
	for _, d := range got {
		found = found || d == want
	}
	if !found {
		t.Fatalf("%s not added: %v", want, got)
	}
	before := os.Getenv("PATH")
	CompleteProcessPATH()
	if os.Getenv("PATH") != before {
		t.Fatal("second call changed PATH")
	}
}

type fakeDoctorAgent struct {
	name, bin, label string
}

func (a fakeDoctorAgent) Name() string                                               { return a.name }
func (a fakeDoctorAgent) StartSession(context.Context, string) (AgentSession, error) { return nil, nil }
func (a fakeDoctorAgent) ListSessions(context.Context) ([]AgentSessionInfo, error)   { return nil, nil }
func (a fakeDoctorAgent) Stop() error                                                { return nil }
func (a fakeDoctorAgent) CLIBinaryName() string                                      { return a.bin }
func (a fakeDoctorAgent) CLIDisplayName() string                                     { return a.label }

func TestDetectLocalCLIsCursorProbeEnv(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell script fixture")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "env.log")
	cli := filepath.Join(dir, "cursor-agent")
	script := "#!/bin/sh\n" +
		`printf '%s|SSH=%s|CI=%s|STORE=%s\n' "$*" "${CURSOR_AGENT_CLI_ASSUME_SSH:-}" "${CI:-}" "${AGENT_CLI_CREDENTIAL_STORE:-}" >> "` + logPath + "\"\n" +
		`case "$1" in` + "\n" +
		`  status) echo '{"isAuthenticated":true}' ;;` + "\n" +
		`  --version) echo '2026.11.19-test' ;;` + "\n" +
		`esac` + "\n"
	if err := os.WriteFile(cli, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SSH_CONNECTION", "10.0.0.1 12345 10.0.0.2 22")
	t.Setenv("SSH_TTY", "/dev/ttys001")
	t.Setenv("CURSOR_AGENT_CLI_ASSUME_SSH", "1")
	t.Setenv("CI", "")
	t.Setenv("AGENT_CLI_CREDENTIAL_STORE", "")
	t.Setenv("CURSOR_API_KEY", "")

	oldLook := lookPath
	lookPath = func(bin string) (string, bool, error) {
		if bin == "cursor-agent" {
			return cli, true, nil
		}
		return "", false, exec.ErrNotFound
	}
	defer func() { lookPath = oldLook }()

	var got LocalCLI
	found := false
	for _, c := range DetectLocalCLIs(context.Background()) {
		if c.AgentType == "cursor" {
			got, found = c, true
		}
	}
	if !found || got.Login != "logged_in" || got.Version != "2026.11.19-test" {
		t.Fatalf("cursor = %+v, found=%v", got, found)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected status and --version invocations, got %q", string(b))
	}
	for _, line := range lines {
		if !strings.Contains(line, "|SSH=0|") {
			t.Fatalf("probe did not set CURSOR_AGENT_CLI_ASSUME_SSH=0: %q", line)
		}
		if !strings.HasSuffix(line, "|STORE=") {
			t.Fatalf("probe unexpectedly modified AGENT_CLI_CREDENTIAL_STORE: %q", line)
		}
		if strings.HasPrefix(line, "status ") && !strings.Contains(line, "|CI=1|") {
			t.Fatalf("cursor status probe did not set CI=1: %q", line)
		}
	}
}

func TestDoctorChecksDisableCursorSSHProbe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell script fixture")
	}
	dir := t.TempDir()
	logPath := filepath.Join(dir, "doctor.log")
	bin := filepath.Join(dir, "agent")
	script := "#!/bin/sh\n" +
		`printf '%s|SSH=%s\n' "$*" "${CURSOR_AGENT_CLI_ASSUME_SSH:-}" >> "` + logPath + "\"\n" +
		`echo '2026.11.19-test'` + "\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(filepath.ListSeparator)+os.Getenv("PATH"))
	t.Setenv("SSH_CONNECTION", "10.0.0.1 12345 10.0.0.2 22")
	t.Setenv("CURSOR_AGENT_CLI_ASSUME_SSH", "1")

	ag := fakeDoctorAgent{name: "cursor", bin: "agent", label: "Cursor Agent"}
	binRes := checkAgentBinary(context.Background(), ag)
	authRes := checkAgentAuth(context.Background(), ag)
	if len(binRes) != 1 || binRes[0].Status != DoctorPass {
		t.Fatalf("checkAgentBinary = %+v", binRes)
	}
	if len(authRes) != 1 || authRes[0].Status != DoctorPass {
		t.Fatalf("checkAgentAuth = %+v", authRes)
	}
	b, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 doctor probes, got %q", string(b))
	}
	for _, line := range lines {
		if !strings.Contains(line, "|SSH=0") {
			t.Fatalf("doctor probe did not set CURSOR_AGENT_CLI_ASSUME_SSH=0: %q", line)
		}
	}
}
