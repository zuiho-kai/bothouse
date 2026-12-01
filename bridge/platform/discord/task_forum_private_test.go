package discord

import (
	"context"
	"testing"

	"github.com/chenhg5/cc-connect/core/model"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// privateThreadAPI records what a private channel's post does on Discord.
type privateThreadAPI struct {
	categoryForumAPI
	sent    []string // channel of each message sent
	started []string // channel:message of each thread started on a message
	forum   int
	edited  []*discordgo.MessageEdit
	tagged  bool
	listed  int
}

func (a *privateThreadAPI) GuildChannels(g string, o ...discordgo.RequestOption) ([]*discordgo.Channel, error) {
	a.listed++
	return a.categoryForumAPI.GuildChannels(g, o...)
}
func (a *privateThreadAPI) GuildThreadsActive(string, ...discordgo.RequestOption) (*discordgo.ThreadsList, error) {
	return &discordgo.ThreadsList{}, nil
}
func (a *privateThreadAPI) ChannelMessageSendComplex(ch string, _ *discordgo.MessageSend, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	a.sent = append(a.sent, ch)
	return &discordgo.Message{ID: "card", ChannelID: ch}, nil
}
func (a *privateThreadAPI) MessageThreadStartComplex(ch, msg string, _ *discordgo.ThreadStart, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	a.started = append(a.started, ch+":"+msg)
	return &discordgo.Channel{ID: msg, ParentID: ch}, nil
}
func (a *privateThreadAPI) ForumThreadStartComplex(string, *discordgo.ThreadStart, *discordgo.MessageSend, ...discordgo.RequestOption) (*discordgo.Channel, error) {
	a.forum++
	return &discordgo.Channel{ID: "forumpost"}, nil
}
func (a *privateThreadAPI) ChannelEdit(id string, e *discordgo.ChannelEdit, _ ...discordgo.RequestOption) (*discordgo.Channel, error) {
	if ch := a.channels[id]; ch != nil && ch.Type == discordgo.ChannelTypeGuildForum {
		return a.categoryForumAPI.ChannelEdit(id, e)
	}
	if e.AppliedTags != nil {
		a.tagged = true
	}
	return &discordgo.Channel{ID: id}, nil
}
func (a *privateThreadAPI) ChannelMessageEditComplex(m *discordgo.MessageEdit, _ ...discordgo.RequestOption) (*discordgo.Message, error) {
	a.edited = append(a.edited, m)
	return &discordgo.Message{}, nil
}

// User 11-24「把帖子变成私密帖吧，如果是那种私人频道的话」: a channel @everyone cannot view gets its
// posts as threads in itself, never the category forum other private channels share.
func TestTaskForumPrivateChannelPostsInItself(t *testing.T) {
	hidden := []*discordgo.PermissionOverwrite{{ID: "g", Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel | 1048576}}
	api := &privateThreadAPI{categoryForumAPI: categoryForumAPI{channels: map[string]*discordgo.Channel{
		"C":    {ID: "C", GuildID: "g", Type: discordgo.ChannelTypeGuildCategory, Name: "小群", PermissionOverwrites: hidden},
		"mine": {ID: "mine", GuildID: "g", ParentID: "C", Type: discordgo.ChannelTypeGuildText, PermissionOverwrites: hidden},
		"open": {ID: "open", GuildID: "g", ParentID: "C", Type: discordgo.ChannelTypeGuildText},
		"solo": {ID: "solo", GuildID: "g", Type: discordgo.ChannelTypeGuildText, PermissionOverwrites: hidden},
	}}}
	p := &Platform{}
	f, err := p.ensureTaskForum(api, "mine", "", []string{core.TaskForumTagRunning})
	// agentm 11-24: the guild channel list was closed for hours; a private channel must not need it.
	if err != nil || f.ID != "mine" || f.Channel != "mine" || len(api.created) != 0 || api.listed != 0 {
		t.Fatalf("private channel: %+v %v created=%v", f, err, api.created)
	}
	open, err := p.ensureTaskForum(api, "open", "", []string{core.TaskForumTagRunning})
	if err != nil || open.Channel != "" || len(api.created) != 1 {
		t.Fatalf("public channel must keep the category forum: %+v %v", open, err)
	}
	if solo, err := p.ensureTaskForum(api, "solo", "", nil); err != nil || solo.ID != "solo" {
		t.Fatalf("a private channel outside any category posts in itself too: %+v %v", solo, err)
	}
	id, err := p.openTaskPost(api, f, model.TaskForumPost{Marker: "#1", Title: "#1 活", Card: "卡", Tag: core.TaskForumTagRunning})
	if err != nil || id != "card" || len(api.sent) != 1 || api.sent[0] != "mine" || len(api.started) != 1 || api.started[0] != "mine:card" || api.forum != 0 {
		t.Fatalf("post must be a thread on a card in the channel: id=%s err=%v sent=%v started=%v forum=%d", id, err, api.sent, api.started, api.forum)
	}
	if err := p.updateTaskPost(api, f, id, model.TaskForumPost{Title: "#1 活", Card: "新卡", Tag: core.TaskForumTagDone, Archived: true}); err != nil {
		t.Fatal(err)
	}
	if api.tagged || len(api.edited) != 1 || api.edited[0].Channel != "mine" || api.edited[0].ID != "card" {
		t.Fatalf("card must be edited in the channel without forum tags: tagged=%v edits=%+v", api.tagged, api.edited)
	}
}

func newPrivateForumTestSession(guild *discordgo.Guild, channels ...*discordgo.Channel) *discordgo.Session {
	s, _ := discordgo.New("Bot test")
	_ = s.State.GuildAdd(guild)
	for _, ch := range channels {
		_ = s.State.ChannelAdd(ch)
	}
	return s
}

func owRoleDenyView(id string) *discordgo.PermissionOverwrite {
	return &discordgo.PermissionOverwrite{ID: id, Type: discordgo.PermissionOverwriteTypeRole, Deny: discordgo.PermissionViewChannel}
}

func owRoleAllowView(id string) *discordgo.PermissionOverwrite {
	return &discordgo.PermissionOverwrite{ID: id, Type: discordgo.PermissionOverwriteTypeRole, Allow: discordgo.PermissionViewChannel}
}

func owMemberAllowView(id string) *discordgo.PermissionOverwrite {
	return &discordgo.PermissionOverwrite{ID: id, Type: discordgo.PermissionOverwriteTypeMember, Allow: discordgo.PermissionViewChannel}
}

func owMemberDenyView(id string) *discordgo.PermissionOverwrite {
	return &discordgo.PermissionOverwrite{ID: id, Type: discordgo.PermissionOverwriteTypeMember, Deny: discordgo.PermissionViewChannel}
}

func TestTaskForumPrivateChannelUsesMatchingOrStricterPrivateForum(t *testing.T) {
	guild := &discordgo.Guild{
		ID: "g",
		Roles: []*discordgo.Role{
			{ID: "r-staff", Name: "staff", Managed: false},
			{ID: "r-bot1", Name: "bot1", Managed: true},
			{ID: "r-bot2", Name: "bot2", Managed: true},
		},
		Members: []*discordgo.Member{
			{User: &discordgo.User{ID: "u-bot1", Bot: true}, Roles: []string{"r-bot1"}},
			{User: &discordgo.User{ID: "u-bot2", Bot: true}, Roles: []string{"r-bot2"}},
			{User: &discordgo.User{ID: "u-human", Bot: false}, Roles: []string{"r-staff"}},
		},
	}
	cat := &discordgo.Channel{ID: "C", GuildID: "g", Type: discordgo.ChannelTypeGuildCategory, Name: "cat"}
	// Forum allows @everyone DENY, r-staff, r-bot1 (managed role), u-bot2 (bot member), u-human.
	forum := &discordgo.Channel{
		ID:       "priv-forum",
		GuildID:  "g",
		ParentID: "C",
		Type:     discordgo.ChannelTypeGuildForum,
		Name:     taskForumName,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{
			owRoleDenyView("g"),
			owRoleAllowView("r-staff"),
			owRoleAllowView("r-bot1"),
			owMemberAllowView("u-bot2"),
			owMemberAllowView("u-human"),
		},
	}
	// Exact match channel.
	exactCh := &discordgo.Channel{
		ID:       "ch-exact",
		GuildID:  "g",
		ParentID: "C",
		Type:     discordgo.ChannelTypeGuildText,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{
			owRoleDenyView("g"),
			owRoleAllowView("r-staff"),
			owRoleAllowView("r-bot1"),
			owMemberAllowView("u-bot2"),
			owMemberAllowView("u-human"),
		},
	}
	// Broader channel (forum is strictly narrower: channel also allows r-extra and u-extra).
	broaderCh := &discordgo.Channel{
		ID:       "ch-broader",
		GuildID:  "g",
		ParentID: "C",
		Type:     discordgo.ChannelTypeGuildText,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{
			owRoleDenyView("g"),
			owRoleAllowView("r-staff"),
			owRoleAllowView("r-bot1"),
			owRoleAllowView("r-extra"),
			owMemberAllowView("u-bot2"),
			owMemberAllowView("u-human"),
			owMemberAllowView("u-extra"),
		},
	}
	// Equivalent channel using opposite bot overwrite kinds: u-bot1 as member, r-bot2 as managed role.
	equivBotCh := &discordgo.Channel{
		ID:       "ch-bot-equiv",
		GuildID:  "g",
		ParentID: "C",
		Type:     discordgo.ChannelTypeGuildText,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{
			owRoleDenyView("g"),
			owRoleAllowView("r-staff"),
			owMemberAllowView("u-bot1"),
			owRoleAllowView("r-bot2"),
			owMemberAllowView("u-human"),
		},
	}

	session := newPrivateForumTestSession(guild, cat, forum, exactCh, broaderCh, equivBotCh)
	api := &privateThreadAPI{categoryForumAPI: categoryForumAPI{channels: map[string]*discordgo.Channel{
		cat.ID:        cat,
		forum.ID:      forum,
		exactCh.ID:    exactCh,
		broaderCh.ID:  broaderCh,
		equivBotCh.ID: equivBotCh,
	}}}
	p := &Platform{session: session}

	for _, chID := range []string{exactCh.ID, broaderCh.ID, equivBotCh.ID} {
		scope, err := p.TaskForumScope(context.Background(), chID)
		if err != nil || scope.CategoryID != "C" || scope.Channel != "" {
			t.Fatalf("%s scope: got %+v err=%v, want category scope without Channel", chID, scope, err)
		}
		f, err := p.ensureTaskForum(api, chID, "", []string{core.TaskForumTagRunning})
		if err != nil || f.ID != forum.ID || f.Channel != "" {
			t.Fatalf("%s ensureTaskForum: got %+v err=%v, want forum %s", chID, f, err, forum.ID)
		}
	}
	if api.listed != 0 || len(api.created) != 0 {
		t.Fatalf("gateway state must avoid GuildChannels and creation: listed=%d created=%d", api.listed, len(api.created))
	}
	id, err := p.openTaskPost(api, model.TaskForum{ID: forum.ID, GuildID: "g", CategoryID: "C"}, model.TaskForumPost{
		Marker: "#1", Title: "#1 task", Card: "card", Tag: core.TaskForumTagRunning,
	})
	if err != nil || id != "forumpost" || api.forum != 1 || len(api.sent) != 0 {
		t.Fatalf("expected forum post creation: id=%s err=%v forum=%d sent=%v", id, err, api.forum, api.sent)
	}
}

func TestTaskForumPrivateChannelRejectsPublicOrWiderForum(t *testing.T) {
	cat := &discordgo.Channel{ID: "C", GuildID: "g", Type: discordgo.ChannelTypeGuildCategory, Name: "cat"}
	baseChat := func(ow ...*discordgo.PermissionOverwrite) *discordgo.Channel {
		return &discordgo.Channel{
			ID:                   "priv",
			GuildID:              "g",
			ParentID:             "C",
			Type:                 discordgo.ChannelTypeGuildText,
			PermissionOverwrites: ow,
		}
	}
	baseForum := func(ow ...*discordgo.PermissionOverwrite) *discordgo.Channel {
		return &discordgo.Channel{
			ID:                   "forum",
			GuildID:              "g",
			ParentID:             "C",
			Type:                 discordgo.ChannelTypeGuildForum,
			Name:                 taskForumName,
			PermissionOverwrites: ow,
		}
	}

	cases := []struct {
		name      string
		guild     *discordgo.Guild
		chat      *discordgo.Channel
		forum     *discordgo.Channel
		wantForum bool
	}{
		{
			name:  "public forum falls back to channel thread",
			guild: &discordgo.Guild{ID: "g"},
			chat:  baseChat(owRoleDenyView("g"), owRoleAllowView("r1")),
			forum: baseForum(),
		},
		{
			name:  "forum with extra role falls back to channel thread",
			guild: &discordgo.Guild{ID: "g"},
			chat:  baseChat(owRoleDenyView("g"), owRoleAllowView("r1")),
			forum: baseForum(owRoleDenyView("g"), owRoleAllowView("r1"), owRoleAllowView("r2")),
		},
		{
			name:  "forum with extra member falls back to channel thread",
			guild: &discordgo.Guild{ID: "g"},
			chat:  baseChat(owRoleDenyView("g"), owMemberAllowView("u1")),
			forum: baseForum(owRoleDenyView("g"), owMemberAllowView("u1"), owMemberAllowView("u2")),
		},
		{
			name:  "forum allowing role without repeating chat explicit member deny falls back",
			guild: &discordgo.Guild{ID: "g"},
			chat:  baseChat(owRoleDenyView("g"), owRoleAllowView("r1"), owMemberDenyView("u-blocked")),
			forum: baseForum(owRoleDenyView("g"), owRoleAllowView("r1")),
		},
		{
			name:      "forum repeating chat explicit member deny is accepted",
			guild:     &discordgo.Guild{ID: "g"},
			chat:      baseChat(owRoleDenyView("g"), owRoleAllowView("r1"), owMemberDenyView("u-blocked")),
			forum:     baseForum(owRoleDenyView("g"), owRoleAllowView("r1"), owMemberDenyView("u-blocked")),
			wantForum: true,
		},
		{
			name:      "forum with member-only allow excluding denied member is accepted",
			guild:     &discordgo.Guild{ID: "g"},
			chat:      baseChat(owRoleDenyView("g"), owMemberAllowView("u1"), owMemberDenyView("u-blocked")),
			forum:     baseForum(owRoleDenyView("g"), owMemberAllowView("u1")),
			wantForum: true,
		},
		{
			name:  "forum explicitly allowing member denied on chat falls back",
			guild: &discordgo.Guild{ID: "g"},
			chat:  baseChat(owRoleDenyView("g"), owRoleAllowView("r1"), owMemberDenyView("u-blocked")),
			forum: baseForum(owRoleDenyView("g"), owMemberAllowView("u-blocked")),
		},
		{
			name: "managed role shared by non-bot is not treated as single-bot role",
			guild: &discordgo.Guild{
				ID:    "g",
				Roles: []*discordgo.Role{{ID: "r-booster", Managed: true}},
				Members: []*discordgo.Member{
					{User: &discordgo.User{ID: "u-human", Bot: false}, Roles: []string{"r-booster"}},
					{User: &discordgo.User{ID: "u-bot", Bot: true}, Roles: []string{"r-booster"}},
				},
			},
			chat:  baseChat(owRoleDenyView("g"), owMemberAllowView("u-bot")),
			forum: baseForum(owRoleDenyView("g"), owRoleAllowView("r-booster")),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			session := newPrivateForumTestSession(tc.guild, cat, tc.chat, tc.forum)
			api := &privateThreadAPI{categoryForumAPI: categoryForumAPI{channels: map[string]*discordgo.Channel{
				cat.ID:      cat,
				tc.chat.ID:  tc.chat,
				tc.forum.ID: tc.forum,
			}}}
			p := &Platform{session: session}

			scope, err := p.TaskForumScope(context.Background(), tc.chat.ID)
			if err != nil {
				t.Fatalf("TaskForumScope error: %v", err)
			}
			f, err := p.ensureTaskForum(api, tc.chat.ID, "", []string{core.TaskForumTagRunning})
			if err != nil {
				t.Fatalf("ensureTaskForum error: %v", err)
			}
			if tc.wantForum {
				if scope.Channel != "" || f.ID != tc.forum.ID || f.Channel != "" {
					t.Fatalf("expected category forum: scope=%+v ensure=%+v", scope, f)
				}
			} else {
				if scope.Channel != tc.chat.ID || f.ID != tc.chat.ID || f.Channel != tc.chat.ID {
					t.Fatalf("expected channel thread fallback: scope=%+v ensure=%+v", scope, f)
				}
			}
			if len(api.created) != 0 || api.listed != 0 {
				t.Fatalf("unexpected create/list: created=%d listed=%d", len(api.created), api.listed)
			}
		})
	}
}

func TestTaskForumPrivateChannelScopeFollowsLiveForumPermissionChanges(t *testing.T) {
	cat := &discordgo.Channel{ID: "C", GuildID: "g", Type: discordgo.ChannelTypeGuildCategory, Name: "cat"}
	chat := &discordgo.Channel{
		ID:                   "priv",
		GuildID:              "g",
		ParentID:             "C",
		Type:                 discordgo.ChannelTypeGuildText,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{owRoleDenyView("g"), owRoleAllowView("r1")},
	}
	forum := &discordgo.Channel{
		ID:                   "forum",
		GuildID:              "g",
		ParentID:             "C",
		Type:                 discordgo.ChannelTypeGuildForum,
		Name:                 taskForumName,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{owRoleDenyView("g"), owRoleAllowView("r1")},
	}
	session := newPrivateForumTestSession(&discordgo.Guild{ID: "g"}, cat, chat, forum)
	p := &Platform{session: session}

	scope, err := p.TaskForumScope(context.Background(), chat.ID)
	if err != nil || scope.Channel != "" {
		t.Fatalf("private forum should be selected: %+v %v", scope, err)
	}
	// Simulate CHANNEL_UPDATE making the forum public.
	pubForum := *forum
	pubForum.PermissionOverwrites = []*discordgo.PermissionOverwrite{}
	_ = session.State.ChannelAdd(&pubForum)

	scope, err = p.TaskForumScope(context.Background(), chat.ID)
	if err != nil || scope.Channel != chat.ID {
		t.Fatalf("public forum update must immediately fall back to channel thread: %+v %v", scope, err)
	}
}

func TestTaskForumPrivateChannelWithoutForumFallsBackWithoutCreating(t *testing.T) {
	cat := &discordgo.Channel{ID: "C", GuildID: "g", Type: discordgo.ChannelTypeGuildCategory, Name: "cat"}
	chat := &discordgo.Channel{
		ID:                   "priv",
		GuildID:              "g",
		ParentID:             "C",
		Type:                 discordgo.ChannelTypeGuildText,
		PermissionOverwrites: []*discordgo.PermissionOverwrite{owRoleDenyView("g"), owRoleAllowView("r1")},
	}
	session := newPrivateForumTestSession(&discordgo.Guild{ID: "g"}, cat, chat)
	api := &privateThreadAPI{categoryForumAPI: categoryForumAPI{channels: map[string]*discordgo.Channel{
		cat.ID:  cat,
		chat.ID: chat,
	}}}
	p := &Platform{session: session}

	scope, err := p.TaskForumScope(context.Background(), chat.ID)
	if err != nil || scope.Channel != chat.ID {
		t.Fatalf("expected channel fallback scope: %+v %v", scope, err)
	}
	f, err := p.ensureTaskForum(api, chat.ID, "", []string{core.TaskForumTagRunning})
	if err != nil || f.ID != chat.ID || f.Channel != chat.ID || len(api.created) != 0 || api.listed != 0 {
		t.Fatalf("expected channel fallback without forum creation or list: f=%+v err=%v created=%d listed=%d", f, err, len(api.created), api.listed)
	}
}
