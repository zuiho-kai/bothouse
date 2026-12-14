package core

import (
	"context"
	"testing"
)

// offerAgent is acceptModelAgent with a chosen model list.
type offerAgent struct {
	acceptModelAgent
	offer []string
}

func (a *offerAgent) AvailableModels(context.Context) []ModelOption {
	var out []ModelOption
	for _, m := range a.offer {
		out = append(out, ModelOption{Name: m})
	}
	return out
}

// User 12-05「现在验收优先改成claude-mythos-5-2-，没有才fable」: mythos when the backend offers it,
// fable when it does not, the old #2371 choice when it offers neither; roles without tiers too.
func TestAcceptModelOrderMythosThenFable(t *testing.T) {
	t.Cleanup(func() { SetAcceptModels(nil) })
	var none *modelTiers
	tiers := &modelTiers{chatModel: "light", taskModel: "strong"}
	item := &teamTaskBoardItem{ID: 1}
	both := &offerAgent{offer: []string{"light", "claude-fable-5-2", "claude-mythos-5-2"}}
	if got := none.acceptModel(both, item, "w"); got != "claude-mythos-5-2" {
		t.Fatalf("no tiers, mythos offered: %q", got)
	}
	if got := tiers.acceptModel(both, item, "w"); got != "claude-mythos-5-2" {
		t.Fatalf("tiers, mythos offered: %q", got)
	}
	fable := &offerAgent{offer: []string{"light", "claude-fable-5-2"}}
	if got := none.acceptModel(fable, item, "w"); got != "claude-fable-5-2" {
		t.Fatalf("no mythos: %q", got)
	}
	neither := &offerAgent{offer: []string{"light", "strong"}}
	if got := tiers.acceptModel(neither, item, "w"); got != "strong" {
		t.Fatalf("neither offered, tiers: %q", got)
	}
	if got := none.acceptModel(neither, item, "w"); got != "" {
		t.Fatalf("neither offered, no tiers: %q", got)
	}
	SetAcceptModels([]string{" strong "})
	if got := none.acceptModel(neither, item, "w"); got != "strong" {
		t.Fatalf("configured order: %q", got)
	}
}

// A role without tiers runs the acceptance turn on job.Model and the next chat turn starts on its
// own model again; the stored model selection is not changed.
func TestAcceptTurnNoTiersSwitchesAndRestores(t *testing.T) {
	p := newProgressPlatform()
	p.n = "discord"
	agent := &offerAgent{offer: []string{"light", "claude-mythos-5-2"}}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	const key = "discord:chat1"
	e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")
	err := e.ExecuteTimerJob(&TimerJob{ID: "acc", SessionKey: key, Prompt: "验收", ReportID: "r", Model: "claude-mythos-5-2", ReplyBoard: 46})
	t.Logf("ExecuteTimerJob: %v", err)
	if m := e.turnModelFor(key); m != "" {
		t.Fatalf("turn model left behind: %q", m)
	}
	e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")
	agent.mu.Lock()
	defer agent.mu.Unlock()
	s := agent.started
	if len(s) < 3 || s[len(s)-2] != "claude-mythos-5-2" || s[len(s)-1] == "claude-mythos-5-2" {
		t.Fatalf("session starts = %q, want …, mythos, own model", s)
	}
}
