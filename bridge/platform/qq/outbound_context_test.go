package qq

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
)

type outboundCaptureAgent struct {
	*outboundCaptureSession
}

func (*outboundCaptureAgent) Name() string { return "outbound-capture" }
func (a *outboundCaptureAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.outboundCaptureSession, nil
}
func (*outboundCaptureAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (*outboundCaptureAgent) Stop() error { return nil }

type outboundCaptureSession struct {
	prompts chan string
	events  chan core.Event
}

func (s *outboundCaptureSession) Send(prompt, _ string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	s.prompts <- prompt
	s.events <- core.Event{Type: core.EventResult, Content: "answer", Done: true}
	return nil
}
func (*outboundCaptureSession) RespondPermission(string, core.PermissionResult) error { return nil }
func (s *outboundCaptureSession) Events() <-chan core.Event                           { return s.events }
func (*outboundCaptureSession) CurrentSessionID() string                              { return "outbound-616" }
func (*outboundCaptureSession) Alive() bool                                           { return true }
func (*outboundCaptureSession) Close() error                                          { return nil }

// Exercise the real QQ adapter and OneBot send acknowledgement on loopback.
// The OneBot server and model are substitutes; no QQ account is contacted.
func TestOutboundContext_RealQQAdapter(t *testing.T) {
	for _, trigger := range []string{"user", "cron"} {
		t.Run(trigger, func(t *testing.T) {
			var (
				mu   sync.Mutex
				hist []map[string]any
			)
			upgrader := websocket.Upgrader{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := upgrader.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer c.Close()
				for {
					var req map[string]any
					if err := c.ReadJSON(&req); err != nil {
						return
					}
					var data map[string]any
					switch req["action"] {
					case "get_login_info":
						data = map[string]any{"user_id": 999999, "nickname": "fish"}
					case "send_private_msg":
						params, _ := req["params"].(map[string]any)
						msgText, _ := params["message"].(string)
						mu.Lock()
						hist = append(hist, map[string]any{
							"message_type": "private",
							"user_id":      float64(999999),
							"message_id":   float64(616),
							"message_seq":  float64(16),
							"real_seq":     float64(1),
							"time":         float64(time.Now().Unix() - 5),
							"sender":       map[string]any{"user_id": float64(999999), "nickname": "fish"},
							"message":      []any{map[string]any{"type": "text", "data": map[string]any{"text": msgText}}},
						})
						mu.Unlock()
						data = map[string]any{"message_id": 616}
					case "get_friend_msg_history":
						params, _ := req["params"].(map[string]any)
						anchor := jsonInt64(params, "message_seq")
						mu.Lock()
						var msgs []any
						for _, m := range hist {
							if anchor != 0 && historySeq(m) > anchor {
								continue
							}
							msgs = append(msgs, m)
						}
						mu.Unlock()
						data = map[string]any{"messages": msgs}
					default:
						data = map[string]any{}
					}
					if err := c.WriteJSON(map[string]any{"status": "ok", "retcode": 0, "echo": req["echo"], "data": data}); err != nil {
						return
					}
				}
			}))
			defer server.Close()
			p, err := New(map[string]any{"ws_url": "ws" + strings.TrimPrefix(server.URL, "http"), "allow_from": "*"})
			if err != nil {
				t.Fatal(err)
			}
			as := &outboundCaptureSession{prompts: make(chan string, 1), events: make(chan core.Event, 1)}
			e := core.NewEngine("fish", &outboundCaptureAgent{as}, []core.Platform{p}, "", core.LangEnglish)
			if err := p.Start(e.ReceiveMessage); err != nil {
				t.Fatal(err)
			}
			defer e.Stop()
			const text = "qq-outbound-616: 今天推荐水煮鱼"
			if err := e.SendToSession("qq:616", text); err != nil {
				t.Fatal(err)
			}
			if trigger == "cron" {
				if err := e.ExecuteCronJob(&core.CronJob{ID: "616", SessionKey: "qq:616", Description: "hb", Prompt: "刚才推荐的是什么？", Mute: true}); err != nil {
					t.Fatal(err)
				}
			} else {
				inbound := map[string]any{
					"message_type": "private",
					"user_id":      float64(616),
					"message_id":   float64(617),
					"message_seq":  float64(17),
					"real_seq":     float64(2),
					"time":         float64(time.Now().Unix()),
					"raw_message":  "刚才推荐的是什么？",
					"sender":       map[string]any{"user_id": float64(616), "nickname": "user"},
				}
				mu.Lock()
				hist = append(hist, inbound)
				mu.Unlock()
				p.(*Platform).handleMessage(inbound)
			}
			select {
			case prompt := <-as.prompts:
				if strings.Count(prompt, text) != 1 || !strings.Contains(prompt, "你这个账号") {
					t.Fatalf("QQ external text missing or duplicated in actual model input:\n%s", prompt)
				}
				t.Log("QQ OneBot send acknowledged; next model input contains external text once via channel history")
			case <-time.After(5 * time.Second):
				t.Fatal("QQ follow-up did not reach model input")
			}
		})
	}
}
