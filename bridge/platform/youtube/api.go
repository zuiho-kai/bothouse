package youtube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type apiError struct {
	status     int
	reason     string
	retryAfter time.Duration
}

func (e *apiError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("HTTP %d (%s)", e.status, e.reason)
	}
	return fmt.Sprintf("HTTP %d", e.status)
}

func (c *Client) get(ctx context.Context, path string, query url.Values, minDelay time.Duration, out any) error {
	backoff := time.Second
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := c.getOnce(ctx, path, query, out)
		if err == nil {
			if c.retry != nil && backoff > time.Second {
				c.retry(nil)
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		var apiErr *apiError
		var transportErr *url.Error
		delay := max(backoff, minDelay)
		switch {
		case errors.As(err, &apiErr):
			if apiErr.status != http.StatusTooManyRequests && apiErr.status < 500 &&
				apiErr.reason != "rateLimitExceeded" && apiErr.reason != "userRateLimitExceeded" {
				return err
			}
			delay = max(delay, apiErr.retryAfter)
		case errors.As(err, &transportErr):
		default:
			return err
		}
		if c.retry != nil {
			c.retry(err)
		}
		if err := c.wait(ctx, delay); err != nil {
			return err
		}
		backoff = min(2*backoff, time.Minute)
	}
}

func (c *Client) getOnce(ctx context.Context, path string, query url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path+"?"+query.Encode(), nil)
	if err != nil {
		return fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("X-Goog-Api-Key", c.apiKey)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var body struct {
			Error struct {
				Errors []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		apiErr := &apiError{status: resp.StatusCode, retryAfter: retryAfter(resp.Header.Get("Retry-After"))}
		// HTTP status still determines retry eligibility if the response has no
		// YouTube error body (for example, an empty 429 from a gateway).
		if err := json.NewDecoder(resp.Body).Decode(&body); err == nil && len(body.Error.Errors) != 0 {
			apiErr.reason = body.Error.Errors[0].Reason
		}
		return apiErr
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func retryAfter(value string) time.Duration {
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if at, err := http.ParseTime(value); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

func waitContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
