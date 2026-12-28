package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
	"github.com/chenhg5/cc-connect/tests/testutil"
	"github.com/gorilla/websocket"
)

func TestMain(m *testing.M) { os.Exit(testutil.RunSandboxed(m)) }

func TestNewSourceClientSecret(t *testing.T) {
	for _, tc := range []struct {
		name       string
		configured string
		env        string
		want       string
	}{
		{name: "TOML takes precedence", configured: " fixture-config ", env: "fixture-env", want: "fixture-config"},
		{name: "environment fallback", env: " fixture-env ", want: "fixture-env"},
		{name: "public app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TWITCH_CLIENT_SECRET", tc.env)
			opts := map[string]any{"client_id": "fixture-app", "broadcaster_id": "42", "user_id": "7"}
			if tc.configured != "" {
				opts["client_secret"] = tc.configured
			}
			src, err := newSource(opts)
			if err != nil {
				t.Fatal(err)
			}
			if src.clientSecret != tc.want {
				t.Fatal("client secret did not come from the expected source")
			}
		})
	}
}

func TestEventSubWarmHandoffKeepsOldSocketAndDeduplicates(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	burst := make(chan struct{})
	handoffRequested := make(chan struct{})
	handoffRead := make(chan struct{})
	subscriptions := make(chan string, 8)
	var fixture *httptest.Server
	fixture = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/validate":
			if r.Method != http.MethodGet || r.Header.Get("Authorization") != "OAuth fixture-token" {
				t.Error("unexpected token validation request")
			}
			fmt.Fprint(w, `{"client_id":"fixture-client","user_id":"7","scopes":["user:read:chat"]}`)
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
				close(handoffRequested)
				select {
				case <-handoffRead:
				case <-ctx.Done():
					return
				}
			}
			sendFrame(t, conn, fmt.Sprintf(welcomeFixture, id))
			if id == "second-session" {
				sendFrame(t, conn, chatFixture("paid", "103", "cheer100 Hero question", `,"cheer":{"bits":100}`))
				sendFrame(t, conn, chatFixture("after", "104", "Replacement socket", ""))
			} else {
				sendFrame(t, conn, chatFixture("first", "100", "/new", ""))
				select {
				case <-burst:
				case <-ctx.Done():
					return
				}
				sendFrame(t, conn, chatFixture("paid", "103", "cheer100 Hero question", `,"cheer":{"bits":100}`))
				sendFrame(t, conn, fmt.Sprintf(`{"metadata":{"message_type":"session_reconnect"},"payload":{"session":{"reconnect_url":%q}}}`, "ws"+strings.TrimPrefix(fixture.URL, "http")+"/reconnect"))
				select {
				case <-handoffRequested:
				case <-ctx.Done():
					return
				}
				// Keep the replacement welcome pending until the client reads a ping
				// that follows the final notifications on the original socket.
				sendFrame(t, conn, chatFixture("normal", "101", "Ordinary question", ""))
				conn.SetPongHandler(func(payload string) error {
					if payload == "handoff" {
						close(handoffRead)
					}
					return nil
				})
				if err := conn.WriteControl(websocket.PingMessage, []byte("handoff"), time.Now().Add(time.Second)); err != nil {
					t.Errorf("send handoff ping: %v", err)
					return
				}
			}
			conn.SetReadDeadline(time.Now().Add(12 * time.Second))
			_, _, _ = conn.ReadMessage()
		default:
			t.Errorf("unexpected Twitch path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer fixture.Close()

	src := &source{
		clientID: "fixture-client", token: "fixture-token", broadcasterID: "42", userID: "7",
		socketURL:       "ws" + strings.TrimPrefix(fixture.URL, "http") + "/ws",
		subscriptionURL: fixture.URL + "/subscriptions", validationURL: fixture.URL + "/validate",
		httpClient: fixture.Client(),
	}

	ready := make(chan struct{}, 2)
	messages := make(chan livestream.Message, 8)
	stopped := make(chan error, 1)
	go func() {
		stopped <- src.Run(ctx, func() { ready <- struct{}{} }, func(msg livestream.Message) {
			messages <- msg
		})
	}()
	defer func() {
		cancel()
		select {
		case <-stopped:
		case <-time.After(3 * time.Second):
			t.Error("EventSub source did not stop")
		}
	}()
	receive(t, ctx, ready)
	for _, want := range []string{chatMessage, chatNotice} {
		if got := receive(t, ctx, subscriptions); got != want {
			t.Fatalf("subscription = %q, want %q", got, want)
		}
	}
	if got := receive(t, ctx, messages); got.ID != "first" || got.Text != "/new" {
		t.Fatalf("first notification = %+v", got)
	}
	close(burst)
	for _, want := range []struct {
		id   string
		kind livestream.Kind
	}{
		{"paid", livestream.PaidChat},
		{"normal", livestream.Chat},
		{"after", livestream.Chat},
	} {
		if got := receive(t, ctx, messages); got.ID != want.id || got.Kind != want.kind {
			t.Fatalf("notification = %+v, want %s with kind %d", got, want.id, want.kind)
		}
	}
	select {
	case got := <-subscriptions:
		t.Errorf("warm reconnect unexpectedly subscribed again: %q", got)
	case <-ready:
		t.Error("warm reconnect reported readiness again")
	default:
	}
}

func TestTwitchGiftNormalization(t *testing.T) {
	src := &source{broadcasterID: "42"}
	const gift = `{"metadata":{"message_type":"notification","subscription_type":"channel.chat.notification"},"payload":{"event":{"broadcaster_user_id":"42","message_id":"gift1","chatter_user_id":"7","chatter_user_name":"Viewer","notice_type":"community_sub_gift","system_message":"Viewer gifted subscriptions"}}}`
	var frame eventFrame
	if err := json.Unmarshal([]byte(gift), &frame); err != nil {
		t.Fatal(err)
	}
	msg, ok := src.viewerMessage(frame)
	if !ok || msg.ID != "gift1" || msg.ViewerID != "7" || msg.ViewerName != "Viewer" || msg.Kind != livestream.Gift || msg.Text != "Viewer gifted subscriptions" {
		t.Fatalf("unexpected gift: %+v, accepted=%t", msg, ok)
	}
	frame.Payload.Event.Anonymous = true
	if _, ok := src.viewerMessage(frame); ok {
		t.Fatal("an anonymous gift was emitted")
	}
	frame = eventFrame{}
	const recipient = `{"metadata":{"message_type":"notification","subscription_type":"channel.chat.notification"},"payload":{"event":{"broadcaster_user_id":"42","message_id":"gift2","chatter_user_id":"7","notice_type":"sub_gift","sub_gift":{"community_gift_id":"community1"},"system_message":"A recipient got a subscription"}}}`
	if err := json.Unmarshal([]byte(recipient), &frame); err != nil {
		t.Fatal(err)
	}
	if _, ok := src.viewerMessage(frame); ok {
		t.Fatal("a community gift recipient generated an additional event")
	}
}

func TestTwitchRegistersRoomWithExplicitViewerAccess(t *testing.T) {
	t.Setenv("TWITCH_ACCESS_TOKEN", "fixture-token")
	opts := map[string]any{"client_id": "fixture-client", "broadcaster_id": "42", "user_id": "7"}
	if _, err := core.CreatePlatform("twitch", opts); err == nil || !strings.Contains(err.Error(), "allow_from") {
		t.Fatalf("missing allow_from: got %v", err)
	}
	opts["allow_from"] = "viewer-name"
	if _, err := core.CreatePlatform("twitch", opts); err == nil || !strings.Contains(err.Error(), "allow_from") {
		t.Fatalf("invalid viewer ID: got %v", err)
	}
	for _, allowFrom := range []string{"7, 42", "all"} {
		opts["allow_from"] = allowFrom
		p, err := core.CreatePlatform("twitch", opts)
		if err != nil {
			t.Fatalf("allow_from = %q: %v", allowFrom, err)
		}
		if _, ok := p.(*livestream.Room); !ok {
			t.Fatalf("platform = %T, want shared room", p)
		}
	}
}

func TestValidateTokenReportsMismatchedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"wrong client", `{"client_id":"other-client","user_id":"7","scopes":["user:read:chat"]}`, "client_id"},
		{"wrong user", `{"client_id":"fixture-client","user_id":"8","scopes":["user:read:chat"]}`, "user_id"},
		{"missing scope", `{"client_id":"fixture-client","user_id":"7","scopes":[]}`, "user:read:chat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprint(w, tc.body)
			}))
			defer fixture.Close()
			p := &source{clientID: "fixture-client", userID: "7", validationURL: fixture.URL, httpClient: fixture.Client()}
			_, err := p.validateAccessToken(context.Background(), p.token)
			if !errors.Is(err, errTwitchConfiguration) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("validate token: got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestEventSubRunClassifiesHTTPFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		wrap   func(error) error
	}{
		{http.StatusBadRequest, livestream.Permanent},
		{http.StatusUnauthorized, livestream.Permanent},
		{http.StatusForbidden, livestream.Permanent},
		{http.StatusTooManyRequests, func(err error) error { return livestream.RetryAfter(err, time.Minute) }},
		{http.StatusServiceUnavailable, func(err error) error { return err }},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			reset := time.Now().Add(time.Minute).Unix()
			fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Ratelimit-Reset", fmt.Sprint(reset))
				w.WriteHeader(tc.status)
			}))
			defer fixture.Close()
			src := &source{validationURL: fixture.URL, httpClient: fixture.Client()}
			err := src.Run(t.Context(), func() { t.Error("reported ready after HTTP error") }, func(livestream.Message) {})
			var failure *requestFailure
			if !errors.As(err, &failure) || failure.status != tc.status {
				t.Fatalf("failure = %v, want HTTP %d", err, tc.status)
			}
			wantProblem := "authorization"
			if tc.status == http.StatusTooManyRequests {
				wantProblem = "rateLimited"
			}
			if tc.status == http.StatusServiceUnavailable {
				wantProblem = "service"
			}
			if problem := twitchProblem(err); problem != wantProblem {
				t.Errorf("dashboard problem = %q, want %q", problem, wantProblem)
			}
			if tc.status == http.StatusTooManyRequests && failure.retryAt.Unix() != reset {
				t.Errorf("retry time = %v, want %d", failure.retryAt, reset)
			}
			if want := reflect.TypeOf(tc.wrap(failure)); reflect.TypeOf(err) != want {
				t.Errorf("error type = %T, want %s", err, want)
			}
		})
	}
}

const welcomeFixture = `{"metadata":{"message_type":"session_welcome"},"payload":{"session":{"id":%q,"keepalive_timeout_seconds":10}}}`

func chatFixture(id, viewer, text, extra string) string {
	return fmt.Sprintf(`{"metadata":{"message_type":"notification","subscription_type":"channel.chat.message","message_id":%q},"payload":{"event":{"broadcaster_user_id":"42","chatter_user_id":%q,"chatter_user_name":"Viewer","message_id":%q,"message":{"text":%q}%s}}}`, "delivery-"+id, viewer, id, text, extra)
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
