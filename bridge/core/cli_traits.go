package core

import "strings"

// cliTraits is what the bridge does for a CLI by its name rather than through an
// interface its adapter implements. Three name lists used to be written where they
// were used (turn_resume.go, turn_orphans.go, agent_hooks.go): a new CLI was simply
// not in them and nothing said so (#2838). Now they are one table, every CLI has a
// row, and bridge/cli_parity_test.go fails when a registered CLI has none or when
// agent/CAPABILITIES.md does not state each trait for it.
type cliTraits struct {
	// ResumesSession: the CLI's session id brings the old context back, so a turn cut
	// by a bridge restart continues in its session (Claude --resume, Codex resume).
	// false: the turn's original message is sent again in full.
	ResumesSession bool
	// OrphanMarkers returns the command-line substrings a process of this CLI must all
	// carry to count as this bridge's; nil (or a nil func) means no such check.
	OrphanMarkers func(dataDir string) []string
	// CodeMaps: the code map hooks (codemap-inject, codemap-fill) are adapted to the
	// CLI's dispatch and completion events.
	CodeMaps bool
}

// cliTraitTable has a row for every registered agent type and for "grok", the hook
// flavour of an acp agent whose cmd is grok (cmd/cc-connect teamHookCLI). Keep each
// row on one line: cli_parity_test.go reads this literal.
var cliTraitTable = map[string]cliTraits{
	"acp":         {},
	"antigravity": {},
	"claudecode":  {ResumesSession: true, OrphanMarkers: claudeOrphanMarkers, CodeMaps: true},
	"codex":       {ResumesSession: true, OrphanMarkers: codexOrphanMarkers, CodeMaps: true},
	"copilot":     {},
	"cursor":      {},
	"devin":       {},
	"dsh":         {CodeMaps: true},
	"gemini":      {CodeMaps: true},
	"grok":        {CodeMaps: true},
	"iflow":       {},
	"kimi":        {},
	"opencode":    {},
	"pi":          {},
	"qoder":       {},
	"reasonix":    {},
	"tmux":        {},
}

// claudeOrphanMarkers: the bridge starts claude with a prompt file under
// <dataDir>/agent-prompts, a path no other bridge or script uses.
func claudeOrphanMarkers(dataDir string) []string {
	if dataDir == "" {
		return nil
	}
	return []string{strings.TrimRight(dataDir, "/") + "/agent-prompts"}
}

// codexOrphanMarkers: fixed args of the bridge's codex exec turn (agent/codex/session.go).
func codexOrphanMarkers(string) []string {
	return []string{"exec", "--skip-git-repo-check"}
}
