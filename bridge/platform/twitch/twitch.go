// Package twitch receives chat through Twitch EventSub and delivers it to the bound role.
package twitch

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
	"github.com/gorilla/websocket"
)

const (
	eventSubURL     = "wss://eventsub.wss.twitch.tv/ws"
	subscriptionURL = "https://api.twitch.tv/helix/eventsub/subscriptions"
)

type Platform struct {
	clientID, token, broadcasterID, userID string
	queueConfig                            livestream.Config
	socketURL, subscriptionURL             string
	httpClient                             *http.Client

	sessionBusy func(string) bool
	lifecycle   core.PlatformLifecycleHandler
	mu          sync.Mutex
	cancel      context.CancelFunc
	done        chan struct{}
}

func init() {
	core.RegisterPlatform("twitch", New)
}

func New(opts map[string]any) (core.Platform, error) {
	clientID, _ := opts["client_id"].(string)
	broadcaster, _ := opts["broadcaster_id"].(string)
	user, _ := opts["user_id"].(string)
	if strings.TrimSpace(clientID) == "" || !twitchID(broadcaster) || !twitchID(user) {
		return nil, fmt.Errorf("twitch requires a client_id and numeric-string broadcaster_id and user_id")
	}
	token, _ := opts["access_token"].(string)
	if token = strings.TrimSpace(token); token == "" {
		token = strings.TrimSpace(os.Getenv("TWITCH_ACCESS_TOKEN"))
	}
	if token == "" {
		return nil, fmt.Errorf("twitch requires TWITCH_ACCESS_TOKEN or the access_token option")
	}
	queue := livestream.Config{Capacity: 32, ViewerCooldown: 5 * time.Second, DuplicateWindow: 2 * time.Second}
	switch terms := opts["blocked_terms"].(type) {
	case []any:
		for _, term := range terms {
			value, ok := term.(string)
			if !ok {
				return nil, fmt.Errorf("twitch blocked_terms must contain strings")
			}
			queue.BlockedTerms = append(queue.BlockedTerms, value)
		}
	case []string:
		queue.BlockedTerms = append([]string(nil), terms...)
	case nil:
	default:
		return nil, fmt.Errorf("twitch blocked_terms must be a string list")
	}
	return &Platform{
		clientID: strings.TrimSpace(clientID), broadcasterID: broadcaster, userID: user,
		token: token, queueConfig: queue,
		socketURL: eventSubURL, subscriptionURL: subscriptionURL,
		httpClient: &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
	}, nil
}

func twitchID(id string) bool {
	return id != "" && strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) < 0
}

func (*Platform) Name() string { return "twitch" }

func (p *Platform) SetRoomSessionBusy(busy func(string) bool) {
	p.sessionBusy = busy
}

func (p *Platform) SetLifecycleHandler(handler core.PlatformLifecycleHandler) {
	p.lifecycle = handler
}

func (p *Platform) Start(handler core.MessageHandler) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		return fmt.Errorf("twitch already started")
	}
	queue, err := livestream.NewQueue(p.queueConfig)
	if err != nil {
		return fmt.Errorf("twitch chat queue: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	done := make(chan struct{})
	p.done = done
	go func() {
		defer close(done)
		var dispatch sync.WaitGroup
		dispatch.Go(func() { p.dispatch(ctx, queue, handler) })
		p.listen(ctx, queue)
		cancel()
		dispatch.Wait()
	}()
	return nil
}

func (p *Platform) Stop() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancel != nil {
		p.cancel()
		<-p.done
		p.cancel = nil
		p.done = nil
	}
	return nil
}

// Speech is picked up by the existing role event stream and desktop pet relay.
func (*Platform) Reply(context.Context, any, string) error { return nil }
func (*Platform) Send(context.Context, any, string) error  { return nil }

func (p *Platform) dispatch(ctx context.Context, queue *livestream.Queue, handler core.MessageHandler) {
	session := p.Name() + ":" + p.broadcasterID
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return
		}
		if p.sessionBusy != nil && p.sessionBusy(session) {
			continue
		}
		entry, ok := queue.Pop()
		if !ok {
			continue
		}
		msg := &core.Message{
			Platform: p.Name(), ChannelID: p.broadcasterID, SessionKey: session,
			MessageID: entry.ID, UserID: entry.ViewerID, UserName: entry.ViewerName, Content: entry.Text,
			GroupChat: true, Mentioned: true, Guest: true,
		}
		if entry.Count > 1 {
			msg.ExtraContent = fmt.Sprintf("The viewer sent this message %d times.", entry.Count)
		}
		handler(p, msg)
	}
}

var dialSocket = websocket.Dialer{HandshakeTimeout: 10 * time.Second}
