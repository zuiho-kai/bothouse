// Package twitch receives viewer events through Twitch EventSub.
package twitch

import (
	"errors"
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
	core.RegisterTwitchSetup(&setupService{client: newTwitchSource})
}

func New(opts map[string]any) (core.Platform, error) {
	src, err := newSource(opts)
	if err != nil {
		return nil, err
	}
	room, err := livestream.ParseOptions("twitch", opts, twitchID)
	if err != nil {
		return nil, err
	}
	refresh, ok := opts["refresh_token"].(string)
	if !ok && opts["refresh_token"] != nil {
		return nil, fmt.Errorf("twitch refresh_token must be a string")
	}
	if src.refreshToken = strings.TrimSpace(refresh); src.refreshToken != "" {
		src.saveRefreshToken, _ = opts["cc_save_twitch_refresh_token"].(func(string, string) error)
		if src.saveRefreshToken == nil {
			return nil, fmt.Errorf("twitch refresh_token requires a writable bridge TOML configuration")
		}
	} else {
		token, _ := opts["access_token"].(string)
		src.token = strings.TrimSpace(token)
		if src.token == "" {
			src.token = strings.TrimSpace(os.Getenv("TWITCH_ACCESS_TOKEN"))
		}
		if src.token == "" {
			return nil, fmt.Errorf("twitch requires refresh_token, access_token, or TWITCH_ACCESS_TOKEN")
		}
	}
	room.ProfileKind, room.ProfileID = "twitch_channel", src.Room()
	room.ConnectionProblem = twitchProblem
	room.Reconnect = true
	room.Broadcast, _ = opts["cc_livestream_broadcast"].(livestream.Broadcast)
	return livestream.NewRoom(src, room), nil
}

func twitchProblem(err error) string {
	var failure *requestFailure
	switch {
	case errors.Is(err, errTwitchConfiguration):
		return "authorization"
	case errors.Is(err, errTwitchTokenRenewed):
		return "renewed"
	case errors.As(err, &failure):
		switch failure.status {
		case http.StatusTooManyRequests:
			return "rateLimited"
		case http.StatusForbidden, http.StatusUnauthorized, http.StatusBadRequest:
			return "authorization"
		}
		return "service"
	}
	return "eventSub"
}

func newSource(opts map[string]any) (*source, error) {
	clientID, _ := opts["client_id"].(string)
	broadcaster, _ := opts["broadcaster_id"].(string)
	user, _ := opts["user_id"].(string)
	clientID = strings.TrimSpace(clientID)
	if clientID == "" || !twitchID(broadcaster) || !twitchID(user) {
		return nil, fmt.Errorf("twitch requires a client_id and numeric-string broadcaster_id and user_id")
	}
	clientSecret, ok := opts["client_secret"].(string)
	if !ok && opts["client_secret"] != nil {
		return nil, fmt.Errorf("twitch client_secret must be a string")
	}
	clientSecret = strings.TrimSpace(clientSecret)
	if clientSecret == "" {
		clientSecret = strings.TrimSpace(os.Getenv("TWITCH_CLIENT_SECRET"))
	}
	src := newTwitchSource(clientID, clientSecret)
	src.broadcasterID, src.userID = broadcaster, user
	return src, nil
}

func newTwitchSource(clientID, clientSecret string) *source {
	return &source{
		clientID: clientID, clientSecret: clientSecret,
		socketURL: eventSubURL, subscriptionURL: subscriptionURL, validationURL: validationURL,
		tokenURL: tokenURL, usersURL: twitchUsersURL,
		httpClient: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

func twitchID(id string) bool {
	return id != "" && strings.IndexFunc(id, func(r rune) bool { return r < '0' || r > '9' }) < 0
}
