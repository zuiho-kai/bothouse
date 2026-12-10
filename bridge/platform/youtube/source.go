package youtube

import (
	"context"
	"errors"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

type source struct {
	client  *Client
	videoID string
}

func (*source) Name() string { return "youtube" }

func (s *source) Room() string { return s.videoID }

func (s *source) Run(ctx context.Context, ready func(), emit func(livestream.Message)) error {
	err := s.client.poll(ctx, s.videoID, ready, emit)
	var apiErr *apiError
	// Poll retries transient HTTP failures at the current page token.
	if errors.Is(err, ErrNoActiveChat) || errors.As(err, &apiErr) {
		return livestream.Permanent(err)
	}
	return err
}
