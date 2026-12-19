package cloudweb

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

type nextOrigin struct {
	platform         *Platform
	user, room, text string
	direct           bool
}

// Check the actual user frame. A generated event ID, an inferred reply address
// or a default room assignment cannot authorize a deferred task.
func (p *Platform) nextCommandOrigin(m *wireInboundMessage) *nextOrigin {
	text := strings.TrimSpace(m.Content)
	if !strings.HasPrefix(text, "/") || m.FromBot || m.Guest || m.Type != "message" || strings.TrimSpace(m.MsgID) == "" ||
		m.ChatID == "" || m.ReplyCtx != m.ChatID || strings.ContainsAny(m.ChatID, ":?") || m.Quote != "" || m.Note != "" || m.ReplyToID != "" ||
		len(m.Images) > 0 || len(m.Files) > 0 || m.Audio != nil {
		return nil
	}
	direct := strings.EqualFold(strings.TrimSpace(m.ChatType), "direct")
	explicit := m.singleMention || (len(m.Members) == 0 && m.Mentioned != nil && *m.Mentioned)
	if !direct && !(explicit && isGroupChat(m.ChatType)) {
		return nil
	}
	return &nextOrigin{p, m.UserID, m.ChatID, text, direct}
}

// NextReplyAllowed validates the original context. A later frame may replace
// the session's cached reply address, so do not reconstruct a deferred reply.
func (p *Platform) NextReplyAllowed(msg *core.Message) bool {
	if msg == nil || msg.Platform != p.name || msg.FromBot || msg.Guest || msg.Recalled || msg.AddressedElsewhere || p.isStopping() {
		return false
	}
	rc, ok := msg.ReplyCtx.(replyContext)
	if !ok || rc.next == nil || rc.next.platform != p || rc.MsgID != msg.MessageID || rc.SessionKey != msg.SessionKey || rc.ReplyCtx != msg.ChannelID {
		return false
	}
	src := rc.next
	if src.user != msg.UserID || src.room != msg.ChannelID || src.direct != msg.Direct || src.text != strings.TrimSpace(msg.Content) || (!msg.Direct && !msg.Mentioned) {
		return false
	}
	allow := p.allowFromCSV()
	return core.FirstAllowFrom(allow) != "" && core.AllowList(allow, src.user) && msg.SessionKey == buildSessionKey(p.name, src.room, src.user, p.shareInChannel, "")
}

// The DSH gateway stores ref_id as a permanent client key. Repeating the
// same task reply returns its previous row without another post or fanout.
func (p *Platform) sendNextReply(ctx context.Context, rc replyContext, event, stage, text string) error {
	if ctx.Err() != nil || !p.supportsReplyAck() || rc.next == nil || rc.next.platform != p || rc.MsgID != event ||
		rc.ReplyCtx == "" || rc.ReplyCtx != rc.next.room || strings.TrimSpace(text) == "" {
		return core.ErrTaskTextNotAccepted
	}
	payload, _ := json.Marshal([6]string{p.project, rc.SessionKey, rc.ReplyCtx, event, stage, text})
	ref := fmt.Sprintf("next-%x", sha256.Sum256(payload))
	id, err := p.sendTaskReply(ctx, rc, ref, text)
	if err != nil {
		return err
	}
	// Other CWIP servers may use opaque handles. DSH returns the numeric
	// database row ID, and an empty handle when no message was stored.
	ws, _ := p.tp.(*wsTransport)
	if p.localDSH || (ws != nil && ws.usesDSHChannels()) {
		if row, err := strconv.ParseUint(id, 10, 63); err != nil || row == 0 {
			return core.ErrTaskTextRejected
		}
	} else if id == "0" || strings.TrimSpace(id) == "" {
		return core.ErrTaskTextRejected
	}
	if rc.recordSent != nil {
		rc.recordSent(id)
	}
	return nil
}
