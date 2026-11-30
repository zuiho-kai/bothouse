package discord

import (
	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
	"testing"
	"time"
)

type forumInboundEngine struct {
	secondary bool
	notOwned  bool
}

func (*forumInboundEngine) OnPlatformEvent(core.Platform, core.PlatformEvent) {}
func (h *forumInboundEngine) ResolveTaskForumReply(platform, guild, parent, thread string) (*core.TaskForumReply, bool) {
	if platform != "discord" || guild != "guild" || thread != "post" || (parent != "" && parent != "forum") {
		return nil, false
	}
	if h.secondary {
		return nil, true
	}
	return &core.TaskForumReply{Board: 779, Thread: thread, Chat: "discord:source", Owned: !h.notOwned}, true
}

func TestTaskForumInboundGateway(t *testing.T) {
	otherBot := &Platform{botID: "222", botName: "C酱"}
	teamPlatforms.Store("222", otherBot)
	t.Cleanup(func() { teamPlatforms.Delete("222") })

	for _, tc := range []struct {
		name                                                string
		bot, webhook, secondary, notOwned, denied, ordinary bool
		content                                             string
		mentions, replyTo                                   string
		want                                                int
	}{
		{name: "owner gets unmentioned human comment", want: 1},
		{name: "owner gets self-reply without mention", content: "补充一句", replyTo: "person", want: 1},
		{name: "non-owner ignores unmentioned human comment", notOwned: true},
		{name: "owner ignores message mentioning another person", content: "<@333> 你直接艾特就好了", mentions: "333"},
		{name: "owner ignores message mentioning another bot", content: "<@222> 暂停", mentions: "222"},
		{name: "owner ignores message calling teammate by name", content: "C酱 看一下"},
		{name: "owner ignores reply to another person", content: "好的", replyTo: "333", mentions: "333"},
		{name: "owner ignores reply to another bot", content: "好的", replyTo: "222"},
		{name: "owner accepts mention of bot", content: "<@111> 暂停", mentions: "111", want: 1},
		{name: "owner accepts mention of bot role", content: "<@&role-bot> 暂停", want: 1},
		{name: "owner accepts reply to bot", content: "选A继续", replyTo: "111", want: 1},
		{name: "owner accepts call by name", content: "lead 暂停", want: 1},
		{name: "non-owner accepts mention of bot", notOwned: true, content: "<@111> 暂停", mentions: "111", want: 1},
		{name: "non-owner accepts mention of bot role", notOwned: true, content: "<@&role-bot> 暂停", want: 1},
		{name: "non-owner accepts reply to bot", notOwned: true, content: "选A继续", replyTo: "111", want: 1},
		{name: "non-owner accepts call by name", notOwned: true, content: "lead 暂停", want: 1},
		{name: "bot explicitly mentioned", bot: true},
		{name: "webhook masquerading as human", webhook: true},
		{name: "secondary engine", secondary: true},
		{name: "unauthorized person", denied: true},
		{name: "ordinary thread", ordinary: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var delivered []*core.Message
			p := &Platform{botID: "111", botName: "lead", allowFrom: "*", allowBots: "person", threadIsolation: true}
			if tc.denied {
				p.allowFrom = "other"
			}
			p.SetPlatformEventHandler(&forumInboundEngine{secondary: tc.secondary, notOwned: tc.notOwned})
			p.botRoleIDs.Store("guild", "role-bot")
			p.handler = func(_ core.Platform, msg *core.Message) { delivered = append(delivered, msg) }
			s := &discordgo.Session{State: discordgo.NewState()}
			id := "post"
			if tc.ordinary {
				id = "ordinary"
			}
			if err := s.State.GuildAdd(&discordgo.Guild{ID: "guild"}); err != nil {
				t.Fatal(err)
			}
			if err := s.State.ChannelAdd(&discordgo.Channel{ID: id, GuildID: "guild", ParentID: "forum", Type: discordgo.ChannelTypeGuildPublicThread}); err != nil {
				t.Fatal(err)
			}
			m := &discordgo.MessageCreate{Message: &discordgo.Message{ID: "message", GuildID: "guild", ChannelID: id, Timestamp: time.Now(), Author: &discordgo.User{ID: "person", Bot: tc.bot}, Content: "暂停"}}
			if tc.ordinary {
				m.Content = "补充要求"
			}
			if tc.bot {
				m.Content = "<@111> 补充要求"
				m.Mentions = []*discordgo.User{{ID: "111"}}
			}
			if tc.webhook {
				m.WebhookID = "hook"
			}
			if tc.content != "" {
				m.Content = tc.content
			}
			if tc.mentions != "" {
				m.Mentions = []*discordgo.User{{ID: tc.mentions}}
			}
			if tc.replyTo != "" {
				m.Type = discordgo.MessageTypeReply
				m.ReferencedMessage = &discordgo.Message{ID: "earlier", ChannelID: id, Author: &discordgo.User{ID: tc.replyTo, Bot: tc.replyTo == "111" || tc.replyTo == "222"}, Content: "上一条"}
			}
			p.handleMessageCreate(s, m)
			if len(delivered) != tc.want {
				t.Fatalf("delivered=%d, want=%d", len(delivered), tc.want)
			}
			if tc.want != 0 {
				msg := delivered[0]
				if msg.TaskForum == nil || msg.TaskForum.Board != 779 || !msg.Mentioned || msg.FromBot {
					t.Fatalf("wrong metadata: %+v", msg)
				}
				rc := msg.ReplyCtx.(replyContext)
				if rc.channelID != "post" || rc.messageID != "message" || rc.lead != "" {
					t.Fatalf("wrong delivery: %+v", rc)
				}
			}
		})
	}
}

func TestTaskForumInboundRoutesOnlyOwnerOnUnmentionedComment(t *testing.T) {
	owner := &Platform{botID: "1001", botName: "大豆包", allowFrom: "*", threadIsolation: true}
	peer := &Platform{botID: "1002", botName: "C酱", allowFrom: "*", threadIsolation: true}
	teamPlatforms.Store(owner.botID, owner)
	teamPlatforms.Store(peer.botID, peer)
	t.Cleanup(func() {
		teamPlatforms.Delete(owner.botID)
		teamPlatforms.Delete(peer.botID)
	})
	owner.SetPlatformEventHandler(&forumInboundEngine{notOwned: false})
	peer.SetPlatformEventHandler(&forumInboundEngine{notOwned: true})
	owner.botRoleIDs.Store("guild", "role-owner")
	peer.botRoleIDs.Store("guild", "role-peer")

	s := &discordgo.Session{State: discordgo.NewState()}
	if err := s.State.GuildAdd(&discordgo.Guild{ID: "guild"}); err != nil {
		t.Fatal(err)
	}
	if err := s.State.ChannelAdd(&discordgo.Channel{ID: "post", GuildID: "guild", ParentID: "forum", Type: discordgo.ChannelTypeGuildPublicThread}); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name      string
		content   string
		mentions  string
		wantOwner int
		wantPeer  int
	}{
		{name: "unmentioned comment wakes only owner", content: "这里再改一下", wantOwner: 1, wantPeer: 0},
		{name: "explicit mention wakes target peer only", content: "<@1002> 看一下", mentions: "1002", wantOwner: 0, wantPeer: 1},
		{name: "leading teammate name wakes target peer only", content: "C酱 看一下", wantOwner: 0, wantPeer: 1},
		{name: "mention of human colleague wakes neither", content: "<@2002> 看一下", mentions: "2002", wantOwner: 0, wantPeer: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var ownerMsgs, peerMsgs []*core.Message
			owner.handler = func(_ core.Platform, msg *core.Message) { ownerMsgs = append(ownerMsgs, msg) }
			peer.handler = func(_ core.Platform, msg *core.Message) { peerMsgs = append(peerMsgs, msg) }
			m := &discordgo.MessageCreate{Message: &discordgo.Message{
				ID: tc.name, GuildID: "guild", ChannelID: "post", Timestamp: time.Now(),
				Author: &discordgo.User{ID: "human1"}, Content: tc.content,
			}}
			if tc.mentions != "" {
				m.Mentions = []*discordgo.User{{ID: tc.mentions}}
			}
			owner.handleMessageCreate(s, m)
			peer.handleMessageCreate(s, m)
			if len(ownerMsgs) != tc.wantOwner || len(peerMsgs) != tc.wantPeer {
				t.Fatalf("got owner=%d peer=%d, want owner=%d peer=%d", len(ownerMsgs), len(peerMsgs), tc.wantOwner, tc.wantPeer)
			}
		})
	}
}
