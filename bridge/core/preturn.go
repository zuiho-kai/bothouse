package core

import (
	"log/slog"
	"sync"
)

// The start of a turn (#2711). From the moment a turn takes the session lock the chat is busy, but the backend
// has not been sent anything yet: the bridge may be opening a new session (context too big, cold cache), sealing
// the old one, writing the handoff, starting the CLI. That took 62 s on 2026-12-10 (彩虹猫, a 33.8 万 token
// handoff whose minutes timed out). A message the gate put into that turn went to the backend as a mid-turn
// message: an ACP backend refused it ("antigravity: no turn running") and it queued behind the whole turn; Claude
// Code would have read it as a turn of its own before the real prompt. Now it is held here and goes out with the
// turn's first prompt, so this turn answers it.

// preTurnInput is one message held for the first prompt of the turn being prepared.
type preTurnInput struct {
	content  string // the text as the injection would have sent it (sender header and all)
	replyCtx any
	images   []ImageAttachment
	files    []FileAttachment
	platform Platform
	msg      *Message // the original message, queued as-is if the turn ends before sending (only these are held)
}

// preTurnHold is the held input of one conversation's turn being prepared.
type preTurnHold struct {
	session *Session
	items   []preTurnInput
}

// preTurnState is the engine's side: the open holds, by interactive key.
type preTurnState struct {
	mu    sync.Mutex
	holds map[string]*preTurnHold
}

// openPreTurn starts holding: from now until takePreTurn, an inject into interactiveKey's turn waits for its
// first prompt. session tells whether a new session is being opened (the receipt says so).
func (e *Engine) openPreTurn(interactiveKey string, session *Session) {
	e.preTurn.mu.Lock()
	defer e.preTurn.mu.Unlock()
	if e.preTurn.holds == nil {
		e.preTurn.holds = map[string]*preTurnHold{}
	}
	e.preTurn.holds[interactiveKey] = &preTurnHold{session: session}
}

// holdForStartingTurn keeps in for the first prompt of interactiveKey's turn when that turn has not sent it yet.
// held is false when no turn is being prepared there (inject the normal way); fresh is true when the turn is
// opening a new session.
func (e *Engine) holdForStartingTurn(interactiveKey string, in preTurnInput) (held, fresh bool) {
	e.preTurn.mu.Lock()
	h := e.preTurn.holds[interactiveKey]
	if h != nil {
		h.items = append(h.items, in)
	}
	e.preTurn.mu.Unlock()
	if h == nil {
		return false, false
	}
	fresh = h.session != nil && h.session.handoffInFlight()
	slog.Info("gate: message held for the first prompt of the turn being prepared",
		"interactive_key", interactiveKey, "len", len(in.content), "fresh_session", fresh)
	return true, fresh
}

// takePreTurn ends holding and returns what was held. Called right before the first prompt is sent, and once
// more when the turn ends (anything still there then was never sent).
func (e *Engine) takePreTurn(interactiveKey string) []preTurnInput {
	e.preTurn.mu.Lock()
	defer e.preTurn.mu.Unlock()
	h := e.preTurn.holds[interactiveKey]
	if h == nil {
		return nil
	}
	delete(e.preTurn.holds, interactiveKey)
	return h.items
}

// mergePreTurn adds the held messages to the first prompt and records their reply contexts like an injected
// message's (the turn's answer carries them).
func (e *Engine) mergePreTurn(state *interactiveState, interactiveKey, prompt string, images []ImageAttachment, files []FileAttachment) (string, []ImageAttachment, []FileAttachment) {
	items := e.takePreTurn(interactiveKey)
	if len(items) == 0 {
		return prompt, images, files
	}
	for _, in := range items {
		prompt += "\n\n" + in.content
		images = append(images, in.images...)
		files = append(files, in.files...)
	}
	if state != nil {
		state.mu.Lock()
		for _, in := range items {
			state.injectedReplyCtxs = append(state.injectedReplyCtxs, &injectedReply{ctx: in.replyCtx})
		}
		state.mu.Unlock()
	}
	slog.Info("turn start: held messages merged into the first prompt", "interactive_key", interactiveKey, "count", len(items))
	return prompt, images, files
}

// requeuePreTurn queues messages held for a turn that ended without sending its prompt; they run next, like any
// message queued behind a turn.
func (e *Engine) requeuePreTurn(interactiveKey string, items []preTurnInput) {
	for _, in := range items {
		if in.msg == nil || in.platform == nil {
			continue // only a person's message is held (injectInto)
		}
		out := e.enqueueForBusySession(in.platform, in.msg, interactiveKey, nil)
		slog.Info("turn start: held message queued, the turn ended before sending", "interactive_key", interactiveKey, "outcome", out)
	}
}

// handoffInFlight: a handoff to a new session is pending or taken by a turn not yet sent.
func (s *Session) handoffInFlight() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.HandoffFrom != "" || s.handoffTaken[0] != ""
}

// injectResult is what injectOrHold did with a message.
type injectResult int

const (
	injectFailed    injectResult = iota // not taken: queue it
	injectSent                          // written into the running turn
	injectHeld                          // held for the first prompt of the turn being prepared
	injectHeldFresh                     // held, and that turn is opening a new session
)

// injectOrHold is injectIntoRunningTurn for a person's message: msg is queued as-is if the turn it was held for
// ends before sending.
func (e *Engine) injectOrHold(p Platform, msg *Message, interactiveKey, content string, images []ImageAttachment, files []FileAttachment) injectResult {
	return e.injectInto(interactiveKey, preTurnInput{content: content, replyCtx: msg.ReplyCtx, images: images, files: files, platform: p, msg: msg})
}

// insertReceipt is the line a person gets for r; plain is the receipt of a mid-turn insert.
func (e *Engine) insertReceipt(r injectResult, plain string) string {
	if r == injectHeldFresh {
		return e.i18n.T(MsgInsertedIntoFreshSession)
	}
	return plain
}
