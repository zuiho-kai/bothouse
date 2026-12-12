package core

import "testing"

// effectiveFooterSession reports a per-conversation effort while the agent's
// configured getter stays empty.
type effectiveFooterSession struct {
	stubAgentSession
	effort string
}

func (s *effectiveFooterSession) GetEffectiveReasoningEffort() string { return s.effort }

// effectiveFooterAgent reports a provider default through the optional
// effective-effort interface.
type effectiveFooterAgent struct {
	stubFooterAgent
	effective string
}

func (a *effectiveFooterAgent) GetEffectiveReasoningEffort() string { return a.effective }

func TestReplyFooterReasoningEffort_ConfiguredWins(t *testing.T) {
	session := &effectiveFooterSession{effort: "medium"}
	agent := &stubFooterAgent{model: "claude-opus-5-5", effort: "high"}
	if got := replyFooterReasoningEffort(session, agent); got != "high" {
		t.Fatalf("configured effort = %q, want high", got)
	}
}

func TestReplyFooterReasoningEffort_SessionEffective(t *testing.T) {
	session := &effectiveFooterSession{effort: "medium"}
	agent := &stubFooterAgent{model: "claude-opus-5-5"}
	if got := replyFooterReasoningEffort(session, agent); got != "medium" {
		t.Fatalf("session effective effort = %q, want medium", got)
	}
}

func TestReplyFooterReasoningEffort_AgentEffective(t *testing.T) {
	agent := &effectiveFooterAgent{effective: "high", stubFooterAgent: stubFooterAgent{model: "codex-pro"}}
	if got := replyFooterReasoningEffort(nil, agent); got != "high" {
		t.Fatalf("agent effective effort = %q, want high", got)
	}
}

func TestReplyFooterReasoningEffort_ModelSuffix(t *testing.T) {
	agent := &stubFooterAgent{model: "claude-sonnet-5-5-medium"}
	if got := replyFooterReasoningEffort(nil, agent); got != "medium" {
		t.Fatalf("model suffix effort = %q, want medium", got)
	}
}

func TestReplyFooterReasoningEffort_UnknownStaysEmpty(t *testing.T) {
	agent := &stubFooterAgent{model: "gpt-6.3-astra"}
	if got := replyFooterReasoningEffort(nil, agent); got != "" {
		t.Fatalf("unknown effort = %q, want empty (no invented tier)", got)
	}
}

func TestReasoningEffortFromModelName(t *testing.T) {
	cases := map[string]string{
		"claude-sonnet-5-5-medium": "medium",
		"gemini-4-neon-xhigh":      "xhigh",
		"gemini-4-neon-high":       "high",
		"gemini-4-neon-low":        "low",
		"gpt-oss-120b-minimal":     "minimal",
		"grok-4.6":                 "",
		"gpt-6.3-astra":            "",
		"claude-opus-5-5":          "",
		"":                         "",
	}
	for model, want := range cases {
		if got := reasoningEffortFromModelName(model); got != want {
			t.Errorf("reasoningEffortFromModelName(%q) = %q, want %q", model, got, want)
		}
	}
}
