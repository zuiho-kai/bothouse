package core

import (
	"strings"
	"testing"
	"time"
)

func reassignSupplementWorkspace(t *testing.T, e *Engine, next int) {
	t.Helper()
	if _, err := e.ParkTeamWorkspaceWhy("discord:ws1", "", time.Time{}, "workspace park", false); err != nil {
		t.Fatal(err)
	}
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "new", next); err != nil {
		t.Fatal(err)
	}
}

func TestSecretarySupplementCapacityRedelivery(t *testing.T) {
	for _, tc := range []struct {
		name string
		busy bool
		next int
	}{
		{"unchanged", false, 0},
		{"busy unchanged", true, 0},
		{"reclaimed before capacity error", false, 7},
		{"reassigned while busy", true, 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, agent, ts := taskTimerFixture(t)
			job := ts.store.Get("bg")
			p := e.platforms[0]
			key := job.SessionKey
			msg := Message{Platform: p.Name(), SessionKey: key, UserID: "timer", Content: "held-supplement", timerJobID: job.ID, turnTrigger: TurnTriggerTimer,
				supplement: &supplementBinding{Board: 7, Handoff: job.TaskHandoff}}
			q := &nativeTurnQueue{}
			if tc.next != 0 {
				e.next = q
				if ok, err := reserveNextTurn(e, &msg, p, agent); !ok || err != nil {
					t.Fatalf("reserve: %v", err)
				}
			}
			session := e.sessions.GetOrCreateActive(key)
			if tc.busy {
				if !session.TryLock() {
					t.Fatal("busy before test")
				}
			} else if tc.next != 0 {
				reassignSupplementWorkspace(t, e, tc.next)
			}
			e.deferForCapacity(p, msg, agent, e.sessions, key, "", time.Hour, false)
			e.capacityRecover("test")
			if tc.busy {
				if tc.next != 0 {
					reassignSupplementWorkspace(t, e, tc.next)
				}
				session.UnlockWithoutUpdate()
			}
			if tc.next == 0 {
				if !strings.Contains(inputPrompt(t, agent), msg.Content) {
					t.Error("lost supplement")
				}
				inputDone(agent, "ok")
			} else {
				waitFor(t, "cancellation or delivery", func() bool { return len(q.snapshot()) >= 2 })
				calls := q.snapshot()
				if len(calls) != 2 || calls[1].Status != "cancelled" || calls[1].ID != msg.nextTicket.ID {
					t.Fatalf("stale supplement was not cancelled: %+v", calls)
				}
			}
			inputWait(t, func() bool { return !session.Busy() && len(e.turnJournalStore().List()) == 0 })
			if len(agent.session.prompts) != 0 {
				t.Fatal("unexpected supplement delivery")
			}
		})
	}
}

func TestSecretarySupplementStaleReplayKeepsQueuedMessage(t *testing.T) {
	e, _, ts := taskTimerFixture(t)
	job := ts.store.Get("bg")
	p, key := e.platforms[0], job.SessionKey
	e.ensureInteractiveStateForQueueing(key, p, "rc")
	id := e.journalTurnBegin(&Message{SessionKey: key, Platform: p.Name(), UserID: "timer", Content: "stale-supplement",
		timerJobID: job.ID, turnTrigger: TurnTriggerTimer, supplement: &supplementBinding{Board: 7, Handoff: job.TaskHandoff}}, key, "", nil)
	msg := &Message{SessionKey: key, Platform: p.Name(), UserID: "u1", Content: "ordinary-followup", MessageID: "m1"}
	if e.enqueueForBusySession(p, msg, key, nil) != queueAccepted {
		t.Fatal("message not accepted")
	}
	reassignSupplementWorkspace(t, e, 8)
	restarted, rp := reportFixture(t)
	restarted.dataDir = e.dataDir
	restarted.platformReady = map[Platform]bool{rp: true}
	entry, ok := restarted.turnJournalStore().Get(id)
	if !ok || len(entry.QueuedMessages) != 1 || entry.Supplement == nil {
		t.Fatal("missing shared entry")
	}
	agent := restarted.agent.(*inputTestAgent)
	go restarted.deliverTurnResume(entry)
	got := inputPrompt(t, agent)
	inputDone(agent, "ok")
	if !strings.Contains(got, msg.Content) || strings.Contains(got, "stale-supplement") {
		t.Fatal("replay must deliver only the ordinary message")
	}
	inputWait(t, func() bool { return len(restarted.turnJournalStore().List()) == 0 })
	if !readAnswered(e.dataDir, e.name)[msg.MessageID] || len(agent.session.prompts) != 0 {
		t.Fatal("queue lost its ID or replayed more than once")
	}
}
