package youtube

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

var channelID = regexp.MustCompile(`^UC[A-Za-z0-9_-]{22}$`)

func init() {
	core.RegisterPlatform("youtube", newPlatform)
	core.RegisterYouTubeSetupCheck(checkSetup)
}

func newPlatform(opts map[string]any) (core.Platform, error) {
	videoID, _ := opts["video_id"].(string)
	videoID = strings.TrimSpace(videoID)
	broadcaster, _ := opts["channel_id"].(string)
	broadcaster = strings.TrimSpace(broadcaster)
	if videoID == "" && !channelID.MatchString(broadcaster) {
		return nil, fmt.Errorf("youtube requires a video_id or a broadcaster channel_id starting with UC")
	}
	room, err := livestream.ParseOptions("youtube", opts, channelID.MatchString)
	if err != nil {
		return nil, err
	}
	room.Broadcast, _ = opts["cc_livestream_broadcast"].(livestream.Broadcast)
	apiKey, _ := opts["api_key"].(string)
	if strings.TrimSpace(apiKey) == "" {
		apiKey = os.Getenv("YOUTUBE_API_KEY")
	}
	client, err := New(apiKey)
	if err != nil {
		return nil, err
	}
	return client.room(videoID, broadcaster, room), nil
}

func (c *Client) room(videoID, broadcaster string, opts livestream.Options) *livestream.Room {
	opts.ConnectionProblem = youtubeProblem
	client := *c
	var room *livestream.Room
	if videoID != "" {
		opts.ProfileKind, opts.ProfileID = "youtube_video", videoID
		room = livestream.NewRoom(&source{client: &client, videoID: videoID}, opts)
	} else {
		opts.ProfileKind, opts.ProfileID = "youtube_channel", broadcaster
		room = livestream.NewFollowingRoom("youtube", client.followChannel(broadcaster), opts)
	}
	client.retry = room.ReportPollRetry
	return room
}

func youtubeProblem(err error) string {
	if errors.Is(err, ErrNoActiveChat) {
		return "noChat"
	}
	var failure *apiError
	if errors.As(err, &failure) {
		switch failure.reason {
		case "quotaExceeded", "dailyLimitExceeded":
			return "quota"
		case "rateLimitExceeded", "userRateLimitExceeded":
			return "rateLimited"
		case "liveChatDisabled", "liveChatNotFound", "liveChatEnded":
			return "noChat"
		}
		switch failure.status {
		case 429:
			return "rateLimited"
		case 400, 401, 403:
			return "authorization"
		case 404:
			return "noChat"
		}
		return "service"
	}
	return "network"
}
