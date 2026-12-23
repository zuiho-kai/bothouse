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

// With [team_review] accept_models unset or blank, acceptModel does not force specific vendor
// models and falls back to existing tier/review logic. Explicit accept_models still takes priority
// in order for both tiered and untiered roles.
func TestAcceptModelOrder(t *testing.T) {
	SetAcceptModels(nil)
	t.Cleanup(func() { SetAcceptModels(nil) })
	var none *modelTiers
	tiers := &modelTiers{chatModel: "light", taskModel: "strong"}
	item := &teamTaskBoardItem{ID: 1}
	both := &offerAgent{offer: []string{"light", "claude-fable-5-2", "claude-mythos-5-2", "strong"}}
	if got := none.acceptModel(both, item, "w"); got != "" {
		t.Fatalf("unset accept_models, no tiers: got %q, want empty", got)
	}
	if got := tiers.acceptModel(both, item, "w"); got != "strong" {
		t.Fatalf("unset accept_models, tiers: got %q, want strong", got)
	}
	fable := &offerAgent{offer: []string{"light", "claude-fable-5-2"}}
	if got := none.acceptModel(fable, item, "w"); got != "" {
		t.Fatalf("unset accept_models, fable offered, no tiers: got %q, want empty", got)
	}
	neither := &offerAgent{offer: []string{"light", "strong"}}
	if got := tiers.acceptModel(neither, item, "w"); got != "strong" {
		t.Fatalf("neither offered, tiers: got %q, want strong", got)
	}
	if got := none.acceptModel(neither, item, "w"); got != "" {
		t.Fatalf("neither offered, no tiers: got %q, want empty", got)
	}
	SetAcceptModels([]string{" custom-first ", "custom-second"})
	customBoth := &offerAgent{offer: []string{"light", "strong", "custom-second", "custom-first"}}
	if got := none.acceptModel(customBoth, item, "w"); got != "custom-first" {
		t.Fatalf("configured order, first offered: got %q, want custom-first", got)
	}
	customSecond := &offerAgent{offer: []string{"light", "strong", "custom-second"}}
	if got := tiers.acceptModel(customSecond, item, "w"); got != "custom-second" {
		t.Fatalf("configured order, second offered: got %q, want custom-second", got)
	}
	if got := tiers.acceptModel(neither, item, "w"); got != "strong" {
		t.Fatalf("configured order, none offered, tiers: got %q, want strong", got)
	}
	if got := none.acceptModel(neither, item, "w"); got != "" {
		t.Fatalf("configured order, none offered, no tiers: got %q, want empty", got)
	}
	SetAcceptModels([]string{"   "})
	if got := none.acceptModel(both, item, "w"); got != "" {
		t.Fatalf("blank accept_models, no tiers: got %q, want empty", got)
	}
	if got := tiers.acceptModel(both, item, "w"); got != "strong" {
		t.Fatalf("blank accept_models, tiers: got %q, want strong", got)
	}
}

// independentGoalModel skips the worker's model and does not force unconfigured vendor models when
// [team_review] accept_models is unset; explicit accept_models still takes priority when offered.
func TestIndependentGoalModelAcceptOrder(t *testing.T) {
	SetAcceptModels(nil)
	t.Cleanup(func() { SetAcceptModels(nil) })
	p := newProgressPlatform()
	p.n = "discord"
	agent := &offerAgent{offer: []string{"worker", "claude-mythos-5-2", "claude-fable-5-2", "judge", "custom-review"}}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	SetDispatchTiers(e, "worker", "judge", "", "worker")
	job := &TimerJob{SessionKey: "discord:chat1"}
	if got := independentGoalModel(e, job, "worker"); got != "judge" {
		t.Fatalf("unset accept_models: got %q, want judge", got)
	}
	SetAcceptModels([]string{" custom-review "})
	if got := independentGoalModel(e, job, "worker"); got != "custom-review" {
		t.Fatalf("configured accept_models: got %q, want custom-review", got)
	}
	if got := independentGoalModel(e, job, "custom-review"); got != "worker" {
		t.Fatalf("configured accept_models matches worker: got %q, want worker", got)
	}
}

// A role without tiers runs the acceptance turn on job.Model and the next chat turn starts on its
// own model again; the stored model selection is not changed.
func TestAcceptTurnNoTiersSwitchesAndRestores(t *testing.T) {
	p := newProgressPlatform()
	p.n = "discord"
	agent := &offerAgent{offer: []string{"light", "review-model"}}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	const key = "discord:chat1"
	e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")
	err := e.ExecuteTimerJob(&TimerJob{ID: "acc", SessionKey: key, Prompt: "验收", ReportID: "r", Model: "review-model", ReplyBoard: 46})
	t.Logf("ExecuteTimerJob: %v", err)
	if m := e.turnModelFor(key); m != "" {
		t.Fatalf("turn model left behind: %q", m)
	}
	e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")
	agent.mu.Lock()
	defer agent.mu.Unlock()
	s := agent.started
	if len(s) < 3 || s[len(s)-2] != "review-model" || s[len(s)-1] == "review-model" {
		t.Fatalf("session starts = %q, want …, review-model, own model", s)
	}
}
