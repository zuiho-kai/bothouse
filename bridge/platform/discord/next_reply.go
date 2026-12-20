package discord

import (
	"context"
	"crypto/sha256"
	"slices"
	"strings"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// Only the live MessageCreate path supplies this. A reconstructed context,
// history replay, webhook or another instance cannot authorize a deferred task.
type nextOrigin struct {
	platform               *Platform
	bot, guild, user, text string
	followup               string
	receipt                nextReceipt
	inputs                 []nextUpload
}

type nextReceipt struct {
	message, id string
	revision    int
}

// Only a confirmed delivery with a single queue target can be followed up.
// Never recover a job ID from the bot's prose, quoted text or progress lists.
func (p *Platform) rememberNextReceipt(ctx context.Context, rc replyContext, message string) {
	id, revision := core.NextReceipt(ctx)
	if id == "" {
		return
	}
	src := rc.next
	p.nextReceipts.Store([5]string{src.bot, src.guild, rc.channelID, src.user, message}, nextReceipt{message, id, revision})
}

// Do not retain potentially large attachment bodies in cached reply contexts.
// A turn merged with unrelated channel history must not authorize extra inputs.
type nextUpload struct {
	name string
	sum  [sha256.Size]byte
}

func nextUploads(files []core.FileAttachment, images []core.ImageAttachment) []nextUpload {
	var uploads []nextUpload
	for _, file := range files {
		uploads = append(uploads, nextUpload{file.FileName, sha256.Sum256(file.Data)})
	}
	for _, image := range images {
		uploads = append(uploads, nextUpload{image.FileName, sha256.Sum256(image.Data)})
	}
	return uploads
}

func (p *Platform) nextCommandOrigin(m *discordgo.MessageCreate, raw, role string, files []core.FileAttachment, images []core.ImageAttachment) *nextOrigin {
	if strings.TrimSpace(m.Content) == "" ||
		m.WebhookID != "" || len(m.Attachments) != len(files)+len(images) || strings.TrimSpace(m.ID) == "" || m.ChannelID == "" || m.Author.ID == "" {
		return nil
	}
	bot := p.selfID()
	if bot == "" {
		return nil
	}
	if m.GuildID != "" && (m.MentionEveryone || otherMentionRe.MatchString(stripDiscordMentionWithRole(raw, bot, role))) {
		return nil
	}
	src := &nextOrigin{platform: p, bot: bot, guild: m.GuildID, user: m.Author.ID}
	if m.Type == discordgo.MessageTypeDefault && m.MessageReference == nil && m.ReferencedMessage == nil {
		if m.GuildID != "" && !hasExplicitDiscordBotMention(raw, bot, role) {
			return nil
		}
		if len(m.Attachments) > 0 {
			text := strings.TrimSpace(m.Content)
			if strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
				return nil
			}
			src.inputs = nextUploads(files, images)
		}
		return src
	}
	if len(m.Attachments) > 0 {
		return nil
	}
	ref, link := m.ReferencedMessage, m.MessageReference
	if m.Type != discordgo.MessageTypeReply || ref == nil || link == nil || ref.ID == "" || ref.ID != link.MessageID ||
		ref.ChannelID != m.ChannelID || ref.Author == nil || !ref.Author.Bot || ref.Author.ID != bot || ref.WebhookID != "" {
		return nil
	}
	text := strings.TrimSpace(raw)
	if m.GuildID != "" {
		text = stripDiscordMentionWithRole(raw, bot, role)
	}
	if text == "" || strings.HasPrefix(text, "/") || strings.HasPrefix(text, "!") {
		return nil
	}
	value, ok := p.nextReceipts.Load([5]string{bot, m.GuildID, m.ChannelID, m.Author.ID, ref.ID})
	if !ok {
		return nil
	}
	src.receipt, src.followup = value, text
	return src
}

// An authenticated reply needs its own turn even when the chat is busy.
func (rc replyContext) NextReceiptReply() bool {
	return rc.next != nil && rc.next.followup != ""
}

// NextFollowupSource returns only this person's new text and the trusted
// receipt identity. The queue still checks ownership and current revision.
func (p *Platform) NextFollowupSource(msg *core.Message) (text, id string, revision int, ok bool) {
	if !p.NextReplyAllowed(msg) || msg.Reference == nil {
		return "", "", 0, false
	}
	src := msg.ReplyCtx.(replyContext).next
	if src.followup == "" || msg.Reference.ID != src.receipt.message || msg.Reference.ChannelID != msg.ChannelID {
		return "", "", 0, false
	}
	return src.followup, src.receipt.id, src.receipt.revision, true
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
	if !slices.Equal(src.inputs, nextUploads(msg.Files, msg.Images)) {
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
