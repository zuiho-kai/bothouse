package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type userMemoryAgent struct {
	nativePromptAgent
	path string
}

func (u userMemoryAgent) UserInstructionsPath() string { return u.path }

// 2026-12-08: the owner's 【硬】 lines sat both in ~/.claude/CLAUDE.md (loaded by Claude Code in every
// session) and in the house rules the bridge sends once per context. A Claude role now gets each such
// line once, from CLAUDE.md; the other house lines and every non-Claude agent are unchanged.
func TestHouseRulesSkipLinesAgentAlreadyLoads(t *testing.T) {
	_, e, a, _, s := inputFixture(t)
	e.SetTeamModeRulesEnabled(false)
	e.dataDir = t.TempDir()
	writeHouseRules(t, e.dataDir, "- 【硬】[R-ask] 先问用户\n- [R-small] 小活才接\n- 【硬】[R-memory] 记忆不删\n")
	mem := filepath.Join(t.TempDir(), "CLAUDE.md")
	if err := os.WriteFile(mem, []byte("# 语言\n\n  - 【硬】[R-ask] 先问用户  \n- 【硬】[R-memory] 记忆不删\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	got := e.contextRules("", "", s, userMemoryAgent{nativePromptAgent{a}, mem})
	if want := houseRulesHead + "\n- [R-small] 小活才接"; got != want {
		t.Fatalf("claude agent: got %q, want %q", got, want)
	}

	s.ResetTurnCtx()
	full := houseRulesHead + "\n- 【硬】[R-ask] 先问用户\n- [R-small] 小活才接\n- 【硬】[R-memory] 记忆不删"
	if got := e.contextRules("", "", s, nativePromptAgent{a}); got != full {
		t.Fatalf("agent without a user instructions file must keep every line: %q", got)
	}

	s.ResetTurnCtx()
	if got := e.contextRules("", "", s, userMemoryAgent{nativePromptAgent{a}, filepath.Join(t.TempDir(), "none.md")}); got != full {
		t.Fatalf("missing CLAUDE.md must keep every line: %q", got)
	}

	// Everything already loaded: no empty heading is sent.
	if err := os.WriteFile(mem, []byte("- 【硬】[R-ask] 先问用户\n- [R-small] 小活才接\n- 【硬】[R-memory] 记忆不删\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.ResetTurnCtx()
	if got := e.contextRules("", "", s, userMemoryAgent{nativePromptAgent{a}, mem}); strings.Contains(got, houseRulesHead) {
		t.Fatalf("all lines loaded: want no house block, got %q", got)
	}
}
