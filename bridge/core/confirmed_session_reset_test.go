package core

import (
	"testing"
	"time"
)

func TestConfirmedSessionReset(t *testing.T) {
	for _, scenario := range []string{"normal", "switch", "switch-back"} {
		t.Run(scenario, func(t *testing.T) {
			const key = "bridge:web-admin:harbor"
			e := newTestEngine()
			sm := e.sessions
			first := sm.GetOrCreateActive(key)
			first.AddHistory("assistant", "first")
			other := sm.NewSession(key, "other")
			other.AddHistory("assistant", "other")
			if _, err := sm.SwitchSession(key, first.ID); err != nil {
				t.Fatal(err)
			}
			original := sm.resetTarget(key)
			worker := newBlockingCloseSession("test")
			e.interactiveStates[key] = &interactiveState{agentSession: worker}
			run := func() bool {
				return e.confirmedNewSession(&confirmedSessionReset{target: original, manager: sm, result: func(string, bool) {}}, sm, key, key, "", "test")
			}
			done := make(chan bool, 1)
			go func() { done <- run() }()
			select {
			case <-worker.closeStarted:
			case <-time.After(3 * time.Second):
				t.Fatal("did not reach Close")
			}
			if run() {
				t.Fatal("duplicate accepted during cleanup")
			}
			if scenario != "normal" {
				if _, err := sm.SwitchSession(key, other.ID); err != nil {
					t.Fatal(err)
				}
				if scenario == "switch-back" {
					if _, err := sm.SwitchSession(key, first.ID); err != nil {
						t.Fatal(err)
					}
				}
			}
			close(worker.releaseClose)
			select {
			case ok := <-done:
				if ok != (scenario == "normal") {
					t.Fatalf("reset result %v", ok)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("reset did not finish")
			}
			if run() {
				t.Fatal("replayed confirmation accepted")
			}
			if len(other.GetHistory(0)) != 1 {
				t.Fatal("cleared a different conversation")
			}
			count := len(sm.ListSessions(key))
			if scenario == "normal" {
				if count != 3 || len(first.GetHistory(0)) != 0 {
					t.Fatal("expected exactly one fresh session and cleared original")
				}
			} else {
				if count != 2 || len(first.GetHistory(0)) != 1 {
					t.Fatal("stale reset changed persisted conversations")
				}
			}
		})
	}
}

func TestConfirmedSessionResetEmptyAndRestart(t *testing.T) {
	const key = "bridge:web-admin:harbor"
	e := newTestEngine()
	sm := e.sessions
	before := sm.resetTarget(key)
	if before.SessionID != "" || before.Revision == "" {
		t.Fatal("need an explicit unbound confirmation")
	}
	other := NewSessionManager("")
	if other.resetTarget(key) == before {
		t.Fatal("confirmation survived manager replacement")
	}
	req := &confirmedSessionReset{target: before, manager: sm, result: func(string, bool) {}}
	if !e.confirmedNewSession(req, sm, key, key, "", "test") || len(sm.ListSessions(key)) != 2 {
		t.Fatal("first reset must preserve default-session semantics")
	}
	if e.confirmedNewSession(req, sm, key, key, "", "test") {
		t.Fatal("unbound confirmation reused")
	}
}
