package core

import (
	"log/slog"
	"os"
	"strings"
	"time"
)

// StalePruneOptions controls which stale sessions PruneStaleSessions removes.
// By default (zero value), only inactive sessions that hold no agent session ID,
// no history, and no pending handoff are removed; active sessions and side
// sessions with an agent session ID or history are preserved.
type StalePruneOptions struct {
	// Now is the reference timestamp for age checks (defaults to time.Now()).
	Now time.Time
	// DryRun reports matching counts without modifying memory or disk.
	DryRun bool
	// MaxSideAge, when > 0, allows pruning inactive one-off cron/timer side
	// sessions whose last activity is older than Now-MaxSideAge, even if they
	// still hold an agent session ID or history.
	MaxSideAge time.Duration
	// MaxIdleActiveAge, when > 0, allows pruning empty active sessions (no agent
	// session ID, no past IDs, no history, no handoff) whose last activity is
	// older than Now-MaxIdleActiveAge.
	MaxIdleActiveAge time.Duration
}

// StalePruneReport summarizes a PruneStaleSessions run.
type StalePruneReport struct {
	TotalBefore          int
	TotalAfter           int
	RemovedEmpty         int // inactive, no agent ID, no past IDs, no history, no handoff
	RemovedPastOnly      int // inactive, only past agent IDs (folded into pastAgentIDs)
	RemovedSide          int // inactive cron/timer side sessions older than MaxSideAge
	RemovedIdleActive    int // empty active sessions older than MaxIdleActiveAge
	FoldedPastAgentIDs   int // agent IDs moved into manager-level pastAgentIDs
	KeptActive           int
	KeptInactiveResumable int // inactive normal sessions with agent ID, history, or handoff
	KeptInactiveSide     int // inactive side sessions kept (no MaxSideAge or newer than cutoff)
	KeptBusy             int
}

// RemovedTotal returns the total number of sessions removed (or matched in dry-run).
func (r StalePruneReport) RemovedTotal() int {
	return r.RemovedEmpty + r.RemovedPastOnly + r.RemovedSide + r.RemovedIdleActive
}

func isSideSessionRecord(s *Session) bool {
	if s.Side {
		return true
	}
	return strings.HasPrefix(s.Name, "cron-") || strings.HasPrefix(s.Name, "timer-")
}

func sessionLastActivityLocked(s *Session) time.Time {
	t := s.UpdatedAt
	if s.LastUserActivity.After(t) {
		t = s.LastUserActivity
	}
	if t.IsZero() {
		t = s.CreatedAt
	}
	return t
}

// PruneStaleSessions identifies and (unless opts.DryRun is true) removes stale
// session records while preserving every active, busy, and resumable normal
// conversation. All agent session IDs (current and past) from removed records
// are folded into sm.pastAgentIDs so KnownAgentSessionIDs keeps tracking them.
func (sm *SessionManager) PruneStaleSessions(opts StalePruneOptions) StalePruneReport {
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	sm.mu.Lock()
	defer sm.mu.Unlock()

	activeIDs := make(map[string]struct{}, len(sm.activeSession))
	for _, sid := range sm.activeSession {
		if sid != "" {
			activeIDs[sid] = struct{}{}
		}
	}

	report := StalePruneReport{TotalBefore: len(sm.sessions)}
	var remove []string
	var foldIDs []string
	removedSet := make(map[string]struct{})

	for id, s := range sm.sessions {
		if s == nil {
			remove = append(remove, id)
			removedSet[id] = struct{}{}
			report.RemovedEmpty++
			continue
		}
		_, isActive := activeIDs[id]
		s.mu.Lock()
		busy := s.busy
		hasAgentID := s.AgentSessionID != "" && s.AgentSessionID != ContinueSession
		hasHistory := len(s.History) > 0
		hasHandoff := s.HandoffFrom != ""
		hasPast := len(s.PastAgentSessionIDs) > 0
		side := isSideSessionRecord(s)
		lastAt := sessionLastActivityLocked(s)
		agentID := s.AgentSessionID
		var pastCopy []string
		if hasPast {
			pastCopy = append([]string(nil), s.PastAgentSessionIDs...)
		}
		s.mu.Unlock()

		if busy {
			report.KeptBusy++
			continue
		}

		// History is flushed out of memory to a per-session file on save/load;
		// check disk before treating a no-SID record as history-free.
		if !hasHistory && !hasAgentID && !hasHandoff && sm.storePath != "" {
			if info, err := os.Stat(sessionHistoryPath(sm.storePath, id)); err == nil && info.Size() > 0 {
				hasHistory = true
			}
		}

		if isActive {
			if opts.MaxIdleActiveAge > 0 && !hasAgentID && !hasHistory && !hasHandoff && !hasPast && now.Sub(lastAt) >= opts.MaxIdleActiveAge {
				remove = append(remove, id)
				removedSet[id] = struct{}{}
				report.RemovedIdleActive++
				continue
			}
			report.KeptActive++
			continue
		}

		if side && (hasAgentID || hasHistory) {
			if opts.MaxSideAge > 0 && !hasHandoff && now.Sub(lastAt) >= opts.MaxSideAge {
				remove = append(remove, id)
				removedSet[id] = struct{}{}
				report.RemovedSide++
				if hasAgentID {
					foldIDs = append(foldIDs, agentID)
				}
				foldIDs = append(foldIDs, pastCopy...)
				continue
			}
			report.KeptInactiveSide++
			continue
		}

		if hasAgentID || hasHistory || hasHandoff {
			report.KeptInactiveResumable++
			continue
		}

		remove = append(remove, id)
		removedSet[id] = struct{}{}
		if hasPast {
			report.RemovedPastOnly++
			foldIDs = append(foldIDs, pastCopy...)
		} else {
			report.RemovedEmpty++
		}
	}

	report.TotalAfter = report.TotalBefore - len(remove)
	// Count unique agent IDs that would be newly folded.
	existing := make(map[string]struct{}, len(sm.pastAgentIDs))
	for _, id := range sm.pastAgentIDs {
		existing[id] = struct{}{}
	}
	var newFold []string
	for _, id := range foldIDs {
		if id == "" || id == ContinueSession {
			continue
		}
		if _, dup := existing[id]; dup {
			continue
		}
		existing[id] = struct{}{}
		newFold = append(newFold, id)
	}
	report.FoldedPastAgentIDs = len(newFold)

	if opts.DryRun || len(remove) == 0 {
		return report
	}

	sm.pastAgentIDs = append(sm.pastAgentIDs, newFold...)
	for _, id := range remove {
		sm.removeSessionRecordLocked(id)
	}
	for userKey, ids := range sm.userSessions {
		kept := ids[:0]
		for _, sid := range ids {
			if _, gone := removedSet[sid]; !gone {
				kept = append(kept, sid)
			}
		}
		if len(kept) == 0 {
			delete(sm.userSessions, userKey)
		} else {
			sm.userSessions[userKey] = kept
		}
		if aid := sm.activeSession[userKey]; aid != "" {
			if _, gone := removedSet[aid]; gone {
				sm.setActiveLocked(userKey, "")
			}
		}
	}

	sm.saveLocked()
	slog.Info("session: pruned stale sessions",
		"before", report.TotalBefore,
		"after", report.TotalAfter,
		"empty", report.RemovedEmpty,
		"past_only", report.RemovedPastOnly,
		"side", report.RemovedSide,
		"idle_active", report.RemovedIdleActive,
		"folded_past_ids", report.FoldedPastAgentIDs,
	)
	return report
}
