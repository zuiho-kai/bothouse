package core

import (
	"context"
	"testing"
	"time"
)

// #2371: the acceptor's chat runs the light tier; its acceptance wake carries the strong model.
func TestAcceptWakeCarriesStrongModel(t *testing.T) {
	e, p, store, item := heldFixture(t)
	e.SetModelTiers("light", "strong", "", "", 10)
	holdForTest(t, e, p, item, "")
	jobs := store.List()
	if len(jobs) != 1 || jobs[0].ReportID == "" {
		t.Fatalf("lead wakes = %+v", jobs)
	}
	if jobs[0].Model != "strong" {
		t.Fatalf("acceptance wake model = %q, want strong", jobs[0].Model)
	}
	if jobs[0].SessionMode != "new_per_run" {
		t.Fatalf("acceptance wake session mode = %q, want new_per_run", jobs[0].SessionMode)
	}
}

func TestAcceptWakeKeepsUserThreadAndModel(t *testing.T) {
	source, parent, store, item := heldFixture(t)
	source.SetModelTiers("light", "strong", "", "", 10)
	holdForTest(t, source, parent, item, "")
	job := store.List()[0]
	p := newProgressPlatform()
	p.n = "discord"
	agent := &acceptModelAgent{}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.SetSessionModels(map[string]string{job.SessionKey: "light"})
	chat := e.sessions.GetOrCreateActive(job.SessionKey)
	chat.SetAgentSessionID("user-thread", agent.Name())
	chat.AddHistory("user", "用户聊天")
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatal(err)
	}
	if e.sessions.GetOrCreateActive(job.SessionKey) != chat || chat.GetAgentSessionID() != "user-thread" ||
		chat.HistoryLen() != 1 || e.sessionModelFor(job.SessionKey) != "light" {
		t.Fatal("acceptance changed the user's active session, history or model")
	}
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.started) != 1 || agent.started[0] != "strong" {
		t.Fatalf("review session starts = %q", agent.started)
	}
}

// Without model tiers the wake carries no model and nothing changes.
func TestAcceptWakeNoTiersNoModel(t *testing.T) {
	e, p, store, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	if jobs := store.List(); len(jobs) != 1 || jobs[0].Model != "" {
		t.Fatalf("lead wakes = %+v", jobs)
	}
}

// The review model of the item's tier is used when the backend offers it and it is not the
// worker's; the task tier otherwise.
func TestAcceptModelNotTheWorker(t *testing.T) {
	e := NewEngine("orange", &stubModelModeAgent{model: "gpt-4.1-mini"}, nil, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop(); SetTeamReviewModels("", "") })
	e.SetModelTiers("gpt-4.1-mini", "strong", "", "", 10)
	item := &teamTaskBoardItem{ID: 1}
	if got := e.tiers.acceptModel(e.agent, item, "w"); got != "strong" {
		t.Fatalf("no review model: %q", got)
	}
	SetTeamReviewModels("gpt-4.1", "")
	if got := e.tiers.acceptModel(e.agent, item, "w"); got != "gpt-4.1" {
		t.Fatalf("review model offered: %q", got)
	}
	if got := e.tiers.acceptModel(e.agent, item, "gpt-4.1"); got != "strong" {
		t.Fatalf("review model is the worker's: %q", got)
	}
	SetTeamReviewModels("not-offered", "")
	if got := e.tiers.acceptModel(e.agent, item, "w"); got != "strong" {
		t.Fatalf("review model not offered: %q", got)
	}
}

// The idle chat session moves off the light model before the acceptance turn and stays on the
// task tier for the follow-up; a hand-picked model is left alone.
func TestApplyAcceptModelSwitchesChat(t *testing.T) {
	agent := &stubModelModeAgent{model: "light"}
	e := NewEngine("orange", agent, nil, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.SetModelTiers("light", "strong", "", "high", 10)
	const key = "discord:chat1"
	if _, err := e.updateSessionModelState(key, sessionModelSelection{Model: "light", Tier: tierChat}, false, nil); err != nil {
		t.Fatal(err)
	}
	job := &TimerJob{ID: "j", ReportID: "r", Model: "strong"}
	if !acceptNeedsSwitch(e, job, key, agent) {
		t.Fatal("light chat session not flagged for a switch")
	}
	applyAcceptModel(e, job, key, key, agent, e.sessions)
	if got := e.sessionModelFor(key); got != "strong" {
		t.Fatalf("session model after acceptance switch = %q", got)
	}
	if got := e.sessionEffortFor(key, agent); got != "high" {
		t.Fatalf("task effort = %q", got)
	}
	if acceptNeedsSwitch(e, job, key, agent) {
		t.Fatal("still flagged after the switch")
	}
	if got := e.tiers.pick(key, tierChat, time.Now()); got != tierTask {
		t.Fatalf("follow-up chat tier = %q, want sticky task", got)
	}
	// a hand pick wins
	if _, err := e.updateSessionModelState(key, sessionModelSelection{Model: "light"}, false, nil); err != nil {
		t.Fatal(err)
	}
	e.tiers.setManual(key, time.Hour)
	if acceptNeedsSwitch(e, job, key, agent) {
		t.Fatal("hand-picked model flagged for a switch")
	}
	applyAcceptModel(e, job, key, key, agent, e.sessions)
	if got := e.sessionModelFor(key); got != "light" {
		t.Fatalf("hand pick overridden: %q", got)
	}
}

type acceptModelAgent struct {
	sessionModelRecordingAgent
}

func (a *acceptModelAgent) StartSession(ctx context.Context, id string) (AgentSession, error) {
	_, _ = a.sessionModelRecordingAgent.StartSession(ctx, id)
	return newToolResultSession("ok"), nil
}

func (a *acceptModelAgent) SetModel(string)  {}
func (a *acceptModelAgent) GetModel() string { return "light" }
func (a *acceptModelAgent) AvailableModels(context.Context) []ModelOption {
	return []ModelOption{{Name: "light"}, {Name: "strong"}}
}

// The acceptance wake, run the way the scheduler runs it, starts the chat session's agent on the
// strong model although the chat had been on the light one.
func TestAcceptWakeTurnStartsOnStrongModel(t *testing.T) {
	p := newProgressPlatform()
	p.n = "discord"
	agent := &acceptModelAgent{}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.SetModelTiers("light", "strong", "", "", 10)
	const key = "discord:chat1"
	if _, err := e.updateSessionModelState(key, sessionModelSelection{Model: "light", Tier: tierChat}, false, nil); err != nil {
		t.Fatal(err)
	}
	// the chat turn before: light
	e.getOrCreateInteractiveStateWith(key, p, "ctx", e.sessions.GetOrCreateActive(key), e.sessions, nil, "")
	err := e.ExecuteTimerJob(&TimerJob{ID: "acc", SessionKey: key, Prompt: "验收", ReportID: "r", Model: "strong", ReplyBoard: 46})
	t.Logf("ExecuteTimerJob: %v", err)
	agent.mu.Lock()
	defer agent.mu.Unlock()
	if len(agent.started) < 2 || agent.started[0] != "light" || agent.started[len(agent.started)-1] != "strong" {
		t.Fatalf("session starts = %q, want light then strong", agent.started)
	}
}
