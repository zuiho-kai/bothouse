package core

import (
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
