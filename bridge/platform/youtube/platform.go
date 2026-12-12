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
	if videoID == "" {
		return nil, fmt.Errorf("youtube requires a video_id")
	}
	room, err := livestream.ParseOptions("youtube", opts, channelID.MatchString)
	if err != nil {
		return nil, err
	}
	apiKey, _ := opts["api_key"].(string)
	if strings.TrimSpace(apiKey) == "" {
		apiKey = os.Getenv("YOUTUBE_API_KEY")
	}
	client, err := New(apiKey)
	if err != nil {
		return nil, err
	}
	return livestream.NewRoom(&source{client: client, videoID: videoID}, room), nil
}
