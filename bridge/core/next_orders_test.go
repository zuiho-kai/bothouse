package core

import (
	"strings"
	"testing"
)

// The work remains supersedable while a reply waits for platform capacity.
// Hold the already rendered text, change the queue, then cross the send boundary.
func TestNextOrdersRecheckBeforeDelivery(t *testing.T) {
	q := nativeTestQueue(t)
	p := &nextRelayPlatform{stubPlatformEngine{n: "chat"}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = q
	finish := claimNativeTestOrder(t, q)
	one, err := q.Call(finish)
	if err != nil || !strings.Contains(one.Reply, finish.Result) {
		t.Fatalf("first result: %+v %v", one, err)
	}
	id := "#" + finish.ID[:8]
	msg := Message{Platform: "chat", SessionKey: "room", UserID: "person", MessageID: "2"}
	source := nativeOrder{e: e, platform: p, source: p, msg: msg}
	run := source
	run.stop, run.id, run.revision = make(chan struct{}), finish.ID, 1
	call := func(event, text string) NextRequest {
		return NextRequest{Op: "command", Project: "test", Agent: "worker", Platform: "chat", Session: "room", User: "person", Event: event, Text: text}
	}
	var held []func()
	for _, r := range []NextRequest{call("2", "/进度"), call("3", "/结果 "+id)} {
		before, err := q.Call(r)
		if err != nil || !strings.Contains(before.Reply, "v1") {
			t.Fatalf("first read: %+v, %v", before, err)
		}
		o := source
		r.Op = "read"
		o.query = &r
		held = append(held, func() {
			if o.reply(before.Reply, false) {
				t.Error("obsolete query sent", r.Text)
			}
		})
	}
	verdict, err := q.Call(call("4", "/验收 "+id+" v1 退回 请补齐"))
	if err != nil || verdict.ID != finish.ID || run.reply(one.Reply, true) {
		t.Fatalf("stale final after review: %+v %v", verdict, err)
	}
	revised, err := q.Call(call("5", "/改口 "+id+" 新要求"))
	if err != nil || !revised.Run || revised.Revision != 2 {
		t.Fatalf("revision: %+v %v", revised, err)
	}
	for _, check := range held {
		check()
	}
	review := source
	review.id, review.revision = verdict.ID, verdict.Revision
	if review.reply(verdict.Reply, false) {
		t.Error("outdated verdict sent")
	}
	close(run.stop)
	if run.reply("v1 已排队", false) || len(p.getSent()) != 0 {
		t.Fatalf("stale messages sent: %v", p.getSent())
	}
	r := call("6", "/进度")
	now, err := q.Call(r)
	r.Op = "read"
	source.query = &r
	if err != nil || !strings.Contains(now.Reply, "v2") || !source.reply(now.Reply, false) || len(p.getSent()) != 1 {
		t.Fatalf("latest status lost: %+v %v", now, err)
	}
}

func TestNextOrdersNoRevisionAfterBackgroundPermissionRemoved(t *testing.T) {
	p := &nextRelayPlatform{stubPlatformEngine{n: "chat"}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	o := &nativeOrder{e: e, platform: p, source: p, msg: Message{Platform: "chat", SessionKey: "chat:room"}, cmd: "改口"}
	if !o.allowed() {
		t.Fatal("expected access")
	}
	e.SetDisabledCommands([]string{"后台"})
	if o.allowed() {
		t.Error("revision would dispatch a fresh job with background access disabled")
	}
	o.cmd = "取消"
	if !o.allowed() {
		t.Error("must still be able to cancel")
	}
}

// The child can commit the final answer and exit before the reply reaches
// the bridge. Only the original execution can still own platform delivery.
func TestNextOrdersDeliverOnceAfterLostCompletion(t *testing.T) {
	q := nativeTestQueue(t)
	s := newTeamRelaySession()
	p := &nextRelayPlatform{stubPlatformEngine{n: "chat"}}
	e := NewEngine("test", &resultAgent{session: s}, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = q
	send := func() {
		e.handlePlatformMessage(p, &Message{MessageID: "101", Platform: "chat", SessionKey: "chat:room", ChannelID: "room", UserID: "person", Mentioned: true, ReplyCtx: "ctx", Content: "/后台 核对票数"})
	}
	send()
	waitTeamRelay(t, s.sent)
	q.mu.Lock()
	lost := &nextLostReply{WriteCloser: q.stdin, replies: q.replies}
	q.stdin = lost
	q.mu.Unlock()
	s.events <- Event{Type: EventResult, Content: "63 张"}
	e.messageWorkers.Wait()
	send()
	e.messageWorkers.Wait()
	sent := p.getSent()
	if !strings.Contains(lost.first.Reply, "63 张") || len(sent) != 2 || sent[1] != lost.first.Reply {
		t.Fatalf("saved %q, delivered %v", lost.first.Reply, sent)
	}
}
