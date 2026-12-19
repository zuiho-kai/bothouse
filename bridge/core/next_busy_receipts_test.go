package core

import (
	"strings"
	"testing"
)

func TestNextNativeBusyBatchReplay(t *testing.T) {
	for _, tc := range []struct {
		name  string
		batch []string
		want  []string
	}{
		{"replay_first_member", []string{"bravo", "charlie"}, []string{"bravo", "charlie"}},
		{"stale_reply_target", []string{"bravo", "alpha"}, []string{"bravo"}},
		{"stale_first_message", []string{"alpha", "bravo"}, []string{"bravo"}},
		{"duplicate_within_batch", []string{"bravo", "bravo"}, []string{"bravo"}},
		{"all_replayed", []string{"alpha", "alpha"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &stubPlatformEngine{n: "test"}
			as := newCapModeSession("hold:first", "second")
			e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.next = nativeTestQueue(t)
			send := func(id string) {
				e.handlePlatformMessage(p, &Message{SessionKey: "test:c1", ChannelID: "c1", Platform: "test", UserID: "u",
					MessageID: id, Content: "body-" + id, Mentioned: true, Direct: true, ReplyCtx: "ctx"})
			}
			send("alpha")
			waitFor(t, "first sent", func() bool { return as.sends() == 1 })
			for _, id := range tc.batch {
				send(id)
			}
			close(as.release)
			idle := func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() }
			waitFor(t, "batch answered", idle)
			sent := as.sentPrompts()
			if len(tc.want) == 0 {
				if len(sent) != 1 {
					t.Errorf("replayed batch made %d extra calls", len(sent)-1)
				}
				return
			}
			if len(sent) != 2 {
				t.Fatalf("got %d calls, want first turn plus one batch", len(sent))
			}
			if strings.Count(sent[1], "body-") != len(tc.want) {
				t.Fatalf("duplicate input in batch: %s", sent[1])
			}
			for _, id := range tc.want {
				if !strings.Contains(sent[1], "body-"+id) {
					t.Errorf("missing %s from batch", id)
				}
				send(id)
				waitFor(t, "replay released", idle)
			}
			if as.sends() != 2 {
				t.Errorf("replays made %d extra calls", as.sends()-2)
			}
			out, err := e.next.Call(NextRequest{Op: "list", Project: e.name})
			if err != nil || strings.Count(string(out.Rows), `"status":"done"`) != 2 || strings.Contains(string(out.Rows), "body-") {
				t.Fatalf("want two completed private turns: %s (%v)", out.Rows, err)
			}
		})
	}
}

func TestNextNativeGroupBatchDrain(t *testing.T) {
	p := &groupQueueStub{stubPlatformEngine{n: "test"}}
	as := newCapModeSession("first", "batch")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	const key = "test:c1"
	session, state := busySessionWithLiveState(t, e, p, key, as)
	queue := func(user, id string) {
		msg := &Message{SessionKey: key, Platform: p.Name(), UserID: user, MessageID: id, Content: "body-" + id, ReplyCtx: "ctx"}
		if !e.queueMessageForBusySession(p, msg, key) {
			t.Fatal("not queued")
		}
	}
	queue("u1", "alpha")
	e.drainPendingMessages(state, session, e.sessions, key)
	if !session.TryLock() {
		t.Fatal("first turn did not release session")
	}
	queue("u2", "bravo")
	queue("u3", "charlie")
	queue("u1", "alpha")
	e.drainPendingMessages(state, session, e.sessions, key)
	sent := as.sentPrompts()
	if len(sent) != 2 || !strings.Contains(sent[1], "body-bravo") || !strings.Contains(sent[1], "body-charlie") || strings.Contains(sent[1], "body-alpha") {
		t.Fatalf("want two unique senders in one group batch, got %d calls", len(sent))
	}
}

func TestNextNativeBusyBatchCapacityRecovery(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	as := newCapModeSession("hold:first", "cap", "cap", "cap", "cap", "recovered")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	sendRetryTestMessage(e, p, "alpha", "body-alpha")
	waitFor(t, "first sent", func() bool { return as.sends() == 1 })
	sendRetryTestMessage(e, p, "bravo", "body-bravo")
	sendRetryTestMessage(e, p, "charlie", "body-charlie")
	close(as.release)
	idle := func() bool { return !e.sessions.GetOrCreateActive("test:c1").Busy() }
	waitFor(t, "capacity deferral", idle)
	if e.capacityWait() == 0 {
		t.Fatal("batch did not defer")
	}
	e.capacityRecover("test")
	waitFor(t, "recovery", idle)
	prompts := as.sentPrompts()
	last := prompts[len(prompts)-1]
	if !strings.Contains(joined(p), "reply:recovered") || !strings.Contains(last, "body-bravo") || !strings.Contains(last, "body-charlie") {
		t.Fatal("recovered batch did not deliver both messages")
	}
	for _, id := range []string{"bravo", "charlie"} {
		sendRetryTestMessage(e, p, id, "body-"+id)
		waitFor(t, "replay released", idle)
	}
	if as.sends() != len(prompts) {
		t.Fatal("recovered batch member ran again")
	}
}

func TestNextNativeBusyReplayKeepsQueueSlot(t *testing.T) {
	p := &stubPlatformEngine{n: "test"}
	as := newCapModeSession("batch")
	e := NewEngine("role", &resultAgent{session: as}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	e.maxQueuedMessages = 2
	const key = "test:c1"
	session, state := busySessionWithLiveState(t, e, p, key, as)
	queue := func(id string) queueOutcome {
		msg := &Message{SessionKey: key, Platform: p.Name(), UserID: "u", MessageID: id, Content: "body-" + id, Direct: true, ReplyCtx: "ctx"}
		return e.enqueueForBusySession(p, msg, key, nil)
	}
	for i, id := range []string{"bravo", "bravo", "charlie", "bravo"} {
		want := queueAccepted
		if i%2 == 1 {
			want = queueRejected
		}
		if got := queue(id); got != want {
			t.Errorf("queue[%d] = %v, want %v", i, got, want)
		}
	}
	if got := p.getSent(); len(got) != 2 {
		t.Errorf("received %d notices for two messages, want two", len(got))
	}
	e.drainPendingMessages(state, session, e.sessions, key)
	if got := as.sentPrompts(); len(got) != 1 || !strings.Contains(got[0], "body-charlie") || strings.Count(got[0], "body-bravo") != 1 {
		t.Fatal("duplicate displaced a new message")
	}
}
