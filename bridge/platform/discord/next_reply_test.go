package discord

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

func TestNextReplySource(t *testing.T) {
	p, posted := newAuxTestPlatform(t, map[string]string{"100": "101"})
	p.self = &progressPlatform{p}
	p.setIdentity("401", "401")
	p.botRoleIDs.Store("200", "501")
	p.channelNameCache.Store("100", "test")
	opts := map[string]any{"allow_from": "1,2", "allow_guilds": "200", "share_session_in_channel": true, "group_reply_all": true}
	p.ReloadOptions(opts)
	var got *core.Message
	p.handler = func(_ core.Platform, m *core.Message) { got = m }
	read := func(id, user, guild, body string) *core.Message {
		got = nil
		m := &discordgo.Message{ID: id, ChannelID: "100", GuildID: guild, Content: body, Author: &discordgo.User{ID: user}, Timestamp: time.Now()}
		p.handleMessageCreate(nil, &discordgo.MessageCreate{Message: m})
		return got
	}
	group := read("1", "1", "200", "<@401> /后台 计算")
	if group == nil || group.Content != "/后台 计算" {
		t.Fatal("missing addressed command")
	}
	source, ok := p.self.(interface{ NextReplyAllowed(*core.Message) bool })
	if !ok {
		t.Fatal("live Discord callback has no authorization check for deferred replies")
	}
	allow := source.NextReplyAllowed
	if !allow(group) || !allow(read("2", "1", "200", "<@&501> /进度")) {
		t.Fatal("lost single mention")
	}
	if read("2", "1", "200", "<@&501> /进度") != nil {
		t.Fatal("duplicate reached handler")
	}
	for _, body := range []string{"/后台 计算", "<@401> <@402> /后台 计算", "<@402> /后台 计算", "/后台 计算 `<@401>`"} {
		if msg := read(body, "1", "200", body); msg == nil || allow(msg) {
			t.Fatalf("ordinary chat changed or task accepted: %s", body)
		}
	}
	other := &Platform{botID: "401", allowFrom: "1", shareSessionInChannel: true}
	if other.NextReplyAllowed(group) {
		t.Fatal("a second instance accepted the original message")
	}
	if allow(read("", "1", "200", "<@401> /进度")) {
		t.Fatal("missing event ID")
	}
	for i, change := range []func(*core.Message){
		func(m *core.Message) { m.UserID = "2" },
		func(m *core.Message) { m.SessionKey = "discord:101" },
		func(m *core.Message) { m.ChannelID = "101" },
		func(m *core.Message) { m.MessageID = "2" },
		func(m *core.Message) { m.Direct = true },
		func(m *core.Message) { m.Content = "/取消 #a" },
		func(m *core.Message) { m.FromBot = true },
		func(m *core.Message) { m.Guest = true },
		func(m *core.Message) { m.ReplyCtx = p.MarkSystemNotice(m.ReplyCtx) },
		func(m *core.Message) { m.ReplyCtx = replyContext{channelID: "100", messageID: "1"} },
	} {
		copy := *group
		change(&copy)
		if allow(&copy) {
			t.Fatalf("accepted changed message %d", i)
		}
	}
	if err := p.Reply(t.Context(), group.ReplyCtx, "41"); err != nil {
		t.Fatal(err)
	}
	if out := posted(); len(out) != 1 || out[0].channelID != "100" || out[0].body["message_reference"].(map[string]any)["message_id"] != "1" {
		t.Fatalf("wrong reply: %v", out)
	}
	opts["allow_guilds"] = "201"
	p.ReloadOptions(opts)
	if allow(group) {
		t.Fatal("guild removed while working")
	}
	opts["allow_guilds"] = "200"
	p.ReloadOptions(opts)
	p.SetAllowFrom("2")
	if allow(group) {
		t.Fatal("sender removed while working")
	}
	p.SetAllowFrom("*")
	dm := read("5", "1", "", "/进度")
	if dm == nil || allow(dm) {
		t.Fatal("wildcard did not keep ordinary DM separate")
	}
	s, err := discordgo.New("Bot fixture")
	if err != nil {
		t.Fatal(err)
	}
	s.Client = &http.Client{Transport: identityRoundTripper(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"401","owner":{"id":"1"}}`))}, nil
	})}
	p.wantMembersIntent(s)
	dm = read("6", "1", "", "/进度")
	if !allow(dm) || allow(read("7", "2", "", "/进度")) {
		t.Fatal("only the verified owner should have a DM command on an open bot")
	}
	if allow(read("8", "1", "200", "<@401> /进度")) {
		t.Fatal("public bot took a guild task")
	}
	p.membersDenied.Store(true)
	p.wantMembersIntent(s)
	if allow(dm) {
		t.Fatal("reused an unverified application owner after reconnect")
	}
	p.membersDenied.Store(false)
	p.wantMembersIntent(s)
	opts["allow_from"] = "*"
	opts["dm_deny_from"] = "1"
	p.ReloadOptions(opts)
	if allow(dm) {
		t.Fatal("DM revoked")
	}
}
