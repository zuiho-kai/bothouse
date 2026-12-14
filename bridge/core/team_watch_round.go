package core

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// #2510 (user 12-07 「定时跟踪改成整体跟踪，不要一个个跟踪，每个频道」): the ten-minute watch follows a
// chat as a whole. The handoffs of one owner chat come due together (joinRound, alignRounds), and what one
// round has to tell that chat is one post (flushRound). Each handoff is still judged by itself in
// check, so the one that stopped is still nudged, resumed or parked.

// watchRoundPost: what one round says in one owner chat.
type watchRoundPost struct {
	p      Platform
	texts  []string
	boards []int
}

// flushRound posts the round's texts, one post per owner chat, and ends the collecting.
func (w *handoffWatch) flushRound() {
	round := w.round
	w.round = nil
	for chat, r := range round {
		text := r.texts[0]
		if len(r.texts) > 1 {
			text = fmt.Sprintf("本频道 %d 件活一起看：\n\n%s", len(r.texts), strings.Join(r.texts, "\n\n"))
		}
		if err := w.send(r.p, chat, text); err != nil {
			slog.Warn("team watch: round post failed", "chat", chat, "items", len(r.texts), "error", err)
			continue
		}
		now := time.Now()
		for _, board := range r.boards {
			recordTeamTaskInterruption(w.e.dataDir, board, "watch:"+now.String(), now)
		}
		slog.Info("team watch: round posted", "chat", chat, "items", len(r.texts))
	}
}

// roundChat: the chat whose round handoff h belongs to.
func (w *handoffWatch) roundChat(h TeamHandoff) string {
	if owner, err := w.e.handoffOwnerChat(h); err == nil {
		return owner
	}
	return h.Chat
}

// watchRoundWindow: a handoff due this soon is checked with a round of its chat that runs now. One
// minute of the ten-minute check (the retry delay), in proportion for a shorter check time.
func watchRoundWindow(h TeamHandoff) time.Duration {
	if d := h.checkAfter() / 10; d < watchRetryDelay {
		return d
	}
	return watchRetryDelay
}

// joinRound adds to the due handoffs the ones about to come due (soon) in the same chats: handed
// out seconds apart, they are one round. 12-09 05:30 #2599, claimed 4 s after #2598, missed the
// round by those 4 s.
func (w *handoffWatch) joinRound(due, soon []watchDue) []watchDue {
	if len(soon) == 0 {
		return due
	}
	chats := map[string]bool{}
	for _, d := range due {
		chats[w.roundChat(d.h)] = true
	}
	for _, d := range soon {
		if chats[w.roundChat(d.h)] {
			due = append(due, d)
		}
	}
	return due
}

// alignRounds brings the handoffs just checked to the next check time of their chat, the earliest
// one with the same check interval, so the chat ends up with one round per interval whatever the
// claim times were. A check is only ever moved earlier, and only right after the handoff was
// checked: moving the unchecked ones back to the round after next left a running task unseen for
// twenty minutes. A nudged handoff, or one on a counted busy or
// background renewal, keeps its whole window; a retry (watchRetryDelay:
// platform down, quota, release hold) keeps its own time and starts no round.
func (w *handoffWatch) alignRounds(checked []watchDue, now time.Time) {
	was := map[string]bool{}
	id := func(d watchDue) string { return d.key + "|" + d.h.Chat + "|" + d.h.At.String() }
	for _, d := range checked {
		was[id(d)] = true
	}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(w.e.dataDir))
	var open []watchDue
	if err == nil {
		for key, list := range st.Handoffs {
			for _, h := range list {
				wait := watchRoundWindow(h)
				if was[id(watchDue{key, h})] {
					wait = watchRetryDelay // checked and due again this soon: a retry
				}
				if teamHandoffOpen(h) && !h.Idle.Returned && h.Due.After(now.Add(wait)) {
					open = append(open, watchDue{key, h})
				}
			}
		}
	}
	teamWorkspaceStore.mu.Unlock() // roundChat reads the board and the store: not under the lock
	if err != nil {
		slog.Warn("team watch: rounds not aligned", "error", err)
		return
	}
	type round struct {
		chat  string
		every time.Duration
	}
	rounds := make([]round, len(open))
	next, seen := map[round]time.Time{}, map[round]int{}
	for i, d := range open {
		r := round{w.roundChat(d.h), d.h.checkAfter()}
		rounds[i] = r
		if was[id(d)] {
			seen[r]++
		}
		if due, ok := next[r]; !ok || d.h.Due.Before(due) {
			next[r] = d.h.Due
		}
	}
	for i, d := range open {
		due := next[rounds[i]]
		if !was[id(d)] || d.h.Nudged || d.h.BusyRenewed > 0 || d.h.BgRenewed > 0 || !d.h.Due.After(due) {
			continue
		}
		if _, err := w.updateHandoff(d.key, d.h, func(x *TeamHandoff) { x.Due = due }); err != nil {
			slog.Warn("team watch: round not aligned", "workspace", d.key, "error", err)
		}
	}
	for r, n := range seen {
		slog.Info("team watch: chat round", "chat", r.chat, "checked", n, "next", next[r].Format(time.RFC3339))
	}
}
