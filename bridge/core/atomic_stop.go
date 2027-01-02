package core

import (
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"
)

// WatchdogPauseHold represents an active user/UI stop hold that suppresses
// outer watchdogs, idle-wake re-arming, and automatic retry re-delivery until
// a human sends a new non-stop message or explicitly resumes the target.
type WatchdogPauseHold struct {
	Key      string `json:"key"`
	Project  string `json:"project,omitempty"`
	Reason   string `json:"reason,omitempty"`
	PausedAt string `json:"paused_at"`
}

// AtomicStopRequest describes a stop request that cancels live execution,
// pending retries, and armed idle wakes while atomically pausing watchdogs.
type AtomicStopRequest struct {
	Project       string `json:"project,omitempty"`
	SessionKey    string `json:"session_key,omitempty"`
	Channel       string `json:"channel,omitempty"`
	Reason        string `json:"reason,omitempty"`
	PauseWatchdog *bool  `json:"pause_watchdog,omitempty"` // default true
}

// AtomicStopResult summarizes the effects of an atomic stop operation.
type AtomicStopResult struct {
	StoppedSessions    []string `json:"stopped_sessions"`
	CancelledRetries   int      `json:"cancelled_retries"`
	CancelledIdleWakes int      `json:"cancelled_idle_wakes"`
	WatchdogPaused     bool     `json:"watchdog_paused"`
	PauseKey           string   `json:"pause_key,omitempty"`
	ProjectsAffected   []string `json:"projects_affected"`
}

var watchdogPauseStore = struct {
	mu    sync.RWMutex
	holds map[string]WatchdogPauseHold
}{
	holds: make(map[string]WatchdogPauseHold),
}

func normalizeWatchdogStopKey(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		return ""
	}
	if chat := teamChatKey(k); chat != "" {
		return chat
	}
	return k
}

// MarkWatchdogPaused records an atomic stop hold for key so outer watchdogs
// and retry flushers will not re-wake or re-deliver work for that channel/session.
func MarkWatchdogPaused(key, project, reason string) string {
	norm := normalizeWatchdogStopKey(key)
	if norm == "" {
		return ""
	}
	if reason == "" {
		reason = "user_stop"
	}
	hold := WatchdogPauseHold{
		Key:      norm,
		Project:  strings.TrimSpace(project),
		Reason:   reason,
		PausedAt: time.Now().UTC().Format(time.RFC3339),
	}
	watchdogPauseStore.mu.Lock()
	watchdogPauseStore.holds[norm] = hold
	watchdogPauseStore.mu.Unlock()
	slog.Info("atomic stop: watchdog pause hold enabled", "key", norm, "project", hold.Project, "reason", hold.Reason)
	return norm
}

// IsWatchdogPaused reports whether outer watchdogs and automatic retries are
// currently suppressed for key.
func IsWatchdogPaused(key string) bool {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return false
	}
	norm := normalizeWatchdogStopKey(trimmed)
	watchdogPauseStore.mu.RLock()
	defer watchdogPauseStore.mu.RUnlock()
	if _, ok := watchdogPauseStore.holds[norm]; ok {
		return true
	}
	if norm != trimmed {
		if _, ok := watchdogPauseStore.holds[trimmed]; ok {
			return true
		}
	}
	return false
}

// ClearWatchdogPause removes the watchdog pause hold for key (or all holds when
// key is "" or "*"). Returns true if any hold was removed.
func ClearWatchdogPause(key string) bool {
	trimmed := strings.TrimSpace(key)
	watchdogPauseStore.mu.Lock()
	defer watchdogPauseStore.mu.Unlock()
	if trimmed == "" || trimmed == "*" {
		if len(watchdogPauseStore.holds) == 0 {
			return false
		}
		clear(watchdogPauseStore.holds)
		slog.Info("atomic stop: cleared all watchdog pause holds")
		return true
	}
	norm := normalizeWatchdogStopKey(trimmed)
	removed := false
	if _, ok := watchdogPauseStore.holds[norm]; ok {
		delete(watchdogPauseStore.holds, norm)
		removed = true
	}
	if norm != trimmed {
		if _, ok := watchdogPauseStore.holds[trimmed]; ok {
			delete(watchdogPauseStore.holds, trimmed)
			removed = true
		}
	}
	if removed {
		slog.Info("atomic stop: watchdog pause hold cleared", "key", norm)
	}
	return removed
}

// ListWatchdogPauses returns all active watchdog pause holds sorted by key.
func ListWatchdogPauses() []WatchdogPauseHold {
	watchdogPauseStore.mu.RLock()
	out := make([]WatchdogPauseHold, 0, len(watchdogPauseStore.holds))
	for _, h := range watchdogPauseStore.holds {
		out = append(out, h)
	}
	watchdogPauseStore.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func isStopCommandOrWord(content string) bool {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if lower == "/stop" || strings.HasPrefix(lower, "/stop ") || lower == "/cancel" || strings.HasPrefix(lower, "/cancel ") {
		return true
	}
	if IsStopAllCommand(trimmed) || IsBareStopWord(trimmed) {
		return true
	}
	return false
}

// AtomicStopSession atomically pauses outer watchdogs, cancels armed idle-wake timers,
// stops live interactive sessions, and drops pending capacity retries for the target.
func AtomicStopSession(engines []*Engine, req AtomicStopRequest) AtomicStopResult {
	pauseWatchdog := req.PauseWatchdog == nil || *req.PauseWatchdog
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		reason = "user_stop"
	}
	targetSession := strings.TrimSpace(req.SessionKey)
	targetChannel := strings.TrimSpace(req.Channel)
	pauseTarget := targetSession
	if pauseTarget == "" {
		pauseTarget = targetChannel
	}

	res := AtomicStopResult{
		StoppedSessions:  []string{},
		ProjectsAffected: []string{},
	}

	// Step 1: Set watchdog pause hold BEFORE cancelling active turns so concurrent
	// turn-end hooks or timers cannot re-arm a wake during teardown.
	if pauseWatchdog && pauseTarget != "" {
		res.PauseKey = MarkWatchdogPaused(pauseTarget, req.Project, reason)
		res.WatchdogPaused = res.PauseKey != ""
	}

	stoppedSet := make(map[string]bool)
	projSet := make(map[string]bool)

	for _, e := range engines {
		if e == nil {
			continue
		}
		if req.Project != "" && e.name != req.Project {
			continue
		}

		// Cancel any armed idle-wake timers for the target.
		engineIdleWakes := 0
		if pauseTarget != "" {
			engineIdleWakes += cancelIdleWakesForKey(e, pauseTarget)
		}

		affected := false
		if targetSession != "" {
			iKey := e.interactiveKeyForSessionKey(targetSession)
			e.revokeInteractiveAuthorization(iKey)
			noteTurnOutcome(e, iKey, outcomeStopped(outcomeReasonUserStop))
			if e.stopInteractiveSessionWithOptions(iKey, true) {
				stoppedSet[iKey] = true
				affected = true
			}
			if found := e.findInteractiveKeyForSession(targetSession); found != "" && found != iKey {
				e.revokeInteractiveAuthorization(found)
				noteTurnOutcome(e, found, outcomeStopped(outcomeReasonUserStop))
				if e.stopInteractiveSessionWithOptions(found, true) {
					stoppedSet[found] = true
					affected = true
				}
			}
			normTarget := normalizeWatchdogStopKey(targetSession)
			held := cancelCapacityPending(e, func(entry capPendingEntry) bool {
				return entry.key == targetSession || entry.key == iKey ||
					(normTarget != "" && normalizeWatchdogStopKey(entry.key) == normTarget)
			})
			if len(held) > 0 {
				res.CancelledRetries += len(held)
				for k := range held {
					stoppedSet[k] = true
				}
				affected = true
			}
		} else if targetChannel != "" {
			// Cancel pending capacity retries BEFORE stopChannel so cancelled retries
			// are accurately counted in res.CancelledRetries rather than swallowed.
			normTarget := normalizeWatchdogStopKey(targetChannel)
			held := cancelCapacityPending(e, func(entry capPendingEntry) bool {
				return entry.key == targetChannel || (normTarget != "" && normalizeWatchdogStopKey(entry.key) == normTarget)
			})
			if len(held) > 0 {
				res.CancelledRetries += len(held)
				for k := range held {
					stoppedSet[k] = true
				}
				affected = true
			}
			plat, _, hasColon := strings.Cut(targetChannel, ":")
			if hasColon && plat != "" {
				if n := e.stopChannel(plat, targetChannel, ""); n > 0 {
					stoppedSet[targetChannel] = true
					affected = true
				}
			}
		} else {
			// Project-wide stop: discover and pause live interactive sessions, pending
			// capacity retries, armed idle-wake timers, and open handoff targets.
			e.interactiveMu.Lock()
			keys := make([]string, 0, len(e.interactiveStates)+len(e.nativeCompactions))
			seenKeys := make(map[string]bool, len(e.interactiveStates)+len(e.nativeCompactions))
			for k := range e.interactiveStates {
				keys = append(keys, k)
				seenKeys[k] = true
			}
			// Native compactions can run on a key with no live interactive state;
			// stopInteractiveStateWithQueue cancels them by key, so include them.
			for k := range e.nativeCompactions {
				if !seenKeys[k] {
					keys = append(keys, k)
				}
			}
			e.interactiveMu.Unlock()

			// Step 1: Discover and pause idle-wake and handoff targets before teardown.
			idleCancelled, idleKeys := cancelAllIdleWakes(e)
			engineIdleWakes += idleCancelled
			for _, k := range idleKeys {
				if pauseWatchdog {
					MarkWatchdogPaused(k, e.name, reason)
					res.WatchdogPaused = true
				}
			}
			if e.dataDir != "" {
				var handoffKeys []string
				teamWorkspaceStore.mu.Lock()
				if st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir)); err == nil && st != nil {
					for wsKey, hs := range st.Handoffs {
						for _, h := range hs {
							if e.watchOwns(nil, h.Owner) {
								handoffKeys = append(handoffKeys, wsKey)
								break
							}
						}
					}
					for wsKey, hs := range st.ScriptWatches {
						for _, h := range hs {
							if e.watchOwns(nil, h.Owner) {
								handoffKeys = append(handoffKeys, wsKey)
								break
							}
						}
					}
				}
				teamWorkspaceStore.mu.Unlock()
				for _, wsKey := range handoffKeys {
					if pauseWatchdog {
						MarkWatchdogPaused(wsKey, e.name, reason)
						res.WatchdogPaused = true
					}
					engineIdleWakes += cancelIdleWakesForKey(e, wsKey)
					affected = true
				}
			}

			for _, k := range keys {
				if pauseWatchdog {
					MarkWatchdogPaused(k, e.name, reason)
					res.WatchdogPaused = true
				}
				engineIdleWakes += cancelIdleWakesForKey(e, k)
				e.revokeInteractiveAuthorization(k)
				noteTurnOutcome(e, k, outcomeStopped(outcomeReasonUserStop))
				if e.stopInteractiveSessionWithOptions(k, true) {
					stoppedSet[k] = true
					affected = true
				}
			}
			held := cancelCapacityPending(e, func(capPendingEntry) bool { return true })
			if len(held) > 0 {
				res.CancelledRetries += len(held)
				for k := range held {
					if pauseWatchdog {
						MarkWatchdogPaused(k, e.name, reason)
						res.WatchdogPaused = true
					}
					stoppedSet[k] = true
				}
				affected = true
			}
		}

		res.CancelledIdleWakes += engineIdleWakes
		if affected || engineIdleWakes > 0 {
			projSet[e.name] = true
		}
	}

	for k := range stoppedSet {
		res.StoppedSessions = append(res.StoppedSessions, k)
	}
	sort.Strings(res.StoppedSessions)
	for p := range projSet {
		res.ProjectsAffected = append(res.ProjectsAffected, p)
	}
	sort.Strings(res.ProjectsAffected)
	return res
}
