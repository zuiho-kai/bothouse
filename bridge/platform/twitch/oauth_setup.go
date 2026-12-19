package twitch

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const (
	callbackPort = "17563"
	callbackIPv4 = "127.0.0.1:" + callbackPort
	callbackIPv6 = "[::1]:" + callbackPort
	callbackHost = "localhost:" + callbackPort
	callbackPath = "/twitch/callback"
	callbackURL  = "http://" + callbackHost + callbackPath
)

var clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)

type twitchTokens struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

func (s *source) exchangeCode(ctx context.Context, code, verifier string) (twitchTokens, error) {
	params := url.Values{
		"client_id": {s.clientID}, "grant_type": {"authorization_code"}, "code": {code},
		"redirect_uri": {callbackURL}, "code_verifier": {verifier},
	}
	if s.clientSecret != "" {
		params.Set("client_secret", s.clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(params.Encode()))
	if err != nil {
		return twitchTokens{}, fmt.Errorf("build Twitch token request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.httpClient.Do(req)
	if err != nil {
		return twitchTokens{}, fmt.Errorf("request Twitch tokens: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return twitchTokens{}, rejectedRequest("request Twitch tokens", res)
	}
	var result twitchTokens
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&result); err != nil || result.Access == "" || result.Refresh == "" {
		return twitchTokens{}, fmt.Errorf("Twitch did not return a complete OAuth token pair")
	}
	return result, nil
}

type signIn struct {
	id          string
	expires     time.Time
	stop        func()
	status      core.TwitchSetupStatus
	tokens      twitchTokens
	credentials core.TwitchSetupCredentials
	role        string
}

type setupService struct {
	mu      sync.Mutex
	current *signIn
	client  func(clientID, clientSecret string) *source
}

func withTwitchClientDefaults(credentials core.TwitchSetupCredentials) core.TwitchSetupCredentials {
	if credentials.ClientID == "" {
		credentials.ClientID = strings.TrimSpace(os.Getenv("TWITCH_CLIENT_ID"))
	}
	if credentials.ClientSecret == "" {
		credentials.ClientSecret = strings.TrimSpace(os.Getenv("TWITCH_CLIENT_SECRET"))
	}
	return credentials
}

func (s *setupService) Begin(role string, credentials core.TwitchSetupCredentials) (core.TwitchSetupStatus, error) {
	return s.begin(role, credentials, net.Listen)
}

func (s *setupService) begin(role string, credentials core.TwitchSetupCredentials, listen func(network, address string) (net.Listener, error)) (core.TwitchSetupStatus, error) {
	credentials = withTwitchClientDefaults(credentials)
	if !clientIDPattern.MatchString(credentials.ClientID) {
		return core.TwitchSetupStatus{}, fmt.Errorf("enter the Twitch app Client ID or set TWITCH_CLIENT_ID")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil {
		s.current.stop()
		s.current = nil
	}
	ipv4, err := listen("tcp4", callbackIPv4)
	if err != nil {
		return core.TwitchSetupStatus{}, fmt.Errorf("could not open the Twitch callback on %s; check whether another setup is using the port: %w", callbackIPv4, err)
	}
	listeners := []net.Listener{ipv4}
	// localhost can resolve to either loopback address. Some hosts have IPv6 disabled.
	if ipv6, err := listen("tcp6", callbackIPv6); err == nil {
		listeners = append(listeners, ipv6)
	}
	closeListeners := func() {
		for _, listener := range listeners {
			_ = listener.Close()
		}
	}
	flowID, state, verifier := rand.Text(), rand.Text(), rand.Text()+rand.Text()
	hash := sha256.Sum256([]byte(verifier))
	params := url.Values{
		"client_id": {credentials.ClientID}, "force_verify": {"true"}, "response_type": {"code"},
		"redirect_uri": {callbackURL}, "scope": {chatScope}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(hash[:])}, "code_challenge_method": {"S256"},
	}
	flow := &signIn{
		id: flowID, expires: time.Now().Add(10 * time.Minute), credentials: credentials, role: role,
		status: core.TwitchSetupStatus{Code: "pending", Message: "Finish signing in on Twitch."},
	}
	server := &http.Server{ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 25 * time.Second}
	timer := time.AfterFunc(time.Until(flow.expires), func() { s.Finish(role, flowID) })
	flow.stop = func() {
		timer.Stop()
		closeListeners()
		_ = server.Close()
	}
	server.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Connection", "close")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Method != http.MethodGet || r.Host != callbackHost || r.URL.Path != callbackPath {
			http.NotFound(w, r)
			return
		}
		if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("state")), []byte(state)) != 1 {
			http.Error(w, "Twitch sign-in state did not match.", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		active := s.current == flow && time.Now().Before(flow.expires) && flow.status.Code == "pending"
		if active {
			flow.status.Code = "checking"
		}
		s.mu.Unlock()
		if !active {
			http.Error(w, "This Twitch sign-in is no longer active.", http.StatusBadRequest)
			return
		}
		defer closeListeners()
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		code := r.URL.Query().Get("code")
		if code == "" || r.URL.Query().Has("error") {
			s.finishSignIn(flow, core.TwitchSetupStatus{Code: "denied", Message: "Twitch authorization was canceled or denied. Try signing in again."}, twitchTokens{})
			http.Error(w, "Twitch authorization was canceled or denied. Return to BotHouse to retry.", http.StatusBadRequest)
			return
		}
		client := s.client(credentials.ClientID, credentials.ClientSecret)
		tokens, err := client.exchangeCode(ctx, code, verifier)
		if err == nil {
			var identity twitchIdentity
			identity, err = client.fetchIdentity(ctx, tokens.Access)
			if err == nil {
				s.finishSignIn(flow, core.TwitchSetupStatus{Code: "authorized", Account: identity.Login, Message: "Signed in to Twitch."}, tokens)
				_, _ = io.WriteString(w, "Signed in to Twitch. Return to BotHouse to select a channel.")
				return
			}
		}
		s.finishSignIn(flow, setupFailure(err), twitchTokens{})
		http.Error(w, "Twitch sign-in did not complete. Return to BotHouse for details.", http.StatusBadRequest)
	})
	s.current = flow
	for _, listener := range listeners {
		go func() { _ = server.Serve(listener) }()
	}
	return core.TwitchSetupStatus{
		Code: "pending", OAuthID: flowID, Authorize: "https://id.twitch.tv/oauth2/authorize?" + params.Encode(),
		Message: flow.status.Message,
	}, nil
}

func (s *setupService) finishSignIn(flow *signIn, status core.TwitchSetupStatus, tokens twitchTokens) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == flow && time.Now().Before(flow.expires) {
		flow.status, flow.tokens = status, tokens
	}
}

func (s *setupService) Status(id string) core.TwitchSetupStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.id != id || !time.Now().Before(s.current.expires) {
		return core.TwitchSetupStatus{Code: "expired", Message: "This Twitch sign-in expired. Sign in again."}
	}
	return s.current.status
}

func (s *setupService) Finish(role, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current != nil && s.current.id == id && s.current.role == role {
		s.current.stop()
		s.current = nil
	}
}
