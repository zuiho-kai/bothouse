package youtube

import (
	"context"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

var videoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

func parseBroadcast(input string) string {
	input = strings.TrimSpace(input)
	if videoIDPattern.MatchString(input) {
		return input
	}
	link, err := url.Parse(input)
	if err != nil || (link.Scheme != "https" && link.Scheme != "http") || link.User != nil || link.Port() != "" {
		return ""
	}
	var id string
	switch strings.ToLower(link.Hostname()) {
	case "youtu.be":
		id = strings.TrimPrefix(link.Path, "/")
	case "youtube.com", "www.youtube.com", "m.youtube.com":
		if link.Path == "/watch" {
			id = link.Query().Get("v")
		} else if strings.HasPrefix(link.Path, "/live/") {
			id = strings.TrimPrefix(link.Path, "/live/")
		}
	}
	if videoIDPattern.MatchString(id) {
		return id
	}
	return ""
}

type broadcastDetails struct {
	ID      string `json:"id"`
	Snippet struct {
		ChannelID            string `json:"channelId"`
		Title                string `json:"title"`
		ChannelTitle         string `json:"channelTitle"`
		LiveBroadcastContent string `json:"liveBroadcastContent"`
	} `json:"snippet"`
	Status struct {
		PrivacyStatus string `json:"privacyStatus"`
	} `json:"status"`
	LiveStreamingDetails struct {
		ActualStartTime  string `json:"actualStartTime"`
		ActiveLiveChatID string `json:"activeLiveChatId"`
		ActualEndTime    string `json:"actualEndTime"`
	} `json:"liveStreamingDetails"`
}

func (c *Client) broadcast(ctx context.Context, id string, retry bool) (broadcastDetails, error) {
	var out struct {
		Items []broadcastDetails `json:"items"`
	}
	query := url.Values{
		"id": {id}, "part": {"snippet,liveStreamingDetails"},
		"fields": {"items(snippet(title,channelTitle,liveBroadcastContent),liveStreamingDetails(activeLiveChatId,actualEndTime))"},
	}
	var err error
	if retry {
		err = c.get(ctx, "/videos", query, defaultPollInterval, &out)
	} else {
		err = c.getOnce(ctx, "/videos", query, &out)
	}
	if err != nil {
		return broadcastDetails{}, err
	}
	if len(out.Items) == 0 {
		return broadcastDetails{}, errVideoUnavailable
	}
	return out.Items[0], nil
}

var errVideoUnavailable = errors.New("video is unavailable")

func checkSetup(ctx context.Context, key, broadcast, broadcaster, viewers string) (core.YouTubeSetupStatus, string) {
	broadcast, broadcaster = strings.TrimSpace(broadcast), strings.TrimSpace(broadcaster)
	status := core.YouTubeSetupStatus{}
	switch {
	case channelID.MatchString(broadcast):
		status.ChannelID = broadcast
	case broadcast != "":
		status.VideoID = parseBroadcast(broadcast)
	case channelID.MatchString(broadcaster):
		status.ChannelID = broadcaster
	}
	fail := func(code, message, fix string) (core.YouTubeSetupStatus, string) {
		status.Code, status.Message, status.Fix = code, message, fix
		return status, ""
	}
	if status.VideoID == "" && status.ChannelID == "" {
		return fail("invalid_broadcast", "Enter a YouTube channel ID, livestream link, or video ID.", "Copy the channel ID beginning with UC, or copy the broadcast's watch link.")
	}
	client, err := New(key)
	if err != nil {
		return fail("missing_api_key", "A YouTube Data API key is required.", "Enable YouTube Data API v3 in Google Cloud then enter the restricted key here, use a saved secret, or set YOUTUBE_API_KEY for bothouse.")
	}
	if status.ChannelID == "" {
		return client.checkBroadcast(ctx, status, viewers)
	}
	var channel struct {
		Items []struct {
			Snippet struct {
				Title string `json:"title"`
			} `json:"snippet"`
		} `json:"items"`
	}
	if err := client.getOnce(ctx, "/channels", url.Values{
		"id": {status.ChannelID}, "part": {"snippet"}, "fields": {"items(snippet(title))"},
	}, &channel); err != nil {
		return youtubeCheckFailure(status, err)
	}
	if len(channel.Items) == 0 {
		return fail("channel_not_found", "YouTube could not find that broadcaster channel.", "Enter the channel ID beginning with UC.")
	}
	status.Channel = channel.Items[0].Snippet.Title
	status.Code, status.Message = "waiting_for_stream", "Channel found. Bothouse will look for its active public livestream when it starts."
	return client.checkViewers(ctx, status, viewers)
}

func (client *Client) checkBroadcast(ctx context.Context, status core.YouTubeSetupStatus, viewers string) (core.YouTubeSetupStatus, string) {
	fail := func(code, message, fix string) (core.YouTubeSetupStatus, string) {
		status.Code, status.Message, status.Fix = code, message, fix
		return status, ""
	}
	video, err := client.broadcast(ctx, status.VideoID, false)
	if errors.Is(err, errVideoUnavailable) {
		return fail("video_unavailable", "YouTube could not find a video visible to this API key.", "Check the link and the broadcast visibility in YouTube Studio.")
	}
	if err != nil {
		return youtubeCheckFailure(status, err)
	}
	status.Title, status.Channel = video.Snippet.Title, video.Snippet.ChannelTitle
	switch {
	case video.LiveStreamingDetails.ActualEndTime != "":
		return fail("stream_ended", "This broadcast has ended.", "Use the link for your current or next broadcast.")
	case video.Snippet.LiveBroadcastContent == "upcoming":
		status.Code, status.Message = "waiting_for_stream", "Scheduled broadcast found. Chat will connect when the broadcast goes live."
	case video.LiveStreamingDetails.ActiveLiveChatID == "":
		if video.Snippet.LiveBroadcastContent != "live" {
			return fail("not_a_livestream", "This video is neither live nor scheduled.", "Copy the link for a current or upcoming livestream.")
		}
		return fail("chat_unavailable", "No active public live chat is visible for this broadcast.", "Check that Live chat is enabled and publicly readable in YouTube Studio.")
	default:
		var page chatPage
		err := client.getOnce(ctx, "/liveChat/messages", url.Values{
			"liveChatId": {video.LiveStreamingDetails.ActiveLiveChatID}, "part": {"snippet"},
			"fields": {"offlineAt,nextPageToken"},
		}, &page)
		if err != nil {
			return youtubeCheckFailure(status, err)
		}
		if page.OfflineAt != "" {
			return fail("stream_ended", "This broadcast has ended.", "Use the link for your current or next broadcast.")
		}
		if page.NextPageToken == "" {
			return fail("chat_unavailable", "YouTube did not return an active chat page.", "Check the broadcast's Live chat settings and try again.")
		}
		status.Code, status.Message = "ready", "YouTube Live chat is readable."
	}

	return client.checkViewers(ctx, status, viewers)
}

func (client *Client) checkViewers(ctx context.Context, status core.YouTubeSetupStatus, viewers string) (core.YouTubeSetupStatus, string) {
	if viewers == "all" {
		return status, viewers
	}
	var allowed []string
	seen := make(map[string]bool)
	for _, viewer := range strings.Split(viewers, ",") {
		id := strings.TrimSpace(viewer)
		if strings.HasPrefix(id, "@") && len(id) > 1 {
			var channels struct {
				Items []struct {
					ID string `json:"id"`
				} `json:"items"`
			}
			err := client.getOnce(ctx, "/channels", url.Values{
				"forHandle": {id}, "part": {"id"}, "fields": {"items(id)"},
			}, &channels)
			if err != nil {
				return youtubeCheckFailure(status, err)
			}
			if len(channels.Items) == 0 {
				status.Code, status.Message, status.Fix = "viewer_not_found", "YouTube could not find a viewer by that handle.", "Check the handle or enter the viewer's channel ID."
				return status, ""
			}
			id = channels.Items[0].ID
		}
		if !channelID.MatchString(id) {
			status.Code, status.Message, status.Fix = "invalid_viewer", "Enter at least one trusted YouTube @handle or channel ID.", "Separate multiple viewers with commas, or enter all to accept any viewer."
			return status, ""
		}
		if !seen[id] {
			seen[id] = true
			allowed = append(allowed, id)
		}
	}
	return status, strings.Join(allowed, ",")
}

func youtubeCheckFailure(status core.YouTubeSetupStatus, err error) (core.YouTubeSetupStatus, string) {
	status.Code = "youtube_unreachable"
	status.Message = "Could not complete the YouTube connection check."
	status.Fix = "Check your network and retry."
	var apiErr *apiError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.reason == "quotaExceeded" || apiErr.reason == "dailyLimitExceeded":
			status.Code, status.Message, status.Fix = "quota_exceeded", "The YouTube API quota is exhausted.", "Check the project's YouTube Data API quota in Google Cloud."
		case apiErr.reason == "liveChatEnded":
			status.Code, status.Message, status.Fix = "stream_ended", "This broadcast has ended.", "Use the link for your current or next broadcast."
		case apiErr.reason == "liveChatDisabled" || apiErr.reason == "liveChatNotFound" || apiErr.reason == "forbidden":
			status.Code, status.Message, status.Fix = "chat_unavailable", "This live chat is disabled, missing, or restricted.", "Check Live chat and visibility in YouTube Studio."
		case apiErr.status == 429 || apiErr.reason == "rateLimitExceeded" || apiErr.reason == "userRateLimitExceeded":
			status.Code, status.Message, status.Fix = "rate_limited", "YouTube is limiting API requests.", "Wait before running the connection check again."
		case apiErr.status == 400 || apiErr.status == 401 || apiErr.status == 403:
			status.Code, status.Message, status.Fix = "api_key_rejected", "Google rejected the YouTube API request.", "Verify that the key is valid and YouTube Data API v3 is enabled and allowed in its restrictions."
		}
	}
	return status, ""
}

const upcomingCheckInterval = time.Minute
