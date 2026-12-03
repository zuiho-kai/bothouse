package core

import (
	"context"
	"errors"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	bridgePrivateTextV1       = "private_text_turn_v1"
	bridgePrivateTextMaxParts = 32
)

// This state lives on an inbound message. It cannot be recovered on a later
// registration, including one with the same platform name.
type bridgeTurnReceipt struct {
	mu               sync.Mutex
	invalid          bool
	adapter          *bridgeAdapter
	session, ref, id string
	parts            int
	ended, sentQueue bool
	merged           []*bridgeTurnReceipt
	media            *bridgeTurnMedia
}

func bridgeReceipt(v any) *bridgeTurnReceipt {
	if rc, ok := v.(*bridgeReplyCtx); ok && rc != nil {
		return rc.receipt
	}
	return nil
}

func markBridgeText(v any) any {
	if rc, ok := v.(*bridgeReplyCtx); ok && rc != nil && rc.TrackedID != "" && rc.receipt != nil {
		copy := *rc
		copy.committed = true
		return &copy
	}
	return v
}

// Route all output for a tracked origin through its captured websocket.
// Never perform the legacy platform-name lookup for an expired handle.
func (bp *BridgePlatform) sendReplyFrame(rc *bridgeReplyCtx, frame map[string]any) error {
	if rc.TrackedID == "" {
		return bp.server.sendToAdapter(rc.Platform, frame)
	}
	if rc.receipt == nil {
		return errors.New("bridge: tracked reply connection expired")
	}
	a := rc.receipt.adapter
	return writeJSON(a.conn, &a.writeMu, frame)
}

func (r *bridgeTurnReceipt) write(frame map[string]any) error {
	frame["session_key"], frame["reply_ctx"], frame["msg_id"] = r.session, r.ref, r.id
	if r.media != nil {
		return r.adapter.writeMediaFrame(frame)
	}
	return writeJSON(r.adapter.conn, &r.adapter.writeMu, frame)
}

func (r *bridgeTurnReceipt) queued() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.adapter == nil || r.ended || r.sentQueue {
		return nil
	}
	if err := r.write(map[string]any{"type": "private_text_turn", "event": "queued"}); err != nil {
		return err
	}
	r.sentQueue = true
	return nil
}

func (r *bridgeTurnReceipt) part(text string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.ended {
		return errors.New("bridge: private text turn already ended")
	}
	if r.invalid || strings.TrimSpace(text) == "" || utf8.RuneCountInString(text) > 4000 || r.parts >= bridgePrivateTextMaxParts {
		r.invalid = true
		return errors.New("bridge: private reply exceeds text or part limit")
	}
	if err := r.write(map[string]any{"type": "reply", "format": "text", "content": text, "part": r.parts + 1}); err != nil {
		r.invalid = true
		return err
	}
	r.parts++
	return nil
}

func attachBridgeMerged(target, input any) any {
	other := bridgeReceipt(input)
	rc, ok := target.(*bridgeReplyCtx)
	if !ok || rc == nil || other == nil {
		return target
	}
	if rc.receipt == nil {
		copied := *rc
		copied.receipt = &bridgeTurnReceipt{}
		rc = &copied
	}
	r := rc.receipt
	r.mu.Lock()
	defer r.mu.Unlock()
	if r != other && !r.ended {
		for _, member := range r.merged {
			if member == other {
				return rc
			}
		}
		r.merged = append(r.merged, other)
	}
	return rc
}

func finishBridgeText(ctx context.Context, v any, outcome string) {
	if r := bridgeReceipt(v); r != nil {
		_ = authorizedOutput(ctx, func() error { return r.end(outcome) })
	}
}

func (r *bridgeTurnReceipt) end(outcome string) error {
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return nil
	}
	r.ended = true
	if r.invalid || (outcome == "merged" && r.parts != 0) {
		outcome = "failed"
	}
	if outcome == "nonempty_result" {
		outcome = "answered"
		if r.parts == 0 && r.adapter != nil {
			outcome = "failed"
		}
	}
	if outcome == "result" {
		outcome = "no_text"
		if r.parts > 0 {
			outcome = "answered"
		}
	}
	var err error
	if r.adapter != nil {
		frame := map[string]any{"type": "private_text_turn", "event": "end", "outcome": outcome, "parts": r.parts}
		if ids := r.media.pendingIDs(); len(ids) > 0 {
			frame["media_pending"] = ids
		}
		err = r.write(frame)
	}
	merged := r.merged
	r.merged = nil
	r.mu.Unlock()
	if outcome == "answered" || outcome == "no_text" {
		outcome = "merged"
		if err != nil {
			outcome = "failed"
		}
	}
	for _, other := range merged {
		if e := other.end(outcome); e != nil && err == nil {
			err = e
		}
	}
	return err
}

// MergeInjectedReply preserves the detached input's terminal receipt without
// copying the running turn's answer into its conversation.
func (*BridgePlatform) MergeInjectedReply(owner, input any) any {
	return attachBridgeMerged(owner, input)
}

func failBridgeTextMessage(e *Engine, msg *Message) {
	if bridgeReceipt(msg.ReplyCtx) == nil {
		return
	}
	if ctx, err := e.turnOutputContext(msg.authorization); err == nil {
		finishBridgeText(ctx, msg.ReplyCtx, "failed")
	}
}
