package cloudweb

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

// faultOutboxTransport simulates a DSH collab gateway with configurable link
// outages, dropped ACKs, and server-side ref_id deduplication matching
// dsh/collab/cloudweb.mjs (clientKey = reply:<member>:<ref_id>).
type faultOutboxTransport struct {
	mu            sync.Mutex
	disconnected  bool
	dropNextAck   bool
	refuseContent string // reply with this content is acked with an empty handle
	caps          map[string]bool
	waiters       map[string]chan string

	nextID     int
	byRefID    map[string]string // ref_id -> posted row id (server dedup table)
	posted     []map[string]any  // unique rows created on the server
	wireFrames []map[string]any  // every wire frame received (including retries)
}

func newFaultOutboxTransport() *faultOutboxTransport {
	return &faultOutboxTransport{
		caps:    capabilitySet([]string{"text", "preview", "update_message", "reply_in_place"}),
		waiters: map[string]chan string{},
		byRefID: map[string]string{},
		nextID:  100,
	}
}

func (f *faultOutboxTransport) Start(context.Context, inboundHandler) error { return nil }
func (f *faultOutboxTransport) Stop() error                                 { return nil }
func (f *faultOutboxTransport) Capabilities() map[string]bool               { return cloneCapabilities(f.caps) }

func (f *faultOutboxTransport) expectPreviewAck(refID string) func(time.Duration) (string, error) {
	return expectAck(&f.mu, f.waiters, refID)
}

func (f *faultOutboxTransport) setDisconnected(v bool) {
	f.mu.Lock()
	f.disconnected = v
	f.mu.Unlock()
}

func (f *faultOutboxTransport) setDropNextAck(v bool) {
	f.mu.Lock()
	f.dropNextAck = v
	f.mu.Unlock()
}

func (f *faultOutboxTransport) Send(_ context.Context, msg map[string]any) error {
	f.mu.Lock()
	if f.disconnected {
		f.mu.Unlock()
		return fmt.Errorf("cloud_web: websocket not connected")
	}
	cp := make(map[string]any, len(msg))
	for k, v := range msg {
		cp[k] = v
	}
	f.wireFrames = append(f.wireFrames, cp)

	if msg["type"] != "reply" {
		f.mu.Unlock()
		return nil
	}
	ref, _ := msg["ref_id"].(string)
	var rowID string
	if ref != "" {
		if existing, seen := f.byRefID[ref]; seen {
			rowID = existing
		} else {
			f.nextID++
			rowID = fmt.Sprintf("%d", f.nextID)
			f.byRefID[ref] = rowID
			f.posted = append(f.posted, cp)
		}
	} else {
		f.nextID++
		rowID = fmt.Sprintf("%d", f.nextID)
		f.posted = append(f.posted, cp)
	}

	if f.refuseContent != "" && msg["content"] == f.refuseContent {
		rowID = "" // gateway answered but stored nothing (room gone)
	}
	dropAck := f.dropNextAck
	if dropAck {
		f.dropNextAck = false
	}
	ch := f.waiters[ref]
	if !dropAck && ch != nil {
		delete(f.waiters, ref)
	}
	f.mu.Unlock()

	if !dropAck && ch != nil {
		ch <- rowID
	}
	return nil
}

func (f *faultOutboxTransport) snapshot() (posted []map[string]any, wire []map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	posted = append([]map[string]any(nil), f.posted...)
	wire = append([]map[string]any(nil), f.wireFrames...)
	return posted, wire
}

func newOutboxTestPlatform(t *testing.T, dataDir string, tp *faultOutboxTransport) *Platform {
	t.Helper()
	p := mustNew(t, map[string]any{
		"token":       "t",
		"transport":   "websocket",
		"ws_url":      "ws://127.0.0.1:1/ws",
		"cc_project":  "tester",
		"cc_data_dir": dataDir,
	})
	p.tp = tp
	p.outboxAckTimeout = 60 * time.Millisecond
	return p
}

func waitUntil(t *testing.T, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestFinalReplyOutbox_DisconnectedThenReconnect(t *testing.T) {
	dir := t.TempDir()
	tp := newFaultOutboxTransport()
	tp.setDisconnected(true)
	p := newOutboxTestPlatform(t, dir, tp)

	rc := p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2", Agent: true})
	if err := p.Reply(context.Background(), rc, "最终答复：实验完成"); err != nil {
		t.Fatalf("Reply while disconnected should persist to outbox without error, got %v", err)
	}
	if p.outbox.Len() != 1 {
		t.Fatalf("outbox len = %d, want 1", p.outbox.Len())
	}
	if _, err := os.Stat(p.outbox.path); err != nil {
		t.Fatalf("outbox file not persisted: %v", err)
	}

	tp.setDisconnected(false)
	p.notifyReady()

	waitUntil(t, "outbox drain on reconnect", func() bool { return p.outbox.Len() == 0 })
	posted, _ := tp.snapshot()
	if len(posted) != 1 {
		t.Fatalf("posted = %d, want 1", len(posted))
	}
	if posted[0]["content"] != "最终答复：实验完成" || posted[0]["agent"] != true {
		t.Fatalf("posted frame = %#v", posted[0])
	}
	if _, err := os.Stat(p.outbox.path); !os.IsNotExist(err) {
		t.Fatalf("outbox file should be removed when empty, stat err = %v", err)
	}
}

func TestFinalReplyOutbox_DroppedAckIdempotentReplay(t *testing.T) {
	dir := t.TempDir()
	tp := newFaultOutboxTransport()
	tp.setDropNextAck(true)
	p := newOutboxTestPlatform(t, dir, tp)

	recorded := make(chan string, 1)
	rc := p.RecordSentMessages(
		p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"}),
		func(id string) { recorded <- id },
	)
	if err := p.Reply(context.Background(), rc, "已写入但 ACK 丢了"); err != nil {
		t.Fatalf("Reply failed: %v", err)
	}
	// Server already stored 1 row, but because ACK dropped, entry remains in outbox.
	if p.outbox.Len() != 1 {
		t.Fatalf("outbox len = %d, want 1 after dropped ACK", p.outbox.Len())
	}
	posted, wire := tp.snapshot()
	if len(posted) != 1 || len(wire) != 1 {
		t.Fatalf("after first attempt: posted=%d wire=%d, want 1/1", len(posted), len(wire))
	}
	firstRef, _ := wire[0]["ref_id"].(string)
	if firstRef == "" {
		t.Fatal("first attempt missing ref_id")
	}

	// Reconnect replays the exact same ref_id; server deduplicates and returns the same row id.
	p.notifyReady()
	waitUntil(t, "outbox drain after idempotent replay", func() bool { return p.outbox.Len() == 0 })

	posted, wire = tp.snapshot()
	if len(wire) != 2 {
		t.Fatalf("wire attempts = %d, want 2", len(wire))
	}
	if wire[1]["ref_id"] != firstRef {
		t.Fatalf("replay ref_id = %v, want %q", wire[1]["ref_id"], firstRef)
	}
	if len(posted) != 1 {
		t.Fatalf("server created %d rows, want 1 (deduplicated)", len(posted))
	}
	select {
	case id := <-recorded:
		if id != "101" {
			t.Fatalf("recorded row id = %q, want 101", id)
		}
	case <-time.After(time.Second):
		t.Fatal("RecordSentMessages callback was not invoked after replay ACK")
	}
}

func TestFinalReplyOutbox_CrashRestartRecovery(t *testing.T) {
	dir := t.TempDir()
	tp1 := newFaultOutboxTransport()
	tp1.setDisconnected(true)
	p1 := newOutboxTestPlatform(t, dir, tp1)

	rc := p1.MarkFinalReply(replyContext{
		SessionKey: "cloud_web:room-9",
		ReplyCtx:   "room-9",
		MsgID:      "trigger-1",
		lead:       "LEAD_BOT",
		Agent:      true,
	})
	if err := p1.Reply(context.Background(), rc, "重启前未发出的交付"); err != nil {
		t.Fatalf("Reply failed: %v", err)
	}
	if p1.outbox.Len() != 1 {
		t.Fatalf("p1 outbox len = %d, want 1", p1.outbox.Len())
	}

	// Simulate process restart: brand new Platform instance pointing to the same dataDir.
	tp2 := newFaultOutboxTransport()
	p2 := newOutboxTestPlatform(t, dir, tp2)
	if p2.outbox.Len() != 1 {
		t.Fatalf("restarted platform loaded %d entries, want 1", p2.outbox.Len())
	}
	p2.notifyReady()
	waitUntil(t, "restarted platform flush", func() bool { return p2.outbox.Len() == 0 })

	posted, _ := tp2.snapshot()
	if len(posted) != 1 {
		t.Fatalf("posted = %d, want 1", len(posted))
	}
	if posted[0]["content"] != "<@LEAD_BOT> 重启前未发出的交付" {
		t.Fatalf("recovered content = %q, want lead mention preserved", posted[0]["content"])
	}
}

func TestFinalReplyOutbox_StrictFIFOAcrossReconnect(t *testing.T) {
	dir := t.TempDir()
	tp := newFaultOutboxTransport()
	tp.setDisconnected(true)
	p := newOutboxTestPlatform(t, dir, tp)

	rc := p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2", Agent: true})
	if err := p.Reply(context.Background(), rc, "第一段"); err != nil {
		t.Fatal(err)
	}
	if err := p.ReplyInPlace(context.Background(), replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "42"}, rc, "第二段原地提交"); err != nil {
		t.Fatal(err)
	}
	if err := p.Reply(context.Background(), rc, "第三段"); err != nil {
		t.Fatal(err)
	}
	if p.outbox.Len() != 3 {
		t.Fatalf("outbox len = %d, want 3", p.outbox.Len())
	}

	tp.setDisconnected(false)
	p.notifyReady()
	waitUntil(t, "all 3 FIFO entries flushed", func() bool { return p.outbox.Len() == 0 })

	posted, _ := tp.snapshot()
	want := []string{"第一段", "第二段原地提交", "第三段"}
	if len(posted) != len(want) {
		t.Fatalf("posted = %d, want %d", len(posted), len(want))
	}
	for i, w := range want {
		if posted[i]["content"] != w {
			t.Fatalf("posted[%d] = %q, want %q", i, posted[i]["content"], w)
		}
	}
	if posted[1]["preview_handle"] != "42" {
		t.Fatalf("posted[1] preview_handle = %v, want 42", posted[1]["preview_handle"])
	}
}

func TestFinalReplyOutbox_NonFinalLeavesWireUnchanged(t *testing.T) {
	dir := t.TempDir()
	tp := newFaultOutboxTransport()
	p := newOutboxTestPlatform(t, dir, tp)

	rc := replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"}
	if err := p.Reply(context.Background(), rc, "中途汇报"); err != nil {
		t.Fatal(err)
	}
	_, wire := tp.snapshot()
	if len(wire) != 1 {
		t.Fatalf("wire = %d, want 1", len(wire))
	}
	if _, has := wire[0]["ref_id"]; has {
		t.Fatalf("non-final reply should not carry ref_id, got %#v", wire[0])
	}
	if p.outbox.Len() != 0 {
		t.Fatalf("outbox len = %d, want 0", p.outbox.Len())
	}
}

func TestFinalReplyOutbox_TTLAndCapacityEviction(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	o := newReplyOutbox(replyOutboxPath(t.TempDir(), "cloud_web", "cap-test"))
	o.maxEntries = 2
	o.ttl = time.Hour
	o.now = func() time.Time { return now }

	if err := o.Enqueue(pendingFinalReply{RefID: "r1", Content: "old", CreatedAt: now.Add(-2 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := o.Enqueue(pendingFinalReply{RefID: "r2", Content: "a", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := o.Enqueue(pendingFinalReply{RefID: "r3", Content: "b", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := o.Enqueue(pendingFinalReply{RefID: "r4", Content: "c", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	snap := o.Snapshot()
	if len(snap) != 2 || snap[0].RefID != "r3" || snap[1].RefID != "r4" {
		t.Fatalf("snapshot after TTL+cap = %#v, want [r3, r4]", snap)
	}
}

// #2618 (from #2666): an empty preview_ack means the gateway stored nothing (room gone).
// The entry must leave the outbox; kept at the head it would hold every later final reply back.
func TestFinalReplyOutbox_EmptyAckDropsHeadAndLaterRepliesGoOut(t *testing.T) {
	dir := t.TempDir()
	tp := newFaultOutboxTransport()
	tp.refuseContent = "发往已删房间"
	p := newOutboxTestPlatform(t, dir, tp)

	gone := p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-gone", ReplyCtx: "room-gone"})
	if err := p.Reply(context.Background(), gone, "发往已删房间"); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if n := p.outbox.Len(); n != 0 {
		t.Fatalf("outbox len = %d after empty ack, want 0", n)
	}
	ok := p.MarkFinalReply(replyContext{SessionKey: "cloud_web:room-2", ReplyCtx: "room-2"})
	if err := p.Reply(context.Background(), ok, "后面的答复"); err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if n := p.outbox.Len(); n != 0 {
		t.Fatalf("outbox len = %d, want 0", n)
	}
	_, wire := tp.snapshot()
	if len(wire) != 2 || wire[1]["content"] != "后面的答复" {
		t.Fatalf("wire = %#v, want the dead reply once then the next one", wire)
	}
}

func TestReplyOutboxPath_PerPlatform(t *testing.T) {
	a := replyOutboxPath("/d", "dsh", "maomao")
	b := replyOutboxPath("/d", "dsh2", "maomao")
	if a == b {
		t.Fatalf("two cloud_web platforms of one project share %s", a)
	}
	if want := "/d/cloudweb-outbox/maomao-dsh.json"; a != want {
		t.Fatalf("path = %s, want %s", a, want)
	}
}
