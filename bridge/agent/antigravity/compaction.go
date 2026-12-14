package antigravity

import (
	"os"
	"slices"
	"strings"
)

// compactOverrideEnv is agy's own setting for when a conversation compacts itself (agy changelog:
// "pass a token count ... to set when conversations compact"; shown by /context). Without it
// Gemini 4 compacts at 512k: 43 compactions measured over six days all came at 474k-516k.
const compactOverrideEnv = "AGY_CLI_AUTO_COMPACT_OVERRIDE"

// defaultCompactTokens keeps agy's conversations at the size the Claude roles work at. Every step
// re-reads the whole conversation, and one that waited more than five minutes is mostly re-read
// uncached. Source: the reminder line of the Claude roles' main sessions (contrib/hooks
// subagent-ctx-hook.py MAIN_START), 90% of whose calls stay under 205k.
const defaultCompactTokens = "200000"

// compactionEnv goes in front of the session's other variables; a value from config.toml or the
// bridge's own environment wins.
func compactionEnv(env []string) []string {
	if os.Getenv(compactOverrideEnv) != "" || slices.ContainsFunc(env, func(kv string) bool {
		return strings.HasPrefix(kv, compactOverrideEnv+"=")
	}) {
		return env
	}
	return append([]string{compactOverrideEnv + "=" + defaultCompactTokens}, env...)
}
