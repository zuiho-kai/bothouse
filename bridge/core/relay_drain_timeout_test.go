package core

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPlainRelayDrainTimeoutNotifiesDispatcher(t *testing.T) {
	old := relayDrainSafety
	relayDrainSafety = 20 * time.Millisecond
	t.Cleanup(func() { relayDrainSafety = old })

	store := settledTimerStore(t)
	source := NewEngine("source", &stubAgent{}, nil, "", LangEnglish)
	source.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(func() { source.cancel() })

	s := newTeamRelaySession()
	target := NewEngine("target", &controllableAgent{nextSession: s}, nil, "", LangEnglish)
	t.Cleanup(func() { target.cancel() })

	var closed atomic.Bool
	go func() {
		<-s.closed
		closed.Store(true)
	}()

	rm := NewRelayManager(t.TempDir())
	rm.SetTimeout(20 * time.Millisecond)
	rm.RegisterEngine("source", source)
	rm.RegisterEngine("target", target)
	rm.Bind("discord", "room", map[string]string{"source": "Source", "target": "Target"})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := rm.Send(ctx, RelayRequest{
		From:       "source",
		To:         "target",
		SessionKey: "discord:room:user",
		Message:    "do long work",
	})
	if err == nil || !strings.Contains(err.Error(), ErrRelayNoReplyYet.Error()) {
		t.Fatalf("SendRelay err = %v, want %v", err, ErrRelayNoReplyYet)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if closed.Load() && len(store.List()) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !closed.Load() {
		t.Fatal("plain relay session was not closed on drain timeout")
	}
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("dispatcher wake jobs = %d, want 1 (%+v)", len(jobs), jobs)
	}
	job := jobs[0]
	if job.Project != "source" || job.SessionKey != "discord:room:user" || !job.WaitUserQuiet {
		t.Fatalf("unexpected wake job: %+v", job)
	}
	if !strings.Contains(job.Prompt, "已关闭") && !strings.Contains(strings.ToLower(job.Prompt), "closed") {
		t.Fatalf("wake prompt does not mention closed session: %q", job.Prompt)
	}
}

// A result that arrived before the safety limit stays the outcome even when the
// backend's Send never returns: the run is neither failed nor without a result.
func TestPlainRelayDrainTimeoutKeepsReceivedResult(t *testing.T) {
	old := relayDrainSafety
	relayDrainSafety = 50 * time.Millisecond
	t.Cleanup(func() { relayDrainSafety = old })

	e := NewEngine("target", &stubAgent{}, nil, "", LangEnglish)
	t.Cleanup(e.cancel)
	s := newTeamRelaySession()
	s.events <- Event{Type: EventResult, Content: "final answer", Done: true}

	outcome := make(chan teamWorkOutcome, 1)
	type ending struct {
		response string
		err      error
	}
	ended := make(chan ending, 1)
	go e.drainRelaySession(quotaScope{}, context.Background(), nil, s, &Session{}, NewSessionManager(""), "stub", "relay:k", "relay:k",
		func(o teamWorkOutcome) { outcome <- o }, s.Events(), make(chan error), false, "", []string{"progress note"}, nil, nil,
		[]func(string, error){func(response string, err error) { ended <- ending{response, err} }})

	select {
	case got := <-ended:
		if got.err != nil || got.response != "final answer" {
			t.Fatalf("completion = %q, %v; want the received result without an error", got.response, got.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("drain did not end at the safety limit")
	}
	if o := <-outcome; o != teamWorkCompleted {
		t.Fatalf("outcome = %q, want %q", o, teamWorkCompleted)
	}
}
