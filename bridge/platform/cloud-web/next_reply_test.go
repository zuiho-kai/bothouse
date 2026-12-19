package cloudweb

import (
	"encoding/json"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestNextReplySource(t *testing.T) {
	p := mustNew(t, map[string]any{"token": "fixture", "ws_url": "ws://127.0.0.1:1/ws?bot=a", "allow_from": "u1,u2", "share_session_in_channel": true, "group_reply_all": true})
	tp := &recTransport{}
	p.tp = tp
	var got *core.Message
	p.handler = func(_ core.Platform, m *core.Message) { got = m }
	read := func(m wireInboundMessage) *core.Message {
		got = nil
		data, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		p.handleWire(data)
		return got
	}
	in := wireInboundMessage{Type: "message", MsgID: "a", ChatID: "room-1", ChatType: "group", ReplyCtx: "room-1", UserID: "u1", Content: "@橘 /后台 计算", Members: []hubMember{{ID: "a", Name: "橘"}, {ID: "b", Name: "蓝"}}}
	group := read(in)
	if group == nil || group.Content != "/后台 计算" {
		t.Fatal("missing addressed command")
	}
	source, ok := core.Platform(p).(interface{ NextReplyAllowed(*core.Message) bool })
	if !ok {
		t.Fatal("live cloud_web callback has no authorization check for deferred replies")
	}
	allow := source.NextReplyAllowed
	if !allow(group) || read(in) != nil {
		t.Fatal("expected one addressed message")
	}
	other := &Platform{name: p.name, allowFrom: "u1", shareInChannel: true}
	if other.NextReplyAllowed(group) {
		t.Fatal("a second instance accepted the original message")
	}
	explicit := true
	for _, tc := range []struct {
		id  string
		mut func(*wireInboundMessage)
		ok  bool
	}{
		{"bare", func(m *wireInboundMessage) { m.Content = "/后台 计算" }, false},
		{"default", func(m *wireInboundMessage) { m.Content = "/后台 计算"; m.DefaultReply = "a" }, false},
		{"other", func(m *wireInboundMessage) { m.Content = "@蓝 /后台 计算" }, false},
		{"many", func(m *wireInboundMessage) { m.Content = "@蓝 @橘 /后台 计算" }, false},
		{"", func(m *wireInboundMessage) {}, false},
		{"guest", func(m *wireInboundMessage) { m.Guest = true }, false},
		{"bot", func(m *wireInboundMessage) { m.FromBot = true }, false},
		{"quote", func(m *wireInboundMessage) { m.Quote = "/后台 其他人说的\n" }, false},
		{"session", func(m *wireInboundMessage) { m.SessionKey = "cloud_web:room-9" }, false},
		{"reply", func(m *wireInboundMessage) { m.ReplyCtx = "room-9" }, false},
		{"direct", func(m *wireInboundMessage) { m.ChatType = "direct"; m.Content = "/进度" }, true},
		{"explicit", func(m *wireInboundMessage) { m.Members = nil; m.Content = "/进度"; m.Mentioned = &explicit }, true},
	} {
		m := in
		m.MsgID = tc.id
		tc.mut(&m)
		if msg := read(m); msg == nil || allow(msg) != tc.ok {
			t.Errorf("%q ordinary input lost or wrong task decision", tc.id)
		}
	}
	for i, change := range []func(*core.Message){
		func(m *core.Message) { m.UserID = "u2" },
		func(m *core.Message) { m.SessionKey = "cloud_web:room-2" },
		func(m *core.Message) { m.ChannelID = "room-2" },
		func(m *core.Message) { m.MessageID = "b" },
		func(m *core.Message) { m.Direct = true },
		func(m *core.Message) { m.Content = "/取消 #a" },
		func(m *core.Message) { m.FromBot = true },
		func(m *core.Message) { m.Guest = true },
		func(m *core.Message) {
			m.ReplyCtx = replyContext{SessionKey: "cloud_web:room-1", ReplyCtx: "room-1", MsgID: "a"}
		},
	} {
		copy := *group
		change(&copy)
		if allow(&copy) {
			t.Fatalf("accepted changed message %d", i)
		}
	}
	p.storeReplyCtx(group.SessionKey, "room-9")
	if !allow(group) {
		t.Fatal("the original reply target is intact")
	}
	if err := p.Reply(t.Context(), group.ReplyCtx, "41"); err != nil {
		t.Fatal(err)
	}
	if len(tp.sent) != 1 || tp.sent[0]["reply_ctx"] != "room-1" || tp.sent[0]["session_key"] != "cloud_web:room-1" {
		t.Fatalf("wrong reply: %v", tp.sent)
	}
	for _, list := range []string{"u2", "*", ""} {
		p.SetAllowFrom(list)
		if allow(group) {
			t.Fatal("sender removed or wildcarded while working")
		}
	}
}
