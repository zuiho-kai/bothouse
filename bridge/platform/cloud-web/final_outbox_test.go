package cloudweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// flakyGateway plays the DSH collab gateway for #2618: a reply frame with ref_id is stored once
// under that ref_id (clientKey reply:<member>:<ref_id>, #2484) and acked with the row id. It can
// be down (Send fails) or drop acks after storing (the 落库后丢 ACK case).
type flakyGateway struct {
	mu       sync.Mutex
	up       bool
	dropAcks bool
	rows     []string          // stored contents, in order
	byRef    map[string]string // ref_id → row id
	frames   []map[string]any  // every frame written
	amu      sync.Mutex
	waiters  map[string]chan string
}

func newFlakyGateway(up bool) *flakyGateway {
	return &flakyGateway{up: up, byRef: map[string]string{}, waiters: map[string]chan string{}}
}

func (g *flakyGateway) Start(context.Context, inboundHandler) error { return nil }
func (g *flakyGateway) Stop() error                                 { return nil }
func (g *flakyGateway) Capabilities() map[string]bool {
	return capabilitySet([]string{"text", "preview", "update_message", "reply_in_place"})
}
func (g *flakyGateway) expectPreviewAck(refID string) func(time.Duration) (string, error) {
	return expectAck(&g.amu, g.waiters, refID)
}

func (g *flakyGateway) set(up, dropAcks bool) {
	g.mu.Lock()
	g.up, g.dropAcks = up, dropAcks
	g.mu.Unlock()
}

func (g *flakyGateway) Send(_ context.Context, msg map[string]any) error {
	g.mu.Lock()
	if !g.up {
		g.mu.Unlock()
		return errors.New("cloud_web: websocket not connected")
	}
	g.frames = append(g.frames, msg)
	ref, hasRef := msg["ref_id"].(string)
	if msg["type"] != "reply" || !hasRef {
		if msg["type"] == "reply" {
			g.rows = append(g.rows, fmt.Sprint(msg["content"]))
		}
		g.mu.Unlock()
		return nil
	}
	id, seen := g.byRef[ref]
	if !seen {
		g.rows = append(g.rows, fmt.Sprint(msg["content"]))
		id = fmt.Sprint(len(g.rows))
		g.byRef[ref] = id
	}
	drop := g.dropAcks
	g.mu.Unlock()
	if drop {
		return nil
	}
	g.amu.Lock()
	ch := g.waiters[ref]
	g.amu.Unlock()
	if ch != nil {
		ch <- id
	}
	return nil
}

func (g *flakyGateway) snapshot() ([]string, []map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]string(nil), g.rows...), append([]map[string]any(nil), g.frames...)
}

// newOutboxPlatform starts a cloud_web platform over g with its outbox under dir.
func newOutboxPlatform(t *testing.T, g *flakyGateway, dir string) *Platform {
	t.Helper()
	p := &Platform{name: "cloud_web", project: "proj", tp: g, replyCtxs: map[string]string{}}
	p.outbox = newFinalOutbox(dir, p.project, p.name, p.sendWire, g)
	p.outbox.ackTimeout = 300 * time.Millisecond // test speed; production uses taskCardAckTimeout
	if err := p.Start(func(core.Platform, *core.Message) {}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Stop() })
	return p
}

func finalCtx(p *Platform) any {
	return p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"})
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func outboxOnDisk(t *testing.T, p *Platform) []outboxRecord {
	t.Helper()
	data, err := os.ReadFile(p.outbox.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var recs []outboxRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		t.Fatal(err)
	}
	return recs
}

// 1. 发送前断线: the websocket is down when the final answer is sent. Reply must not fail (core
// would give up or send it a second way); the answer is on disk and goes out once on reconnect.
func TestFinalOutboxDownBeforeSend(t *testing.T) {
	g := newFlakyGateway(false)
	p := newOutboxPlatform(t, g, t.TempDir())
	if err := p.Reply(context.Background(), finalCtx(p), "最终答复"); err != nil {
		t.Fatalf("Reply while down = %v, want nil (queued)", err)
	}
	recs := outboxOnDisk(t, p)
	if len(recs) != 1 || recs[0].Frame["content"] != "最终答复" {
		t.Fatalf("outbox on disk = %+v", recs)
	}
	if fi, err := os.Stat(p.outbox.path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("outbox file mode = %v, %v", fi.Mode(), err)
	}
	g.set(true, false)
	p.outbox.kick() // what ws.onConnected does
	waitFor(t, "outbox empty", func() bool { return p.outbox.pending() == 0 })
	rows, _ := g.snapshot()
	if len(rows) != 1 || rows[0] != "最终答复" {
		t.Fatalf("channel rows = %q", rows)
	}
	if len(outboxOnDisk(t, p)) != 0 {
		t.Fatal("confirmed reply left on disk")
	}
}

// 2. 落库后丢 ACK: the gateway stored the row but the ack was lost. The resend uses the same
// ref_id, the gateway dedups it, and the channel shows the answer exactly once.
func TestFinalOutboxAckLostAfterStore(t *testing.T) {
	g := newFlakyGateway(true)
	g.set(true, true)
	p := newOutboxPlatform(t, g, t.TempDir())
	ids := make(chan string, 2)
	rc := p.RecordSentMessages(finalCtx(p), func(id string) { ids <- id })
	if err := p.Reply(context.Background(), rc, "答复A"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "first send", func() bool { _, f := g.snapshot(); return len(f) == 1 })
	time.Sleep(400 * time.Millisecond) // past ackTimeout
	if p.outbox.pending() != 1 {
		t.Fatalf("unconfirmed reply dropped: pending=%d", p.outbox.pending())
	}
	g.set(true, false)
	p.outbox.kick()
	waitFor(t, "outbox empty", func() bool { return p.outbox.pending() == 0 })
	rows, frames := g.snapshot()
	if len(rows) != 1 {
		t.Fatalf("channel rows = %q, want one", rows)
	}
	if len(frames) < 2 {
		t.Fatalf("no resend: %v", frames)
	}
	for _, f := range frames {
		if f["ref_id"] != frames[0]["ref_id"] {
			t.Fatalf("resend must reuse ref_id: %v", frames)
		}
	}
	select {
	case id := <-ids:
		if id != "1" {
			t.Fatalf("recorded id %q", id)
		}
	case <-time.After(time.Second):
		t.Fatal("sent id not recorded after confirmation")
	}
}

// 3. 投递中 Bridge 崩溃重启: the answer was queued and the process went away before it was
// confirmed. A new process on the same data dir sends it with the same ref_id.
func TestFinalOutboxSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	g := newFlakyGateway(false)
	p1 := newOutboxPlatform(t, g, dir)
	if err := p1.Reply(context.Background(), finalCtx(p1), "重启前的答复"); err != nil {
		t.Fatal(err)
	}
	ref := outboxOnDisk(t, p1)[0].RefID
	_ = p1.Stop()

	g.set(true, false)
	p2 := newOutboxPlatform(t, g, dir) // Start loads the file; the first connect kicks it
	p2.outbox.kick()
	waitFor(t, "outbox empty after restart", func() bool { return p2.outbox.pending() == 0 })
	rows, frames := g.snapshot()
	if len(rows) != 1 || rows[0] != "重启前的答复" || frames[0]["ref_id"] != ref {
		t.Fatalf("rows=%q frames=%v want ref %s", rows, frames, ref)
	}
}

// 4. 多条待发保序: several final answers held back by an outage go out in the order written.
func TestFinalOutboxKeepsOrder(t *testing.T) {
	g := newFlakyGateway(false)
	p := newOutboxPlatform(t, g, t.TempDir())
	for _, s := range []string{"一", "二", "三"} {
		if err := p.Reply(context.Background(), finalCtx(p), s); err != nil {
			t.Fatal(err)
		}
	}
	// A ReplyInPlace final commit queues behind them, keeping its preview_handle.
	if err := p.ReplyInPlace(context.Background(), replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "77"}, finalCtx(p), "四"); err != nil {
		t.Fatal(err)
	}
	g.set(true, false)
	p.outbox.kick()
	waitFor(t, "outbox empty", func() bool { return p.outbox.pending() == 0 })
	rows, frames := g.snapshot()
	if fmt.Sprint(rows) != "[一 二 三 四]" {
		t.Fatalf("order = %q", rows)
	}
	if frames[3]["preview_handle"] != "77" {
		t.Fatalf("in-place frame lost preview_handle: %v", frames[3])
	}
}

// 5. 非最终消息 wire 格式不变: an interim reply carries no ref_id and never touches the outbox;
// while down it still fails as before.
func TestFinalOutboxLeavesInterimRepliesAlone(t *testing.T) {
	g := newFlakyGateway(true)
	p := newOutboxPlatform(t, g, t.TempDir())
	if err := p.Reply(context.Background(), replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"}, "中间段"); err != nil {
		t.Fatal(err)
	}
	_, frames := g.snapshot()
	if len(frames) != 1 {
		t.Fatalf("frames = %v", frames)
	}
	if _, has := frames[0]["ref_id"]; has {
		t.Fatalf("interim reply got ref_id: %v", frames[0])
	}
	want := map[string]any{"type": "reply", "session_key": "cloud_web:room-2", "reply_ctx": "room-2", "content": "中间段", "format": "text"}
	if fmt.Sprint(frames[0]) != fmt.Sprint(want) {
		t.Fatalf("interim frame = %v, want %v", frames[0], want)
	}
	g.set(false, false)
	if err := p.Reply(context.Background(), replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"}, "x"); err == nil {
		t.Fatal("interim reply while down must still report the error")
	}
	if p.outbox.pending() != 0 || len(outboxOnDisk(t, p)) != 0 {
		t.Fatal("interim reply went into the outbox")
	}
}

// New wires the outbox only when the bridge passes a data dir; without one nothing changes.
func TestFinalOutboxNeedsDataDir(t *testing.T) {
	without := mustNew(t, map[string]any{"token": "t", "transport": "websocket", "ws_url": "ws://127.0.0.1:1/ws"})
	if without.outbox != nil {
		t.Fatal("outbox without cc_data_dir")
	}
	dir := t.TempDir()
	with := mustNew(t, map[string]any{"token": "t", "transport": "websocket", "ws_url": "ws://127.0.0.1:1/ws", "cc_data_dir": dir, "cc_project": "maomao"})
	if with.outbox == nil || with.outbox.path != dir+"/cloudweb-outbox/maomao-cloud_web.json" {
		t.Fatalf("outbox = %+v", with.outbox)
	}
}
