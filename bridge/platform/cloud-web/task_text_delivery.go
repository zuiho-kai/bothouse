package cloudweb

import (
	"context"

	"github.com/chenhg5/cc-connect/core"
)

func (p *Platform) PrepareTaskText(text string) []string { return []string{text} }

func (p *Platform) TaskTextDeduplicated() bool { return true }

func (p *Platform) SendTaskTextPart(ctx context.Context, target, key, text string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", core.ErrTaskTextNotAccepted
	}
	if k, ok := p.tp.(interface{ CapabilitiesKnown() bool }); ok && !k.CapabilitiesKnown() {
		return "", core.ErrTaskTextNotAccepted
	}
	if ws, ok := p.tp.(*wsTransport); ok {
		ws.mu.RLock()
		connected := ws.conn != nil
		ws.mu.RUnlock()
		if !connected {
			return "", core.ErrTaskTextNotAccepted
		}
	}
	rctx, err := p.ReconstructReplyCtx(target)
	if err != nil {
		return "", core.ErrTaskTextRejected
	}
	rc, err := parseReplyCtx(rctx)
	if err != nil {
		return "", core.ErrTaskTextRejected
	}
	return p.sendTaskReply(ctx, rc, key, text)
}

// Next keeps the original live address. Persisted task text reconstructs it
// above. Both require a matching gateway acknowledgement before proceeding.
func (p *Platform) sendTaskReply(ctx context.Context, rc replyContext, key, text string) (string, error) {
	waiter, ok := p.tp.(previewWaiter)
	if !ok {
		return "", core.ErrTaskTextRejected
	}
	wait := waiter.expectPreviewAck(key)
	frame := map[string]any{"type": "reply", "session_key": rc.SessionKey, "reply_ctx": rc.ReplyCtx, "content": text, "format": "text", "ref_id": key}
	if err := p.sendWire(ctx, frame); err != nil {
		_, _ = wait(0)
		return "", err
	}
	id, err := wait(p.outboxAckWait())
	if err == nil && id == "" {
		return "", core.ErrTaskTextRejected
	}
	return id, err
}
