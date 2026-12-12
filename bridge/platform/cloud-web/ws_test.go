package cloudweb

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
)

func TestWebSocketChannelReplyGuidance(t *testing.T) {
	for _, tc := range []struct {
		server    string
		wantGuide bool
	}{
		{"conest-dsh-collab", true},
		{"role-household", false},
	} {
		t.Run(tc.server, func(t *testing.T) {
			upgrader := websocket.Upgrader{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer func() { _ = conn.Close() }()
				if _, _, err = conn.ReadMessage(); err != nil {
					return
				}
				_ = conn.WriteJSON(wireRegisterAck{Type: "register_ack", OK: true, Server: map[string]any{"name": tc.server}})
			}))
			defer srv.Close()
			ws := newWSTransport("ws"+strings.TrimPrefix(srv.URL, "http"), "test", "member", "project")
			p := &Platform{tp: ws}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			connected := false
			var guidance string
			ws.onConnected = func() {
				connected = true
				guidance = p.ChannelReplyGuidance()
				cancel()
			}
			err := ws.connectOnce(ctx)
			if !connected {
				t.Fatalf("websocket did not register: %v", err)
			}
			if tc.wantGuide {
				if !strings.Contains(guidance, `\$10`) || !strings.Contains(guidance, `\(…\)`) {
					t.Fatalf("missing currency and formula guidance: %q", guidance)
				}
				if !strings.Contains(guidance, "structured question tool") {
					t.Fatalf("missing question guidance: %q", guidance)
				}
			} else if guidance != "" {
				t.Fatalf("non-DSH gateway got guidance: %q", guidance)
			}
		})
	}
}

func TestWebSocketIntegration(t *testing.T) {
	var mu sync.Mutex
	var outbound []map[string]any
	done := make(chan struct{}, 1)

	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, regRaw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var reg wireRegister
		if json.Unmarshal(regRaw, &reg) != nil || reg.Type != "register" {
			return
		}
		_ = conn.WriteJSON(wireRegisterAck{
			Type:         "register_ack",
			OK:           true,
			Capabilities: []string{"text", "reconstruct_reply"},
		})
		msg, _ := json.Marshal(wireInboundMessage{
			Type:       "message",
			MsgID:      "m1",
			SessionKey: "cloud_web:chat1:user1",
			UserID:     "user1",
			Content:    "hello",
			ReplyCtx:   "ctx-1",
		})
		_ = conn.WriteMessage(websocket.TextMessage, msg)
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil {
				mu.Lock()
				outbound = append(outbound, m)
				mu.Unlock()
				if m["type"] == "reply" {
					select {
					case done <- struct{}{}:
					default:
					}
					return
				}
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
	p := mustNew(t, map[string]any{
		"token":     "secret",
		"transport": "websocket",
		"ws_url":    wsURL,
	})

	var received sync.WaitGroup
	received.Add(1)
	err := p.Start(func(_ core.Platform, msg *core.Message) {
		if msg.Content != "hello" {
			t.Errorf("content = %q", msg.Content)
		}
		received.Done()
		_ = p.Reply(context.Background(), msg.ReplyCtx, "world")
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	received.Wait()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("timeout waiting for reply")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(outbound) == 0 || outbound[len(outbound)-1]["type"] != "reply" {
		t.Fatalf("outbound = %#v", outbound)
	}
}

func TestAllowFromFilter(t *testing.T) {
	p := mustNew(t, map[string]any{
		"token": "t", "transport": "websocket", "ws_url": "ws://127.0.0.1:1/ws",
		"allow_from": "user2",
	})
	p.allowFrom = "user2"

	called := false
	p.handler = func(_ core.Platform, _ *core.Message) { called = true }

	raw, _ := json.Marshal(wireInboundMessage{
		Type: "message", MsgID: "a1", UserID: "user1", Content: "x", ReplyCtx: "r",
	})
	p.handleMessage(raw)
	if called {
		t.Fatal("expected blocked user")
	}
}

type recordHandler struct {
	mu   sync.Mutex
	recs []slog.Record
}

func (h *recordHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h *recordHandler) Handle(_ context.Context, r slog.Record) error {
	h.mu.Lock()
	h.recs = append(h.recs, r)
	h.mu.Unlock()
	return nil
}
func (h *recordHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *recordHandler) WithGroup(string) slog.Handler      { return h }
func (h *recordHandler) count(level slog.Level, msgPart string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, r := range h.recs {
		if r.Level == level && strings.Contains(r.Message, msgPart) {
			n++
		}
	}
	return n
}

func TestConnectLoopBackoffAndQuietLogs(t *testing.T) {
	rec := &recordHandler{}
	old := slog.Default()
	slog.SetDefault(slog.New(rec))
	defer slog.SetDefault(old)

	// Nothing listens here: connection refused.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ws := newWSTransport("ws://"+addr, "test", "member", "project")
	ws.reconnectMin = 5 * time.Millisecond
	ws.reconnectMax = 40 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := ws.Start(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Fail for a while: 5+10+20+40+40... ms => several attempts.
	time.Sleep(400 * time.Millisecond)
	warns := rec.count(slog.LevelWarn, "connect failed")
	debugs := rec.count(slog.LevelDebug, "connect failed")
	if warns != 1 {
		t.Fatalf("want exactly 1 WARN during outage, got %d (debug %d)", warns, debugs)
	}
	// With a 40ms cap, 400ms allows at most ~12 attempts; without growth (5ms) it would be ~80.
	if debugs < 3 || debugs > 15 {
		t.Fatalf("attempt count %d not consistent with capped exponential backoff", debugs+1)
	}

	// Bring the server up on the same address: loop must connect, reset, and log INFO.
	l2, err := net.Listen("tcp", addr)
	if err != nil {
		t.Skipf("cannot rebind %s: %v", addr, err)
	}
	upgrader := websocket.Upgrader{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err = conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteJSON(wireRegisterAck{Type: "register_ack", OK: true, Server: map[string]any{"name": "role-household"}})
		_, _, _ = conn.ReadMessage() // hold until client goes away
	}))
	srv.Listener.Close()
	srv.Listener = l2
	srv.Start()
	defer srv.Close()

	deadline := time.Now().Add(2 * time.Second)
	for rec.count(slog.LevelInfo, "websocket reconnected") == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no recovery INFO logged")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if ws.Capabilities() == nil || !ws.CapabilitiesKnown() {
		t.Fatal("not connected after recovery")
	}
}

func TestConnectLoopDelayResetsAfterConnect(t *testing.T) {
	// Server accepts, registers, then drops the client at once, repeatedly.
	// After each connect the delay must reset to the minimum (no growth to max).
	upgrader := websocket.Upgrader{}
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		if _, _, err = conn.ReadMessage(); err != nil {
			return
		}
		_ = conn.WriteJSON(wireRegisterAck{Type: "register_ack", OK: true, Server: map[string]any{"name": "x"}})
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
	}))
	defer srv.Close()
	ws := newWSTransport("ws"+strings.TrimPrefix(srv.URL, "http"), "t", "m", "p")
	ws.reconnectMin = 10 * time.Millisecond
	ws.reconnectMax = time.Hour
	ws.pingInterval = time.Millisecond // ping write fails fast once the server is gone, so connectOnce returns
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_ = ws.Start(ctx, nil)
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	n := len(times)
	mu.Unlock()
	// Without reset delays would be 10,20,40,80,160... => <=6 connects in 300ms.
	if n < 10 {
		t.Fatalf("only %d reconnects in 300ms; delay not reset after successful connect", n)
	}
}

func TestBuildRegisterPayloadIncludesAgentTypeAndModel(t *testing.T) {
	reg := buildRegisterPayload("cloud_web", "role-a", "websocket", "antigravity", "claude-opus-4-6-thinking")
	if reg.Metadata["agent_type"] != "antigravity" {
		t.Fatalf("agent_type = %v, want antigravity", reg.Metadata["agent_type"])
	}
	if reg.Metadata["model"] != "claude-opus-4-6-thinking" {
		t.Fatalf("model = %v, want claude-opus-4-6-thinking", reg.Metadata["model"])
	}
}
