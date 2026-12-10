// Package twitch receives viewer events through Twitch EventSub.
package twitch

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

const (
	eventSubURL     = "wss://eventsub.wss.twitch.tv/ws"
	subscriptionURL = "https://api.twitch.tv/helix/eventsub/subscriptions"
	validationURL   = "https://id.twitch.tv/oauth2/validate"
)

func init() {
	core.RegisterPlatform("twitch", New)
}

func New(opts map[string]any) (core.Platform, error) {
	clientID, _ := opts["client_id"].(string)
	broadcaster, _ := opts["broadcaster_id"].(string)
	user, _ := opts["user_id"].(string)
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || !twitchID(broadcaster) || !twitchID(user) {
		return nil, fmt.Errorf("twitch requires a client_id and numeric-string broadcaster_id and user_id")
	}
	token, _ := opts["access_token"].(string)
	if token = strings.TrimSpace(token); token == "" {
		token = strings.TrimSpace(os.Getenv("TWITCH_ACCESS_TOKEN"))
	}
	if token == "" {
		return nil, fmt.Errorf("twitch requires TWITCH_ACCESS_TOKEN or the access_token option")
	}
	room, err := livestream.ParseOptions("twitch", opts, twitchID)
	if err != nil {
		return nil, err
	}
	room.Reconnect = true
	return livestream.NewRoom(&source{
		clientID: clientID, broadcasterID: broadcaster, userID: user, token: token,
		socketURL: eventSubURL, subscriptionURL: subscriptionURL, validationURL: validationURL,
		httpClient: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, room), nil
}

func twitchID(id string) bool {
	return id != "" && strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) < 0
}
