package twitch

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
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

func (p *Platform) viewerMessage(frame eventFrame) (livestream.Message, bool) {
	event := frame.Payload.Event
	if frame.Metadata.Kind != "notification" || event.BroadcasterID != p.broadcasterID ||
		event.ViewerID == p.userID || event.ID == "" {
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
		if event.Anonymous {
			msg.ViewerID = "anonymous-gift"
			msg.ViewerName = "Anonymous viewer"
		}
	default:
		return livestream.Message{}, false
	}
	return msg, msg.ViewerID != "" && strings.TrimSpace(msg.Text) != ""
}

func (p *Platform) listen(ctx context.Context, queue *livestream.Queue) {
	var dedup core.MessageDedup
	for ctx.Err() == nil {
		err := p.receive(ctx, queue, &dedup)
		if ctx.Err() != nil {
			return
		}
		if p.lifecycle != nil {
			p.lifecycle.OnPlatformUnavailable(p, err)
		}
		delay := 5 * time.Second
		var rejected *subscriptionFailure
		if errors.As(err, &rejected) {
			if rejected.status == http.StatusUnauthorized || rejected.status == http.StatusForbidden {
				slog.Error("twitch EventSub needs a valid authorized user token", "channel", p.broadcasterID, "error", err)
				return
			}
			delay = max(delay, time.Until(rejected.retryAt))
		}
		slog.Warn("twitch EventSub reconnecting", "channel", p.broadcasterID, "error", err, "delay", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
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
			return nil, fmt.Errorf("connect EventSub websocket: HTTP %d", resp.StatusCode)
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

func (p *Platform) receive(ctx context.Context, queue *livestream.Queue, dedup *core.MessageDedup) error {
	socket, err := openEventSocket(ctx, p.socketURL)
	if err != nil {
		return err
	}
	defer func() { socket.close() }()
	for _, subscription := range []string{chatMessage, chatNotice} {
		if err := p.subscribe(ctx, socket.sessionID, subscription); err != nil {
			return err
		}
	}
	if p.lifecycle != nil {
		p.lifecycle.OnPlatformReady(p)
	}
	for {
		var frame eventFrame
		if err := socket.read(&frame, socket.keepalive+time.Second); err != nil {
			return fmt.Errorf("read EventSub: %w", err)
		}
		switch frame.Metadata.Kind {
		case "session_reconnect":
			destination, err := url.Parse(frame.Payload.Session.ReconnectURL)
			original, _ := url.Parse(p.socketURL)
			if err != nil || destination.Host != original.Host || destination.Scheme != original.Scheme || destination.User != nil {
				return fmt.Errorf("invalid EventSub reconnect URL")
			}
			next, err := openEventSocket(ctx, frame.Payload.Session.ReconnectURL)
			if err != nil {
				return fmt.Errorf("follow EventSub reconnect: %w", err)
			}
			socket.close()
			socket = next
		case "revocation":
			return fmt.Errorf("Twitch revoked an EventSub subscription (%q)", frame.Payload.Subscription.Status)
		case "notification":
			msg, ok := p.viewerMessage(frame)
			if ok && !dedup.IsDuplicate(msg.ID) {
				queue.Push(msg)
			}
		}
	}
}

type subscriptionFailure struct {
	event   string
	status  int
	retryAt time.Time
}

func (e *subscriptionFailure) Error() string {
	return fmt.Sprintf("subscribe %s: Twitch returned HTTP %d", e.event, e.status)
}

func (p *Platform) subscribe(ctx context.Context, sessionID, event string) error {
	request := struct {
		Type      string            `json:"type"`
		Version   string            `json:"version"`
		Condition map[string]string `json:"condition"`
		Transport map[string]string `json:"transport"`
	}{
		Type: event, Version: "1",
		Condition: map[string]string{"broadcaster_user_id": p.broadcasterID, "user_id": p.userID},
		Transport: map[string]string{"method": "websocket", "session_id": sessionID},
	}
	body, err := json.Marshal(request)
	if err != nil {
		return fmt.Errorf("encode Twitch subscription: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.subscriptionURL, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build Twitch subscription: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+p.token)
	req.Header.Set("Client-Id", p.clientID)
	req.Header.Set("Content-Type", "application/json")
	res, err := p.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("subscribe %s: %w", event, err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusAccepted {
		failure := &subscriptionFailure{event: event, status: res.StatusCode}
		if res.StatusCode == http.StatusTooManyRequests {
			if reset, err := strconv.ParseInt(res.Header.Get("Ratelimit-Reset"), 10, 64); err == nil {
				failure.retryAt = time.Unix(reset, 0)
			}
		}
		return failure
	}
	return nil
}
