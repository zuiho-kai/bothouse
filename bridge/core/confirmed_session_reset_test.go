package core

import (
	"testing"
	"time"
)

func TestConfirmedSessionReset(t *testing.T) {
	for _, scenario := range []string{"normal", "switch", "switch-back"} {
		t.Run(scenario, func(t *testing.T) {
			const key = "bridge:web-admin:harbor"
			_, server, e := testManagementServer(t, "test-token")
			sm := e.sessions
			first := sm.GetOrCreateActive(key)
			first.AddHistory("assistant", "first")
			other := sm.NewSession(key, "other")
			other.AddHistory("assistant", "other")
			switchTo := func(id string) {
				t.Helper()
				r := mgmtPost(t, server.URL+"/api/v1/projects/test-project/sessions/switch", "test-token",
					map[string]string{"session_key": key, "session_id": id})
				if !r.OK {
					t.Fatal(r.Error)
				}
			}
			switchTo(first.ID)
			original := sm.resetTarget(key)
			worker := newBlockingCloseSession("test")
			e.interactiveStates[key] = &interactiveState{agentSession: worker}
			run := func() bool {
				var received, ok bool
				request := &confirmedSessionReset{target: original, manager: sm, result: func(_ string, success bool) { received, ok = true, success }}
				e.handleMessage(&stubPlatformEngine{n: "test"}, &Message{SessionKey: key, UserID: "web-admin", Content: "/new", ReplyCtx: &bridgeReplyCtx{confirmedReset: request}})
				if !received {
					t.Error("no reset result from command dispatch")
				}
				return ok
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
				switchTo(other.ID)
				if scenario == "switch-back" {
					switchTo(first.ID)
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
				active := sm.ActiveSessionID(key)
				if count != 2 || active == first.ID || active == other.ID || sm.FindByID(first.ID) != nil || len(first.GetHistory(0)) != 0 {
					t.Fatal("expected exactly one fresh session in place of the cleared original")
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
	if !req.apply(e, sm, key, key, "", "test") || len(sm.ListSessions(key)) != 1 {
		t.Fatal("first reset must open exactly one session")
	}
	if req.apply(e, sm, key, key, "", "test") {
		t.Fatal("unbound confirmation reused")
	}
}
