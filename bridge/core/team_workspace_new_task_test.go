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
}
