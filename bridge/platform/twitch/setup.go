package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

const twitchUsersURL = "https://api.twitch.tv/helix/users"

var twitchLogin = regexp.MustCompile(`^[a-z0-9_]{1,25}$`)

type twitchUser struct {
	ID    string `json:"id"`
	Login string `json:"login"`
}

func normalizeChannel(input string) string {
	value := strings.ToLower(strings.TrimSpace(input))
	if strings.Contains(value, "://") {
		u, err := url.Parse(value)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil ||
			(u.Host != "twitch.tv" && u.Host != "www.twitch.tv" && u.Host != "m.twitch.tv") {
			return ""
		}
		value = strings.Trim(u.Path, "/")
	}
	value = strings.TrimPrefix(value, "@")
	if twitchLogin.MatchString(value) {
		return value
	}
	return ""
}

func (s *source) findUser(ctx context.Context, key, value string) (twitchUser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.usersURL+"?"+url.Values{key: {value}}.Encode(), nil)
	if err != nil {
		return twitchUser{}, fmt.Errorf("build Twitch user lookup: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.token)
	req.Header.Set("Client-Id", s.clientID)
	res, err := s.httpClient.Do(req)
	if err != nil {
		return twitchUser{}, fmt.Errorf("look up Twitch user: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return twitchUser{}, rejectedRequest("look up Twitch user", res)
	}
	var body struct {
		Data []twitchUser `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<10)).Decode(&body); err != nil {
		return twitchUser{}, fmt.Errorf("decode Twitch user lookup: %w", err)
	}
	if len(body.Data) == 0 || !twitchID(body.Data[0].ID) {
		return twitchUser{}, errUserNotFound
	}
	return body.Data[0], nil
}

func (s *setupService) Check(ctx context.Context, role string, req core.WizardTwitch, credentials core.TwitchSetupCredentials, existing map[string]any) (core.TwitchSetupStatus, map[string]any) {
	credentials = withTwitchClientDefaults(credentials)
	var grant twitchTokens
	if req.OAuthID != "" {
		s.mu.Lock()
		flow := s.current
		ok := flow != nil && flow.id == req.OAuthID && flow.role == role &&
			flow.status.Code == "authorized" && time.Now().Before(flow.expires)
		if ok {
			ok = credentials.ClientID == flow.credentials.ClientID &&
				credentials.ClientSecret == flow.credentials.ClientSecret &&
				credentials.ClientSecretRef == flow.credentials.ClientSecretRef
			grant = flow.tokens
		}
		s.mu.Unlock()
		if !ok {
			return signInRequired("This Twitch sign-in expired or the selected role or app changed."), nil
		}
	}
	if !clientIDPattern.MatchString(credentials.ClientID) {
		return signInRequired("Twitch requires a Client ID and an authorized account."), nil
	}

	previousRefresh, _ := existing["refresh_token"].(string)
	hasRefresh := strings.TrimSpace(previousRefresh) != ""
	token := grant.Access
	if token == "" && !hasRefresh {
		token = credentials.AccessToken
		if token == "" {
			token = strings.TrimSpace(os.Getenv("TWITCH_ACCESS_TOKEN"))
		}
	}
	if grant.Refresh == "" && hasRefresh {
		if existing["client_id"] != credentials.ClientID {
			return signInRequired("Sign in with the new app before changing the saved Twitch authorization."), nil
		}
		if req.AccessTokenName != "" {
			return signInRequired("This configuration uses Twitch refresh authorization. Sign in again to replace it."), nil
		}
	}

	client := s.client(credentials.ClientID, credentials.ClientSecret)
	client.token = token
	var status core.TwitchSetupStatus
	var allowed string
	if client.token == "" {
		// A connection check must not exchange the saved refresh token: Twitch
		// may rotate it, and dry runs never write the replacement.
		client.userID, _ = existing["user_id"].(string)
		client.broadcasterID, _ = existing["broadcaster_id"].(string)
		if !hasRefresh || !twitchID(client.userID) || !twitchID(client.broadcasterID) || strings.TrimSpace(req.Channel) != "" {
			return signInRequired("This check requires a Twitch user access token."), nil
		}
		var err error
		allowed, err = client.trustedViewers(ctx, req.AllowFrom, existing)
		if errors.Is(err, errViewerLookupRequiresToken) {
			return signInRequired("Sign in to look up Twitch viewer logins, or use numeric viewer IDs."), nil
		}
		if err != nil {
			return setupFailure(err), nil
		}
		status = core.TwitchSetupStatus{
			Code: "settings_ready", Message: "Settings are valid. The bridge will verify the saved authorization at startup.",
		}
	} else {
		var err error
		status, allowed, err = client.checkChannel(ctx, req, existing)
		if err != nil {
			return status, nil
		}
		if grant.Refresh == "" && hasRefresh && existing["user_id"] != client.userID {
			return signInRequired("This access token and the saved refresh authorization belong to different Twitch accounts."), nil
		}
	}

	options := map[string]any{
		"client_id": client.clientID, "broadcaster_id": client.broadcasterID,
		"user_id": client.userID, "allow_from": allowed,
	}
	if status.Channel != "" {
		options["channel_login"] = status.Channel
	}
	if grant.Refresh != "" {
		options["refresh_token"] = grant.Refresh
		options["access_token"] = "" // remove any previously saved short-lived access token
		if credentials.ClientSecretRef == "" && existing["client_id"] != credentials.ClientID {
			options["client_secret"] = "" // remove the old app’s secret when replacing it
		}
	}
	if credentials.ClientSecretRef != "" {
		options["client_secret"] = credentials.ClientSecretRef
	}
	if credentials.AccessTokenRef != "" {
		options["access_token"] = credentials.AccessTokenRef
	}
	roomOptions := make(map[string]any, len(existing)+len(options))
	maps.Copy(roomOptions, existing)
	maps.Copy(roomOptions, options)
	if _, err := livestream.ParseOptions("twitch", roomOptions, twitchID); err != nil {
		return core.TwitchSetupStatus{Code: "invalid_room", Message: err.Error(), Fix: "Check the Twitch room options in config.toml."}, nil
	}
	return status, options
}

func signInRequired(message string) core.TwitchSetupStatus {
	return core.TwitchSetupStatus{
		Code: "sign_in_required", Message: message,
		Fix: "Sign in from Connected apps → Twitch, or supply a user access token with user:read:chat.",
	}
}

func (s *source) checkChannel(ctx context.Context, req core.WizardTwitch, existing map[string]any) (core.TwitchSetupStatus, string, error) {
	identity, err := s.fetchIdentity(ctx, s.token)
	if err != nil {
		return setupFailure(err), "", err
	}
	s.userID = identity.UserID
	channel := twitchUser{ID: identity.UserID, Login: identity.Login}
	input := strings.TrimSpace(req.Channel)
	if input != "" {
		login := normalizeChannel(input)
		if login == "" {
			return core.TwitchSetupStatus{
				Code: "invalid_channel", Message: "Enter a Twitch channel login or channel URL.", Account: identity.Login,
			}, "", fmt.Errorf("invalid Twitch channel")
		}
		channel, err = s.findUser(ctx, "login", login)
	} else if previous, _ := existing["broadcaster_id"].(string); twitchID(previous) && previous != identity.UserID {
		channel, err = s.findUser(ctx, "id", previous)
	}
	if err != nil {
		failed := setupFailure(err)
		failed.Account = identity.Login
		return failed, "", err
	}
	s.broadcasterID = channel.ID
	status := core.TwitchSetupStatus{Account: identity.Login, Channel: channel.Login}
	allowed, err := s.trustedViewers(ctx, req.AllowFrom, existing)
	if err != nil {
		failed := setupFailure(err)
		failed.Account, failed.Channel = status.Account, status.Channel
		return failed, "", err
	}
	socket, err := openEventSocket(ctx, s.socketURL)
	if err == nil {
		defer socket.close()
		for _, event := range []string{chatMessage, chatNotice} {
			if err = s.subscribe(ctx, socket.sessionID, event); err != nil {
				break
			}
		}
	}
	if err != nil {
		var failure *requestFailure
		if errors.As(err, &failure) && failure.status == http.StatusConflict &&
			existing["broadcaster_id"] == s.broadcasterID && existing["user_id"] == s.userID && existing["client_id"] == s.clientID {
			status.Code = "already_connected"
			status.Message = "Twitch already has a matching chat subscription. Save and restart to apply the updated settings."
			return status, allowed, nil
		}
		failed := setupFailure(err)
		failed.Account, failed.Channel = status.Account, status.Channel
		return failed, "", err
	}
	status.Code, status.Message = "ready", "Twitch accepted the chat subscriptions."
	return status, allowed, nil
}

func (s *source) trustedViewers(ctx context.Context, input string, existing map[string]any) (string, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		// Carry over audience settings for the same room. A different channel
		// starts with the new broadcaster unless access is set explicitly.
		if existing["broadcaster_id"] == s.broadcasterID {
			input, _ = existing["allow_from"].(string)
			input = strings.TrimSpace(input)
		}
	}
	if input == "" || input == "broadcaster" {
		return s.broadcasterID, nil
	}
	if input == "all" {
		return input, nil
	}
	var ids []string
	seen := make(map[string]bool)
	for _, item := range strings.Split(input, ",") {
		id := strings.TrimSpace(item)
		if !twitchID(id) {
			login := normalizeChannel(id)
			if login == "" || strings.Contains(id, "://") {
				return "", errInvalidViewer
			}
			if s.token == "" {
				return "", errViewerLookupRequiresToken
			}
			user, err := s.findUser(ctx, "login", login)
			if errors.Is(err, errUserNotFound) {
				return "", errInvalidViewer
			}
			if err != nil {
				return "", err
			}
			id = user.ID
		}
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	return strings.Join(ids, ","), nil
}

var (
	errUserNotFound              = errors.New("Twitch user not found")
	errInvalidViewer             = errors.New("invalid Twitch viewer")
	errViewerLookupRequiresToken = errors.New("Twitch viewer lookup requires a user access token")
)

func setupFailure(err error) core.TwitchSetupStatus {
	switch {
	case errors.Is(err, errInvalidViewer):
		return core.TwitchSetupStatus{Code: "invalid_viewer", Message: "A trusted viewer could not be resolved.", Fix: "Enter comma-separated Twitch logins or numeric user IDs."}
	case errors.Is(err, errUserNotFound):
		return core.TwitchSetupStatus{Code: "channel_not_found", Message: "Twitch could not find this channel.", Fix: "Check the channel login or URL."}
	case errors.Is(err, errTwitchConfiguration):
		return core.TwitchSetupStatus{Code: "reauthorize", Message: err.Error(), Fix: "Sign in with the intended Twitch account and approve the chat read permission."}
	}
	var refusal *requestFailure
	if errors.As(err, &refusal) {
		switch refusal.status {
		case http.StatusBadRequest, http.StatusUnauthorized:
			return core.TwitchSetupStatus{Code: "reauthorize", Message: "Twitch rejected the authorization.", Fix: "Check the app Client ID, client secret for a Confidential app, and callback URL, then sign in again."}
		case http.StatusForbidden:
			return core.TwitchSetupStatus{Code: "channel_forbidden", Message: "Twitch refused access to this chat.", Fix: "Check that the account can join the channel’s chat."}
		case http.StatusConflict:
			return core.TwitchSetupStatus{Code: "subscription_conflict", Message: "An EventSub subscription is already open for this account and channel.", Fix: "Disconnect the other client or choose another Twitch account."}
		case http.StatusTooManyRequests:
			return core.TwitchSetupStatus{Code: "rate_limited", Message: "Twitch is limiting requests.", Fix: "Wait a moment and try again."}
		}
	}
	return core.TwitchSetupStatus{Code: "unreachable", Message: "Could not complete the Twitch connection test.", Fix: "Check your connection to Twitch and try again."}
}
