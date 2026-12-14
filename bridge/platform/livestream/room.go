package livestream

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Room queues admitted livestream messages for a single project session.
type Room struct {
	source    Source
	options   Options
	busy      func(string) bool
	lifecycle core.PlatformLifecycleHandler

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

var (
	_ core.Platform                 = (*Room)(nil)
	_ core.QueuedRoomPlatform       = (*Room)(nil)
	_ core.AsyncRecoverablePlatform = (*Room)(nil)
)

func NewRoom(src Source, o Options) *Room {
	return &Room{source: src, options: o}
}

func (r *Room) Name() string { return r.source.Name() }

func (r *Room) SetRoomSessionBusy(busy func(string) bool) { r.busy = busy }

func (r *Room) SetLifecycleHandler(handler core.PlatformLifecycleHandler) { r.lifecycle = handler }

func (r *Room) Start(handler core.MessageHandler) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel != nil {
		return fmt.Errorf("%s already started", r.Name())
	}
	queue, err := NewQueue(r.options.Queue)
	if err != nil {
		return fmt.Errorf("%s chat queue: %w", r.Name(), err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	done := make(chan struct{})
	r.done = done
	go func() {
		defer close(done)
		defer cancel()
		inputDone := make(chan struct{})
		var dispatch sync.WaitGroup
		dispatch.Go(func() { r.dispatch(ctx, queue, handler, inputDone) })
		err := r.runSource(ctx, queue)
		if err != nil && r.options.Reconnect {
			// A channel that cannot reconnect drops its queue.
			r.unavailable(ctx, err)
			cancel()
		}
		close(inputDone)
		dispatch.Wait()
		r.unavailable(ctx, err)
	}()
	return nil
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

// Role replies reach the pet via the role event stream and desktop pet relay.
func (*Room) Reply(context.Context, any, string) error { return nil }
func (*Room) Send(context.Context, any, string) error  { return nil }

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

func (r *Room) dispatch(ctx context.Context, queue *Queue, handler core.MessageHandler, inputDone <-chan struct{}) {
	name, room := r.Name(), r.source.Room()
	sessionKey := name + ":" + room
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-inputDone:
			// Keep draining the queue when a broadcast ends.
			inputDone = nil
		case <-tick.C:
		}
		if ctx.Err() != nil {
			return
		}
		if r.busy != nil && r.busy(sessionKey) {
			if inputDone == nil && queue.empty() {
				return
			}
			continue
		}
		entry, ok := queue.Pop()
		if !ok {
			if inputDone == nil {
				return
			}
			continue
		}
		msg := &core.Message{
			Platform: name, ChannelID: room, SessionKey: sessionKey,
			MessageID: entry.ID, UserID: entry.ViewerID, UserName: entry.ViewerName, Content: entry.Text,
			GroupChat: true, Mentioned: true, Guest: true,
		}
		if entry.Count > 1 {
			msg.ExtraContent = fmt.Sprintf("The viewer sent this message %d times.", entry.Count)
		}
		handler(r, msg)
	}
}
