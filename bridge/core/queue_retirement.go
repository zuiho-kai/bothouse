package core

// A worker that retires its interactiveState (agent exit, cleanup) still holds
// the Session for a moment. A message accepted in that moment queues on a fresh
// placeholder state the worker's own final queue check never looks at.

// queueAwaitsStartLocked reports whether state holds queued messages and no agent
// process has been started for them, so whoever holds the session must start one.
// A stopped state or a failed start is terminal. Caller holds state.mu.
func queueAwaitsStartLocked(state *interactiveState) bool {
	return state.agentSession == nil && len(state.pendingMessages) > 0 &&
		(state.agentCloseDone != nil || (!state.stopped && state.startErr == ""))
}

// queueOwnedBy reports whether session is the one first was queued for. After
// /new a worker of the replaced session must leave the new session's queue alone.
// A cron/timer side session is never its key's active session but owns its queue.
func queueOwnedBy(sessions *SessionManager, session *Session, interactiveKey string, first queuedMessage) bool {
	active := sessions.ActiveSessionID(first.msgSessionKey)
	return active == "" || active == session.ID || isScheduledSideKey(interactiveKey)
}

// startRetiredQueue runs after a worker has released session. Enqueue appends
// and then tries the session lock; this releases the lock and then looks at the
// queue, so for every order of the two at least one of them sees the message and
// gets the lock (or a newer worker holds it and drains the queue itself).
func startRetiredQueue(e *Engine, session *Session, sessions *SessionManager, interactiveKey string, agent Agent, workspaceDir string) {
	if e.ctx.Err() != nil {
		return
	}
	e.interactiveMu.Lock()
	state := e.interactiveStates[interactiveKey]
	e.interactiveMu.Unlock()
	if state == nil {
		return
	}
	state.mu.Lock()
	waiting := queueAwaitsStartLocked(state) && queueOwnedBy(sessions, session, interactiveKey, state.pendingMessages[0])
	state.mu.Unlock()
	if !waiting || !session.TryLock() {
		return
	}
	if agent == nil {
		agent = e.agent
	}
	if !e.startMessageWorker(func() { e.drainOrphanedQueue(session, sessions, interactiveKey, agent, workspaceDir) }) {
		session.Unlock()
	}
}
