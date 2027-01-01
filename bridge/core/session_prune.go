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
	// AllowLegacySideNamePrefix extends MaxSideAge matching to records with
	// Side == false whose name starts with "cron-" or "timer-", for explicit
	// one-time migration of stores written before Side was persisted. Leave
	// false in normal operation so user-named conversations are never matched.
	AllowLegacySideNamePrefix bool
	// MaxIdleActiveAge, when > 0, allows pruning empty active sessions (no agent
	// session ID, no past IDs, no history, no handoff, no pending outbound)
	// whose last activity is older than Now-MaxIdleActiveAge.
	MaxIdleActiveAge time.Duration
}

// StalePruneReport summarizes a PruneStaleSessions run.
type StalePruneReport struct {
	TotalBefore           int
	TotalAfter            int
	RemovedEmpty          int // inactive, no agent ID, no past IDs, no history, no handoff
	RemovedPastOnly       int // inactive, only past agent IDs (moved by keepPastAgentIDsLocked)
	RemovedSide           int // inactive cron/timer side sessions older than MaxSideAge
	RemovedIdleActive     int // empty active sessions older than MaxIdleActiveAge
	FoldedPastAgentIDs    int // agent IDs of removed records not already in pastAgentIDs
	KeptActive            int
	KeptInactiveResumable int // inactive normal sessions with agent ID, history, or handoff
	KeptInactiveSide      int // inactive side sessions kept (no MaxSideAge or newer than cutoff)
	KeptBusy              int
}

// RemovedTotal returns the total number of sessions removed (or matched in dry-run).
func (r StalePruneReport) RemovedTotal() int {
	return r.RemovedEmpty + r.RemovedPastOnly + r.RemovedSide + r.RemovedIdleActive
}

func hasSessionHistoryFile(storePath, id string) (bool, error) {
	info, err := os.Stat(sessionHistoryPath(storePath, id))
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	return info.Size() > 0, nil
}

func isSideSessionRecord(s *Session, allowLegacyNamePrefix bool) bool {
	if s.Side {
		return true
	}
	if !allowLegacyNamePrefix {
		return false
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
// stay with their chat (keepPastAgentIDsLocked), so KnownAgentSessionIDs keeps tracking them.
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
	foldIDs := make(map[string][]string) // removed record → its agent IDs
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
		histRewrite := s.histRewrite
		hasHandoff := s.HandoffFrom != ""
		hasPendingOutbound := len(s.PendingOutbound) > 0
		hasPast := len(s.PastAgentSessionIDs) > 0
		side := isSideSessionRecord(s, opts.AllowLegacySideNamePrefix)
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

		// History may remain only on disk (e.g., metadata-only merged records).
		// Skip pruning when existence cannot be confirmed; respect histRewrite
		// after an intentional ClearHistory.
		if !hasHistory && !histRewrite && !hasAgentID && !hasHandoff && !hasPendingOutbound && sm.storePath != "" {
			hasDisk, err := hasSessionHistoryFile(sm.storePath, id)
			if err != nil {
				slog.Warn("session: failed to check history file during pruning; keeping record", "session", id, "error", err)
				if isActive {
					report.KeptActive++
				} else {
					report.KeptInactiveResumable++
				}
				continue
			}
			hasHistory = hasDisk
		}

		if isActive {
			if opts.MaxIdleActiveAge > 0 && !hasAgentID && !hasHistory && !hasHandoff && !hasPendingOutbound && !hasPast && now.Sub(lastAt) >= opts.MaxIdleActiveAge {
				remove = append(remove, id)
				removedSet[id] = struct{}{}
				report.RemovedIdleActive++
				continue
			}
			report.KeptActive++
			continue
		}

		if side && (hasAgentID || hasHistory) {
			if opts.MaxSideAge > 0 && !hasHandoff && !hasPendingOutbound && now.Sub(lastAt) >= opts.MaxSideAge {
				remove = append(remove, id)
				removedSet[id] = struct{}{}
				report.RemovedSide++
				if hasAgentID {
					pastCopy = append(pastCopy, agentID)
				}
				foldIDs[id] = pastCopy
				continue
			}
			report.KeptInactiveSide++
			continue
		}

		if hasAgentID || hasHistory || hasHandoff || hasPendingOutbound {
			report.KeptInactiveResumable++
			continue
		}

		remove = append(remove, id)
		removedSet[id] = struct{}{}
		if hasPast {
			report.RemovedPastOnly++
			foldIDs[id] = pastCopy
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
	for _, ids := range foldIDs {
		for _, id := range ids {
			if _, dup := existing[id]; id == "" || id == ContinueSession || dup {
				continue
			}
			existing[id] = struct{}{}
			report.FoldedPastAgentIDs++
		}
	}

	if opts.DryRun || len(remove) == 0 {
		return report
	}

	for _, id := range remove {
		sm.removeSessionRecordLocked(id)
	}
	for userKey, ids := range sm.userSessions {
		kept := ids[:0]
		var pastIDs []string
		for _, sid := range ids {
			if _, gone := removedSet[sid]; !gone {
				kept = append(kept, sid)
				continue
			}
			pastIDs = append(pastIDs, foldIDs[sid]...)
			delete(foldIDs, sid)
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
		sm.keepPastAgentIDsLocked(userKey, pastIDs)
	}
	for _, ids := range foldIDs { // records no chat listed
		for _, id := range ids {
			sm.recordPastAgentIDLocked(id)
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
