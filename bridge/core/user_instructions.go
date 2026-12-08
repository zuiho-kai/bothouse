package core

import (
	"os"
	"strings"
)

// UserInstructionsLoader is an optional interface for agents whose CLI puts a user-level
// instructions file into every session by itself (Claude Code: <config dir>/CLAUDE.md, loaded
// as user memory). "" = no such file, or the agent cannot tell (another OS user, for one).
//
// 2026-12-08 measure (bridge vs plain Claude Code): the owner's rules generator writes the same
// 【硬】 lines into ~/.claude/CLAUDE.md and into <data dir>/rules/house*.md, so a Claude role read
// them twice in every new context. contextRules drops the house-rule lines that file already
// holds word for word; every other agent (Codex, DSH, Gemini…) still gets the whole house file.
type UserInstructionsLoader interface {
	UserInstructionsPath() string
}

// userInstructionsMaxBytes bounds the file read on each delivery; a larger file is not compared.
const userInstructionsMaxBytes = 256 << 10

// dropLinesAgentLoads removes from house (heading line first, then one rule per line) every
// non-empty line that already appears, after trimming, as a line of the agent's own user
// instructions file. The heading always stays unless no rule line is left, then "" is returned.
func dropLinesAgentLoads(house string, agent Agent) string {
	if house == "" {
		return house
	}
	loader, ok := agent.(UserInstructionsLoader)
	if !ok {
		return house
	}
	path := loader.UserInstructionsPath()
	if path == "" {
		return house
	}
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > userInstructionsMaxBytes {
		return house
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return house
	}
	loaded := map[string]bool{}
	for _, l := range strings.Split(string(b), "\n") {
		if t := strings.TrimSpace(l); t != "" {
			loaded[t] = true
		}
	}
	head, body, _ := strings.Cut(house, "\n")
	var kept []string
	dropped := false
	for _, l := range strings.Split(body, "\n") {
		if t := strings.TrimSpace(l); t != "" && loaded[t] {
			dropped = true
			continue
		}
		kept = append(kept, l)
	}
	if !dropped {
		return house
	}
	rest := strings.TrimSpace(strings.Join(kept, "\n"))
	if rest == "" {
		return ""
	}
	return head + "\n" + rest
}
