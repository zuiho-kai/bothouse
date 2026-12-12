package twitch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	tokenURL  = "https://id.twitch.tv/oauth2/token"
	chatScope = "user:read:chat"
)

func (s *source) ensureToken(ctx context.Context) (time.Duration, bool, error) {
	// Retry the disk write before using the in-memory token or exchanging again.
	if err := s.persistRefreshToken(); err != nil {
		return 0, false, err
	}
	if s.token == "" && s.refreshToken != "" {
		if err := s.refreshAccessToken(ctx); err != nil {
			return 0, false, err
		}
		delay, err := s.validateAccessToken(ctx, s.token)
		return delay, false, err
	}
	delay, err := s.validateAccessToken(ctx, s.token)
	var rejected *requestFailure
	if s.refreshToken == "" || !errors.As(err, &rejected) || rejected.status != http.StatusUnauthorized {
		return delay, false, err
	}
	if err := s.refreshAccessToken(ctx); err != nil {
		return 0, false, err
	}
	delay, err = s.validateAccessToken(ctx, s.token)
	return delay, true, err
}

func (s *source) refreshAccessToken(ctx context.Context) error {
	form := url.Values{
		"client_id": {s.clientID}, "grant_type": {"refresh_token"}, "refresh_token": {s.refreshToken},
	}
	if s.clientSecret != "" {
		form.Set("client_secret", s.clientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("build Twitch refresh request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := s.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("refresh Twitch access token: %w", err)
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK:
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w: Twitch refused the token exchange (HTTP %d); check refresh_token and the client_secret or TWITCH_CLIENT_SECRET for your Confidential app", errTwitchConfiguration, res.StatusCode)
	default:
		return rejectedRequest("refresh Twitch access token", res)
	}
	var fresh struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 16<<10)).Decode(&fresh); err != nil {
		return errors.New("Twitch returned an invalid token refresh response")
	}
	s.token = strings.TrimSpace(fresh.AccessToken)
	if fresh.RefreshToken != "" && fresh.RefreshToken != s.refreshToken {
		s.pendingRefreshToken = fresh.RefreshToken
		if err := s.persistRefreshToken(); err != nil {
			return err
		}
	}
	if s.token == "" {
		return errors.New("Twitch refresh response did not contain an access token")
	}
	slog.Info("twitch: renewed user access token")
	return nil
}

func (s *source) persistRefreshToken() error {
	if s.pendingRefreshToken == "" {
		return nil
	}
	if err := s.saveRefreshToken(s.refreshToken, s.pendingRefreshToken); err != nil {
		return fmt.Errorf("save rotated Twitch refresh_token: %w", err)
	}
	s.refreshToken, s.pendingRefreshToken = s.pendingRefreshToken, ""
	slog.Info("twitch: saved rotated refresh_token to config")
	return nil
}
