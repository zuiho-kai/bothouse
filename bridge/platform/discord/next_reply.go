package discord

import (
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// Only the live MessageCreate path supplies this. A reconstructed context,
// history replay, webhook or another instance cannot authorize a deferred task.
type nextOrigin struct {
	platform               *Platform
	bot, guild, user, text string
}

func (p *Platform) nextCommandOrigin(m *discordgo.MessageCreate, raw, role string) *nextOrigin {
	text := strings.TrimSpace(m.Content)
	if text == "" || m.Type != discordgo.MessageTypeDefault || m.MessageReference != nil || m.ReferencedMessage != nil ||
		m.WebhookID != "" || len(m.Attachments) > 0 || strings.TrimSpace(m.ID) == "" || m.ChannelID == "" || m.Author.ID == "" {
		return nil
	}
	bot := p.selfID()
	if bot == "" {
		return nil
	}
	if m.GuildID != "" && (m.MentionEveryone || !hasExplicitDiscordBotMention(raw, bot, role) || otherMentionRe.MatchString(stripDiscordMentionWithRole(raw, bot, role))) {
		return nil
	}
	return &nextOrigin{p, bot, m.GuildID, m.Author.ID, text}
}

// NextReplyAllowed rechecks the sender and exact return address against live
// settings, both before accepting a task and just before replying.
func (p *Platform) NextReplyAllowed(msg *core.Message) bool {
	if msg == nil || msg.Platform != p.Name() || msg.FromBot || msg.Guest || msg.Recalled || p.isStopping() {
		return false
	}
	rc, ok := msg.ReplyCtx.(replyContext)
	if !ok || rc.next == nil || rc.next.platform != p || rc.notice || rc.messageID != msg.MessageID ||
		rc.msgChannelID != msg.ChannelID || rc.targetChannelID() != msg.ChannelID {
		return false
	}
	src := rc.next
	if src.user != msg.UserID || src.text != strings.TrimSpace(msg.Content) || msg.Direct != (src.guild == "") || (!msg.Direct && !msg.Mentioned) {
		return false
	}
	session := p.makeSessionKey(msg.ChannelID, msg.UserID)
	if rc.threadID != "" {
		session = p.threadSessionKey(msg.ChannelID, msg.UserID)
	}
	policy := p.accessPolicy()
	if session != msg.SessionKey || !p.guildAllowedIn(src.guild, policy.allowGuilds) ||
		dmDeniedIn(src.guild, msg.UserID, policy.dmDenyFrom) || !core.AllowList(policy.allowFrom, msg.UserID) {
		return false
	}
	p.identityMu.RLock()
	defer p.identityMu.RUnlock()
	named := core.FirstAllowFrom(policy.allowFrom) != ""
	ownerDM := msg.Direct && strings.TrimSpace(policy.allowFrom) == "*" && p.applicationOwner.app == src.bot && p.applicationOwner.user == src.user
	return p.botID == src.bot && (named || ownerDM)
}

// NextWorkOwner limits local development to the verified application owner
// in a DM. The engine may also admit an explicitly configured administrator.
func (p *Platform) NextWorkOwner(msg *core.Message) bool {
	p.identityMu.RLock()
	defer p.identityMu.RUnlock()
	return msg.Direct && p.applicationOwner.app == p.botID && p.applicationOwner.user == msg.UserID
}
