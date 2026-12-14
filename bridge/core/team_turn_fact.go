package core

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// #699 batch B: the turn fact. The engine writes it when a turn starts and ends
// (processInteractiveMessageWith), keyed by the chat of the turn ("<platform>:<chat>"), with the
// task the turn belongs to. Everything that asks "is this workspace running a turn" reads this one
// record: the watch, the auto return, claims and the idle-workspace list.
//
// Before, two implementations answered it and disagreed: the watch's workspaceBusy scanned only
// each engine's main session table, watchBusy also the workspace pool's. On 11-11 15:42 工作区3
// (#677) the watch's check found no busy session while the queue log showed the turn 9m23s in, so
// it parked a running turn (design §2 item 5). A turn registered here is running whichever session
// table holds it.

type teamTurnFact struct {
	Chat    string // "<platform>:<chat>"
	Session string // the session key of the turn
	Engine  string // project running it
	TaskID  int    // board id of the task the turn belongs to (0: not a task's turn)
	Started time.Time
	// lastEvent: unix nanos of the turn's last agent event (interactiveState.lastEventAt).
	lastEvent *atomic.Int64
}

var teamTurns = struct {
	mu   sync.Mutex
	next uint64
	by   map[string]map[uint64]teamTurnFact
	// lastEnd: when the last turn in a chat ended (the watch's "a turn ended in this window").
	lastEnd map[string]time.Time
	// failNext: the running turn in a chat ended with an API error (#1562, noteTeamTurnFailed) or
	// only wrote text (#1724, noteTeamTurnTextOnly); its end is not recorded in lastEnd, so such
	// a turn is not the watch's progress.
	failNext map[string]bool
}{by: map[string]map[uint64]teamTurnFact{}, lastEnd: map[string]time.Time{}, failNext: map[string]bool{}}

// noteTeamTurnFailed marks the turn running in chat as ended by an API error (#1562): 11-13 a
// Qwen workspace's turn that ended on "API Error: 500 Context size has been exceeded" counted
// as a turn that ended in the window, i.e. progress, and the watch renewed it.
func noteTeamTurnFailed(chat string) {
	teamTurns.mu.Lock()
	teamTurns.failNext[teamChatKey(chat)] = true
	teamTurns.mu.Unlock()
}

// noteTeamTurnTextOnly marks the turn running in chat as one that only wrote text (no tool ran,
// so no handback either): its end is not recorded in lastEnd and is not the watch's progress
// (#1724; user 11-17, on a workspace that stopped at 23:59 and was renewed as 「有进展」).
func noteTeamTurnTextOnly(chat string) {
	teamTurns.mu.Lock()
	teamTurns.failNext[teamChatKey(chat)] = true
	teamTurns.mu.Unlock()
}

// beginTeamTurn records a running turn and returns the function that ends it.
func beginTeamTurn(f teamTurnFact) (end func()) {
	chat := teamChatKey(f.Chat)
	f.Chat = chat
	if f.Started.IsZero() {
		f.Started = time.Now()
	}
	teamTurns.mu.Lock()
	teamTurns.next++
	id := teamTurns.next
	if teamTurns.by[chat] == nil {
		teamTurns.by[chat] = map[uint64]teamTurnFact{}
	}
	teamTurns.by[chat][id] = f
	teamTurns.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			teamTurns.mu.Lock()
			delete(teamTurns.by[chat], id)
			if len(teamTurns.by[chat]) == 0 {
				delete(teamTurns.by, chat)
			}
			if teamTurns.failNext[chat] {
				delete(teamTurns.failNext, chat)
			} else {
				teamTurns.lastEnd[chat] = time.Now()
			}
			teamTurns.mu.Unlock()
		})
	}
}

// noteTeamTurnOK clears noteTeamTurnFailed: a later turn in the same run (a drained queued
// message) ended normally.
func noteTeamTurnOK(chat string) {
	teamTurns.mu.Lock()
	delete(teamTurns.failNext, teamChatKey(chat))
	teamTurns.mu.Unlock()
}

// teamTurnsOf returns the turns running in chat (any session, any engine).
func teamTurnsOf(chat string) []teamTurnFact {
	chat = teamChatKey(chat)
	teamTurns.mu.Lock()
	defer teamTurns.mu.Unlock()
	out := make([]teamTurnFact, 0, len(teamTurns.by[chat]))
	for _, f := range teamTurns.by[chat] {
		out = append(out, f)
	}
	return out
}

// teamTurnRunning: a turn is running in chat.
func teamTurnRunning(chat string) bool { return len(teamTurnsOf(chat)) > 0 }

// teamTurnEndedSince: a turn in chat ended at or after since (a turn ended by an API error does
// not count, noteTeamTurnFailed).
func teamTurnEndedSince(chat string, since time.Time) bool {
	chat = teamChatKey(chat)
	teamTurns.mu.Lock()
	defer teamTurns.mu.Unlock()
	at, ok := teamTurns.lastEnd[chat]
	return ok && !at.Before(since)
}

// teamTaskTurnStarted returns the board id of the task dispatched/working in workspace chat (0:
// none, or the state is unreadable) and moves a dispatched one to working: its first turn started
// (design §3.2, the engine's turn start is the event). The turn fact takes its task from here —
// the state record, not a title or the message text, says which task holds the workspace.
func (e *Engine) teamTaskTurnStarted(chat string) int {
	if e == nil || e.dataDir == "" {
		return 0
	}
	key := teamChatKey(chat)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		return 0
	}
	best := 0
	var bestAt time.Time
	for id, t := range st.Tasks {
		if teamTaskInWork(t.State) && t.WS == key && (best == 0 || t.Since.After(bestAt)) {
			best, bestAt = id, t.Since
		}
	}
	first := false // the task's first turn since it was handed to this workspace
	if best > 0 && st.Tasks[best].State == TeamTaskDispatched {
		if _, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: best, To: TeamTaskWorking, By: "turn start"}, time.Now()); err != nil {
			slog.Warn("team task: not moved to working at its turn start", "board", best, "error", err)
		} else {
			first = true
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if first && e.team != nil {
		go recordTeamTaskRequest(e.dataDir, e.team.dir, best, bestAt)
	}
	if first && e.timerScheduler != nil {
		e.timerScheduler.releaseTaskTimers(best) // its own wakes that came due while it was in no workspace
	}
	return best
}

// teamTurnOfTask: a turn of task id is running in chat.
func teamTurnOfTask(chat string, id int) bool {
	for _, f := range teamTurnsOf(chat) {
		if f.TaskID == id {
			return true
		}
	}
	return false
}

// teamTurnOfOtherTask: a turn running in chat belongs to a task other than id (a turn of no task
// does not count).
func teamTurnOfOtherTask(chat string, id int) bool {
	for _, f := range teamTurnsOf(chat) {
		if f.TaskID > 0 && f.TaskID != id {
			return true
		}
	}
	return false
}

// teamTurnOtherWorkspaceOfTask returns the canonical chat key (other than except) where a turn
// for task id is currently running, or empty when none is running elsewhere.
func teamTurnOtherWorkspaceOfTask(id int, except string) string {
	if id <= 0 {
		return ""
	}
	except = teamChatKey(except)
	teamTurns.mu.Lock()
	defer teamTurns.mu.Unlock()
	var hit string
	for chat, m := range teamTurns.by {
		if chat == except {
			continue
		}
		for _, f := range m {
			if f.TaskID == id && (hit == "" || chat < hit) {
				hit = chat
			}
		}
	}
	return hit
}

// clearTeamTurns drops active turn records for chat once its turns are stopped on give-back.
func clearTeamTurns(chat string) {
	chat = teamChatKey(chat)
	teamTurns.mu.Lock()
	delete(teamTurns.by, chat)
	teamTurns.mu.Unlock()
}
