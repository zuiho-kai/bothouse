package youtube

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

// At 20 minutes, one continuously offline role uses about 72 of the standard
// 100 daily search.list calls. Chat polling and videos.list use their own quota.
const discoveryInterval = 20 * time.Minute

func (c *Client) followChannel(channel string) func(context.Context, string) (livestream.Source, error) {
	return func(ctx context.Context, previous string) (livestream.Source, error) {
		for {
			current, err := c.discover(ctx, channel, previous)
			if err != nil {
				return nil, err
			}
			if current.ID != "" {
				return &source{client: c, videoID: current.ID, chatID: current.LiveStreamingDetails.ActiveLiveChatID}, nil
			}
			if err := c.wait(ctx, discoveryInterval); err != nil {
				return nil, err
			}
		}
	}
}

func (c *Client) discover(ctx context.Context, channel, previous string) (broadcastDetails, error) {
	var search struct {
		Items []struct {
			ID struct {
				VideoID string `json:"videoId"`
			} `json:"id"`
		} `json:"items"`
	}
	query := url.Values{
		"channelId": {channel}, "eventType": {"live"}, "type": {"video"},
		"part": {"id"}, "order": {"date"}, "maxResults": {"50"}, "fields": {"items(id(videoId))"},
	}
	if err := c.get(ctx, "/search", query, discoveryInterval, &search); err != nil {
		return broadcastDetails{}, fmt.Errorf("youtube: discover livestreams: %w", err)
	}
	var ids []string
	for _, item := range search.Items {
		if id := item.ID.VideoID; videoIDPattern.MatchString(id) && id != previous {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return broadcastDetails{}, nil
	}
	var videos struct {
		Items []broadcastDetails `json:"items"`
	}
	query = url.Values{
		"id": {strings.Join(ids, ",")}, "part": {"snippet,status,liveStreamingDetails"},
		"fields": {"items(id,snippet(channelId),status(privacyStatus),liveStreamingDetails(activeLiveChatId,actualStartTime,actualEndTime))"},
	}
	if err := c.get(ctx, "/videos", query, defaultPollInterval, &videos); err != nil {
		return broadcastDetails{}, fmt.Errorf("youtube: verify active livestreams: %w", err)
	}
	var best broadcastDetails
	var bestStart time.Time
	for _, video := range videos.Items {
		details := video.LiveStreamingDetails
		if video.Snippet.ChannelID != channel || video.Status.PrivacyStatus != "public" ||
			details.ActiveLiveChatID == "" || details.ActualEndTime != "" {
			continue
		}
		start, err := time.Parse(time.RFC3339, details.ActualStartTime)
		if err != nil {
			continue
		}
		if best.ID == "" || start.After(bestStart) || (start.Equal(bestStart) && video.ID < best.ID) {
			best, bestStart = video, start
		}
	}
	return best, nil
}
