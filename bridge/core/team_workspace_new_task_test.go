package core

import (
	"testing"
	"time"
)

func TestFreshForNewTask(t *testing.T) {
	dir := t.TempDir()
	e := &Engine{dataDir: dir}
	const key = "discord:100"
	t1 := time.Now().Add(-time.Hour)
	t2 := t1.Add(30 * time.Minute)
	set := func(hs ...TeamHandoff) {
		t.Helper()
		teamWorkspaceStore.mu.Lock()
		defer teamWorkspaceStore.mu.Unlock()
		st, err := loadTeamWorkspacesLocked(teamWorkspacePath(dir))
		if err != nil {
			t.Fatal(err)
		}
		st.Handoffs = map[string][]TeamHandoff{key: hs}
		if err := saveTeamWorkspacesLocked(teamWorkspacePath(dir), st); err != nil {
			t.Fatal(err)
		}
	}
	a, b := TeamHandoff{Chat: "discord:1", At: t1}, TeamHandoff{Chat: "discord:1", At: t2}
	closed := func(h TeamHandoff) TeamHandoff { h.Closed = time.Now(); return h }
	s := &Session{}
	s.SetAgentSessionID("old", "x")

	set(a)
	if freshForNewTask(e, s, key) || s.GetAgentSessionID() != "old" {
		t.Fatal("first turn of a task must keep the conversation")
	}
	set(a, b) // both in work
	if freshForNewTask(e, s, key) {
		t.Fatal("the earlier task is still in work")
	}
	set(a, closed(b)) // the later one ended first
	if freshForNewTask(e, s, key) || s.GetAgentSessionID() != "old" {
		t.Fatal("the earlier task goes on in the same conversation")
	}
	set(closed(a), b)
	if !freshForNewTask(e, s, key) || s.GetAgentSessionID() != "" {
		t.Fatal("a new task must start a fresh conversation")
	}
	s.SetAgentSessionID("new", "x")
	if freshForNewTask(e, s, key) || s.GetAgentSessionID() != "new" {
		t.Fatal("later turns of the same task must keep it")
	}
	set(closed(a), closed(b))
	if freshForNewTask(e, s, key) {
		t.Fatal("no task in work")
	}

	for _, tc := range []struct {
		name       string
		old, next  int
		chat, from string
		closed     bool
		resume     bool
	}{
		{"same parked task", 46, 46, "chat", "chat", false, true},
		{"different task", 46, 47, "chat", "chat", false, false},
		{"different chat", 46, 46, "chat", "other", false, false},
		{"unknown chat", 46, 46, "", "", false, false},
		{"unnumbered", 0, 0, "chat", "chat", false, false},
		{"already closed", 46, 46, "chat", "chat", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := TeamHandoff{At: t1, Chat: tc.from, Board: tc.old, Parked: t1.Add(time.Minute)}
			if tc.closed {
				old = closed(old)
			}
			next := TeamHandoff{At: t2, Chat: tc.chat, Board: tc.next}
			set(old, next)
			session := &Session{TaskHandoff: teamHandoffID(old)}
			session.SetAgentSessionID("prior", "x")
			reset := freshForNewTask(e, session, key)
			if reset == tc.resume || (session.GetAgentSessionID() == "prior") != tc.resume {
				t.Fatalf("resume=%v, got reset=%v session=%q", tc.resume, reset, session.GetAgentSessionID())
			}
			if session.TaskHandoff != teamHandoffID(next) || !e.staleHandoffEnv(key, teamHandoffID(old)) {
				t.Fatal("the new claim must replace the old CC_HANDOFF")
			}
		})
	}
}
