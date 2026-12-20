package discord

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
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
	natural := read("natural", "1", "", "Please arrange independent review of the deliverable.")
	if !allow(natural) || !p.NextWorkOwner(natural) || allow(read("other", "2", "", "Please arrange independent review.")) {
		t.Fatal("invalid natural request origin")
	}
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

func TestNextReplyReceipts(t *testing.T) {
	session, _ := discordgo.New("Bot fixture")
	p := &Platform{session: session}
	recorded := 0
	rc := replyContext{channelID: "100", msgChannelID: "100", messageID: "601", next: &nextOrigin{platform: p}, recordSent: func(string) { recorded++ }}
	var attempts int
	var reply string
	var status int
	session.Client = &http.Client{Transport: &stallRetryTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		attempts++
		return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply))}, nil
	})}}
	for _, bad := range []string{`{"id":"123","channel_id":"200"}`, `{}`, `{"id":"0","channel_id":"100"}`, `{"id":"bad","channel_id":"100"}`, `null`, "upstream"} {
		status, reply, attempts, recorded = 200, bad, 0, 0
		if bad == "upstream" {
			status = 502
		}
		ctx := core.WithNextDelivery(t.Context(), "601", "ack")
		if err := p.Reply(ctx, rc, strings.Repeat("x", maxDiscordLen+1)); err == nil || attempts != 1 || recorded != 0 {
			t.Errorf("%q: err=%v requests=%d recorded=%d", bad, err, attempts, recorded)
		}
	}
	status, reply, attempts = 200, `{"id":"123","channel_id":"100"}`, 0
	moved := rc
	moved.channelID = "200"
	for _, target := range []any{moved, &interactionReplyCtx{channelID: "100"}} {
		if err := p.Reply(core.WithNextDelivery(t.Context(), "601", "final"), target, "result"); err == nil || attempts != 0 {
			t.Fatalf("re-routed task: %v, attempts=%d", err, attempts)
		}
	}
	// An ordinary slash command has the same origin. It must retain the normal reply path.
	status, reply, attempts = 200, `{}`, 0
	if err := p.Reply(t.Context(), rc, "ordinary"); err != nil || attempts != 1 {
		t.Fatalf("ordinary reply: %v, attempts=%d", err, attempts)
	}
}

func TestNextReplyNonce(t *testing.T) {
	session, _ := discordgo.New("Bot fixture")
	p := &Platform{session: session}
	rc := replyContext{channelID: "100", msgChannelID: "100", messageID: "601", next: &nextOrigin{platform: p}}
	var nonces []string
	session.Client = &http.Client{Transport: &stallRetryTransport{base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		var body struct {
			Nonce     string
			Enforce   bool                        `json:"enforce_nonce"`
			Reference *discordgo.MessageReference `json:"message_reference"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || !body.Enforce || body.Nonce == "" || len(body.Nonce) > 25 || body.Reference == nil || body.Reference.MessageID != rc.messageID {
			t.Fatalf("bad request: %+v, %v", body, err)
		}
		nonces = append(nonces, body.Nonce)
		if len(nonces) == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"id":"123","channel_id":"100"}`))}, nil
	})}}
	text := strings.Repeat("x", 2*maxDiscordLen)
	for _, send := range []struct{ event, stage, body string }{{"601", "ack", text}, {"601", "ack", text}, {"601", "final", text}, {"602", "ack", text}, {"602", "ack", "error"}} {
		rc.messageID = send.event
		if err := p.Reply(core.WithNextDelivery(t.Context(), send.event, send.stage), rc, send.body); err != nil {
			t.Fatal(err)
		}
	}
	if len(nonces) != 10 || nonces[0] != nonces[1] || nonces[1] != nonces[3] || nonces[2] != nonces[4] {
		t.Fatalf("retry was not idempotent: %v", nonces)
	}
	seen := map[string]bool{}
	for _, i := range []int{1, 2, 5, 6, 7, 8, 9} {
		if seen[nonces[i]] {
			t.Fatalf("different event, stage or fragment reused nonce: %v", nonces)
		}
		seen[nonces[i]] = true
	}
}

func TestNextFollowupSource(t *testing.T) {
	p, _ := newAuxTestPlatform(t, nil)
	p.setIdentity("401", "401")
	p.SetAllowFrom("1,2")
	p.channelNameCache.Store("100", "test")
	var got *core.Message
	p.handler = func(_ core.Platform, m *core.Message) { got = m }
	receive := func(id, user, text string, ref *discordgo.Message) *core.Message {
		got = nil
		m := &discordgo.Message{ID: id, ChannelID: "100", Author: &discordgo.User{ID: user}, Timestamp: time.Now(), Content: text}
		if ref != nil {
			m.Type, m.MessageReference, m.ReferencedMessage = discordgo.MessageTypeReply, ref.Reference(), ref
		}
		p.handleMessageCreate(nil, &discordgo.MessageCreate{Message: m})
		return got
	}
	const job = "0123abcd123456789abcdef012345678"
	remember := func(r nextReceipt) {
		p.nextReceipts.Store([5]string{"401", "", "100", "1", r.message}, r)
	}
	remember(nextReceipt{"500", job, 2})
	ref := &discordgo.Message{ID: "500", ChannelID: "100", Author: &discordgo.User{ID: "401", Bot: true}, Content: "#0123abcd v2 待验收\n/取消 #0123abcd"}
	source, ok := p.self.(interface {
		NextFollowupSource(*core.Message) (string, string, int, bool)
	})
	if !ok {
		t.Fatal("Discord has no verified receipt follow-up source")
	}
	reply := receive("11", "1", "Keep the columns in source order.", ref)
	text, id, rev, ok := source.NextFollowupSource(reply)
	if !ok || text != "Keep the columns in source order." || id != job || rev != 2 ||
		reply.Reference == nil || reply.Reference.Text != "#0123abcd v2" || strings.Contains(reply.Content, "/取消") {
		t.Fatalf("incorrect reply or quote isolation: %q %s v%d %v", text, id, rev, ok)
	}
	if p.NextReplyAllowed(receive("12", "2", "Continue", ref)) || p.NextReplyAllowed(receive("13", "1", "/取消 #0123abcd", ref)) {
		t.Fatal("receipt enabled someone else's reply or a command")
	}
	ref.ID = "501"
	if p.NextReplyAllowed(receive("14", "1", "Continue", ref)) {
		t.Fatal("ordinary bot text impersonated a receipt")
	}
	p.SetAllowFrom("2")
	if _, _, _, ok := source.NextFollowupSource(reply); ok {
		t.Fatal("follow-up survived permission revocation")
	}
	p.SetAllowFrom("1")
	remember(nextReceipt{"501", job, 3})
	remember(nextReceipt{"502", "abcdef01", 0})
	ref.ID = "500"
	if _, id, rev, ok := source.NextFollowupSource(receive("15", "1", "Continue", ref)); !ok || id != job || rev != 2 {
		t.Fatal("the queue must receive the original revision for its stale-version check")
	}
	ref.ID = "502"
	if _, id, rev, ok := source.NextFollowupSource(receive("16", "1", "Continue", ref)); !ok || id != "abcdef01" || rev != 0 {
		t.Fatal("used quoted text instead of the confirmed proposal identity")
	}
}

func TestNextGuildReceiptReply(t *testing.T) {
	p, _ := newAuxTestPlatform(t, nil)
	p.setIdentity("401", "401")
	p.botRoleIDs.Store("200", "501")
	p.channelNameCache.Store("100", "test")
	p.ReloadOptions(map[string]any{"allow_from": "1,2", "allow_guilds": "200", "share_session_in_channel": true})
	remember := func(r nextReceipt) {
		p.nextReceipts.Store([5]string{"401", "200", "100", "1", r.message}, r)
	}
	remember(nextReceipt{"500", "0123abcd", 2})
	remember(nextReceipt{"501", "abcdef01", 1})
	remember(nextReceipt{"502", "fedcba98", 0})
	remember(nextReceipt{"504", "cafebabe", 0})
	var got *core.Message
	p.handler = func(_ core.Platform, m *core.Message) { got = m }
	for _, tc := range []struct{ event, user, receipt, body, want string }{
		{"10", "1", "502", "按这个做", "fedcba98"},
		{"11", "1", "500", "Use TSV instead.", "0123abcd"},
		{"12", "1", "501", "<@401> 这版通过", "abcdef01"},
		{"13", "2", "500", "通过", ""},
		{"14", "1", "500", "<@402> 通过", ""},
		{"15", "1", "500", "@everyone 通过", ""},
		{"16", "1", "503", "通过", ""},
		{"17", "1", "504", "Go ahead", "cafebabe"},
	} {
		got = nil
		ref := &discordgo.Message{ID: tc.receipt, ChannelID: "100", GuildID: "200", Author: &discordgo.User{ID: "401", Bot: true}, Content: "untrusted quote"}
		m := &discordgo.Message{ID: tc.event, ChannelID: "100", GuildID: "200", Author: &discordgo.User{ID: tc.user}, Timestamp: time.Now(), Content: tc.body, Type: discordgo.MessageTypeReply, MessageReference: ref.Reference(), ReferencedMessage: ref}
		p.handleMessageCreate(nil, &discordgo.MessageCreate{Message: m})
		text, id, _, ok := p.NextFollowupSource(got)
		if got.ReplyCtx.(replyContext).NextReceiptReply() != (tc.want != "") || ok != (tc.want != "") || id != tc.want || ok && (text != strings.TrimPrefix(tc.body, "<@401> ") || strings.Contains(got.Content, "untrusted quote")) {
			t.Errorf("event %s: got %q %q %v", tc.event, text, id, ok)
		}
	}
}

func TestNextReceiptReplyAfterRestart(t *testing.T) {
	dir := t.TempDir()
	open := func(project, bot string) *Platform {
		platform, err := New(map[string]any{
			"token": "fixture", "cc_data_dir": dir, "cc_project": project,
			"allow_from": "1,2", "allow_guilds": "200,201", "share_session_in_channel": true,
		})
		if err != nil {
			t.Fatal(err)
		}
		p := platform.(*progressPlatform).Platform
		p.setIdentity(bot, bot)
		p.botRoleIDs.Store("200", "501")
		p.channelNameCache.Store("100", "test")
		return p
	}
	before := open("a", "401")
	receipts := []nextReceipt{{"500", "0123abcd", 0}, {"501", "abcdef01", 2}, {"502", "abcdef01", 3}}
	for _, r := range receipts {
		before.nextReceipts.Store([5]string{"401", "200", "100", "1", r.message}, r)
	}
	after := open("a", "401")
	var got *core.Message
	after.handler = func(_ core.Platform, m *core.Message) { got = m }
	const followup = "Use TSV instead."
	for _, want := range receipts {
		ref := &discordgo.Message{
			ID: want.message, ChannelID: "100", GuildID: "200",
			Author: &discordgo.User{ID: "401", Bot: true}, Content: "#ffffffff v9",
		}
		m := &discordgo.Message{
			ID: "9" + want.message, ChannelID: "100", GuildID: "200",
			Author: &discordgo.User{ID: "1"}, Timestamp: time.Now(), Content: followup,
			Type: discordgo.MessageTypeReply, MessageReference: ref.Reference(), ReferencedMessage: ref,
		}
		got = nil
		after.handleMessageCreate(nil, &discordgo.MessageCreate{Message: m})
		text, id, revision, ok := after.NextFollowupSource(got)
		if !ok || text != followup || id != want.id || revision != want.revision {
			t.Fatalf("receipt %s after restart: got %q %q v%d ok=%v", want.message, text, id, revision, ok)
		}
	}
	after.SetAllowFrom("2")
	if _, _, _, ok := after.NextFollowupSource(got); ok {
		t.Fatal("restored receipt bypassed revoked access")
	}
	key := [5]string{"401", "200", "100", "1", "501"}
	if _, ok := open("b", "401").nextReceipts.Load(key); ok {
		t.Fatal("receipt crossed projects")
	}
	for i := range key {
		other := key
		other[i] += "9"
		if _, ok := after.nextReceipts.Load(other); ok {
			t.Errorf("receipt crossed identity field %d", i)
		}
	}
	if err := os.WriteFile(after.nextReceipts.path(key), []byte(`{"id":"abcdef01"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := after.nextReceipts.Load(key); ok {
		t.Fatal("missing revision became an actionable proposal")
	}
}
