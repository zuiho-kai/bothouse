package twitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
	"github.com/gorilla/websocket"
)

const (
	chatMessage = "channel.chat.message"
	chatNotice  = "channel.chat.notification"
)

type eventFrame struct {
	Metadata struct {
		ID           string `json:"message_id"`
		Kind         string `json:"message_type"`
		Subscription string `json:"subscription_type"`
	} `json:"metadata"`
	Payload struct {
		Session struct {
			ID           string `json:"id"`
			Keepalive    int    `json:"keepalive_timeout_seconds"`
			ReconnectURL string `json:"reconnect_url"`
		} `json:"session"`
		Subscription struct {
			Status string `json:"status"`
		} `json:"subscription"`
		Event struct {
			BroadcasterID string `json:"broadcaster_user_id"`
			ViewerID      string `json:"chatter_user_id"`
			ViewerName    string `json:"chatter_user_name"`
			Anonymous     bool   `json:"chatter_is_anonymous"`
			ID            string `json:"message_id"`
			NoticeType    string `json:"notice_type"`
			SystemMessage string `json:"system_message"`
			Cheer         *struct {
				Bits int `json:"bits"`
			} `json:"cheer"`
			SubGift *struct {
				CommunityID string `json:"community_gift_id"`
			} `json:"sub_gift"`
			Message struct {
				Text string `json:"text"`
			} `json:"message"`
		} `json:"event"`
	} `json:"payload"`
}

func (s *source) viewerMessage(frame eventFrame) (livestream.Message, bool) {
	event := frame.Payload.Event
	if event.Anonymous || event.BroadcasterID != s.broadcasterID || event.ID == "" {
		return livestream.Message{}, false
	}
	msg := livestream.Message{ID: event.ID, ViewerID: event.ViewerID, ViewerName: event.ViewerName, Text: event.Message.Text}
	switch frame.Metadata.Subscription {
	case chatMessage:
		if event.Cheer != nil && event.Cheer.Bits > 0 {
			msg.Kind = livestream.PaidChat
		}
	case chatNotice:
		switch event.NoticeType {
		case "community_sub_gift":
		case "sub_gift":
			// A community gift emits a summary and one notice per recipient.
			if event.SubGift != nil && event.SubGift.CommunityID != "" {
				return livestream.Message{}, false
			}
		default:
			return livestream.Message{}, false
		}
		msg.Kind = livestream.Gift
		msg.Text = strings.TrimSpace(event.SystemMessage + " " + event.Message.Text)
	default:
		return livestream.Message{}, false
	}
	return msg, msg.ViewerID != "" && strings.TrimSpace(msg.Text) != ""
}

type source struct {
	clientID, token, broadcasterID, userID              string
	socketURL, subscriptionURL, validationURL, usersURL string
	httpClient                                          *http.Client
	tokenURL                                            string
	refreshToken, pendingRefreshToken, clientSecret     string
	saveRefreshToken                                    func(string, string) error
	dedup                                               core.MessageDedup
}

var dialSocket = websocket.Dialer{HandshakeTimeout: 10 * time.Second}

func (*source) Name() string { return "twitch" }

func (s *source) Room() string { return s.broadcasterID }

func (s *source) Run(ctx context.Context, ready func(), emit func(livestream.Message)) error {
	err := s.receive(ctx, ready, emit)
	if errors.Is(err, errTwitchConfiguration) {
		return livestream.Permanent(err)
	}
	var rejected *requestFailure
	if errors.As(err, &rejected) {
		switch rejected.status {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
			return livestream.Permanent(err)
		case http.StatusTooManyRequests:
			if delay := time.Until(rejected.retryAt); delay > 0 {
				return livestream.RetryAfter(err, delay)
			}
		}
	}
	return err
}

type eventSocket struct {
	*websocket.Conn
	cancelClose func() bool
	sessionID   string
	keepalive   time.Duration
}

func (socket *eventSocket) close() {
	socket.cancelClose()
	_ = socket.Conn.Close()
}

func openEventSocket(ctx context.Context, socketURL string) (*eventSocket, error) {
	conn, resp, err := dialSocket.DialContext(ctx, socketURL, nil)
	if err != nil {
		if resp != nil {
			_ = resp.Body.Close()
			return nil, rejectedRequest("connect EventSub websocket", resp)
		}
		return nil, fmt.Errorf("connect EventSub websocket: %w", err)
	}
	socket := &eventSocket{
		Conn:        conn,
		cancelClose: context.AfterFunc(ctx, func() { _ = conn.Close() }),
	}
	conn.SetReadLimit(256 << 10)
	welcome := eventFrame{}
	if err := socket.read(&welcome, 10*time.Second); err != nil {
		socket.close()
		return nil, fmt.Errorf("read EventSub welcome: %w", err)
	}
	session := welcome.Payload.Session
	if welcome.Metadata.Kind != "session_welcome" || session.ID == "" || session.Keepalive <= 0 || session.Keepalive > 600 {
		socket.close()
		return nil, fmt.Errorf("invalid EventSub session welcome")
	}
	socket.sessionID = session.ID
	socket.keepalive = time.Duration(session.Keepalive) * time.Second
	return socket, nil
}

func (socket *eventSocket) read(frame *eventFrame, timeout time.Duration) error {
	if err := socket.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	return socket.ReadJSON(frame)
}

type socketSignal struct {
	reconnectURL string
	err          error
}

func (socket *eventSocket) receive(ctx context.Context, notification func(eventFrame)) (<-chan socketSignal, func()) {
	readCtx, cancel := context.WithCancel(ctx)
	signals := make(chan socketSignal)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			var frame eventFrame
			var signal socketSignal
			if err := socket.read(&frame, socket.keepalive+time.Second); err != nil {
				signal.err = fmt.Errorf("read EventSub: %w", err)
			} else {
				switch frame.Metadata.Kind {
				case "notification":
					notification(frame)
					continue
				case "session_reconnect":
					signal.reconnectURL = frame.Payload.Session.ReconnectURL
				case "revocation":
					signal.err = fmt.Errorf("%w: Twitch revoked an EventSub subscription (%q)", errTwitchConfiguration, frame.Payload.Subscription.Status)
				default:
					continue
				}
			}
			select {
			case signals <- signal:
			case <-readCtx.Done():
				return
			}
			if signal.err != nil {
				return
			}
		}
	}()
	return signals, func() {
		cancel()
		socket.close()
		<-done
	}
}

func (s *source) receive(ctx context.Context, ready func(), emit func(livestream.Message)) error {
	validationDelay, _, err := s.ensureToken(ctx)
	if err != nil {
		return err
	}
	socket, err := openEventSocket(ctx, s.socketURL)
	if err != nil {
		return err
	}
	for _, subscription := range []string{chatMessage, chatNotice} {
		if err := s.subscribe(ctx, socket.sessionID, subscription); err != nil {
			socket.close()
			var rejection *requestFailure
			if s.refreshToken != "" && errors.As(err, &rejection) && rejection.status == http.StatusUnauthorized {
				if err := s.refreshAccessToken(ctx); err != nil {
					return err
				}
				return errTwitchTokenRenewed
			}
			return err
		}
	}
	handle := func(frame eventFrame) {
		if msg, ok := s.viewerMessage(frame); ok && frame.Metadata.ID != "" && !s.dedup.IsDuplicate(frame.Metadata.ID) {
			emit(msg)
		}
	}
	ready()
	events, stop := socket.receive(ctx, handle)
	defer func() { stop() }()
	original, _ := url.Parse(s.socketURL)
	validateAgain := time.NewTimer(validationDelay)
	defer validateAgain.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-validateAgain.C:
			delay, renewed, err := s.ensureToken(ctx)
			if err != nil {
				return err
			}
			if renewed {
				return errTwitchTokenRenewed
			}
			validateAgain.Reset(delay)
		case event := <-events:
			if event.err != nil {
				return event.err
			}
			destination, err := url.Parse(event.reconnectURL)
			if err != nil || destination.Host != original.Host || destination.Scheme != original.Scheme || destination.User != nil {
				return fmt.Errorf("invalid EventSub reconnect URL")
			}
			// The original reader continues to handle notifications and pings
			// while the replacement waits for its welcome frame.
			next, err := openEventSocket(ctx, event.reconnectURL)
			if err != nil {
				return fmt.Errorf("follow EventSub reconnect: %w", err)
			}
			stop()
			events, stop = next.receive(ctx, handle)
		}
	}
}

var (
	errTwitchConfiguration = errors.New("invalid Twitch configuration")
	errTwitchTokenRenewed  = errors.New("Twitch authorization renewed; reconnecting with the new token")
)

type requestFailure struct {
	operation string
	status    int
	retryAt   time.Time
}

func (e *requestFailure) Error() string {
	return fmt.Sprintf("%s: Twitch returned HTTP %d", e.operation, e.status)
}

func rejectedRequest(operation string, res *http.Response) error {
	failure := &requestFailure{operation: operation, status: res.StatusCode}
	if res.StatusCode == http.StatusTooManyRequests {
		if reset, err := strconv.ParseInt(res.Header.Get("Ratelimit-Reset"), 10, 64); err == nil {
			failure.retryAt = time.Unix(reset, 0)
		}
	}
	return failure
}

type twitchIdentity struct {
	ClientID  string   `json:"client_id"`
	UserID    string   `json:"user_id"`
	Login     string   `json:"login"`
	Scopes    []string `json:"scopes"`
	ExpiresIn *int     `json:"expires_in"`
}

func (s *source) fetchIdentity(ctx context.Context, token string) (twitchIdentity, error) {
	var identity twitchIdentity
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.validationURL, nil)
	if err != nil {
		return identity, fmt.Errorf("build Twitch token validation: %w", err)
	}
	req.Header.Set("Authorization", "OAuth "+token)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return identity, fmt.Errorf("validate Twitch token: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return identity, rejectedRequest("validate Twitch token", res)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&identity); err != nil {
		return identity, fmt.Errorf("decode Twitch token validation: %w", err)
	}
	switch {
	case identity.ClientID != s.clientID:
		return identity, fmt.Errorf("%w: client_id must match the access token's app", errTwitchConfiguration)
	case !twitchID(identity.UserID):
		return identity, fmt.Errorf("%w: Twitch did not return a user identity", errTwitchConfiguration)
	case !slices.Contains(identity.Scopes, chatScope):
		return identity, fmt.Errorf("%w: the user access token needs user:read:chat", errTwitchConfiguration)
	}
	return identity, nil
}

func (s *source) validateAccessToken(ctx context.Context, token string) (time.Duration, error) {
	identity, err := s.fetchIdentity(ctx, token)
	if err != nil {
		return 0, err
	}
	if identity.UserID != s.userID {
		return 0, fmt.Errorf("%w: user_id must be the Twitch user ID associated with the access token", errTwitchConfiguration)
	}
	// Check hourly, or just after expiry when Twitch reports less time remaining.
	if identity.ExpiresIn != nil && *identity.ExpiresIn < int(time.Hour/time.Second) {
		return time.Duration(max(0, *identity.ExpiresIn)+1) * time.Second, nil
	}
	return time.Hour, nil
}

func (s *source) subscribe(ctx context.Context, sessionID, event string) error {
	request := struct {
		Type      string            `json:"type"`
		Version   string            `json:"version"`
		Condition map[string]string `json:"condition"`
		Transport map[string]string `json:"transport"`
	}{
		Type: event, Version: "1",
		Condition: map[string]string{"broadcaster_user_id": s.broadcasterID, "user_id": s.userID},
		Transport: map[string]string{"method": "websocket", "session_id": sessionID},
	}
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode Twitch subscription: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.subscriptionURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build Twitch subscription: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Client-Id", s.clientID)
	req.Header.Set("Content-Type", "application/json")
	res, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", event, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		return rejectedRequest("subscribe "+event, res)
	}
	return nil
}
