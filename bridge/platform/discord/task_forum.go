package discord

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/core/model"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// maomao fork: one task forum per existing Discord category (user 2026-11-15),
// one post per task-board item. core/team_task_forum.go decides
// what each post says and which state tag it wears; this file only talks to Discord.

var _ model.TaskForumPoster = (*Platform)(nil)

// taskForumName retains the existing forum name within each category.
const taskForumName = "任务"
const taskForumTopic = "本类别的任务，一件活一个帖子。点「等你拍板」筛选；进帖回话可答复、补充要求、暂停或重开。"

// taskForumAPI is the part of discordgo the forum uses; tests inject a fake.
type taskForumAPI interface {
	workspaceAPI
	ForumThreadStartComplex(channelID string, threadData *discordgo.ThreadStart, messageData *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Channel, error)
	MessageThreadStartComplex(channelID, messageID string, data *discordgo.ThreadStart, options ...discordgo.RequestOption) (*discordgo.Channel, error)
	ChannelMessageEditComplex(m *discordgo.MessageEdit, options ...discordgo.RequestOption) (*discordgo.Message, error)
	ChannelMessageSendComplex(channelID string, data *discordgo.MessageSend, options ...discordgo.RequestOption) (*discordgo.Message, error)
	GuildThreadsActive(guildID string, options ...discordgo.RequestOption) (*discordgo.ThreadsList, error)
}

func (p *Platform) taskForumSession() (taskForumAPI, error) {
	if s := p.boardSession(); s != nil {
		return rateGuardedSession{s}, nil
	}
	return nil, fmt.Errorf("discord: task forum: not connected: %w", core.ErrPlatformNotReady)
}

// TaskForumScope reads gateway state first, which follows channel moves. It
// never creates categories or infers a category from a channel's name.
func (p *Platform) TaskForumScope(ctx context.Context, chat string) (model.TaskForum, error) {
	session := p.boardSession()
	if session == nil {
		return model.TaskForum{}, fmt.Errorf("discord: task forum: not connected: %w", core.ErrPlatformNotReady)
	}
	ch, err := session.State.Channel(chat)
	if err != nil {
		ch, err = session.Channel(chat, discordgo.WithContext(ctx))
	}
	if err != nil {
		return model.TaskForum{}, unrecoverableErr(err)
	}
	if ch.IsThread() {
		parent := ch.ParentID
		ch, err = session.State.Channel(parent)
		if err != nil {
			ch, err = session.Channel(parent, discordgo.WithContext(ctx))
		}
		if err != nil {
			return model.TaskForum{}, unrecoverableErr(err)
		}
	}
	var cat *discordgo.Channel
	if ch.ParentID != "" {
		if cat, err = session.State.Channel(ch.ParentID); err != nil {
			cat, _ = session.Channel(ch.ParentID, discordgo.WithContext(ctx))
		}
	}
	return taskForumScope(ch, cat)
}

// The workspace category never gets a task forum (user 2026-11-16「工作区不应该开任务论坛，聊天区按分类开」):
// a source resolving there is reported as ErrTaskForumWorkspaceCategory so core uses a chat channel instead.
func taskForumScope(ch, cat *discordgo.Channel) (model.TaskForum, error) {
	if ch.GuildID == "" {
		return model.TaskForum{}, core.ErrNotTeamChannel
	}
	if cat != nil && cat.Name == workspaceCategoryName {
		return model.TaskForum{}, core.ErrTaskForumWorkspaceCategory
	}
	if privateChannel(ch) {
		return model.TaskForum{GuildID: ch.GuildID, CategoryID: ch.ParentID, Channel: ch.ID}, nil
	}
	if ch.ParentID == "" {
		return model.TaskForum{}, core.ErrTaskForumCategoryRequired
	}
	return model.TaskForum{GuildID: ch.GuildID, CategoryID: ch.ParentID}, nil
}

// privateChannel: @everyone may not view the channel. Its posts become threads in the channel
// itself: a category forum is shared by every channel of the category and a forum post cannot
// be private, while a thread follows its channel's permissions (user 11-24「把帖子变成私密帖吧，
// 如果是那种私人频道的话」).
func privateChannel(ch *discordgo.Channel) bool {
	if ch == nil || ch.Type != discordgo.ChannelTypeGuildText {
		return false
	}
	for _, o := range ch.PermissionOverwrites {
		if o != nil && o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == ch.GuildID && o.Deny&discordgo.PermissionViewChannel != 0 {
			return true
		}
	}
	return false
}

// TaskForumForPost recovers a persisted post's actual parent, independently of
// where its source chat lives now. Old posts are never moved or recreated.
func (p *Platform) TaskForumForPost(ctx context.Context, thread string, tags []string) (model.TaskForum, error) {
	api, err := p.taskForumSession()
	if err != nil {
		return model.TaskForum{}, err
	}
	ch, err := api.Channel(thread, discordgo.WithContext(ctx))
	if err != nil {
		return model.TaskForum{}, unrecoverableErr(err)
	}
	if !ch.IsThread() {
		return model.TaskForum{}, fmt.Errorf("discord: task post %s is not a thread", thread)
	}
	forum, err := api.Channel(ch.ParentID, discordgo.WithContext(ctx))
	if err != nil {
		return model.TaskForum{}, unrecoverableErr(err)
	}
	if forum.Type == discordgo.ChannelTypeGuildText {
		return model.TaskForum{ID: forum.ID, GuildID: forum.GuildID, CategoryID: forum.ParentID, Channel: forum.ID}, nil
	}
	if forum.Type != discordgo.ChannelTypeGuildForum {
		return model.TaskForum{}, fmt.Errorf("discord: post %s parent is not a forum", thread)
	}
	ids, err := ensureForumTags(api, forum, tags, discordgo.WithContext(ctx))
	if err != nil {
		return model.TaskForum{}, unrecoverableErr(p.missingPermissionErrIn(err, permManageChannels, forum.ID))
	}
	return model.TaskForum{ID: forum.ID, GuildID: forum.GuildID, CategoryID: forum.ParentID, Tags: ids}, nil
}

// EnsureTaskForum implements model.TaskForumPoster.
func (p *Platform) EnsureTaskForum(ctx context.Context, chatChannelID, remembered string, tags []string) (model.TaskForum, error) {
	api, err := p.taskForumSession()
	if err != nil {
		return model.TaskForum{}, err
	}
	f, err := p.ensureTaskForum(api, chatChannelID, remembered, tags, discordgo.WithContext(ctx))
	return f, unrecoverableErr(workspaceErr(p.missingPermissionErrIn(err, permManageChannels, chatChannelID)))
}

func (p *Platform) ensureTaskForum(api taskForumAPI, chatChannelID, remembered string, tags []string, options ...discordgo.RequestOption) (model.TaskForum, error) {
	ch, err := api.Channel(chatChannelID, options...)
	if err != nil {
		return model.TaskForum{}, err
	}
	if ch.GuildID == "" {
		return model.TaskForum{}, fmt.Errorf("discord: channel %s: %w", chatChannelID, core.ErrNotTeamChannel)
	}
	if ch.IsThread() {
		ch, err = api.Channel(ch.ParentID, options...)
		if err != nil {
			return model.TaskForum{}, err
		}
	}
	// The category is read by its own ID, not from the guild channel list: a private channel's
	// post needs nothing else, so it never waits on the guild-wide channels bucket.
	var cat *discordgo.Channel
	var list []*discordgo.Channel
	if ch.ParentID != "" {
		if cat, err = api.Channel(ch.ParentID, options...); err != nil {
			cat = nil
			if list, err = api.GuildChannels(ch.GuildID, options...); err != nil {
				return model.TaskForum{}, err
			}
			for _, c := range list {
				if c != nil && c.ID == ch.ParentID {
					cat = c
				}
			}
		}
	}
	scope, err := taskForumScope(ch, cat)
	if err != nil {
		return model.TaskForum{}, err
	}
	if scope.Channel != "" {
		scope.ID = scope.Channel
		return scope, nil
	}
	if list == nil {
		if list, err = api.GuildChannels(ch.GuildID, options...); err != nil {
			return model.TaskForum{}, err
		}
	}
	forum := findTaskForum(list, scope.CategoryID, remembered)
	if forum == nil && remembered != "" {
		// A forum the bot cannot view is left out of GuildChannels. Creating another one then
		// repeats every round until the category is full (agentm 11-23: 47 forums in one
		// category), so the remembered forum is asked for by ID and only a deleted one is replaced.
		c, err := api.Channel(remembered, options...)
		switch {
		case err == nil:
			if c.Type == discordgo.ChannelTypeGuildForum && c.ParentID == scope.CategoryID {
				forum = c
			}
		case !isUnknownChannel(err):
			return model.TaskForum{}, err
		}
	}
	if forum == nil {
		forum, err = api.GuildChannelCreateComplex(ch.GuildID, discordgo.GuildChannelCreateData{
			Name: taskForumName, Type: discordgo.ChannelTypeGuildForum, ParentID: scope.CategoryID,
			Topic: taskForumTopic,
		}, options...)
		if err != nil {
			return model.TaskForum{}, err
		}
	}
	ids, err := ensureForumTags(api, forum, tags, options...)
	if err != nil {
		// The forum exists even when its tags cannot be set; return it so it is remembered
		// and not created again next round.
		return model.TaskForum{ID: forum.ID, GuildID: ch.GuildID, CategoryID: scope.CategoryID}, err
	}
	return model.TaskForum{ID: forum.ID, GuildID: ch.GuildID, CategoryID: scope.CategoryID, Tags: ids}, nil
}

func isUnknownChannel(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound
}

// Only adopt forums in the source category, even if a legacy remembered ID
// names a different category's forum.
func findTaskForum(list []*discordgo.Channel, category, remembered string) *discordgo.Channel {
	for _, c := range list {
		if c != nil && c.Type == discordgo.ChannelTypeGuildForum && c.ParentID == category && remembered != "" && c.ID == remembered {
			return c
		}
	}
	for _, c := range list {
		if c != nil && c.Type == discordgo.ChannelTypeGuildForum && c.ParentID == category && c.Name == taskForumName {
			return c
		}
	}
	return nil
}

// ensureForumTags reconciles managed order and icons in place, retaining tag IDs
// (posts already refer to them) and every custom tag after the managed ones.
func ensureForumTags(api taskForumAPI, forum *discordgo.Channel, tags []string, options ...discordgo.RequestOption) (map[string]string, error) {
	ids := map[string]string{}
	existing := map[string]discordgo.ForumTag{}
	for _, tag := range forum.AvailableTags {
		existing[tag.Name] = tag
		ids[tag.Name] = tag.ID
	}
	all := make([]discordgo.ForumTag, 0, len(forum.AvailableTags))
	for _, name := range tags {
		tag := existing[name]
		tag.Name, tag.EmojiID, tag.EmojiName = name, "", core.TaskForumTagEmoji(name)
		all = append(all, tag)
	}
	for _, tag := range forum.AvailableTags {
		if !slices.Contains(tags, tag.Name) {
			all = append(all, tag)
		}
	}
	if slices.Equal(all, forum.AvailableTags) && forum.Topic == taskForumTopic {
		return ids, nil
	}
	edited, err := api.ChannelEdit(forum.ID, &discordgo.ChannelEdit{AvailableTags: &all, Topic: taskForumTopic}, options...)
	if err != nil {
		return nil, err
	}
	ids = map[string]string{}
	for _, tag := range edited.AvailableTags {
		ids[tag.Name] = tag.ID
	}
	for _, name := range tags {
		if ids[name] == "" {
			return nil, fmt.Errorf("discord: forum %s did not keep tag %q", forum.ID, name)
		}
	}
	return ids, nil
}

// OpenTaskPost implements model.TaskForumPoster: it finds the post this bot already opened for the
// item (a lost create response) by its title marker, else creates it.
func (p *Platform) OpenTaskPost(ctx context.Context, forum model.TaskForum, post model.TaskForumPost) (string, error) {
	api, err := p.taskForumSession()
	if err != nil {
		return "", err
	}
	id, err := p.openTaskPost(api, forum, post, discordgo.WithContext(ctx))
	return id, unrecoverableErr(p.missingPermissionErrIn(err, core.PermSendMessages, forum.ID))
}

func (p *Platform) openTaskPost(api taskForumAPI, forum model.TaskForum, post model.TaskForumPost, options ...discordgo.RequestOption) (string, error) {
	if active, err := api.GuildThreadsActive(forum.GuildID, options...); err == nil && active != nil {
		for _, th := range active.Threads {
			if th != nil && th.ParentID == forum.ID && th.OwnerID == p.selfID() && strings.HasPrefix(th.Name, post.Marker) {
				return th.ID, nil
			}
		}
	} else if err != nil {
		return "", err
	}
	if forum.Channel != "" {
		// The 现状卡 is a message in the private channel and the post is the thread on it, so the
		// thread's ID is the card's, as in a forum.
		card, err := api.ChannelMessageSendComplex(forum.Channel, &discordgo.MessageSend{Content: p.plainTaskMentions(forum.GuildID, post.Card), AllowedMentions: noMentions()}, options...)
		if err != nil {
			return "", err
		}
		th, err := api.MessageThreadStartComplex(forum.Channel, card.ID, &discordgo.ThreadStart{
			Name: truncateDiscordThreadName(post.Title, 90), AutoArchiveDuration: discordTaskThreadAutoArchiveMinutes,
		}, options...)
		if err != nil {
			return "", err
		}
		return th.ID, nil
	}
	start := &discordgo.ThreadStart{
		Name:                truncateDiscordThreadName(post.Title, 90),
		AutoArchiveDuration: discordTaskThreadAutoArchiveMinutes,
		AppliedTags:         forumTagIDs(forum, post.Tag),
	}
	th, err := api.ForumThreadStartComplex(forum.ID, start, &discordgo.MessageSend{
		Content: p.plainTaskMentions(forum.GuildID, post.Card), AllowedMentions: noMentions(),
	}, options...)
	if err != nil {
		return "", err
	}
	return th.ID, nil
}

func forumTagIDs(forum model.TaskForum, tag string) []string {
	if id := forum.Tags[tag]; id != "" {
		return []string{id}
	}
	return []string{}
}

// UpdateTaskPost implements model.TaskForumPoster: the starter message (its ID is the post's) gets
// the new 现状卡, the post the new title and its one state tag, and is archived or reopened.
func (p *Platform) UpdateTaskPost(ctx context.Context, forum model.TaskForum, threadID string, post model.TaskForumPost) error {
	api, err := p.taskForumSession()
	if err != nil {
		return err
	}
	err = p.updateTaskPost(api, forum, threadID, post, discordgo.WithContext(ctx))
	return taskForumUnrecoverableErr(p.missingPermissionErrIn(err, core.PermSendMessages, forum.ID))
}

func (p *Platform) updateTaskPost(api taskForumAPI, forum model.TaskForum, threadID string, post model.TaskForumPost, options ...discordgo.RequestOption) error {
	if post.Archived {
		// An archived post cannot be edited: write the last state first, then archive.
		if err := p.editTaskPost(api, forum, threadID, post, false, options...); err != nil {
			return err
		}
		archived := true
		_, err := api.ChannelEdit(threadID, &discordgo.ChannelEdit{Archived: &archived}, options...)
		return err
	}
	return p.editTaskPost(api, forum, threadID, post, true, options...)
}

func (p *Platform) editTaskPost(api taskForumAPI, forum model.TaskForum, threadID string, post model.TaskForumPost, unarchive bool, options ...discordgo.RequestOption) error {
	edit := &discordgo.ChannelEdit{Name: truncateDiscordThreadName(post.Title, 90)}
	cardChannel := threadID
	if forum.Channel != "" {
		cardChannel = forum.Channel // a channel thread has no tags; its card sits in the channel
	} else {
		tags := forumTagIDs(forum, post.Tag)
		edit.AppliedTags = &tags
	}
	if unarchive {
		archived := false
		edit.Archived = &archived
	}
	if _, err := api.ChannelEdit(threadID, edit, options...); err != nil {
		if !isArchivedThreadError(err) {
			return err
		}
		// Discord archived it on its own: reopen, then apply the same edit.
		if rerr := reopenArchivedTaskThread(api, threadID, options...); rerr != nil {
			return rerr
		}
		if _, err := api.ChannelEdit(threadID, edit, options...); err != nil {
			return err
		}
	}
	content := p.plainTaskMentions(forum.GuildID, post.Card)
	msg := &discordgo.MessageEdit{
		ID: threadID, Channel: cardChannel, Content: &content, AllowedMentions: noMentions(),
	}
	if _, err := api.ChannelMessageEditComplex(msg, options...); err != nil {
		if !isArchivedThreadError(err) {
			return err
		}
		// ChannelEdit leaves an already-archived thread closed when metadata is unchanged.
		if rerr := reopenArchivedTaskThread(api, threadID, options...); rerr != nil {
			return rerr
		}
		if _, err := api.ChannelMessageEditComplex(msg, options...); err != nil {
			return err
		}
	}
	return nil
}

func reopenArchivedTaskThread(api taskForumAPI, threadID string, options ...discordgo.RequestOption) error {
	archived := false
	_, err := api.ChannelEdit(threadID, &discordgo.ChannelEdit{Archived: &archived}, options...)
	return err
}

// PostTaskNode implements model.TaskForumPoster: one key moment, posted in the post.
func (p *Platform) PostTaskNode(ctx context.Context, threadID, text string) error {
	api, err := p.taskForumSession()
	if err != nil {
		return err
	}
	parts := core.SplitMessageCodeFenceAware(p.plainTaskMentions(p.threadGuildID(threadID), text), maxDiscordLen)
	return taskForumUnrecoverableErr(postTaskNodeParts(api, threadID, parts, nil, discordgo.WithContext(ctx)))
}

func postTaskNodeParts(api taskForumAPI, threadID string, parts []string, firstMentions *discordgo.MessageAllowedMentions, options ...discordgo.RequestOption) error {
	for i, part := range parts {
		mentions := noMentions()
		if i == 0 && firstMentions != nil {
			mentions = firstMentions
		}
		if err := postTaskNodePart(api, threadID, part, mentions, options...); err != nil {
			return err
		}
	}
	return nil
}

func postTaskNodePart(api taskForumAPI, threadID, part string, mentions *discordgo.MessageAllowedMentions, options ...discordgo.RequestOption) error {
	msg := &discordgo.MessageSend{Content: part, AllowedMentions: mentions}
	_, err := api.ChannelMessageSendComplex(threadID, msg, options...)
	if isArchivedThreadError(err) {
		if rerr := reopenArchivedTaskThread(api, threadID, options...); rerr != nil {
			return rerr
		}
		_, err = api.ChannelMessageSendComplex(threadID, msg, options...)
	}
	return err
}

// taskForumUnrecoverableErr keeps reopenable archived-thread errors (50083) retryable so
// transient failures while reopening or posting do not permanently give up on a task post.
func taskForumUnrecoverableErr(err error) error {
	if isArchivedThreadError(err) {
		return err
	}
	return unrecoverableErr(err)
}

// TaskPostLimit implements model.TaskForumPoster: the 现状卡 is one Discord message, held to the
// same limit every message this adapter sends is split at (maxDiscordLen).
func (p *Platform) TaskPostLimit() int { return maxDiscordLen }

// OwnsTaskPost implements model.TaskForumPoster: Discord lets only a message's author edit it, so
// the post's 现状卡 is this bot's to keep current only when this bot opened the post.
func (p *Platform) OwnsTaskPost(ctx context.Context, threadID string) (bool, error) {
	api, err := p.taskForumSession()
	if err != nil {
		return false, err
	}
	th, err := api.Channel(threadID, discordgo.WithContext(ctx))
	if err != nil {
		return false, unrecoverableErr(err)
	}
	return th != nil && th.OwnerID != "" && th.OwnerID == p.selfID(), nil
}

// TaskPostGone implements model.TaskForumPoster: Discord answers 404 for a deleted post or forum.
func (p *Platform) TaskPostGone(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound
}

// PostTaskUserNode allows exactly the identified dispatcher, once on the state move.
// Even if the text contains role/everyone/other-user mentions they remain disabled.
func (p *Platform) PostTaskUserNode(ctx context.Context, threadID, text, user string) error {
	api, err := p.taskForumSession()
	if err != nil {
		return err
	}
	parts := core.SplitMessageCodeFenceAware("<@"+user+"> "+p.plainTaskMentions(p.threadGuildID(threadID), text), maxDiscordLen)
	firstMentions := &discordgo.MessageAllowedMentions{Users: []string{user}}
	return taskForumUnrecoverableErr(postTaskNodeParts(api, threadID, parts, firstMentions, discordgo.WithContext(ctx)))
}

var taskForumMentionRe = regexp.MustCompile(`<@([!&]?)(\d+)>`)

func (p *Platform) threadGuildID(threadID string) string {
	if p == nil || threadID == "" {
		return ""
	}
	s := p.boardSession()
	if s == nil || s.State == nil {
		return ""
	}
	if ch, err := s.State.Channel(threadID); err == nil && ch != nil {
		return ch.GuildID
	}
	return ""
}

// plainTaskMentions converts Discord user/role mention tokens into plain "@name" (or "@id") text
// so task cards and non-alerting nodes never trigger bot mention detection from body text.
func (p *Platform) plainTaskMentions(guildID, text string) string {
	if !strings.Contains(text, "<@") {
		return text
	}
	return taskForumMentionRe.ReplaceAllStringFunc(text, func(tok string) string {
		m := taskForumMentionRe.FindStringSubmatch(tok)
		if len(m) != 3 {
			return tok
		}
		var name string
		if m[1] == "&" {
			name = p.resolveRoleMentionName(guildID, m[2])
		} else {
			name = p.resolveUserMentionName(guildID, m[2])
		}
		if name != "" {
			return "@" + name
		}
		return "@" + m[2]
	})
}

func (p *Platform) resolveUserMentionName(guildID, id string) string {
	if p != nil && id == p.selfID() && p.botName != "" {
		return p.botName
	}
	if v, ok := teamPlatforms.Load(id); ok {
		if tp, _ := v.(*Platform); tp != nil && tp.botName != "" {
			return tp.botName
		}
	}
	if p != nil {
		if s := p.boardSession(); s != nil && s.State != nil {
			if guildID != "" {
				if m, err := s.State.Member(guildID, id); err == nil {
					if n := memberDisplayName(m); n != "" {
						return n
					}
				}
			} else {
				s.State.RLock()
				for _, g := range s.State.Guilds {
					for _, m := range g.Members {
						if m != nil && m.User != nil && m.User.ID == id {
							if n := memberDisplayName(m); n != "" {
								s.State.RUnlock()
								return n
							}
						}
					}
				}
				s.State.RUnlock()
			}
		}
	}
	var found string
	personNames.Range(func(k, v any) bool {
		n, _ := k.(string)
		uid, _ := v.(string)
		if uid == id && n != "" && (found == "" || n < found) {
			found = n
		}
		return true
	})
	return found
}

func (p *Platform) hasBotRoleID(roleID string) bool {
	if p == nil || roleID == "" {
		return false
	}
	matched := false
	p.botRoleIDs.Range(func(_, v any) bool {
		if id, _ := v.(string); id == roleID {
			matched = true
			return false
		}
		return true
	})
	return matched
}

func (p *Platform) resolveRoleMentionName(guildID, roleID string) string {
	if p != nil && p.botName != "" {
		if (guildID != "" && p.botRoleIDForGuild(guildID) == roleID) || (guildID == "" && p.hasBotRoleID(roleID)) {
			return p.botName
		}
	}
	var name string
	teamPlatforms.Range(func(_, v any) bool {
		tp, _ := v.(*Platform)
		if tp == nil || tp.botName == "" {
			return true
		}
		if (guildID != "" && tp.botRoleIDForGuild(guildID) == roleID) || (guildID == "" && tp.hasBotRoleID(roleID)) {
			name = tp.botName
			return false
		}
		return true
	})
	if name != "" {
		return name
	}
	if p != nil {
		if s := p.boardSession(); s != nil && s.State != nil {
			if guildID != "" {
				if r, err := s.State.Role(guildID, roleID); err == nil && r != nil && r.Name != "" {
					return r.Name
				}
			} else {
				s.State.RLock()
				for _, g := range s.State.Guilds {
					for _, r := range g.Roles {
						if r != nil && r.ID == roleID && r.Name != "" {
							s.State.RUnlock()
							return r.Name
						}
					}
				}
				s.State.RUnlock()
			}
		}
	}
	return ""
}
