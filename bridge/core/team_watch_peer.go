package core

import "time"

// After an install the replaced process keeps running the turns it already had, without a time
// limit (handover.go Wait). The turn facts, sessions and journal of this process know nothing of
// them, so the watch judged such a workspace idle: it nudged, resumed and parked two tasks that
// were working all along (12-08 23:16 #2582; 12-09 01:56 #2594, whose turn ended at 02:07). What
// the retiring process publishes — its busy chats and its own journal — is read here.

// peerTurns: whether a live retiring process still works in workspace key, and the journal entries
// of its turns there.
func (w *handoffWatch) peerTurns(key string) (busy bool, turns []TurnJournalEntry) {
	if w == nil || w.e == nil || ProcessRetiring() {
		return false, nil
	}
	for _, st := range handoverPeerStates(w.e.dataDir) {
		if st.Exited {
			continue
		}
		projects := map[string]bool{}
		for _, k := range st.Busy {
			_, byKey := interactiveSessionInWorkspace(k.InteractiveKey, key)
			_, bySession := interactiveSessionInWorkspace(k.SessionKey, key)
			if byKey || bySession {
				busy, projects[k.Project] = true, true
			}
		}
		for project := range projects {
			for _, en := range readJournalFile(TurnJournalPath(w.e.dataDir, project) + retiringSuffix(st.PID)) {
				if _, ok := interactiveSessionInWorkspace(en.InteractiveKey, key); ok && !en.Held {
					turns = append(turns, *en)
				}
			}
		}
	}
	return busy, turns
}

// peerActiveSince: a turn a retiring process runs in workspace key made progress at or after since.
func (w *handoffWatch) peerActiveSince(key string, since time.Time) bool {
	_, turns := w.peerTurns(key)
	for _, en := range turns {
		if !en.ProgressAt.IsZero() && !en.ProgressAt.Before(since) {
			return true
		}
	}
	return false
}

// peerOnlyBackground: what a retiring process has left in the workspace is background work its
// ended turn waits for (a command, a sub-agent), no running turn.
func peerOnlyBackground(turns []TurnJournalEntry) bool {
	for _, en := range turns {
		if en.BackgroundWork == "" {
			return false
		}
	}
	return len(turns) > 0
}
