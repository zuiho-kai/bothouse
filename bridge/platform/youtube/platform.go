package youtube

import (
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
	if videoID != "" {
		return livestream.NewRoom(&source{client: c, videoID: videoID}, opts)
	}
	return livestream.NewFollowingRoom("youtube", c.followChannel(broadcaster), opts)
}
