// Package youtube fetches public YouTube Live chat for livestream consumers.
package youtube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

const defaultPollInterval = 5 * time.Second

// ErrNoActiveChat means the requested video has no active chat visible to the API key.
var ErrNoActiveChat = errors.New("youtube: video has no active live chat")

// Client reads YouTube Live chat with the YouTube Data API.
type Client struct {
	retry      func(error)
	apiKey     string
	baseURL    string
	httpClient *http.Client
	wait       func(context.Context, time.Duration) error
}

// New creates a YouTube Data API v3 client for public live chat.
func New(apiKey string) (*Client, error) {
	apiKey = strings.TrimSpace(apiKey)
	if apiKey == "" {
		return nil, errors.New("youtube: API key is required")
	}
	return &Client{
		apiKey:  apiKey,
		baseURL: "https://youtube.googleapis.com/youtube/v3",
		httpClient: &http.Client{
			Timeout:       15 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		wait: waitContext,
	}, nil
}

type chatPage struct {
	NextPageToken         string     `json:"nextPageToken"`
	PollingIntervalMillis uint32     `json:"pollingIntervalMillis"`
	OfflineAt             string     `json:"offlineAt"`
	Items                 []chatItem `json:"items"`
}

type chatItem struct {
	ID     string `json:"id"`
	Author struct {
		ChannelID   string `json:"channelId"`
		DisplayName string `json:"displayName"`
	} `json:"authorDetails"`
	Snippet struct {
		Type string `json:"type"`
		Text struct {
			MessageText string `json:"messageText"`
		} `json:"textMessageDetails"`
		SuperChat struct {
			UserComment string `json:"userComment"`
		} `json:"superChatDetails"`
	} `json:"snippet"`
}

// Poll follows one video's active chat, skipping the initial backlog. It calls
// receive synchronously in API order for new text messages and Super Chat
// comments. It returns when chat ends, the context is canceled, or a permanent
// error occurs.
func (c *Client) Poll(ctx context.Context, videoID string, receive func(livestream.Message)) error {
	return c.poll(ctx, videoID, func() {}, receive)
}

func (c *Client) poll(ctx context.Context, videoID string, ready func(), receive func(livestream.Message)) error {
	videoID = strings.TrimSpace(videoID)
	if videoID == "" || receive == nil {
		return errors.New("youtube: video ID and message callback are required")
	}
	var chatID string
	for {
		video, err := c.broadcast(ctx, videoID, true)
		if errors.Is(err, errVideoUnavailable) {
			return ErrNoActiveChat
		}
		if err != nil {
			return fmt.Errorf("youtube: resolve active chat: %w", err)
		}
		if video.LiveStreamingDetails.ActualEndTime != "" {
			return ErrNoActiveChat
		}
		chatID = video.LiveStreamingDetails.ActiveLiveChatID
		if chatID != "" {
			break
		}
		if video.Snippet.LiveBroadcastContent != "upcoming" {
			return ErrNoActiveChat
		}
		if err := c.wait(ctx, upcomingCheckInterval); err != nil {
			return err
		}
	}

	return c.pollChat(ctx, chatID, ready, receive)
}

func (c *Client) pollChat(ctx context.Context, chatID string, ready func(), receive func(livestream.Message)) error {
	query := url.Values{
		"liveChatId": {chatID},
		"part":       {"snippet,authorDetails"},
		"fields":     {"nextPageToken,pollingIntervalMillis,offlineAt,items(id,authorDetails(channelId,displayName),snippet(type,textMessageDetails(messageText),superChatDetails(userComment)))"},
	}
	interval := defaultPollInterval
	var dedup core.MessageDedup
	for {
		var page chatPage
		if err := c.get(ctx, "/liveChat/messages", query, interval, &page); err != nil {
			var apiErr *apiError
			if errors.As(err, &apiErr) && apiErr.reason == "liveChatEnded" {
				return nil
			}
			return fmt.Errorf("youtube: fetch live chat: %w", err)
		}
		if page.OfflineAt == "" && page.NextPageToken == "" {
			return errors.New("youtube: live chat response is missing its next page token")
		}
		initial := query.Get("pageToken") == ""
		if initial && page.OfflineAt == "" {
			ready()
		}
		for _, item := range page.Items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Remember the backlog IDs in case they reappear on later pages.
			if msg, ok := item.message(); ok && !dedup.IsDuplicate(msg.ID) && !initial {
				receive(msg)
			}
		}
		if page.OfflineAt != "" {
			return nil
		}
		query.Set("pageToken", page.NextPageToken)
		interval = time.Duration(page.PollingIntervalMillis) * time.Millisecond
		if interval == 0 {
			interval = defaultPollInterval
		}
		if err := c.wait(ctx, interval); err != nil {
			return err
		}
	}
}

func (item chatItem) message() (livestream.Message, bool) {
	viewer := livestream.Message{ID: item.ID, ViewerID: item.Author.ChannelID, ViewerName: item.Author.DisplayName}
	switch item.Snippet.Type {
	case "textMessageEvent":
		viewer.Text = item.Snippet.Text.MessageText
	case "superChatEvent":
		viewer.Text = item.Snippet.SuperChat.UserComment
		viewer.Kind = livestream.PaidChat
	default:
		return livestream.Message{}, false
	}
	if item.ID == "" || viewer.ViewerID == "" || strings.TrimSpace(viewer.Text) == "" {
		return livestream.Message{}, false
	}
	return viewer, true
}
