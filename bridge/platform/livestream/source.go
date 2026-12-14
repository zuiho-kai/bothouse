package livestream

import (
	"context"
	"time"
)

// Source translates a platform's live events into messages for one room.
type Source interface {
	Name() string
	Room() string

	// Run blocks until the context is canceled or the connection ends. Call
	// ready once the connection can receive messages, before emitting any.
	// Finish all callback calls before returning. A nil error means the stream
	// ended normally.
	// Return Permanent for configuration or authorization errors and RetryAfter
	// to request a minimum delay before reconnecting after a transient failure.
	Run(ctx context.Context, ready func(), emit func(Message)) error
}

type permanentError struct{ error }

func (e permanentError) Unwrap() error { return e.error }

// Permanent marks an error that reconnecting cannot resolve.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

type retryError struct {
	error
	delay time.Duration
}

func (e retryError) Unwrap() error { return e.error }

// RetryAfter specifies a minimum delay for reconnecting after err.
func RetryAfter(err error, delay time.Duration) error {
	if err == nil {
		return nil
	}
	return retryError{error: err, delay: delay}
}
