package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	"image/png"
	"path/filepath"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type bridgeDelayedAudio struct {
	release chan struct{}
	fail    bool
}

func (s *bridgeDelayedAudio) Synthesize(ctx context.Context, _ string, _ TTSSynthesisOpts) ([]byte, string, error) {
	select {
	case <-ctx.Done():
		return nil, "", ctx.Err()
	case <-s.release:
	}
	if s.fail {
		return nil, "", errors.New("fixture TTS error")
	}
	b := make([]byte, 44+8000)
	copy(b, "RIFF")
	copy(b[8:], "WAVEfmt ")
	copy(b[36:], "data")
	for offset, value := range map[int]uint32{4: uint32(len(b) - 8), 16: 16, 24: 16000, 28: 32000, 40: 8000} {
		binary.LittleEndian.PutUint32(b[offset:], value)
	}
	for offset, value := range map[int]uint16{20: 1, 22: 1, 32: 2, 34: 16} {
		binary.LittleEndian.PutUint16(b[offset:], value)
	}
	return b, "wav", nil
}

// ACP advertises strict resume; the engine closes its process immediately
// after an ordinary successful turn while preserving its conversation.
type bridgeResumableAgent struct{ *resultAgent }

func (*bridgeResumableAgent) SupportsStrictResume() bool { return true }
func (a *bridgeResumableAgent) StartSessionStrict(ctx context.Context, id string) (AgentSession, error) {
	return a.StartSession(ctx, id)
}

func TestBridgePrivateMediaThroughEngine(t *testing.T) {
	for _, mode := range []string{"image-then-late-audio", "failure", "stop", "reconnect", "text-only", "expired"} {
		t.Run(mode, func(t *testing.T) {
			bs, url := startTestBridge(t, "")
			bp := bs.NewPlatform("house")
			agent := &bridgeControlledSession{resultAgentSession: resultAgentSession{events: make(chan Event, 8)}, prompts: make(chan string, 4)}
			e := NewEngine("house", &bridgeResumableAgent{&resultAgent{session: agent}}, []Platform{bp}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)
			bs.RegisterEngine("house", e, bp)
			synth := &bridgeDelayedAudio{release: make(chan struct{}), fail: mode == "failure"}
			cfg := &TTSCfg{Enabled: mode != "text-only", TTS: synth}
			cfg.SetTTSMode("always")
			e.SetTTSConfig(cfg)
			if err := e.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = e.Stop() })
			conn := dialWS(t, url, nil)
			mustWriteJSON(t, conn, map[string]any{"type": "register", "platform": "reader", "capabilities": []string{"text", bridgePrivateTextV1, bridgePrivateMediaV1}})
			ack := readMsg(t, conn)
			accepts, ok := ack["accepted_capabilities"].([]any)
			if !ok || len(accepts) != 2 || accepts[1] != bridgePrivateMediaV1 {
				t.Fatal(ack)
			}
			req := map[string]any{"type": "message", "project": "house", "msg_id": "1", "session_key": "reader:chat", "reply_ctx": "r1", "user_id": "u", "direct": true, "content": "a book", "receipt_mode": bridgePrivateTextV1}
			expires := time.Now().Add(time.Minute)
			if mode == "expired" {
				expires = time.Now().Add(-time.Second)
			}
			if mode != "text-only" {
				req["media"] = bridgeMediaRequest{Mode: bridgePrivateMediaV1, Kinds: []string{"audio", "image"}, Expires: expires.UnixMilli()}
			}
			mustWriteJSON(t, conn, req)
			select {
			case <-agent.prompts:
			case <-time.After(5 * time.Second):
				t.Fatal("no prompt")
			}
			ev := Event{Type: EventResult, Done: true, Content: "answer"}
			var picture bytes.Buffer
			if mode == "image-then-late-audio" {
				if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 16, 16))); err != nil {
					t.Fatal(err)
				}
				ev.Images = []ImageAttachment{{MimeType: "image/png", Data: picture.Bytes(), FileName: "book.png"}}
			}
			agent.events <- ev
			next := func(kind string) map[string]any {
				t.Helper()
				for {
					f := readMsg(t, conn)
					if f["msg_id"] == nil {
						continue
					}
					if f["msg_id"] != "1" || f["session_key"] != "reader:chat" || f["reply_ctx"] != "r1" || (f["type"] != kind && f["event"] != kind) {
						t.Fatalf("want %s on original: %v", kind, f)
					}
					return f
				}
			}
			id := float64(1)
			if mode == "image-then-late-audio" {
				f := next("accepted")
				if f["kind"] != "image" || f["media_id"] != id {
					t.Fatal(f)
				}
				f = next("image")
				if f["media_id"] != id || f["data"] != base64.StdEncoding.EncodeToString(picture.Bytes()) {
					t.Fatal("wrong image")
				}
				id++
			}
			if f := next("reply"); f["part"] != float64(1) || f["content"] != "answer" {
				t.Fatal(f)
			}
			if mode == "text-only" || mode == "expired" {
				if f := next("end"); f["outcome"] != "answered" || f["media_pending"] != nil {
					t.Fatal(f)
				}
				return
			}
			if f := next("accepted"); f["kind"] != "audio" || f["media_id"] != id {
				t.Fatal(f)
			}
			end := next("end")
			pending, ok := end["media_pending"].([]any)
			if !ok || len(pending) != 1 || pending[0] != id || end["parts"] != float64(1) || end["outcome"] != "answered" {
				t.Fatal(end)
			}
			// Hold the provider until the production strict-resume lifecycle
			// has actually closed the agent process and retired its state.
			expiresAt := time.Now().Add(4 * time.Second)
			for {
				e.interactiveMu.Lock()
				retired := len(e.interactiveStates) == 0
				e.interactiveMu.Unlock()
				if retired {
					break
				}
				if time.Now().After(expiresAt) {
					t.Fatal("resumable process did not retire")
				}
				time.Sleep(time.Millisecond)
			}
			switch mode {
			case "reconnect":
				replacement := dialWS(t, url, nil)
				register(t, replacement, "reader", []string{"text"})
				mustWriteJSON(t, replacement, map[string]any{"type": "ping"})
				if pong := readMsg(t, replacement); pong["type"] != "pong" {
					t.Fatal(pong)
				}
			case "stop":
				// Use the ordinary engine stop entry with the same interactive session.
				if !e.stopInteractiveSession(e.interactiveKeyForSessionKey("reader:chat"), nil, nil) {
					t.Fatal("stop did not find session")
				}
				if f := next("end"); f["type"] != "private_turn_media" || f["outcome"] != "cancelled" || f["media_id"] != id {
					t.Fatal(f)
				}
			default:
				close(synth.release)
				if mode == "failure" {
					if f := next("end"); f["outcome"] != "failed" || f["media_id"] != id {
						t.Fatal(f)
					}
				} else {
					f := next("audio")
					b, err := base64.StdEncoding.DecodeString(f["data"].(string))
					if err != nil || !privateTurnWAV(b) || f["media_id"] != id {
						t.Fatal("wrong audio")
					}
				}
			}
			deadline := time.Now().Add(3 * time.Second)
			for len(bs.mediaSlots) != 0 && time.Now().Before(deadline) {
				time.Sleep(time.Millisecond)
			}
			if len(bs.mediaSlots) != 0 {
				t.Fatal("media slot still occupied")
			}
		})
	}
}

func TestBridgePrivateMediaNegotiation(t *testing.T) {
	_, url := startTestBridge(t, "")
	for _, caps := range [][]string{{"text"}, {bridgePrivateTextV1}, {bridgePrivateMediaV1}, {bridgePrivateMediaV1, bridgePrivateTextV1, "preview"}} {
		c := dialWS(t, url, nil)
		mustWriteJSON(t, c, map[string]any{"type": "register", "platform": "test", "capabilities": caps})
		ack := readMsg(t, c)
		accepted, _ := ack["accepted_capabilities"].([]any)
		for _, a := range accepted {
			if a == bridgePrivateMediaV1 {
				t.Fatal(ack)
			}
		}
		mustWriteJSON(t, c, map[string]any{"type": "message", "media": bridgeMediaRequest{Mode: bridgePrivateMediaV1, Kinds: []string{"audio"}, Expires: time.Now().Add(time.Minute).UnixMilli()}})
		_ = c.SetReadDeadline(time.Now().Add(time.Second))
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, websocket.CloseAbnormalClosure) {
			t.Fatalf("explicit unnegotiated request: %v", err)
		}
	}
}

func TestBridgePrivateMediaLimits(t *testing.T) {
	bs, url := startTestBridge(t, "")
	bp := bs.NewPlatform("house")
	e := NewEngine("house", &stubAgent{}, []Platform{bp}, "", LangEnglish)
	bs.RegisterEngine("house", e, bp)
	input := make(chan *Message, 1)
	bp.handler = func(_ Platform, m *Message) { input <- m }
	c := dialWS(t, url, nil)
	register(t, c, "fixture", []string{"text", bridgePrivateTextV1, bridgePrivateMediaV1})
	req := map[string]any{"type": "message", "project": "house", "user_id": "u", "msg_id": "m", "direct": true, "reply_ctx": "r", "session_key": "chat", "content": "hi", "receipt_mode": bridgePrivateTextV1, "media": bridgeMediaRequest{Mode: bridgePrivateMediaV1, Kinds: []string{"audio", "image"}, Expires: time.Now().Add(time.Hour).UnixMilli()}}
	mustWriteJSON(t, c, req)
	var r *bridgeTurnReceipt
	select {
	case msg := <-input:
		r = bridgeReceipt(msg.ReplyCtx)
	case <-time.After(time.Second):
		t.Fatal("no turn")
	}
	ctx := context.Background()
	if r.media.deadline.After(time.Now().Add(5 * time.Minute)) {
		t.Fatal("deadline extended")
	}
	denied, cancel := context.WithCancel(ctx)
	cancel()
	if r.acceptMedia(denied, "image") != nil || len(bs.mediaSlots) != 0 {
		t.Fatal("cancelled admission used a slot")
	}
	items := make([]*bridgeMediaItem, 0, 12)
	for i := 1; i <= 32; i++ {
		item := r.acceptMedia(ctx, "image")
		if item == nil || item.id != i {
			t.Fatal("bad item", i)
		}
		if f := readMsg(t, c); f["event"] != "accepted" {
			t.Fatal(f)
		}
		items = append(items, item)
		if len(items) == 12 {
			if r.acceptMedia(ctx, "audio") != nil {
				t.Fatal("worker cap exceeded")
			}
		}
		if len(items) == 12 || i == 32 {
			for _, open := range items {
				open.fail(ctx, "failed")
				if f := readMsg(t, c); f["outcome"] != "failed" {
					t.Fatal(f)
				}
				open.release()
			}
			items = nil
		}
	}
	if r.acceptMedia(ctx, "audio") != nil || len(bs.mediaSlots) != 0 {
		t.Fatal("item 33 admitted or slot leaked")
	}
	if err := r.end("result"); err != nil {
		t.Fatal(err)
	}
	if f := readMsg(t, c); f["media_pending"] != nil || f["outcome"] != "no_text" {
		t.Fatal(f)
	}
	if r.acceptMedia(ctx, "image") != nil {
		t.Fatal("late item admitted")
	}
}
