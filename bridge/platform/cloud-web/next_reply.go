package cloudweb

import (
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
