package core

import "crypto/rand"

// The revision identifies one activation, including an observed empty slot.
// Reopening the store invalidates confirmations from the previous process.
type sessionResetTarget struct {
	SessionKey string `json:"session_key"`
	SessionID  string `json:"session_id"`
	Revision   string `json:"revision"`
}

type confirmedSessionReset struct {
	target  sessionResetTarget
	manager *SessionManager
	result  func(activeID string, ok bool)
}

func (sm *SessionManager) setActiveLocked(key, id string) {
	if sm.activeSession[key] == id {
		return
	}
	sm.activation[key] = rand.Text()
	if id == "" {
		delete(sm.activeSession, key)
	} else {
		sm.activeSession[key] = id
	}
}

func (sm *SessionManager) resetTargetLocked(key string) sessionResetTarget {
	revision := sm.activation[key]
	if revision == "" {
		revision = sm.resetEpoch
	}
	return sessionResetTarget{SessionKey: key, SessionID: sm.activeSession[key], Revision: revision}
}

func (sm *SessionManager) resetTarget(key string) sessionResetTarget {
	sm.mu.RLock()
	defer sm.mu.RUnlock()
	return sm.resetTargetLocked(key)
}

func (request *confirmedSessionReset) apply(e *Engine, sm *SessionManager, interactiveKey, key, name, reason string) bool {
	// Capture the identities before checking the activation. Cleanup must not
	// detach a replacement that another turn installed during a slow Close.
	e.interactiveMu.Lock()
	state, compact := e.interactiveStates[interactiveKey], e.nativeCompactions[interactiveKey]
	e.interactiveMu.Unlock()

	sm.mu.Lock()
	current := sm.resetTargetLocked(key)
	if request.manager != sm || request.target != current || sm.resetting[key] {
		sm.mu.Unlock()
		request.result(current.SessionID, false)
		return false
	}
	sm.resetting[key] = true
	e.dropPendingReset(key)
	sm.mu.Unlock()

	if compact != nil {
		compact.cancel()
	}
	if state != nil {
		e.cleanupInteractiveState(interactiveKey, state)
	}

	sm.mu.Lock()
	delete(sm.resetting, key)
	current = sm.resetTargetLocked(key)
	if current != request.target {
		sm.mu.Unlock()
		request.result(current.SessionID, false)
		return false
	}
	fresh, sealFrom := sm.finishNewSessionLocked(e.agent, key, name, reason)
	sm.mu.Unlock()
	if sealFrom != "" {
		go e.sealWriteAhead(key, sealFrom, fresh)
	}
	request.result(fresh.ID, true)
	return true
}
