package core

import (
	"log/slog"
)

// The start of a turn (#2711). From the moment a turn takes the session lock the chat is busy, but the backend
// has not been sent anything yet: the bridge may be opening a new session (context too big, cold cache), sealing
// the old one, writing the handoff, starting the CLI. That took 62 s on 2026-12-10 (彩虹猫, a 33.8 万 token
// handoff whose minutes timed out). A message the gate put into that turn went to the backend as a mid-turn
// message: an ACP backend refused it ("antigravity: no turn running") and it queued behind the whole turn; Claude
// Code would have read it as a turn of its own before the real prompt. Now it is held here and goes out with the
// turn's first prompt, so this turn answers it.
//
// The hold belongs to the conversation whose turn is being prepared, so it lives on the Session (preTurn there)
// and the helpers below are package functions: Engine is under a size ratchet (engine_shape_test.go) that only
// goes down, so a feature brings its own state and its own functions instead of landing on Engine.

// preTurnInput is one message held for the first prompt of the turn being prepared.
type preTurnInput struct {
	content  string // the text as the injection would have sent it (sender header and all)
	replyCtx any
	images   []ImageAttachment
	files    []FileAttachment
	platform Platform
	msg      *Message // the original message, queued as-is if the turn ends before sending (only these are held)
}

// preTurnHold is one conversation's hold, on the Session while its turn is being prepared; guarded by Session.mu.
// open is false between turns and once the first prompt has gone out.
type preTurnHold struct {
	open  bool
	items []preTurnInput
}

// openPreTurn starts holding: from now until takePreTurn, an inject into this conversation waits for its first
// prompt. Only the turn holding the session lock can call it, so one hold exists per conversation at a time.
func openPreTurn(s *Session) {
	s.mu.Lock()
	s.preTurn = preTurnHold{open: true}
	s.mu.Unlock()
}

// holdForStartingTurn keeps in for the first prompt of this conversation's turn when that turn has not sent it
// yet. held is false when no turn is being prepared there (inject the normal way); fresh is true when the turn is
// opening a new session.
func holdForStartingTurn(s *Session, interactiveKey string, in preTurnInput) (held, fresh bool) {
	s.mu.Lock()
	h := &s.preTurn
	if h.open {
		h.items = append(h.items, in)
	}
	s.mu.Unlock()
	if !h.open {
		return false, false
	}
	fresh = s.handoffInFlight()
	slog.Info("gate: message held for the first prompt of the turn being prepared",
		"interactive_key", interactiveKey, "len", len(in.content), "fresh_session", fresh)
	return true, fresh
}

// takePreTurn ends holding and returns what was held. Called right before the first prompt is sent, and once
// more when the turn ends (anything still there then was never sent).
func takePreTurn(s *Session) []preTurnInput {
	s.mu.Lock()
	h := s.preTurn
	s.preTurn = preTurnHold{}
	s.mu.Unlock()
	if !h.open {
		return nil
	}
	return h.items
}

// mergePreTurn adds the held messages to the first prompt and records their reply contexts like an injected
// message's (the turn's answer carries them).
func mergePreTurn(s *Session, state *interactiveState, interactiveKey, prompt string, images []ImageAttachment, files []FileAttachment) (string, []ImageAttachment, []FileAttachment) {
	items := takePreTurn(s)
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
			state.injectedReplyCtxs = append(state.injectedReplyCtxs, &injectedReply{
				ctx:   in.replyCtx,
				human: isHumanMidTurnInput(in.msg),
			})
		}
		state.mu.Unlock()
	}
	slog.Info("turn start: held messages merged into the first prompt", "interactive_key", interactiveKey, "count", len(items))
	return prompt, images, files
}

// requeuePreTurn queues messages held for a turn that ended without sending its prompt; they run next, like any
// message queued behind a turn.
func requeuePreTurn(e *Engine, interactiveKey string, items []preTurnInput) {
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
func injectOrHold(e *Engine, p Platform, s *Session, msg *Message, interactiveKey, content string, images []ImageAttachment, files []FileAttachment) injectResult {
	if e.next != nil && msg.nativeOrigin && nextReceiptReply(msg.ReplyCtx) {
		return injectFailed // queue separately so this reply gets its own intake
	}
	return injectInto(e, s, interactiveKey, preTurnInput{content: content, replyCtx: msg.ReplyCtx, images: images, files: files, platform: p, msg: msg})
}

// insertReceipt is the line a person gets for r; plain is the receipt of a mid-turn insert.
func insertReceipt(e *Engine, r injectResult, plain string) string {
	if r == injectHeldFresh {
		return e.i18n.T(MsgInsertedIntoFreshSession)
	}
	return plain
}
