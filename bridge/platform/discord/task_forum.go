package discord

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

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
	ch, err := stateChannelCopy(session, chat)
	if err != nil {
		ch, err = session.Channel(chat, discordgo.WithContext(ctx))
	}
	if err != nil {
		return model.TaskForum{}, unrecoverableErr(err)
	}
	if ch.IsThread() {
		parent := ch.ParentID
		ch, err = stateChannelCopy(session, parent)
		if err != nil {
			ch, err = session.Channel(parent, discordgo.WithContext(ctx))
		}
		if err != nil {
			return model.TaskForum{}, unrecoverableErr(err)
		}
	}
	var cat *discordgo.Channel
	if ch.ParentID != "" {
		if cat, err = stateChannelCopy(session, ch.ParentID); err != nil {
			cat, _ = session.Channel(ch.ParentID, discordgo.WithContext(ctx))
		}
	}
	var forum *discordgo.Channel
	var botRoles botRoleMap
	var botAccess botForumAccess
	if privateChannel(ch) && ch.ParentID != "" && (cat == nil || cat.Name != workspaceCategoryName) {
		forum, botRoles, botAccess = statePrivateForumContext(session, p.selfID(), ch.GuildID, ch.ParentID, "")
	}
	return taskForumScope(ch, cat, forum, botRoles, botAccess)
}

func stateChannelCopy(s *discordgo.Session, id string) (*discordgo.Channel, error) {
	if s == nil || s.State == nil {
		return nil, discordgo.ErrNilState
	}
	s.State.RLock()
	defer s.State.RUnlock()
	for _, g := range s.State.Guilds {
		if g == nil {
			continue
		}
		for _, c := range g.Channels {
			if c != nil && c.ID == id {
				cp := *c
				return &cp, nil
			}
		}
		for _, th := range g.Threads {
			if th != nil && th.ID == id {
				cp := *th
				return &cp, nil
			}
		}
	}
	for _, c := range s.State.PrivateChannels {
		if c != nil && c.ID == id {
			cp := *c
			return &cp, nil
		}
	}
	return nil, discordgo.ErrStateNotFound
}

// The workspace category never gets a task forum: a source resolving there is
// reported as ErrTaskForumWorkspaceCategory so core uses a chat channel instead.
func taskForumScope(ch, cat, forum *discordgo.Channel, botRoles botRoleMap, botAccess botForumAccess) (model.TaskForum, error) {
	if ch.GuildID == "" {
		return model.TaskForum{}, core.ErrNotTeamChannel
	}
	if cat != nil && cat.Name == workspaceCategoryName {
		return model.TaskForum{}, core.ErrTaskForumWorkspaceCategory
	}
	if privateChannel(ch) {
		if privateForumFitsChannel(ch, forum, botRoles) && botAccess.canPostIn(forum) {
			return model.TaskForum{ID: forum.ID, GuildID: ch.GuildID, CategoryID: ch.ParentID, Private: true}, nil
		}
		return model.TaskForum{GuildID: ch.GuildID, CategoryID: ch.ParentID, Channel: ch.ID}, nil
	}
	if ch.ParentID == "" {
		return model.TaskForum{}, core.ErrTaskForumCategoryRequired
	}
	return model.TaskForum{GuildID: ch.GuildID, CategoryID: ch.ParentID}, nil
}

// channelDeniesEveryoneView reports whether @everyone is explicitly denied
// PermissionViewChannel (without also allowing it) on ch.
func channelDeniesEveryoneView(ch *discordgo.Channel) bool {
	if ch == nil || ch.GuildID == "" {
		return false
	}
	for _, o := range ch.PermissionOverwrites {
		if o != nil && o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == ch.GuildID {
			return o.Deny&discordgo.PermissionViewChannel != 0 && o.Allow&discordgo.PermissionViewChannel == 0
		}
	}
	return false
}

// privateChannel reports whether a text channel denies @everyone ViewChannel.
// Its posts fall back to threads in the channel itself unless the category
// already has a private task forum whose viewable audience is no wider.
func privateChannel(ch *discordgo.Channel) bool {
	return ch != nil && ch.Type == discordgo.ChannelTypeGuildText && channelDeniesEveryoneView(ch)
}

type botRoleMap struct {
	roleToBot map[string]string
	botToRole map[string][]string
}

func indexBotManagedRoles(roles []*discordgo.Role, members []*discordgo.Member) botRoleMap {
	if len(roles) == 0 || len(members) == 0 {
		return botRoleMap{}
	}
	managed := make(map[string]bool)
	for _, r := range roles {
		if r != nil && r.Managed {
			managed[r.ID] = true
		}
	}
	if len(managed) == 0 {
		return botRoleMap{}
	}
	owner := make(map[string]string)
	for _, m := range members {
		if m == nil || m.User == nil || !m.User.Bot {
			continue
		}
		for _, rid := range m.Roles {
			if !managed[rid] {
				continue
			}
			if prev, exists := owner[rid]; !exists {
				owner[rid] = m.User.ID
			} else if prev != m.User.ID {
				owner[rid] = ""
			}
		}
	}
	// Exclude any managed role also held by a non-bot member (e.g. booster roles).
	for _, m := range members {
		if m == nil || m.User == nil || m.User.Bot {
			continue
		}
		for _, rid := range m.Roles {
			if _, ok := owner[rid]; ok {
				owner[rid] = ""
			}
		}
	}
	var out botRoleMap
	for rid, uid := range owner {
		if uid == "" {
			continue
		}
		if out.roleToBot == nil {
			out.roleToBot = make(map[string]string)
			out.botToRole = make(map[string][]string)
		}
		out.roleToBot[rid] = uid
		out.botToRole[uid] = append(out.botToRole[uid], rid)
	}
	return out
}

const requiredPrivateForumPerms = discordgo.PermissionViewChannel | discordgo.PermissionSendMessages | discordgo.PermissionSendMessagesInThreads

// botForumAccess captures this bot's guild-level roles and base permissions from
// gateway state so TaskForumScope and ensureTaskForum evaluate effective forum
// access consistently on any forum snapshot.
type botForumAccess struct {
	selfID    string
	hasMember bool
	isAdmin   bool
	basePerms int64
	roleIDs   map[string]bool
}

func buildBotForumAccess(g *discordgo.Guild, selfID string) botForumAccess {
	if g == nil || selfID == "" {
		return botForumAccess{selfID: selfID}
	}
	acc := botForumAccess{selfID: selfID}
	if g.OwnerID != "" && g.OwnerID == selfID {
		acc.isAdmin = true
		return acc
	}
	var selfMember *discordgo.Member
	for _, m := range g.Members {
		if m != nil && m.User != nil && m.User.ID == selfID {
			selfMember = m
			break
		}
	}
	if selfMember == nil {
		return acc
	}
	acc.hasMember = true
	acc.roleIDs = make(map[string]bool, len(selfMember.Roles))
	for _, rid := range selfMember.Roles {
		acc.roleIDs[rid] = true
	}
	for _, r := range g.Roles {
		if r == nil {
			continue
		}
		if r.ID == g.ID || acc.roleIDs[r.ID] {
			acc.basePerms |= r.Permissions
		}
	}
	if acc.basePerms&discordgo.PermissionAdministrator != 0 {
		acc.isAdmin = true
	}
	return acc
}

func (a botForumAccess) canPostIn(forum *discordgo.Channel) bool {
	if forum == nil {
		return false
	}
	if a.selfID == "" || a.isAdmin {
		return true
	}
	if !a.hasMember {
		// Without guild member state, still reject if the bot itself is explicitly
		// denied a required permission on the forum.
		for _, o := range forum.PermissionOverwrites {
			if o != nil && o.Type == discordgo.PermissionOverwriteTypeMember && o.ID == a.selfID {
				denied := o.Deny & ^o.Allow
				if denied&requiredPrivateForumPerms != 0 {
					return false
				}
			}
		}
		return true
	}
	perms := a.basePerms
	for _, o := range forum.PermissionOverwrites {
		if o != nil && o.Type == discordgo.PermissionOverwriteTypeRole && o.ID == forum.GuildID {
			perms &^= o.Deny
			perms |= o.Allow
		}
	}
	var roleDeny, roleAllow int64
	for _, o := range forum.PermissionOverwrites {
		if o != nil && o.Type == discordgo.PermissionOverwriteTypeRole && a.roleIDs[o.ID] {
			roleDeny |= o.Deny
			roleAllow |= o.Allow
		}
	}
	perms &^= roleDeny
	perms |= roleAllow
	for _, o := range forum.PermissionOverwrites {
		if o != nil && o.Type == discordgo.PermissionOverwriteTypeMember && o.ID == a.selfID {
			perms &^= o.Deny
			perms |= o.Allow
		}
	}
	return perms&requiredPrivateForumPerms == requiredPrivateForumPerms
}

func statePrivateForumContext(s *discordgo.Session, selfID, guildID, categoryID, remembered string) (*discordgo.Channel, botRoleMap, botForumAccess) {
	if s == nil || s.State == nil || guildID == "" {
		return nil, botRoleMap{}, botForumAccess{selfID: selfID}
	}
	s.State.RLock()
	defer s.State.RUnlock()
	if selfID == "" && s.State.User != nil {
		selfID = s.State.User.ID
	}
	var g *discordgo.Guild
	for _, candidate := range s.State.Guilds {
		if candidate != nil && candidate.ID == guildID {
			g = candidate
			break
		}
	}
	if g == nil {
		return nil, botRoleMap{}, botForumAccess{selfID: selfID}
	}
	var forum *discordgo.Channel
	if f := findTaskForum(g.Channels, categoryID, remembered); f != nil {
		cp := *f
		forum = &cp
	}
	return forum, indexBotManagedRoles(g.Roles, g.Members), buildBotForumAccess(g, selfID)
}

func viewOverwriteSets(ch *discordgo.Channel) (allowRoles, allowMembers, denyMembers map[string]bool) {
	allowRoles = make(map[string]bool)
	allowMembers = make(map[string]bool)
	denyMembers = make(map[string]bool)
	for _, o := range ch.PermissionOverwrites {
		if o == nil {
			continue
		}
		switch o.Type {
		case discordgo.PermissionOverwriteTypeRole:
			if o.ID != ch.GuildID && o.Allow&discordgo.PermissionViewChannel != 0 {
				allowRoles[o.ID] = true
			}
		case discordgo.PermissionOverwriteTypeMember:
			if o.Allow&discordgo.PermissionViewChannel != 0 {
				allowMembers[o.ID] = true
			} else if o.Deny&discordgo.PermissionViewChannel != 0 {
				denyMembers[o.ID] = true
			}
		}
	}
	return allowRoles, allowMembers, denyMembers
}

// privateForumFitsChannel reports whether forum is an existing private task forum
// in ch's category whose viewable set is a subset of (or equal to) ch's.
func privateForumFitsChannel(ch, forum *discordgo.Channel, botRoles botRoleMap) bool {
	if ch == nil || forum == nil || ch.GuildID == "" || ch.ParentID == "" {
		return false
	}
	if forum.Type != discordgo.ChannelTypeGuildForum || forum.GuildID != ch.GuildID || forum.ParentID != ch.ParentID {
		return false
	}
	if !channelDeniesEveryoneView(ch) || !channelDeniesEveryoneView(forum) {
		return false
	}
	chAllowRoles, chAllowMembers, chDenyMembers := viewOverwriteSets(ch)
	forumAllowRoles, forumAllowMembers, forumDenyMembers := viewOverwriteSets(forum)

	memberCanViewChat := func(uid string) bool {
		if chAllowMembers[uid] {
			return true
		}
		if chDenyMembers[uid] {
			return false
		}
		for _, rid := range botRoles.botToRole[uid] {
			if chAllowRoles[rid] {
				return true
			}
		}
		return false
	}

	for rid := range forumAllowRoles {
		if chAllowRoles[rid] {
			continue
		}
		if botID := botRoles.roleToBot[rid]; botID != "" && memberCanViewChat(botID) {
			continue
		}
		return false
	}
	for uid := range forumAllowMembers {
		if !memberCanViewChat(uid) {
			return false
		}
	}
	for uid := range chDenyMembers {
		if forumAllowMembers[uid] {
			return false
		}
		if forumDenyMembers[uid] {
			continue
		}
		for rid := range forumAllowRoles {
			if botID := botRoles.roleToBot[rid]; botID != "" && botID != uid {
				continue
			}
			return false
		}
	}
	return true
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
	return model.TaskForum{ID: forum.ID, GuildID: forum.GuildID, CategoryID: forum.ParentID, Private: channelDeniesEveryoneView(forum), Tags: ids}, nil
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
	var forum *discordgo.Channel
	var botRoles botRoleMap
	var botAccess botForumAccess
	if privateChannel(ch) && ch.ParentID != "" && (cat == nil || cat.Name != workspaceCategoryName) {
		forum, botRoles, botAccess = statePrivateForumContext(p.boardSession(), p.selfID(), ch.GuildID, ch.ParentID, remembered)
		if forum != nil {
			fresh, err := api.Channel(forum.ID, options...)
			switch {
			case err == nil:
				forum = fresh
			case isUnknownChannel(err) || isForbiddenChannel(err):
				forum = nil
			default:
				return model.TaskForum{}, err
			}
		} else if remembered != "" && remembered != ch.ID {
			c, err := api.Channel(remembered, options...)
			switch {
			case err == nil:
				if c.Type == discordgo.ChannelTypeGuildForum && c.ParentID == ch.ParentID {
					forum = c
				}
			case isUnknownChannel(err) || isForbiddenChannel(err):
				// Forum deleted or inaccessible to this bot: fall back to channel thread.
			default:
				return model.TaskForum{}, err
			}
		} else if list != nil {
			forum = findTaskForum(list, ch.ParentID, remembered)
		}
	}
	scope, err := taskForumScope(ch, cat, forum, botRoles, botAccess)
	if err != nil {
		return model.TaskForum{}, err
	}
	if scope.Channel != "" {
		scope.ID = scope.Channel
		return scope, nil
	}
	if forum == nil {
		if list == nil {
			if list, err = api.GuildChannels(ch.GuildID, options...); err != nil {
				return model.TaskForum{}, err
			}
		}
		forum = findTaskForum(list, scope.CategoryID, remembered)
		if forum == nil && remembered != "" {
			// A forum the bot cannot view is left out of GuildChannels. Creating another one then
			// repeats every round until the category is full, so the remembered forum is asked for
			// by ID and only a deleted one is replaced.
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
	}
	ids, err := ensureForumTags(api, forum, tags, options...)
	if err != nil {
		// The forum exists even when its tags cannot be set; return it so it is remembered
		// and not created again next round.
		return model.TaskForum{ID: forum.ID, GuildID: ch.GuildID, CategoryID: scope.CategoryID, Private: scope.Private}, err
	}
	return model.TaskForum{ID: forum.ID, GuildID: ch.GuildID, CategoryID: scope.CategoryID, Private: scope.Private, Tags: ids}, nil
}

func isUnknownChannel(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusNotFound
}

func isForbiddenChannel(err error) bool {
	var rest *discordgo.RESTError
	return errors.As(err, &rest) && rest.Response != nil && rest.Response.StatusCode == http.StatusForbidden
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
		card, err := api.ChannelMessageSendComplex(forum.Channel, &discordgo.MessageSend{Content: plainTaskMentions(post.Card), AllowedMentions: noMentions()}, options...)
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
		Content: plainTaskMentions(post.Card), AllowedMentions: noMentions(),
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
	content := plainTaskMentions(post.Card)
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
	parts := core.SplitMessageCodeFenceAware(plainTaskMentions(text), maxDiscordLen)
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
	parts := core.SplitMessageCodeFenceAware("<@"+user+"> "+plainTaskMentions(text), maxDiscordLen)
	firstMentions := &discordgo.MessageAllowedMentions{Users: []string{user}}
	return taskForumUnrecoverableErr(postTaskNodeParts(api, threadID, parts, firstMentions, discordgo.WithContext(ctx)))
}

var taskForumMentionRe = regexp.MustCompile(`<@([!&]?)(\d+)>`)

// plainTaskMentions writes user and role mentions as plain text: task posts call no one, and a bot
// message is read as a call by its text, whatever its allowed_mentions say. The result is never
// longer than text, since a card may already fill the platform limit: a name that would make it
// longer stays an ID.
func plainTaskMentions(text string) string {
	return taskForumMentionRe.ReplaceAllStringFunc(text, func(tok string) string {
		m := taskForumMentionRe.FindStringSubmatch(tok)
		if name := taskMentionName(m[1] == "&", m[2]); name != "" && utf8.RuneCountInString(name) < utf8.RuneCountInString(tok) {
			return "@" + name
		}
		return "@" + m[2]
	})
}

// taskMentionName is the name this process knows for a user or a bot's managed role; "" when unknown.
func taskMentionName(role bool, id string) string {
	name := ""
	teamPlatforms.Range(func(k, v any) bool {
		tp, _ := v.(*Platform)
		if tp == nil {
			return true
		}
		match := !role && k == id
		if role {
			tp.botRoleIDs.Range(func(_, r any) bool {
				match = r == id
				return !match
			})
		}
		if match {
			name = tp.botName
		}
		return !match
	})
	if name != "" || role {
		return name
	}
	personNames.Range(func(k, v any) bool {
		if n, _ := k.(string); v == id && (name == "" || n < name) {
			name = n
		}
		return true
	})
	return name
}
