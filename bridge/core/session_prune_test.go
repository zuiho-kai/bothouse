package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPruneStaleSessions_DefaultAndDryRun(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	// 1. Active empty session (must be kept by default)
	actEmpty := sm.NewSession("discord:act-empty", "default")
	actEmpty.mu.Lock()
	actEmpty.CreatedAt = now.Add(-60 * 24 * time.Hour)
	actEmpty.UpdatedAt = now.Add(-60 * 24 * time.Hour)
	actEmpty.mu.Unlock()

	// 2. Inactive empty shell (should be removed)
	sm.NewSession("discord:shared", "old-empty")
	// 3. Inactive past-only shell (should be removed, past ID folded)
	pastOnly := sm.NewSession("discord:shared", "old-past")
	pastOnly.SetAgentSessionID("past-agent-1", "codex")
	pastOnly.SetAgentSessionID("", "")
	// 4. Inactive resumable normal session with agent ID (must be kept)
	resumable := sm.NewSession("discord:shared", "resumable")
	resumable.SetAgentSessionID("keep-agent-1", "codex")
	resumable.mu.Lock()
	resumable.UpdatedAt = now.Add(-90 * 24 * time.Hour)
	resumable.mu.Unlock()
	// 5. Inactive normal session with history only (must be kept)
	withHist := sm.NewSession("discord:shared", "with-hist")
	withHist.AddHistory("user", "hello")
	// 6. Inactive normal session with handoff only (must be kept)
	withHandoff := sm.NewSession("discord:shared", "with-handoff")
	withHandoff.SetHandoffFrom("prev-h", "new")
	// 7. Inactive busy empty session (must be kept)
	busyEmpty := sm.NewSession("discord:shared", "busy-empty")
	if !busyEmpty.TryLock() {
		t.Fatal("failed to lock busyEmpty")
	}
	defer busyEmpty.UnlockWithoutUpdate()
	// 8. Inactive old side session with agent ID (must be kept when MaxSideAge == 0)
	oldSide := sm.NewSideSession("discord:shared", "timer-old")
	oldSide.SetAgentSessionID("side-agent-old", "antigravity")
	oldSide.mu.Lock()
	oldSide.UpdatedAt = now.Add(-40 * 24 * time.Hour)
	oldSide.mu.Unlock()
	// Make a different active session for discord:shared
	actMain := sm.NewSession("discord:shared", "active-main")
	actMain.SetAgentSessionID("active-agent-1", "antigravity")
	sm.Save()

	beforeBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}

	dry := sm.PruneStaleSessions(StalePruneOptions{Now: now, DryRun: true})
	if dry.TotalBefore != 9 || dry.RemovedEmpty != 1 || dry.RemovedPastOnly != 1 ||
		dry.RemovedSide != 0 || dry.RemovedIdleActive != 0 || dry.FoldedPastAgentIDs != 1 ||
		dry.KeptActive != 2 || dry.KeptInactiveResumable != 3 || dry.KeptInactiveSide != 1 || dry.KeptBusy != 1 {
		t.Fatalf("unexpected dry-run report: %+v", dry)
	}
	if len(sm.AllSessions()) != 9 {
		t.Fatalf("dry-run mutated memory: got %d sessions, want 9", len(sm.AllSessions()))
	}
	afterDryBytes, _ := os.ReadFile(path)
	if string(beforeBytes) != string(afterDryBytes) {
		t.Fatal("dry-run mutated store file on disk")
	}

	real := sm.PruneStaleSessions(StalePruneOptions{Now: now})
	if real != dry || real.TotalAfter != 7 {
		t.Fatalf("real report = %+v, dry = %+v", real, dry)
	}

	// Verify ownership tracking preserved after reload.
	reloaded := NewSessionManager(path)
	known := reloaded.KnownAgentSessionIDs()
	for _, want := range []string{"past-agent-1", "keep-agent-1", "side-agent-old", "active-agent-1"} {
		if _, ok := known[want]; !ok {
			t.Fatalf("KnownAgentSessionIDs missing %q after prune+reload", want)
		}
	}
	if reloaded.FindByID(withHist.ID) == nil || reloaded.FindByID(withHandoff.ID) == nil ||
		reloaded.FindByID(resumable.ID) == nil || reloaded.FindByID(oldSide.ID) == nil ||
		reloaded.FindByID(actEmpty.ID) == nil || reloaded.FindByID(actMain.ID) == nil {
		t.Fatal("expected kept sessions missing after prune+reload")
	}
}

func TestPruneStaleSessions_SideAndIdleActiveAges(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	// Old side session (via Side flag)
	oldSideFlag := sm.NewSideSession("discord:1", "custom-job")
	oldSideFlag.SetAgentSessionID("side-old-1", "codex")
	oldSideFlag.AddHistory("user", "run")
	oldSideFlag.mu.Lock()
	oldSideFlag.UpdatedAt = now.Add(-8 * 24 * time.Hour)
	oldSideFlag.mu.Unlock()

	// Old normal session whose user-chosen name happens to start with "cron-".
	// Must be preserved unless AllowLegacySideNamePrefix is explicitly enabled.
	oldSidePrefix := sm.NewSession("discord:other", "cron-abc123")
	oldSidePrefix.SetAgentSessionID("side-old-2", "codex")
	oldSidePrefix.mu.Lock()
	oldSidePrefix.UpdatedAt = now.Add(-10 * 24 * time.Hour)
	oldSidePrefix.mu.Unlock()
	// Replace active so oldSidePrefix is inactive
	sm.NewSession("discord:other", "default")

	// Recent side session (must be kept)
	recentSide := sm.NewSideSession("discord:1", "timer-recent")
	recentSide.SetAgentSessionID("side-new-1", "codex")
	recentSide.mu.Lock()
	recentSide.UpdatedAt = now.Add(-2 * 24 * time.Hour)
	recentSide.mu.Unlock()

	// Old empty active session (should be pruned when MaxIdleActiveAge=30d)
	idleEmpty := sm.NewSession("discord:idle-empty", "default")
	idleEmpty.mu.Lock()
	idleEmpty.UpdatedAt = now.Add(-45 * 24 * time.Hour)
	idleEmpty.mu.Unlock()

	// Old active session WITH agent ID (must be kept!)
	idleActiveWithID := sm.NewSession("discord:idle-with-id", "default")
	idleActiveWithID.SetAgentSessionID("act-old-id", "codex")
	idleActiveWithID.mu.Lock()
	idleActiveWithID.UpdatedAt = now.Add(-45 * 24 * time.Hour)
	idleActiveWithID.mu.Unlock()

	// Old inactive normal session WITH agent ID (must be kept!)
	oldNorm := sm.NewSession("discord:1", "old-norm")
	oldNorm.SetAgentSessionID("norm-old-id", "codex")
	oldNorm.mu.Lock()
	oldNorm.UpdatedAt = now.Add(-90 * 24 * time.Hour)
	oldNorm.mu.Unlock()
	// Active session for discord:1
	sm.NewSession("discord:1", "default")
	sm.Save()

	// First run with default AllowLegacySideNamePrefix=false must NOT delete cron-abc123.
	rep := sm.PruneStaleSessions(StalePruneOptions{
		Now:              now,
		MaxSideAge:       7 * 24 * time.Hour,
		MaxIdleActiveAge: 30 * 24 * time.Hour,
	})
	if rep.RemovedSide != 1 || rep.RemovedIdleActive != 1 || rep.FoldedPastAgentIDs != 1 ||
		rep.KeptInactiveSide != 1 || rep.KeptInactiveResumable != 2 {
		t.Fatalf("unexpected report without legacy prefix opt-in: %+v", rep)
	}
	if sm.FindByID(oldSidePrefix.ID) == nil {
		t.Fatal("normal session named cron-* must be kept when AllowLegacySideNamePrefix is false")
	}

	// Explicit legacy opt-in removes oldSidePrefix while keeping recentSide / oldNorm.
	repLegacy := sm.PruneStaleSessions(StalePruneOptions{
		Now:                       now,
		MaxSideAge:                7 * 24 * time.Hour,
		AllowLegacySideNamePrefix: true,
		MaxIdleActiveAge:          30 * 24 * time.Hour,
	})
	if repLegacy.RemovedSide != 1 || repLegacy.FoldedPastAgentIDs != 1 ||
		repLegacy.KeptInactiveSide != 1 || repLegacy.KeptInactiveResumable != 1 {
		t.Fatalf("unexpected report with legacy prefix opt-in: %+v", repLegacy)
	}
	if sm.FindByID(oldSideFlag.ID) != nil || sm.FindByID(oldSidePrefix.ID) != nil || sm.FindByID(idleEmpty.ID) != nil {
		t.Fatal("expected stale side/idle-empty sessions to be removed")
	}
	if sm.ActiveSessionID("discord:idle-empty") != "" {
		t.Fatal("expected pruned idle active key to be cleared")
	}
	if _, err := os.Stat(sessionHistoryPath(path, oldSideFlag.ID)); !os.IsNotExist(err) {
		t.Fatalf("expected pruned side history file to be removed, err=%v", err)
	}
	if sm.FindByID(recentSide.ID) == nil || sm.FindByID(idleActiveWithID.ID) == nil || sm.FindByID(oldNorm.ID) == nil {
		t.Fatal("expected recent side / active with ID / old normal resumable session to survive")
	}
	known := NewSessionManager(path).KnownAgentSessionIDs()
	for _, want := range []string{"side-old-1", "side-old-2", "side-new-1", "act-old-id", "norm-old-id"} {
		if _, ok := known[want]; !ok {
			t.Fatalf("KnownAgentSessionIDs missing %q", want)
		}
	}
}

func TestSessionManagerSave_LegacyAutoClearAndFlushFastPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	sm.legacyData = true

	s := sm.NewSession("discord:1", "default")
	s.SetAgentSessionID(ContinueSession, "codex")
	sm.Save()
	if !sm.legacyData {
		t.Fatal("legacyData should stay true while a session has no ID")
	}

	s.SetAgentSessionID("real-1", "codex")
	s.AddHistory("user", "first")
	sm.Save()
	if sm.legacyData {
		t.Fatal("legacyData should auto-clear once every session has an ID")
	}
	// Calling Save again on clean history must not fail or rewrite history file.
	hp := sessionHistoryPath(path, s.ID)
	fi1, err := os.Stat(hp)
	if err != nil {
		t.Fatalf("expected history file after first flush: %v", err)
	}
	sm.Save()
	fi2, err := os.Stat(hp)
	if err != nil {
		t.Fatalf("expected history file to remain: %v", err)
	}
	if fi1.Size() != fi2.Size() || !fi1.ModTime().Equal(fi2.ModTime()) {
		t.Fatal("clean history file should not be rewritten on unrelated Save()")
	}
}

func TestPruneStaleSessions_KeepsDiskOnlyHistoryAndPendingOutbound(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)
	now := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

	// Session with flushed history on disk, then simulate metadata-only in-memory state.
	diskOnly := sm.NewSession("discord:hist-disk", "hist-only")
	diskOnly.AddHistory("user", "keep this on disk")
	sm.NewSession("discord:hist-disk", "current")
	sm.Save()

	diskOnly.mu.Lock()
	diskOnly.History = nil
	diskOnly.histSaved = 0
	diskOnly.histRewrite = false
	diskOnly.mu.Unlock()

	// Empty active session with PendingOutbound older than MaxIdleActiveAge.
	actPending := sm.NewSession("discord:act-pending", "default")
	actPending.mu.Lock()
	actPending.UpdatedAt = now.Add(-60 * 24 * time.Hour)
	actPending.PendingOutbound = []ChannelHistoryMessage{{ID: "m1", Author: "bot", Content: "sent"}}
	actPending.mu.Unlock()

	// Empty inactive session with PendingOutbound.
	inactPending := sm.NewSession("discord:inact-pending", "old-pending")
	inactPending.mu.Lock()
	inactPending.PendingOutbound = []ChannelHistoryMessage{{ID: "m2", Author: "bot", Content: "sent"}}
	inactPending.mu.Unlock()
	sm.NewSession("discord:inact-pending", "current")

	// Empty inactive session with intentionally cleared history (histRewrite=true) must still be droppable.
	cleared := sm.NewSession("discord:cleared", "cleared-empty")
	cleared.AddHistory("user", "to be cleared")
	sm.Save()
	cleared.ClearHistory()
	sm.NewSession("discord:cleared", "current")

	rep := sm.PruneStaleSessions(StalePruneOptions{
		Now:              now,
		MaxIdleActiveAge: 30 * 24 * time.Hour,
	})
	if rep.RemovedEmpty != 1 || rep.KeptInactiveResumable != 2 {
		t.Fatalf("expected only cleared empty session pruned, got report=%+v", rep)
	}
	if sm.FindByID(diskOnly.ID) == nil || sm.FindByID(actPending.ID) == nil || sm.FindByID(inactPending.ID) == nil {
		t.Fatal("disk-only history or pending-outbound session was pruned")
	}
	if sm.FindByID(cleared.ID) != nil {
		t.Fatal("cleared empty session should have been pruned")
	}
	if _, err := os.Stat(sessionHistoryPath(path, diskOnly.ID)); err != nil {
		t.Fatalf("expected flushed history file to remain, err=%v", err)
	}

	// Shared dropEmptySessionLocked path must also protect disk-only history & pending outbound.
	sm.mu.Lock()
	_, droppedDisk := sm.dropEmptySessionLocked(diskOnly)
	_, droppedPending := sm.dropEmptySessionLocked(inactPending)
	sm.mu.Unlock()
	if droppedDisk || droppedPending {
		t.Fatalf("dropEmptySessionLocked dropped protected session: disk=%v pending=%v", droppedDisk, droppedPending)
	}
}

func TestPruneStaleSessions_KeepsRecordWhenHistoryStatFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sessions.json")
	sm := NewSessionManager(path)

	s := sm.NewSession("discord:stat-err", "old")
	sm.NewSession("discord:stat-err", "current")
	// Replace the history directory path with a regular file so os.Stat returns ENOTDIR.
	if err := os.WriteFile(filepath.Dir(sessionHistoryPath(path, s.ID)), []byte("not-a-dir"), 0o600); err != nil {
		t.Fatal(err)
	}

	rep := sm.PruneStaleSessions(StalePruneOptions{})
	if rep.RemovedTotal() != 0 || sm.FindByID(s.ID) == nil {
		t.Fatalf("expected record preserved on history stat error, report=%+v", rep)
	}
	sm.mu.Lock()
	_, dropped := sm.dropEmptySessionLocked(s)
	sm.mu.Unlock()
	if dropped {
		t.Fatal("dropEmptySessionLocked must keep record when history stat fails")
	}
}
