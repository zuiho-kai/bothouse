package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// storedOwnerOf returns the user key whose records in the store file carry agentID. Readers outside
// the bridge attribute agent transcripts to chats this way.
func storedOwnerOf(t *testing.T, path, agentID string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snap sessionSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	for key, ids := range snap.UserSessions {
		for _, id := range ids {
			if s := snap.Sessions[id]; s != nil && (s.AgentSessionID == agentID || slices.Contains(s.PastAgentSessionIDs, agentID)) {
				return key
			}
		}
	}
	return ""
}

func TestNewSessionKeepsPastAgentIDsWithTheirChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	sm := NewSessionManager(path)
	const key = "discord:owner"
	sm.GetOrCreateActive(key).SetAgentSessionID("agent-1", "codex")
	for _, next := range []string{"agent-2", "agent-3"} {
		sm.mu.Lock()
		fresh, _ := sm.finishNewSessionLocked(nil, key, "", "")
		sm.mu.Unlock()
		fresh.SetAgentSessionID(next, "codex")
	}
	sm.Save()
	for _, id := range []string{"agent-1", "agent-2", "agent-3"} {
		if got := storedOwnerOf(t, path, id); got != key {
			t.Errorf("owner of %s = %q, want %q", id, got, key)
		}
	}
	if n := len(sm.ListSessions(key)); n != 1 {
		t.Errorf("sessions kept = %d, want 1", n)
	}
}

func TestCancelKeepsPastAgentIDsWithTheirChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, path, LangEnglish)
	defer e.Stop()
	const key = "test:owner"
	e.sessions.GetOrCreateActive(key).SetAgentSessionID("agent-1", "codex")
	e.cmdCancel(p, &Message{SessionKey: key, Platform: "test", ReplyCtx: "ctx"})
	if got := storedOwnerOf(t, path, "agent-1"); got != key {
		t.Errorf("owner of agent-1 = %q, want %q", got, key)
	}
}

func TestPruneStaleSessionsKeepsPastAgentIDsWithTheirChat(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.json")
	sm := NewSessionManager(path)
	const key = "discord:owner"
	past := sm.NewSession(key, "old")
	past.SetAgentSessionID("past-1", "codex")
	past.SetAgentSessionID("", "")
	side := sm.NewSideSession(key, "timer-old")
	side.SetAgentSessionID("side-1", "codex")
	sm.NewSession(key, "current").SetAgentSessionID("live-1", "codex")
	sm.PruneStaleSessions(StalePruneOptions{Now: time.Now().Add(8 * 24 * time.Hour), MaxSideAge: 7 * 24 * time.Hour})
	if n := len(sm.ListSessions(key)); n != 1 {
		t.Fatalf("sessions kept = %d, want 1", n)
	}
	for _, id := range []string{"past-1", "side-1", "live-1"} {
		if got := storedOwnerOf(t, path, id); got != key {
			t.Errorf("owner of %s = %q, want %q", id, got, key)
		}
	}
}

func TestMergeUserFromKeepsSide(t *testing.T) {
	dir := t.TempDir()
	const key = "discord:1"
	retiring := NewSessionManager(filepath.Join(dir, "retiring.json"))
	side := retiring.NewSideSession(key, "custom-job")
	side.SetAgentSessionID("side-1", "codex")
	retiring.Save()

	sm := NewSessionManager(filepath.Join(dir, "sessions.json"))
	if n := sm.mergeUserFrom(retiring.StorePath(), key); n != 1 {
		t.Fatalf("merged %d sessions, want 1", n)
	}
	if got := sm.FindByID(side.ID); got == nil || !got.Side {
		t.Fatalf("Side lost when taking over a retiring process's session: %+v", got)
	}
}
