package core

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// acceptFallbackAgent answers each session start with the next scripted outcome:
// "quota" (a quota-exhausted result), "fail" (a backend call error) or "ok".
type acceptFallbackAgent struct {
	acceptModelAgent
	mu     sync.Mutex
	script []string
	sends  int
}

func (a *acceptFallbackAgent) AvailableModels(context.Context) []ModelOption {
	return []ModelOption{
		{Name: "light"},
		{Name: "claude-mythos-5-2"},
		{Name: "claude-fable-5-2"},
	}
}

func (a *acceptFallbackAgent) StartSession(_ context.Context, _ string) (AgentSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.started = append(a.started, a.current)
	outcome := "ok"
	if len(a.script) > 0 {
		outcome, a.script = a.script[0], a.script[1:]
	}
	return &acceptFallbackSession{events: make(chan Event, 4), outcome: outcome, capLeft: 3, id: fmt.Sprintf("s%d", len(a.started))}, nil
}

type acceptFallbackSession struct {
	events  chan Event
	outcome string
	capLeft int
	id      string
}

func (s *acceptFallbackSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	out := s.outcome
	if out == "cap3" {
		if s.capLeft > 0 {
			s.capLeft--
			out = "cap"
		} else {
			out = "ok"
		}
	}
	switch out {
	case "cap":
		s.events <- Event{Type: EventError, Error: errors.New("Selected model is at capacity. Please try a different model.")}
	case "quota":
		s.events <- Event{Type: EventResult, Content: "You've hit your session limit · resets 10pm (Asia/Tokyo)", Done: true,
			Metadata: WithQuotaExhausted(nil, "10pm (Asia/Tokyo)")}
	case "fail":
		s.events <- Event{Type: EventError, Error: &BackendUnavailableError{
			Provider: "Claude", Kind: BackendErrorInternal, Detail: "upstream connection failed", UsedPercent: -1,
		}}
	default:
		s.events <- Event{Type: EventResult, Content: "放行", Done: true}
	}
	return nil
}

func (s *acceptFallbackSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *acceptFallbackSession) Events() <-chan Event                             { return s.events }
func (s *acceptFallbackSession) CurrentSessionID() string                         { return s.id }
func (s *acceptFallbackSession) Alive() bool                                      { return true }
func (s *acceptFallbackSession) Close() error                                     { return nil }

func acceptFallbackFixture(t *testing.T, script ...string) (*Engine, *acceptFallbackAgent, *TimerScheduler, *TimerJob) {
	t.Helper()
	p := newProgressPlatform()
	p.n = "discord"
	agent := &acceptFallbackAgent{script: script}
	e := NewEngine("orange", agent, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	e.SetTimerScheduler(ts)
	t.Cleanup(ts.Stop)
	job := &TimerJob{
		ID: "acc1", Project: "orange", SessionKey: "discord:chat1",
		ScheduledAt: time.Now().Add(time.Hour), CreatedAt: time.Now(),
		Prompt: "验收这份交回", ReportID: "report-key", Model: "claude-mythos-5-2", ReplyBoard: 46,
	}
	if err := ts.AddJob(job); err != nil {
		t.Fatal(err)
	}
	return e, agent, ts, job
}

// nextPending returns the single pending job other than the original wake.
func nextPending(t *testing.T, store *TimerStore, original string) *TimerJob {
	t.Helper()
	var out []*TimerJob
	for _, j := range store.ListPending() {
		if j.ID != original {
			out = append(out, j)
		}
	}
	if len(out) != 1 {
		t.Fatalf("pending next-model wakes = %d, want 1", len(out))
	}
	return out[0]
}

func startedModels(a *acceptFallbackAgent) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.started...)
}

// User 12-05「现在验收优先改成claude-mythos-5-2-，没有才fable」: a mythos quota that is used up
// moves this acceptance to fable instead of ending it, and the fable turn completes.
func TestAcceptQuotaFallsBackToFable(t *testing.T) {
	e, agent, ts, job := acceptFallbackFixture(t, "quota", "ok")
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatalf("mythos acceptance: %v", err)
	}
	if got := startedModels(agent); len(got) != 1 || got[0] != "claude-mythos-5-2" {
		t.Fatalf("mythos turn started %q", got)
	}
	ts.Store().MarkFired(job.ID, nil)
	retry := nextPending(t, ts.Store(), job.ID)
	if retry.Model != "claude-fable-5-2" || retry.ReportID != job.ReportID || retry.SessionKey != job.SessionKey {
		t.Fatalf("next wake = %+v", retry)
	}
	if len(retry.acceptTried) != 1 || retry.acceptTried[0] != "claude-mythos-5-2" {
		t.Fatalf("tried models = %q", retry.acceptTried)
	}
	if err := e.ExecuteTimerJob(retry); err != nil {
		t.Fatalf("fable acceptance: %v", err)
	}
	if got := startedModels(agent); len(got) != 2 || got[1] != "claude-fable-5-2" {
		t.Fatalf("acceptance turns started %q, want mythos then fable", got)
	}
	ts.Store().MarkFired(retry.ID, nil)
	if got := ts.Store().ListPending(); len(got) != 1 { // only the original, now marked fired
		for _, j := range got {
			if j.ID == retry.ID {
				t.Fatalf("fable completion queued another wake: %+v", j)
			}
		}
	}
}

// A model call that fails (not a quota) also moves the acceptance to the next model.
func TestAcceptCallFailureFallsBackToFable(t *testing.T) {
	e, agent, ts, job := acceptFallbackFixture(t, "fail", "ok")
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatalf("mythos acceptance: %v", err)
	}
	ts.Store().MarkFired(job.ID, nil)
	retry := nextPending(t, ts.Store(), job.ID)
	if retry.Model != "claude-fable-5-2" {
		t.Fatalf("next wake model = %q", retry.Model)
	}
	if err := e.ExecuteTimerJob(retry); err != nil {
		t.Fatalf("fable acceptance: %v", err)
	}
	if got := startedModels(agent); len(got) != 2 || got[1] != "claude-fable-5-2" {
		t.Fatalf("acceptance turns started %q, want mythos then fable", got)
	}
}

// A call that only fails as "at capacity" also moves the acceptance to the next model, without
// putting the whole role into a capacity cooldown.
func TestAcceptCapacityFailureFallsBack(t *testing.T) {
	old := rateLimitBackoffBase
	rateLimitBackoffBase = 20 * time.Millisecond
	t.Cleanup(func() { rateLimitBackoffBase = old })
	e, agent, ts, job := acceptFallbackFixture(t, "cap3")
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatalf("mythos acceptance: %v", err)
	}
	ts.Store().MarkFired(job.ID, nil)
	retry := nextPending(t, ts.Store(), job.ID)
	if retry.Model != "claude-fable-5-2" {
		t.Fatalf("next wake model = %q", retry.Model)
	}
	if wait := e.capacityWait(); wait > 0 {
		t.Fatalf("acceptance fallback started a capacity cooldown: %s", wait)
	}
	if err := e.ExecuteTimerJob(retry); err != nil {
		t.Fatalf("fable acceptance: %v", err)
	}
	if got := startedModels(agent); len(got) != 2 || got[1] != "claude-fable-5-2" {
		t.Fatalf("acceptance turns started %q, want mythos then fable", got)
	}
}

// Both accept models failing ends the fallback: no third wake.
func TestAcceptFallbackStopsAfterTheOrder(t *testing.T) {
	e, agent, ts, job := acceptFallbackFixture(t, "fail", "fail")
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatalf("mythos acceptance: %v", err)
	}
	ts.Store().MarkFired(job.ID, nil)
	retry := nextPending(t, ts.Store(), job.ID)
	if err := e.ExecuteTimerJob(retry); err != nil {
		t.Fatalf("fable acceptance: %v", err)
	}
	ts.Store().MarkFired(retry.ID, nil)
	if got := ts.Store().ListPending(); len(got) != 0 {
		t.Fatalf("fallback queued past the order: %+v", got)
	}
	if got := startedModels(agent); len(got) != 2 || got[1] != "claude-fable-5-2" {
		t.Fatalf("acceptance turns started %q", got)
	}
}
