package livestream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/livestage"
)

type Broadcast func(context.Context, PublicReply) error

type Room struct {
	source    Source
	options   Options
	busy      func(string) bool
	lifecycle core.PlatformLifecycleHandler

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func NewRoom(src Source, o Options) *Room {
	return &Room{source: src, options: o}
}

func (r *Room) Name() string { return r.source.Name() }

func (r *Room) SetRoomSessionBusy(busy func(string) bool) { r.busy = busy }

func (r *Room) SetLifecycleHandler(handler core.PlatformLifecycleHandler) { r.lifecycle = handler }

func (*Room) Reply(context.Context, any, string) error { return nil }
func (*Room) Send(context.Context, any, string) error  { return nil }

func (r *Room) Start(_ core.MessageHandler) error {
	_, err := r.start(context.Background(), r.options.Broadcast)
	return err
}

func (r *Room) Run(ctx context.Context, broadcast Broadcast) error {
	result, err := r.start(ctx, broadcast)
	if err != nil {
		return err
	}
	defer r.Stop()
	return <-result
}

func (r *Room) start(parent context.Context, broadcast Broadcast) (<-chan error, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.options.Model.validate(); err != nil {
		return nil, err
	}
	if broadcast == nil {
		return nil, errors.New("livestream: public broadcast required")
	}
	if r.cancel != nil {
		return nil, fmt.Errorf("%s already started", r.Name())
	}
	queue, err := NewQueue(r.options.Queue)
	if err != nil {
		return nil, fmt.Errorf("%s chat queue: %w", r.Name(), err)
	}
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	done := make(chan struct{})
	r.done = done
	result := make(chan error, 1)
	go func() {
		defer close(done)
		defer cancel()
		result <- r.run(ctx, queue, broadcast)
	}()
	return result, nil
}

func (r *Room) run(ctx context.Context, queue *Queue, broadcast Broadcast) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	inputDone := make(chan struct{})
	outputDone := make(chan error, 1)
	go func() {
		err := r.dispatch(ctx, queue, broadcast, inputDone)
		if err != nil {
			cancel()
		}
		outputDone <- err
	}()
	err := r.runSource(ctx, queue)
	if err != nil && r.options.Reconnect {
		r.unavailable(ctx, err)
		cancel()
	}
	close(inputDone)
	if outputErr := <-outputDone; outputErr != nil {
		return outputErr
	}
	r.unavailable(ctx, err)
	return err
}

func (r *Room) Stop() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		r.cancel()
		<-r.done
		r.cancel = nil
		r.done = nil
	}
	return nil
}

func (r *Room) runSource(ctx context.Context, queue *Queue) error {
	const initialBackoff = 5 * time.Second
	backoff := initialBackoff
	for ctx.Err() == nil {
		err := r.source.Run(ctx, func() {
			backoff = initialBackoff
			if r.lifecycle != nil {
				r.lifecycle.OnPlatformReady(r)
			}
		}, func(msg Message) {
			if _, allowed := r.options.Viewers[msg.ViewerID]; allowed || r.options.AllowAll {
				queue.Push(msg)
			}
		})
		var permanent permanentError
		if ctx.Err() != nil || err == nil || !r.options.Reconnect || errors.As(err, &permanent) {
			return err
		}
		r.unavailable(ctx, err)
		delay := backoff
		var retry retryError
		if errors.As(err, &retry) {
			delay = max(delay, retry.delay)
		}
		slog.Warn("livestream reconnecting", "platform", r.Name(), "room", r.source.Room(), "delay", delay)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		backoff = min(2*backoff, time.Minute)
	}
	return ctx.Err()
}

func (r *Room) unavailable(ctx context.Context, err error) {
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("livestream source unavailable", "platform", r.Name(), "room", r.source.Room(), "error", err)
	}
	if r.lifecycle != nil {
		r.lifecycle.OnPlatformUnavailable(r, err)
	}
}

func (r *Room) dispatch(ctx context.Context, queue *Queue, broadcast Broadcast, inputDone <-chan struct{}) error {
	sessionKey := r.Name() + ":" + r.source.Room()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-inputDone:
			// Keep draining the queue when a broadcast ends.
			inputDone = nil
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return nil
		}
		if r.busy != nil && r.busy(sessionKey) {
			if inputDone == nil && queue.empty() {
				return nil
			}
			continue
		}
		entry, ok := queue.Pop()
		if !ok {
			if inputDone == nil {
				return nil
			}
			continue
		}
		turn, topic, finish := livestage.Turn(ctx, r.options.Model.Topic)
		err := broadcastTurn(turn, r.options.Model, topic, entry, broadcast)
		interrupted := turn.Err() != nil
		finish()
		if err != nil && !interrupted {
			if errors.Is(err, errPublicToolCall) {
				slog.Warn("livestream skipped a non-public turn", "platform", r.Name(), "error", err)
				continue
			}
			r.unavailable(ctx, err)
			return err
		}
	}
}

func broadcastTurn(ctx context.Context, model LocalModel, topic string, entry Entry, broadcast Broadcast) error {
	if topic != model.Topic {
		model.Topic = topic
		if err := model.validate(); err != nil {
			return err
		}
	}
	reply, err := model.answer(ctx, entry)
	if err != nil || ctx.Err() != nil {
		return err
	}
	if err := broadcast(ctx, reply); err != nil {
		return fmt.Errorf("livestream public broadcast: %w", err)
	}
	return nil
}
