package twitch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
	"github.com/chenhg5/cc-connect/tests/mocks"
	"github.com/chenhg5/cc-connect/tests/testutil"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/mock"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunSandboxed(m)) }

func TestTwitchRoomQueueToRoleSpeech(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	burst := make(chan struct{})
	reconnected := make(chan struct{})
	subscriptions := make(chan string, 8)
	var fixture *httptest.Server
	fixture = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/subscriptions":
			var req struct {
				Type      string            `json:"type"`
				Condition map[string]string `json:"condition"`
				Transport map[string]string `json:"transport"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("subscription request: %v", err)
			}
			if r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("Client-Id") != "fixture-client" ||
				req.Condition["broadcaster_user_id"] != "42" || req.Condition["user_id"] != "7" ||
				req.Transport["session_id"] != "first-session" || req.Transport["method"] != "websocket" {
				t.Errorf("unexpected subscription: %+v", req)
			}
			w.WriteHeader(http.StatusAccepted)
			subscriptions <- req.Type
		case "/ws", "/reconnect":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Errorf("upgrade: %v", err)
				return
			}
			defer conn.Close()
			id := "first-session"
			if r.URL.Path == "/reconnect" {
				id = "second-session"
			}
			sendFrame(t, conn, fmt.Sprintf(welcomeFixture, id))
			if id == "second-session" {
				sendFrame(t, conn, chatFixture("paid", "103", "cheer100 Hero question", `,"cheer":{"bits":100}`))
				close(reconnected)
			} else {
				sendFrame(t, conn, chatFixture("first", "100", "/new", ""))
				select {
				case <-burst:
				case <-ctx.Done():
					return
				}
				sendFrame(t, conn, chatFixture("normal", "101", "Ordinary question", ""))
				sendFrame(t, conn, chatFixture("repeat", "101", "ordinary   QUESTION", ""))
				sendFrame(t, conn, chatFixture("cooldown", "101", "Another question", ""))
				sendFrame(t, conn, chatFixture("blocked", "102", "blocked phrase", ""))
				sendFrame(t, conn, chatFixture("paid", "103", "cheer100 Hero question", `,"cheer":{"bits":100}`))
				sendFrame(t, conn, fmt.Sprintf(`{"metadata":{"message_type":"session_reconnect"},"payload":{"session":{"reconnect_url":%q}}}`, "ws"+strings.TrimPrefix(fixture.URL, "http")+"/reconnect"))
			}
			conn.SetReadDeadline(time.Now().Add(12 * time.Second))
			_, _, _ = conn.ReadMessage()
		default:
			t.Errorf("unexpected Twitch path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fixture.Close()

	t.Setenv("TWITCH_ACCESS_TOKEN", "fixture-token")
	raw, err := core.CreatePlatform("twitch", map[string]any{
		"client_id": "fixture-client", "broadcaster_id": "42", "user_id": "7",
		"blocked_terms": []any{"blocked phrase"},
	})
	if err != nil {
		t.Fatal(err)
	}
	platform := raw.(*Platform)
	platform.socketURL = "ws" + strings.TrimPrefix(fixture.URL, "http") + "/ws"
	platform.subscriptionURL = fixture.URL + "/subscriptions"

	agent := &mocks.MockAgent{}
	session := &heldAgentSession{prompts: make(chan string, 6), events: make(chan core.Event, 6)}
	agent.On("Name").Return("fixture")
	agent.On("StartSession", mock.Anything, mock.Anything).Return(session, nil)
	agent.On("Stop").Return(nil)
	dir := t.TempDir()
	engine := core.NewEngine("twitch-role", agent, []core.Platform{platform}, filepath.Join(dir, "sessions.json"), core.LangEnglish)
	engine.SetDataDir(dir)
	engine.SetGate(fixture.URL+"/gate", 1000, "reply")

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	management := core.NewManagementServer(port, "fixture-management", nil)
	management.SetHost("127.0.0.1")
	management.RegisterEngine("twitch-role", engine)
	management.Start()
	defer management.Stop()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+address+"/api/v1/roles/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer fixture-management")
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("role events HTTP %d", response.StatusCode)
	}
	speech := make(chan core.RoleEvent, 8)
	go func() {
		defer close(speech)
		scanner := bufio.NewScanner(response.Body)
		for scanner.Scan() {
			line := scanner.Text()
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				var event core.RoleEvent
				if json.Unmarshal([]byte(data), &event) == nil && event.Type == "speech" {
					select {
					case speech <- event:
					case <-ctx.Done():
						return
					}
				}
			}
		}
	}()

	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	defer engine.Stop()
	if got := receive(t, ctx, subscriptions); got != chatMessage {
		t.Fatalf("first subscription = %q", got)
	}
	if got := receive(t, ctx, subscriptions); got != chatNotice {
		t.Fatalf("second subscription = %q", got)
	}
	if got := receive(t, ctx, session.prompts); !strings.Contains(got, "/new") {
		t.Fatalf("viewer command was not delivered as plain text: %q", got)
	}
	close(burst)
	select {
	case <-reconnected:
	case <-ctx.Done():
		t.Fatal("Twitch fixture did not reconnect")
	}
	select {
	case got := <-session.prompts:
		t.Fatalf("room dispatched while the role was busy: %q", got)
	case <-time.After(250 * time.Millisecond):
	}
	for i, expected := range []string{"first reply", "paid reply", "ordinary reply"} {
		session.events <- core.Event{Type: core.EventResult, Done: true, Content: expected}
		if got := receive(t, ctx, speech); got.Text != expected || got.SessionKey != "twitch:42" || got.RoleKey != "bridge:twitch-role" {
			t.Fatalf("speech %d = %+v, want %q from Twitch session", i, got, expected)
		}
		switch i {
		case 0:
			if got := receive(t, ctx, session.prompts); !strings.Contains(got, "Hero question") {
				t.Fatalf("priority chat was not first after idle: %q", got)
			}
		case 1:
			if got := receive(t, ctx, session.prompts); !strings.Contains(got, "Ordinary question") || !strings.Contains(got, "2 times") {
				t.Fatalf("ordinary repeats were not grouped: %q", got)
			}
		}
	}
	select {
	case got := <-session.prompts:
		t.Fatalf("a blocked, cooled down, or duplicated event reached the role: %q", got)
	case got := <-subscriptions:
		t.Fatalf("warm reconnect unexpectedly subscribed again: %q", got)
	case <-time.After(400 * time.Millisecond):
	}
}

func TestSubscriptionGiftNormalization(t *testing.T) {
	platform := &Platform{broadcasterID: "42", userID: "7"}
	var frame eventFrame
	err := json.Unmarshal([]byte(`{"metadata":{"message_type":"notification","subscription_type":"channel.chat.notification"},"payload":{"event":{"broadcaster_user_id":"42","message_id":"gift1","chatter_is_anonymous":true,"notice_type":"community_sub_gift","system_message":"An anonymous viewer gifted subscriptions"}}}`), &frame)
	if err != nil {
		t.Fatal(err)
	}
	msg, ok := platform.viewerMessage(frame)
	if !ok || msg.ID != "gift1" || msg.ViewerName != "Anonymous viewer" || msg.Kind != livestream.Gift || msg.Text != "An anonymous viewer gifted subscriptions" {
		t.Fatalf("unexpected gift: %+v, accepted=%t", msg, ok)
	}
	frame = eventFrame{}
	err = json.Unmarshal([]byte(`{"metadata":{"message_type":"notification","subscription_type":"channel.chat.notification"},"payload":{"event":{"broadcaster_user_id":"42","message_id":"gift2","notice_type":"sub_gift","sub_gift":{"community_gift_id":"community1"},"system_message":"A recipient got a subscription"}}}`), &frame)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := platform.viewerMessage(frame); ok {
		t.Fatal("a community gift recipient generated an additional event")
	}
}

func TestSubscriptionRateLimitReportsResetTime(t *testing.T) {
	const reset = 1800000000
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Ratelimit-Reset", fmt.Sprint(reset))
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer fixture.Close()
	platform := &Platform{subscriptionURL: fixture.URL, httpClient: fixture.Client()}
	err := platform.subscribe(context.Background(), "session", chatMessage)
	var failure *subscriptionFailure
	if !errors.As(err, &failure) || failure.status != http.StatusTooManyRequests || failure.retryAt.Unix() != reset {
		t.Fatalf("subscription failure = %+v, want HTTP 429 and reset %d", err, reset)
	}
}

const welcomeFixture = `{"metadata":{"message_type":"session_welcome"},"payload":{"session":{"id":%q,"keepalive_timeout_seconds":10}}}`

func chatFixture(id, viewer, text, extra string) string {
	return fmt.Sprintf(`{"metadata":{"message_type":"notification","subscription_type":"channel.chat.message"},"payload":{"event":{"broadcaster_user_id":"42","chatter_user_id":%q,"chatter_user_name":"Viewer","message_id":%q,"message":{"text":%q}%s}}}`, viewer, id, text, extra)
}

func sendFrame(t *testing.T, conn *websocket.Conn, frame string) {
	t.Helper()
	if err := conn.WriteMessage(websocket.TextMessage, []byte(frame)); err != nil {
		t.Errorf("EventSub fixture send: %v", err)
	}
}

func receive[T any](t *testing.T, ctx context.Context, ch <-chan T) T {
	t.Helper()
	select {
	case v, ok := <-ch:
		if !ok {
			t.Fatal("test stream closed unexpectedly")
		}
		return v
	case <-ctx.Done():
		t.Fatalf("waiting for Twitch fixture: %v", ctx.Err())
		var empty T
		return empty
	}
}

type heldAgentSession struct {
	prompts chan string
	events  chan core.Event
	once    sync.Once
}

func (s *heldAgentSession) Send(prompt, _ string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	s.prompts <- prompt
	return nil
}
func (s *heldAgentSession) Events() <-chan core.Event                           { return s.events }
func (*heldAgentSession) Alive() bool                                           { return true }
func (*heldAgentSession) CurrentSessionID() string                              { return "held-fixture" }
func (*heldAgentSession) RespondPermission(string, core.PermissionResult) error { return nil }
func (s *heldAgentSession) Close() error {
	s.once.Do(func() { close(s.events) })
	return nil
}
