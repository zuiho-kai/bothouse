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
