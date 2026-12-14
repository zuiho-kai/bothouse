package twitch

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/gorilla/websocket"
)

func TestTwitchBrowserSetupUsesRoleBoundGrant(t *testing.T) {
	credentials := core.TwitchSetupCredentials{
		ClientID: "fixtureclient", ClientSecret: "fixtureclientsecret", ClientSecretRef: core.SecretRef("fixture-twitch"),
	}
	var mu sync.Mutex
	var challenge string
	var subscriptions []string
	fixture := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Error(err)
			}
			verifierHash := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
			mu.Lock()
			want := challenge
			mu.Unlock()
			if r.Form.Get("client_secret") != credentials.ClientSecret || r.Form.Get("client_id") != credentials.ClientID ||
				r.Form.Get("redirect_uri") != callbackURL || r.Form.Get("grant_type") != "authorization_code" ||
				r.Form.Get("code") != "fixturecode" || base64.RawURLEncoding.EncodeToString(verifierHash[:]) != want {
				t.Error("incorrect OAuth code exchange")
			}
			fmt.Fprint(w, `{"access_token":"fixtureaccess","refresh_token":"fixturerefresh"}`)
		case "/validate":
			if r.Header.Get("Authorization") != "OAuth fixtureaccess" {
				t.Error("wrong validation token")
			}
			fmt.Fprint(w, `{"client_id":"fixtureclient","user_id":"7","login":"reader","scopes":["user:read:chat"]}`)
		case "/users":
			switch r.URL.Query().Get("login") {
			case "streamer":
				fmt.Fprint(w, `{"data":[{"id":"42","login":"streamer"}]}`)
			case "cohost":
				fmt.Fprint(w, `{"data":[{"id":"24","login":"cohost"}]}`)
			default:
				fmt.Fprint(w, `{"data":[]}`)
			}
		case "/ws":
			upgrader := websocket.Upgrader{}
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			sendFrame(t, conn, fmt.Sprintf(welcomeFixture, "fixture-room"))
		case "/subscriptions":
			var subscription struct {
				Type      string            `json:"type"`
				Condition map[string]string `json:"condition"`
				Transport map[string]string `json:"transport"`
			}
			if err := json.NewDecoder(r.Body).Decode(&subscription); err != nil {
				t.Error(err)
			}
			if r.Header.Get("Authorization") != "Bearer fixtureaccess" || subscription.Condition["broadcaster_user_id"] != "42" ||
				subscription.Condition["user_id"] != "7" || subscription.Transport["session_id"] != "fixture-room" {
				t.Error("subscription did not use the validated role and channel")
			}
			mu.Lock()
			subscriptions = append(subscriptions, subscription.Type)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected Twitch fixture request: %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer fixture.Close()

	service := &setupService{client: func(clientID, clientSecret string) *source {
		src := newTwitchSource(clientID, clientSecret)
		src.httpClient = fixture.Client()
		src.tokenURL, src.validationURL = fixture.URL+"/token", fixture.URL+"/validate"
		src.usersURL, src.subscriptionURL = fixture.URL+"/users", fixture.URL+"/subscriptions"
		src.socketURL = "ws" + strings.TrimPrefix(fixture.URL, "http") + "/ws"
		return src
	}}
	ipv4, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ipv4.Close()
	ipv6, ipv6Err := net.Listen("tcp6", "[::1]:0")
	if ipv6Err == nil {
		defer ipv6.Close()
	}
	var openedIPv6 bool
	start, err := service.begin("pet", credentials, func(network, _ string) (net.Listener, error) {
		if network == "tcp6" {
			openedIPv6 = true
			return ipv6, ipv6Err
		}
		return ipv4, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Finish("pet", start.OAuthID)
	if ipv6Err == nil && !openedIPv6 {
		t.Fatal("localhost OAuth callback did not open an IPv6 loopback listener")
	}
	auth, err := url.Parse(start.Authorize)
	if err != nil {
		t.Fatal(err)
	}
	if auth.Query().Has("client_secret") {
		t.Fatal("authorization URL contains a client secret")
	}
	mu.Lock()
	challenge = auth.Query().Get("code_challenge")
	mu.Unlock()
	callbackClient := &http.Client{Timeout: 3 * time.Second}
	callback := func(listener net.Listener, state string) int {
		req, err := http.NewRequest(http.MethodGet, "http://"+listener.Addr().String()+callbackPath+
			"?code=fixturecode&state="+url.QueryEscape(state), nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = callbackHost
		response, err := callbackClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		return response.StatusCode
	}
	if got := callback(ipv4, "wrong-state"); got != http.StatusBadRequest || service.Status(start.OAuthID).Code != "pending" {
		t.Fatalf("wrong OAuth state consumed the sign-in: %d", got)
	}
	listener := ipv4
	if ipv6Err == nil {
		listener = ipv6
	}
	if got := callback(listener, auth.Query().Get("state")); got != http.StatusOK {
		t.Fatalf("callback: HTTP %d", got)
	}
	if status := service.Status(start.OAuthID); status.Account != "reader" || status.Code != "authorized" {
		t.Fatalf("completion status: %+v", status)
	}

	req := core.WizardTwitch{OAuthID: start.OAuthID, Channel: "https://www.twitch.tv/streamer", AllowFrom: "42,cohost,24"}
	if status, opts := service.Check(t.Context(), "another-role", req, credentials, nil); status.Code != "sign_in_required" || opts != nil {
		t.Fatal("OAuth was usable from a role other than the selected one")
	}
	status, opts := service.Check(t.Context(), "pet", req, credentials, nil)
	if status.Code != "ready" || status.Account != "reader" || status.Channel != "streamer" {
		t.Fatalf("check status: %+v", status)
	}
	if opts["refresh_token"] != "fixturerefresh" || opts["access_token"] != "" || opts["client_secret"] != credentials.ClientSecretRef ||
		opts["allow_from"] != "42,24" || opts["user_id"] != "7" || opts["broadcaster_id"] != "42" {
		t.Fatal("unexpected Twitch room or persistence options")
	}
	mu.Lock()
	gotSubscriptions := slices.Clone(subscriptions)
	mu.Unlock()
	if !slices.Equal(gotSubscriptions, []string{chatMessage, chatNotice}) {
		t.Errorf("subscriptions = %v", gotSubscriptions)
	}
	service.Finish("pet", start.OAuthID)
	if status, _ := service.Check(t.Context(), "pet", req, credentials, nil); status.Code != "sign_in_required" {
		t.Fatal("consumed OAuth reference could still be used")
	}
}

func TestTwitchSetupDoesNotRotateSavedRefreshToken(t *testing.T) {
	service := &setupService{client: func(clientID, clientSecret string) *source {
		s := newTwitchSource(clientID, clientSecret)
		s.httpClient.Transport = forbidSetupNetwork{t: t}
		return s
	}}
	existing := map[string]any{
		"client_id": "fixtureclient", "refresh_token": "fixturerefresh",
		"broadcaster_id": "42", "user_id": "7", "allow_from": "all",
	}
	credentials := core.TwitchSetupCredentials{ClientID: "fixtureclient"}
	status, options := service.Check(t.Context(), "pet", core.WizardTwitch{}, credentials, existing)
	if status.Code != "settings_ready" || options["allow_from"] != "all" || options["refresh_token"] != nil {
		t.Fatalf("saved settings check: %+v", status)
	}
	status, options = service.Check(t.Context(), "pet", core.WizardTwitch{AllowFrom: "broadcaster"}, credentials, existing)
	if status.Code != "settings_ready" || options["allow_from"] != "42" {
		t.Fatalf("broadcaster-only settings check: %+v", status)
	}
	status, _ = service.Check(t.Context(), "pet", core.WizardTwitch{Channel: "newchannel"}, credentials, existing)
	if status.Code != "sign_in_required" {
		t.Fatalf("new channel check: %+v", status)
	}
}

type forbidSetupNetwork struct{ t *testing.T }

func (f forbidSetupNetwork) RoundTrip(*http.Request) (*http.Response, error) {
	f.t.Error("test settings with saved refresh authorization made an HTTP request")
	return nil, context.Canceled
}
