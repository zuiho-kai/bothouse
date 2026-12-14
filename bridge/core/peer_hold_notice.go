package core

import (
	"log/slog"
	"sync"
	"time"
)

// peerHoldNoticeAfter: a message held for a retiring process that still has not been let go
// after this long gets one notice in its chat.
const peerHoldNoticeAfter = 10 * time.Minute

var peerHoldNotices sync.Map // project + "\x00" + key -> struct{}: a notice is scheduled or sent for this hold

// peerTurnInfo returns the retiring process that is busy on key and how long the turn there has
// run (the turn's journal start; the retirement start when the journal has no such turn).
func peerTurnInfo(e *Engine, key string) (int, time.Duration) {
	for _, st := range handoverPeerStates(e.dataDir) {
		if st.Exited {
			continue
		}
		for _, k := range st.Busy {
			if k.Project != e.name || (k.InteractiveKey != key && k.SessionKey != key) {
				continue
			}
			var start time.Time
			for _, en := range readJournalFile(TurnJournalPath(e.dataDir, e.name) + retiringSuffix(st.PID)) {
				if en.InteractiveKey == key && !en.Held && !en.StartedAt.IsZero() && (start.IsZero() || en.StartedAt.Before(start)) {
					start = en.StartedAt
				}
			}
			if start.IsZero() {
				start = st.Since
			}
			if start.IsZero() {
				return st.PID, 0
			}
			return st.PID, time.Since(start)
		}
	}
	return 0, 0
}

// notifyPeerHold schedules the one-time notice for this hold; the entry stays until the peer lets
// the chat go, so more held messages in the same hold add no second notice.
func notifyPeerHold(e *Engine, p Platform, replyCtx any, key string) {
	if p == nil {
		return
	}
	id := e.name + "\x00" + key
	if _, dup := peerHoldNotices.LoadOrStore(id, struct{}{}); dup {
		return
	}
	tick := func() {
		if !peerBusy(e.dataDir, e.name, key) {
			peerHoldNotices.Delete(id)
			return
		}
		_, ran := peerTurnInfo(e, key)
		slog.Info("handover: held message still waiting for the retiring process; notice sent", "project", e.name, "key", key)
		e.sendSystemNotice(p, replyCtx, e.i18n.Tf(MsgPeerHoldNotice, ran.Round(time.Minute).String()))
		// The entry stays until the peer lets go; check again then to clear it.
		var clear func()
		clear = func() {
			if peerBusy(e.dataDir, e.name, key) {
				time.AfterFunc(time.Minute, clear)
				return
			}
			peerHoldNotices.Delete(id)
		}
		time.AfterFunc(time.Minute, clear)
	}
	time.AfterFunc(peerHoldNoticeAfter, tick)
}
