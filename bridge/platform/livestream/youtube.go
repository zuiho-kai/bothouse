package livestream

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

type YouTubeSource struct {
	ChatID    string
	transport http.RoundTripper
}

func (YouTubeSource) Name() string        { return "youtube" }
func (source YouTubeSource) Room() string { return source.ChatID }

type youtubePage struct {
	NextPageToken         string `json:"nextPageToken"`
	PollingIntervalMillis uint32 `json:"pollingIntervalMillis"`
	OfflineAt             string `json:"offlineAt"`
	Items                 []struct {
		ID      string `json:"id"`
		Snippet struct {
			Type               string `json:"type"`
			AuthorChannelID    string `json:"authorChannelId"`
			TextMessageDetails struct {
				MessageText string `json:"messageText"`
			} `json:"textMessageDetails"`
		} `json:"snippet"`
	} `json:"items"`
}

func validChannelID(id string) bool {
	return validViewerID(id) && strings.Trim(id, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-") == ""
}

func (source YouTubeSource) Run(ctx context.Context, ready func(), emit func(Message)) error {
	if source.ChatID == "" || len(source.ChatID) > 1024 || strings.ContainsAny(source.ChatID, ":/?#&") ||
		strings.IndexFunc(source.ChatID, unicode.IsSpace) >= 0 || strings.IndexFunc(source.ChatID, unicode.IsControl) >= 0 {
		return Permanent(errors.New("youtube: expected a live chat ID"))
	}
	client := &http.Client{
		Transport:     source.transport,
		Timeout:       10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if client.Transport == nil {
		client.Transport = &http.Transport{}
	}
	defer client.CloseIdleConnections()
	key := os.Getenv("YOUTUBE_API_KEY")
	var token string
	var previous map[string]bool
	var interval time.Duration
	backoff := time.Second
	for ctx.Err() == nil {
		page, err := source.list(ctx, client, key, token)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			var retry retryError
			if !errors.As(err, &retry) {
				return err
			}
			// Preserve the cursor and deduplication window while the provider recovers.
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(max(backoff, interval, retry.delay)):
				backoff = min(2*backoff, time.Minute)
				continue
			}
		}
		backoff = time.Second
		seen := make(map[string]bool, len(page.Items))
		for _, item := range page.Items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if item.Snippet.Type == "chatEndedEvent" {
				return nil
			}
			if item.ID == "" || seen[item.ID] {
				continue
			}
			seen[item.ID] = true
			if token == "" || previous[item.ID] || item.Snippet.Type != "textMessageEvent" {
				continue
			}
			channel := item.Snippet.AuthorChannelID
			text := item.Snippet.TextMessageDetails.MessageText
			if validChannelID(channel) && strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= 300 {
				emit(Message{ID: item.ID, ViewerID: channel, Text: text, Kind: Chat})
			}
		}
		if page.OfflineAt != "" {
			return nil
		}
		if strings.TrimSpace(page.NextPageToken) == "" || page.PollingIntervalMillis == 0 {
			return errors.New("youtube: missing page token or polling interval")
		}
		if token == "" {
			ready()
		}
		previous, token = seen, page.NextPageToken
		interval = time.Duration(page.PollingIntervalMillis) * time.Millisecond
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	return ctx.Err()
}

func (source YouTubeSource) list(ctx context.Context, client *http.Client, key, token string) (*youtubePage, error) {
	const endpoint = "https://youtube.googleapis.com/youtube/v3/liveChat/messages"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, errors.New("youtube: cannot create chat request")
	}
	query := request.URL.Query()
	query.Set("liveChatId", source.ChatID)
	query.Set("part", "id,snippet")
	if token != "" {
		query.Set("pageToken", token)
	}
	request.URL.RawQuery = query.Encode()
	if key != "" {
		request.Header.Set("X-Goog-Api-Key", key)
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, RetryAfter(errors.New("youtube: chat request failed or timed out"), 0)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		err := fmt.Errorf("youtube: chat unavailable (HTTP %d)", response.StatusCode)
		if response.StatusCode < 500 && response.StatusCode != http.StatusTooManyRequests {
			return nil, Permanent(err)
		}
		return nil, RetryAfter(err, RetryAfterDelay(response.Header.Get("Retry-After")))
	}
	const limit = 2 << 20
	payload, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	var page youtubePage
	if err != nil || len(payload) > limit || !utf8.Valid(payload) || json.Unmarshal(payload, &page) != nil {
		return nil, errors.New("youtube: invalid chat response")
	}
	return &page, nil
}
