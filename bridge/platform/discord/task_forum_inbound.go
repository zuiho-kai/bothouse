package discord

import (
	"log/slog"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// handleTaskForumReply runs after account/guild allowlists and before mention
// and thread-isolation routing. Only the team's persisted post map identifies
// a task; arbitrary threads with task-looking titles keep ordinary behavior.
//
// Being in a task post does not address non-owner bots: people talk to each other there.
// A message wakes this bot when it @-s or replies to it (or calls its name, #2121), or when a
// person posts an unaddressed comment (not @-ing/naming/replying to someone else) in the post
// whose owner is this bot (r.Owned).
func (p *Platform) handleTaskForumReply(s *discordgo.Session, m *discordgo.MessageCreate, botRoleID string) bool {
	if m.GuildID == "" {
		return false
	}
	p.mu.RLock()
	h, ok := p.eventHandler.(core.TaskForumInboundHandler)
	if !ok {
		h, ok = p.lifecycleHandler.(core.TaskForumInboundHandler)
	}
	p.mu.RUnlock()
	if !ok {
		return false
	}
	// Webhooks stay out unless test_webhook_people names them (asTestPerson already cleared
	// Author.Bot for those, as on every other route): test servers have no second human account.
	fromBot := m.Author.Bot || (m.WebhookID != "" && !p.testWebhookPeople[m.WebhookID])
	parent := channelParent(s, m.ChannelID)
	if parent == "" && fromBot && m.ID == m.ChannelID {
		// A forum post's opening message has the post's own ID; the post itself may not be in
		// gateway state yet.
		if api := p.boardSession(); api != nil {
			ch, err := api.Channel(m.ChannelID)
			if err != nil {
				slog.Warn("discord: forum post parent lookup failed", "channel", m.ChannelID, "error", err)
			} else {
				parent = ch.ParentID
			}
		}
	}
	r, known := h.ResolveTaskForumReply(p.Name(), m.GuildID, parent, m.ChannelID)
	if !known {
		// The opening message arrives before the post is saved: r says the thread is in a task
		// forum, where a bot's message calls no one. People's messages go the ordinary route.
		return r != nil && fromBot
	}
	if r == nil || fromBot {
		return true
	}
	mentioned, accept := p.humanReplyRoute(m, botRoleID, isDiscordBotMention(m, p.selfID(), botRoleID, p.respondToAtEveryoneAndHere))
	if !accept {
		slog.Debug("discord: ignoring task post message addressed elsewhere", "channel", m.ChannelID)
		return true
	}
	addressed := mentioned || nameCalled(m.Content, p.botName, teamBotNames(p.selfID())...)
	otherCalled := callsOther(m, p.selfID(), botRoleID)
	if !addressed && (!r.Owned || otherCalled) {
		slog.Debug("discord: ignoring task post message without bot mention", "channel", m.ChannelID)
		return true
	}
	if parent == "" {
		// Threads restored after reconnect may not yet be in gateway state. Use
		// the existing channel API, rather than guessing their parent from text.
		if api := p.boardSession(); api != nil {
			ch, err := api.Channel(m.ChannelID)
			if err != nil {
				slog.Warn("discord: task reply channel lookup failed", "channel", m.ChannelID, "error", err)
				return true
			}
			parent = ch.ParentID
		}
		if parent == "" {
			return true
		}
		if r2, matched := h.ResolveTaskForumReply(p.Name(), m.GuildID, parent, m.ChannelID); !matched || r2 == nil {
			return true
		} else {
			r = r2
		}
	}
	images, files, audio, missed := classifyAttachments(m.Attachments, downloadURL)
	content := core.WithMissedAttachments(m.Content, missed...)
	if m.ReferencedMessage != nil {
		content, images = applyReferencedMessage(m.ReferencedMessage, content, images, downloadURL)
	}
	p.dispatchMessage(&core.Message{
		SessionKey: p.makeSessionKey(m.ChannelID, m.Author.ID), Platform: p.Name(),
		ChannelID: m.ChannelID, MessageID: m.ID, UserID: m.Author.ID, UserName: m.Author.Username,
		Content: content, Images: images, Files: files, Audio: audio, Mentioned: true, TaskForum: r,
		ReplyCtx: replyContext{channelID: m.ChannelID, messageID: m.ID},
	})
	return true
}

// isTaskForumThread reports whether channelID is a task-forum post (restart catch-up leaves
// those to the task route; handleTaskForumReply dispatches by itself).
func (p *Platform) isTaskForumThread(s *discordgo.Session, guildID, channelID string) bool {
	if guildID == "" {
		return false
	}
	p.mu.RLock()
	h, ok := p.eventHandler.(core.TaskForumInboundHandler)
	if !ok {
		h, ok = p.lifecycleHandler.(core.TaskForumInboundHandler)
	}
	p.mu.RUnlock()
	if !ok {
		return false
	}
	_, known := h.ResolveTaskForumReply(p.Name(), guildID, channelParent(s, channelID), channelID)
	return known
}
