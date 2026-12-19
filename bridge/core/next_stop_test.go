package core

import "testing"

func TestNextStopAllScopesNativeOrders(t *testing.T) {
	e, p := newStopBot(t, "role", t.TempDir())
	q := &nativeTurnQueue{}
	e.next = q
	orders := &e.relaySessions.orders
	orders.running = make(map[string]*nativeOrder)
	add := func(id, platform, room, user string, rev int) *nativeOrder {
		msg := Message{Platform: platform, SessionKey: platform + ":" + room, ChannelID: room, UserID: user}
		o := &nativeOrder{e: e, id: id, revision: rev, msg: msg, stop: make(chan struct{})}
		orders.running[id] = o
		return o
	}
	mine := add("mine", "discord", "room", "u2", 3)
	other := add("other", "discord", "room", "u3", 2)
	thread := add("thread", "discord", "thread", "u2", 1)
	thread.msg.ChannelKey = "room" // parent workspace
	web := add("web", "cloud_web", "room", "u2", 1)

	check := func(o *nativeOrder, stopped bool) {
		t.Helper()
		select {
		case <-o.stop:
			if !stopped || orders.running[o.id] != nil {
				t.Fatalf("unexpected stop or retained entry for %s", o.id)
			}
		default:
			if stopped || orders.running[o.id] != o {
				t.Fatalf("missing stop or lost entry for %s", o.id)
			}
		}
	}
	send := func(id, text string) {
		e.handlePlatformMessage(p, &Message{MessageID: id, Platform: "discord", SessionKey: "discord:room:u2",
			ChannelID: "room", UserID: "u2", StopAll: true, ReplyCtx: "ctx", Content: text})
	}
	// A non-admin's bare stop reaches only that person's work, even in a shared session.
	send("1", "停")
	check(mine, true)
	check(other, false)
	check(thread, false)
	check(web, false)

	send("2", "/stop all")
	send("3", "/stop all") // idle, no extra acknowledgement or double close
	check(other, true)
	check(thread, false)
	check(web, false)
	if got := p.getSent(); len(got) != 2 {
		t.Fatalf("stop confirmations = %q", got)
	}
	got := q.snapshot()
	if len(got) != 2 {
		t.Fatalf("queue calls = %+v", got)
	}
	for i, o := range []*nativeOrder{mine, other} {
		r := got[i]
		if r.Op != "finish" || r.Project != "role" || r.ID != o.id || r.Revision != o.revision || r.Status != "cancelled" {
			t.Fatalf("unexpected cancellation %+v", r)
		}
	}
}
