package main

import (
	"math"
	"testing"

	"github.com/chenhg5/cc-connect/config"
)

// An agent env value TOML accepts but JSON cannot encode (inf, nan) used to make both sides
// encode to "" and compare equal, so `config apply` skipped probing a role whose env changed.
func TestSameAgentSettingsUnencodableIsNotSame(t *testing.T) {
	role := func(env map[string]any) config.ProjectConfig {
		return config.ProjectConfig{Name: "r", Agent: config.AgentConfig{Type: "claudecode", Options: map[string]any{"env": env}}}
	}
	cur := &config.Config{Projects: []config.ProjectConfig{role(map[string]any{"RATIO": math.Inf(1), "CLAUDE_CODE_USE_BEDROCK": int64(0)})}}
	cand := role(map[string]any{"RATIO": math.Inf(1), "CLAUDE_CODE_USE_BEDROCK": int64(1)})
	if sameAgentSettings(cur, cand) {
		t.Fatal("sameAgentSettings = true for env blocks that differ but do not encode as JSON")
	}
	plain := &config.Config{Projects: []config.ProjectConfig{role(map[string]any{"A": "1"})}}
	if !sameAgentSettings(plain, role(map[string]any{"A": "1"})) {
		t.Fatal("sameAgentSettings = false for identical encodable settings")
	}
}
