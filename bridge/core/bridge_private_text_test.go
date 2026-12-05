package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type bridgeControlledSession struct {
	resultAgentSession
	prompts chan string
}

func (s *bridgeControlledSession) Send(_ string, id string, _ []ImageAttachment, _ []FileAttachment) error {
	s.prompts <- id
	return nil
}

func TestBridgePrivateTextTurnThroughEngine(t *testing.T) {
	bs, url := startTestBridge(t, "")
	bp := bs.NewPlatform("house")
	session := &bridgeControlledSession{resultAgentSession: resultAgentSession{events: make(chan Event, 8)}, prompts: make(chan string, 4)}
	e := NewEngine("house", &resultAgent{session: session}, []Platform{bp}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
	bs.RegisterEngine("house", e, bp)
	if err := e.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Stop() })
	conn := dialWS(t, url, nil)
	mustWriteJSON(t, conn, map[string]any{"type": "register", "platform": "friend", "capabilities": []string{"text", bridgePrivateTextV1}})
	ack := readMsg(t, conn)
	if ack["accepted_capabilities"] == nil {
		t.Fatal(ack)
	}
	send := func(id string) {
		mustWriteJSON(t, conn, map[string]any{"type": "message", "project": "house", "receipt_mode": bridgePrivateTextV1, "direct": true, "msg_id": id, "reply_ctx": "turn-" + id, "session_key": "arcade:abc", "user_id": "reader", "content": "read a book"})
	}
	prompt := func(id string) {
		t.Helper()
		select {
		case got := <-session.prompts:
			if got != id {
				t.Fatalf("prompt %q, want %q", got, id)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("no prompt", id)
		}
	}
	next := func(id string, kind string) map[string]any {
		t.Helper()
		for {
			m := readMsg(t, conn)
			if m["msg_id"] == nil {
				continue
			}
			if m["msg_id"] != id || m["reply_ctx"] != "turn-"+id || m["session_key"] != "arcade:abc" {
				t.Fatal(m)
			}
			if m["event"] != kind && m["type"] != kind {
				t.Fatalf("wanted %s, got %v", kind, m)
			}
			return m
		}
	}
	send("1")
	prompt("1")
	send("2")
	next("2", "queued")
	if os.Getenv("BOTHOUSE_TEST_SLOW_PRIVATE_TURN") == "1" {
		// Keep the registered socket live while the actual pending generation
		// crosses the legacy receiver's one-minute post-notice boundary.
		for i := 0; i < 3; i++ {
			time.Sleep(21 * time.Second)
			mustWriteJSON(t, conn, map[string]any{"type": "ping"})
			for {
				frame := readMsg(t, conn)
				if frame["type"] == "pong" {
					break
				}
				if frame["msg_id"] != nil {
					t.Fatal("premature turn output", frame)
				}
			}
		}
	}
	for _, id := range []string{"1", "2"} {
		if id == "2" {
			prompt(id)
		}
		session.events <- Event{Type: EventResult, Content: "answer", Done: true}
		if m := next(id, "reply"); m["part"] != float64(1) || m["content"] != "answer" {
			t.Fatal(m)
		}
		if m := next(id, "end"); m["parts"] != float64(1) || m["outcome"] != "answered" {
			t.Fatal(m)
		}
	}
}

func TestBridgePrivateTextSocketAndParts(t *testing.T) {
	bs, url := startTestBridge(t, "")
	bp := bs.NewPlatform("house")
	bs.RegisterEngine("house", NewEngine("house", &stubAgent{}, []Platform{bp}, "", LangEnglish), bp)
	inputs := make(chan *Message, 1)
	bp.handler = func(_ Platform, m *Message) { inputs <- m }
	first := dialWS(t, url, nil)
	register(t, first, "friend", []string{bridgePrivateTextV1})
	send := map[string]any{"type": "message", "project": "house", "receipt_mode": bridgePrivateTextV1, "direct": true, "msg_id": "2", "reply_ctx": "b", "session_key": "chat", "user_id": "reader", "content": "hello"}
	mustWriteJSON(t, first, send)
	m := <-inputs
	r := bridgeReceipt(m.ReplyCtx)
	if err := r.queued(); err != nil {
		t.Fatal(err)
	}
	if err := r.queued(); err != nil {
		t.Fatal(err)
	}
	if msg := readMsg(t, first); msg["event"] != "queued" {
		t.Fatal(msg)
	}
	for i := 1; i <= 2; i++ {
		if err := bp.Reply(context.Background(), markBridgeText(m.ReplyCtx), "same"); err != nil {
			t.Fatal(err)
		}
		if msg := readMsg(t, first); msg["part"] != float64(i) {
			t.Fatal(msg)
		}
	}
	if err := r.end("result"); err != nil {
		t.Fatal(err)
	}
	if msg := readMsg(t, first); msg["outcome"] != "answered" || msg["parts"] != float64(2) {
		t.Fatal(msg)
	}
	if err := r.end("result"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, outcome string
		count       int
	}{
		{"empty", "no_text", 0}, {"cancelled", "cancelled", 0}, {"bad", "failed", 0}, {"merged", "merged", 0}, {"full", "answered", 32}, {"limit", "failed", 32},
	} {
		send["msg_id"] = tc.id
		send["reply_ctx"] = "r-" + tc.id
		mustWriteJSON(t, first, send)
		req := <-inputs
		receipt := bridgeReceipt(req.ReplyCtx)
		if tc.count == 32 {
			if err := receipt.queued(); err != nil {
				t.Fatal(err)
			}
			if f := readMsg(t, first); f["event"] != "queued" {
				t.Fatal(f)
			}
		}
		for i := 1; i <= tc.count; i++ {
			if err := receipt.part("text"); err != nil {
				t.Fatal(err)
			}
			if f := readMsg(t, first); f["part"] != float64(i) {
				t.Fatal(f)
			}
		}
		outcome := tc.outcome
		if tc.id == "limit" {
			if receipt.part("overflow") == nil {
				t.Fatal("33rd part allowed")
			}
			outcome = "result"
		}
		if tc.outcome == "no_text" || tc.outcome == "answered" {
			outcome = "result"
		}
		if err := receipt.end(outcome); err != nil {
			t.Fatal(err)
		}
		if f := readMsg(t, first); f["event"] != "end" || f["parts"] != float64(tc.count) || f["outcome"] != tc.outcome {
			t.Fatal(f)
		}
	}
	send["msg_id"] = "fold"
	mustWriteJSON(t, first, send)
	fold := <-inputs
	send["msg_id"] = "winner"
	mustWriteJSON(t, first, send)
	winner := <-inputs
	owner := bp.MergeInjectedReply(winner.ReplyCtx, fold.ReplyCtx)
	denied, cancel := context.WithCancel(context.Background())
	cancel()
	finishBridgeText(denied, owner, "result")
	if err := bp.Send(context.Background(), markBridgeText(owner), "winner"); err != nil {
		t.Fatal(err)
	}
	finishBridgeText(context.Background(), owner, "result")
	for _, want := range []struct{ id, kind string }{{"winner", "reply"}, {"winner", "answered"}, {"fold", "merged"}} {
		got := readMsg(t, first)
		if got["msg_id"] != want.id || got["type"] != want.kind && got["outcome"] != want.kind {
			t.Fatal(got)
		}
	}
	send["msg_id"] = "3"
	send["reply_ctx"] = "c"
	mustWriteJSON(t, first, send)
	old := <-inputs
	second := dialWS(t, url, nil)
	register(t, second, "friend", nil)
	if err := bp.Send(context.Background(), markBridgeText(old.ReplyCtx), "late"); err == nil {
		t.Fatal("old connection could deliver")
	}
	mustWriteJSON(t, second, map[string]any{"type": "ping"})
	if msg := readMsg(t, second); msg["type"] != "pong" {
		t.Fatal(msg)
	}
}

func TestBridgePrivateTextNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		caps    []string
		accepts bool
	}{
		{"legacy", []string{"text"}, false},
		{"offered", []string{"text", bridgePrivateTextV1}, true},
		{"preview", []string{"preview", bridgePrivateTextV1}, false},
		{"card", []string{"card", bridgePrivateTextV1}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bs, url := startTestBridge(t, "")
			bp := bs.NewPlatform("house")
			bs.RegisterEngine("house", NewEngine("house", &stubAgent{}, []Platform{bp}, "", LangEnglish), bp)
			bp.handler = func(_ Platform, m *Message) {
				if err := bp.Send(context.Background(), markBridgeText(m.ReplyCtx), "legacy"); err != nil {
					t.Error(err)
				}
			}
			conn := dialWS(t, url, nil)
			mustWriteJSON(t, conn, map[string]any{"type": "register", "platform": "friend", "capabilities": tc.caps})
			ack := readMsg(t, conn)
			accepted, _ := ack["accepted_capabilities"].([]any)
			if ack["ok"] != true || (len(accepted) == 1 && accepted[0] == bridgePrivateTextV1) != tc.accepts {
				t.Fatal(ack)
			}
			msg := map[string]any{"type": "message", "project": "house", "msg_id": "1", "direct": true, "user_id": "reader", "session_key": "chat", "reply_ctx": "r", "content": "hello"}
			mustWriteJSON(t, conn, msg)
			if f := readMsg(t, conn); f["content"] != "legacy" || f["part"] != nil || f["msg_id"] != nil {
				t.Fatal(f)
			}
			// An unnegotiated mode or a negotiated mode on a group request cannot dispatch.
			msg["receipt_mode"] = bridgePrivateTextV1
			msg["direct"] = false
			mustWriteJSON(t, conn, msg)
			if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, _, err := conn.ReadMessage(); err == nil {
				t.Fatal("invalid tracked request was dispatched")
			}
		})
	}
}
