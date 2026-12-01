package claudecode

import (
	"slices"
	"testing"
)

// #2230: the account picked runs Claude Code with its own CLAUDE_CONFIG_DIR; "" leaves the default login.
func TestAccountHomeSetsClaudeConfigDir(t *testing.T) {
	a := &Agent{activeIdx: -1, accountHome: "/acct/a"}
	if !slices.Contains(a.runtimeEnvLocked(), "CLAUDE_CONFIG_DIR=/acct/a") {
		t.Fatalf("env %v: want CLAUDE_CONFIG_DIR of the account", a.runtimeEnvLocked())
	}
	if a.WorkspaceAgentOptions()["account_home"] != "/acct/a" {
		t.Fatal("workspace agents must inherit the account")
	}
	a.SetAccountHome("")
	for _, kv := range a.runtimeEnvLocked() {
		if len(kv) > 18 && kv[:18] == "CLAUDE_CONFIG_DIR=" {
			t.Fatalf("default login must not set %s", kv)
		}
	}
	if a.AccountHomeOption() != "account_home" {
		t.Fatal("option key")
	}
}
