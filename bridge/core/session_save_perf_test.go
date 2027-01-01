package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func buildRealisticSessionManager(tb testing.TB, storePath string, total int) *SessionManager {
	tb.Helper()
	sm := NewSessionManager(storePath)
	baseTime := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	const channels = 640
	for i := 0; i < total; i++ {
		key := fmt.Sprintf("discord:1563964848%09d", i%channels)
		id := sm.nextID()
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		s := &Session{
			ID:        id,
			CreatedAt: ts,
			UpdatedAt: ts,
			histSaved: 0,
		}
		switch {
		case i < channels:
			s.Name = "default"
			sm.activeSession[key] = id
		case i%10 == 0:
			s.Name = fmt.Sprintf("timer-goal-review-%d", i)
			s.Side = true
			s.AgentSessionID = fmt.Sprintf("agent-side-%d", i)
			s.AgentType = "antigravity"
			s.LastModel = "gemini-3-flash"
		case i%4 == 0:
			s.PastAgentSessionIDs = []string{fmt.Sprintf("past-%d-a", i), fmt.Sprintf("past-%d-b", i)}
			s.LastSeenMsgID = fmt.Sprintf("1588000000%09d", i)
		case i%6 == 0:
			s.AgentSessionID = fmt.Sprintf("agent-%d", i)
			s.AgentType = "antigravity"
			s.LastModel = "gemini-3-pro"
			s.ContextWindow = 200000
			s.ContextWindowOf = s.AgentSessionID
			s.LastSeenMsgID = fmt.Sprintf("1588100000%09d", i)
			s.TurnCtx = &TurnCtxSent{
				Epoch:         fmt.Sprintf("ep-%d", i),
				Continued:     true,
				LeadHandoff:   "handoff-record",
				LeadHandoffAt: ts,
				Once:          map[string]string{"rules": "v1", "memory": "v2"},
				ContextTokens: 45000,
				ReplyTasks:    []string{"task-1"},
			}
		default:
			if i%2 == 0 {
				s.LastSeenMsgID = fmt.Sprintf("1588200000%09d", i)
			}
		}
		sm.sessions[id] = s
		sm.userSessions[key] = append(sm.userSessions[key], id)
	}
	sm.Save()
	return sm
}

func TestSessionManagerSaveCompactAndRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	side := sm.NewSideSession("discord:100", "timer-check")
	side.mu.Lock()
	side.CreatedAt = now
	side.UpdatedAt = now
	side.AgentSessionID = "agent-side-1"
	side.AgentType = "antigravity"
	side.PastAgentSessionIDs = []string{"agent-side-0"}
	side.LastModel = "model-a"
	side.ActiveProvider = "prov-a"
	side.LastSeenMsgID = "msg-42"
	side.PendingOutbound = []ChannelHistoryMessage{{ID: "out-1", Author: "bot", Content: "hi"}}
	side.HandoffFrom = "prev-agent"
	side.HandoffReason = "rotation"
	side.ContextWindow = 1000000
	side.ContextWindowOf = "agent-side-1"
	side.TaskHandoff = "handoff-99"
	side.TurnCtx = &TurnCtxSent{
		Epoch:         "epoch-1",
		Continued:     true,
		LeadHandoff:   "lead-rec",
		LeadHandoffAt: now,
		Once:          map[string]string{"k1": "v1"},
		ContextTokens: 12345,
		ReplyTasks:    []string{"r1", "r2"},
	}
	side.mu.Unlock()
	sm.Save()

	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if bytes.Contains(raw, []byte("\n  ")) {
		t.Fatalf("expected compact JSON without indentation, got %d bytes starting with:\n%.200s", len(raw), raw)
	}
	if bytes.Contains(raw, []byte(`"last_user_activity"`)) {
		t.Fatalf("expected zero last_user_activity to be omitted from compact snapshot: %s", raw)
	}

	reloaded := NewSessionManager(path)
	got := reloaded.FindByID(side.ID)
	if got == nil {
		t.Fatalf("side session %s missing after reload", side.ID)
	}
	if !got.Side {
		t.Fatalf("Side flag lost after save+reload")
	}
	if got.AgentSessionID != "agent-side-1" || got.AgentType != "antigravity" || got.LastModel != "model-a" ||
		got.ActiveProvider != "prov-a" || got.LastSeenMsgID != "msg-42" ||
		got.HandoffFrom != "prev-agent" || got.HandoffReason != "rotation" ||
		got.ContextWindow != 1000000 || got.ContextWindowOf != "agent-side-1" ||
		got.TaskHandoff != "handoff-99" || len(got.PastAgentSessionIDs) != 1 ||
		len(got.PendingOutbound) != 1 || got.TurnCtx == nil || got.TurnCtx.Epoch != "epoch-1" ||
		got.TurnCtx.Once["k1"] != "v1" || got.TurnCtx.ContextTokens != 12345 ||
		len(got.TurnCtx.ReplyTasks) != 2 {
		t.Fatalf("round-trip mismatch: %+v turnCtx=%+v", got, got.TurnCtx)
	}
	var check map[string]any
	if err := json.Unmarshal(raw, &check); err != nil {
		t.Fatalf("saved JSON invalid: %v", err)
	}
}

func TestFinishNewSessionLocked_DropsSupersededEmptySessions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	key := "discord:channel-1"

	// When no active session exists yet, no phantom "default" shell should be left behind.
	sm.mu.Lock()
	first, _ := sm.finishNewSessionLocked(nil, key, "", "")
	sm.mu.Unlock()
	if got := sm.ListSessions(key); len(got) != 1 || got[0].ID != first.ID {
		t.Fatalf("after first finishNewSessionLocked on empty key: got %d sessions, want 1 (%s)", len(got), first.ID)
	}

	// Simulate several /new cycles with agent session IDs.
	first.SetAgentSessionID("agent-1", "codex")
	sm.mu.Lock()
	second, _ := sm.finishNewSessionLocked(nil, key, "", "")
	sm.mu.Unlock()
	second.SetAgentSessionID("agent-2", "codex")
	sm.mu.Lock()
	third, _ := sm.finishNewSessionLocked(nil, key, "", "")
	sm.mu.Unlock()
	third.SetAgentSessionID("agent-3", "codex")
	sm.Save()

	if got := sm.ListSessions(key); len(got) != 1 || got[0].ID != third.ID {
		t.Fatalf("after 3 /new cycles: got %d sessions, want 1 active session (%s)", len(got), third.ID)
	}
	known := sm.KnownAgentSessionIDs()
	for _, want := range []string{"agent-1", "agent-2", "agent-3"} {
		if _, ok := known[want]; !ok {
			t.Fatalf("KnownAgentSessionIDs missing %q after pruning superseded session; known=%v", want, known)
		}
	}
	// Must survive reload.
	reloaded := NewSessionManager(path)
	known2 := reloaded.KnownAgentSessionIDs()
	for _, want := range []string{"agent-1", "agent-2", "agent-3"} {
		if _, ok := known2[want]; !ok {
			t.Fatalf("reloaded KnownAgentSessionIDs missing %q; known=%v", want, known2)
		}
	}
}

func BenchmarkSessionManagerSave_8500(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := buildRealisticSessionManager(b, path, 8500)
	fi, err := os.Stat(path)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportMetric(float64(fi.Size()), "file_bytes")
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		sm.Save()
	}
}

func BenchmarkSessionManagerLoad_8500(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, "sessions.json")
	_ = buildRealisticSessionManager(b, path, 8500)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = NewSessionManager(path)
	}
}
