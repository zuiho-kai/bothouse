package core

import (
	"path/filepath"
	"testing"
)

// #2521: a restart forgot the 1M window and swapped contexts at 140k.
func TestContextWindowSurvivesRestart(t *testing.T) {
	store := filepath.Join(t.TempDir(), "s.json")
	h := &SessionHandoff{ContextTokens: 150000}
	engine := func() *Engine {
		return &Engine{agent: &windowAgent{h: h}, coldFreshEnabled: true, coldFreshMaxTokens: 280000}
	}
	sm := NewSessionManager(store)
	s := sm.GetOrCreateActive("discord:1")
	s.SetAgentSessionID("a1", "x")
	e := engine()
	e.ctxWindows.Store("a1", 1000000)
	e.keepContextWindow(s, sm, "a1")

	e2 := engine()
	s2 := NewSessionManager(store).GetOrCreateActive("discord:1")
	if overLimit(e2.contextSize(e2.agent, s2, "")) != nil {
		t.Fatal("150k of a 1M window counted as over the 280k limit after a restart")
	}
	s2.SetAgentSessionID("a2", "x") // another context: its window is unknown
	if overLimit(e2.contextSize(e2.agent, s2, "")) == nil {
		t.Fatal("an unknown window must keep the 140k limit")
	}
}

type windowAgent struct {
	stubAgent
	h *SessionHandoff
}

func (a *windowAgent) ReadSessionHandoff(string) (*SessionHandoff, error) { return a.h, nil }
