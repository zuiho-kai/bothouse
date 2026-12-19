package core

import (
	"fmt"
	"strings"
)

// personaRulesCompactMarker marks a generated persona rules block written in compact mode. Refresh/setup keeps
// that mode unless the caller explicitly asks for full; without the marker every restart would reinject the long
// text into a deployment-maintained layered persona.
const personaRulesCompactMarker = "<!-- conest:rules-mode: compact -->"

func normalizePersonaRulesMode(mode string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "":
		return "", nil
	case "full":
		return "full", nil
	case "compact":
		return "compact", nil
	default:
		return "", fmt.Errorf("rules mode must be full or compact, got %q", mode)
	}
}

// personaRulesMode resolves requested ("", full, compact) against the persona's current generated block.
// "" preserves a compact block and defaults a missing or unmarked block to full.
func personaRulesMode(persona, begin, end, requested string) (string, error) {
	mode, err := normalizePersonaRulesMode(requested)
	if err != nil {
		return "", err
	}
	if mode != "" {
		return mode, nil
	}
	if block, ok := markedBlock(persona, begin, end); ok && strings.Contains(block, personaRulesCompactMarker) {
		return "compact", nil
	}
	return "full", nil
}

func withPersonaRulesModeMarker(block, mode string) string {
	if block == "" || mode != "compact" {
		return block
	}
	return personaRulesCompactMarker + "\n" + block
}
