package core

import (
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// #2510 (user 12-07 「定时跟踪改成整体跟踪，不要一个个跟踪，每个频道」): the ten-minute watch follows a
// chat as a whole. All handoffs of one owner chat come due together (alignRounds), and what one
// round has to tell that chat is one post (flushRound). Each handoff is still judged by itself in
// check, so the one that stopped is still nudged, resumed or parked.

// watchRoundPost: what one round says in one owner chat.
type watchRoundPost struct {
	p     Platform
	texts []string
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

// alignRounds gives every watched handoff of a chat that was just checked the same next check
// time, so the chat has one round per watchCheckAfter whatever the claim times were. A handoff
// claimed since the last round waits for the next one; a retry (watchRetryDelay: platform down,
// quota, release hold) keeps its own time and starts no round.
func (w *handoffWatch) alignRounds(checked []watchDue, now time.Time) {
	was := map[string]bool{}
	for _, d := range checked {
		was[d.key+"|"+d.h.Chat+"|"+d.h.At.String()] = true
	}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(w.e.dataDir))
	var open []watchDue
	if err == nil {
		for key, list := range st.Handoffs {
			for _, h := range list {
				// A checked one due again within the retry delay is a retry. One not checked now is
				// not: claimed within a minute of the last round, it would make a round of its own.
				from := now
				if was[key+"|"+h.Chat+"|"+h.At.String()] {
					from = now.Add(watchRetryDelay)
				}
				if teamHandoffOpen(h) && !h.Idle.Returned && h.Due.After(from) {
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
	chats := make([]string, len(open))
	next, seen := map[string]time.Time{}, map[string]int{}
	for i, d := range open {
		chats[i] = w.roundChat(d.h)
		if was[d.key+"|"+d.h.Chat+"|"+d.h.At.String()] {
			seen[chats[i]]++
			if d.h.Due.After(next[chats[i]]) {
				next[chats[i]] = d.h.Due
			}
		}
	}
	for i, d := range open {
		due, ok := next[chats[i]]
		if !ok || d.h.Due.Equal(due) {
			continue
		}
		if _, err := w.updateHandoff(d.key, d.h, func(x *TeamHandoff) { x.Due = due }); err != nil {
			slog.Warn("team watch: round not aligned", "workspace", d.key, "error", err)
		}
	}
	for chat, due := range next {
		slog.Info("team watch: chat round", "chat", chat, "checked", seen[chat], "next", due.Format(time.RFC3339))
	}
}
