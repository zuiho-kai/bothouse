package youtube

import (
	"context"
	"errors"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

type source struct {
	client  *Client
	videoID string
	chatID  string // populated when discovery already resolved the active chat
}

func (*source) Name() string { return "youtube" }

func (s *source) Room() string { return s.videoID }

func (s *source) Run(ctx context.Context, ready func(), emit func(livestream.Message)) error {
	var err error
	var apiErr *apiError
	if s.chatID != "" {
		err = s.client.pollChat(ctx, s.chatID, ready, emit)
		// The chat can disappear between discovery and the first request.
		if errors.As(err, &apiErr) && (apiErr.reason == "liveChatNotFound" || apiErr.reason == "liveChatDisabled") {
			return nil
		}
	} else {
		err = s.client.poll(ctx, s.videoID, ready, emit)
	}
	// Poll retries transient HTTP failures at the current page token.
	if errors.Is(err, ErrNoActiveChat) || errors.As(err, &apiErr) {
		return livestream.Permanent(err)
	}
	return err
}
