package livestream

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/internal/livestage"
)

// StageActivity sends only a visual cue, never viewer text or model output.
type StageActivity func(context.Context, SayCue) error

type Broadcast func(context.Context, PublicReply) error

// Room queues admitted livestream messages for public replies.
type Room struct {
	name      string
	source    Source
	next      func(context.Context, string) (Source, error)
	options   Options
	busy      func(string) bool
	lifecycle core.PlatformLifecycleHandler

	stdinPreview bool

	// mu protects lifecycle and the status board. Queue operations take
	// their own lock and run outside mu.
	mu          sync.Mutex
	status      core.LivestreamStatus
	queue       *Queue
	ready       bool
	cancelInput context.CancelCauseFunc
	cancel      context.CancelFunc
	done        chan struct{}
}

func NewRoom(src Source, o Options) *Room {
	return &Room{name: src.Name(), source: src, options: o}
}

// NewFollowingRoom discovers successive broadcasts, passing the last completed room ID to next.
func NewFollowingRoom(name string, next func(context.Context, string) (Source, error), o Options) *Room {
	return &Room{name: name, next: next, options: o}
}

func (r *Room) Name() string { return r.name }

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
	return r.startLocked(parent, broadcast)
}

func (r *Room) startLocked(parent context.Context, broadcast Broadcast) (<-chan error, error) {
	if err := r.options.Model.validate(); err != nil {
		r.status.State, r.status.Problem = "disconnected", "model"
		return nil, err
	}
	if broadcast == nil {
		r.status.State, r.status.Problem = "disconnected", "stage"
		return nil, errors.New("livestream: public broadcast required")
	}
	if r.done != nil {
		return nil, fmt.Errorf("%s already started", r.Name())
	}
	queue, err := NewQueue(r.options.Queue)
	if err != nil {
		return nil, fmt.Errorf("%s chat queue: %w", r.Name(), err)
	}
	r.status = core.LivestreamStatus{Refreshes: r.status.Refreshes, State: "connecting", Capacity: queue.config.Capacity}
	ctx, cancel := context.WithCancel(parent)
	r.cancel = cancel
	done := make(chan struct{})
	r.done = done
	result := make(chan error, 1)
	go func() {
		defer close(done)
		defer cancel()
		err := r.run(ctx, queue, broadcast)
		r.mu.Lock()
		r.queue = nil
		r.status.State = "disconnected"
		if ctx.Err() == nil {
			r.status.Problem = r.problem(err)
		}
		r.mu.Unlock()
		result <- err
	}()
	return result, nil
}

func (r *Room) run(ctx context.Context, queue *Queue, broadcast Broadcast) error {
	if r.next == nil {
		return r.runBroadcast(ctx, r.source, queue, broadcast)
	}
	var previous string
	for ctx.Err() == nil {
		r.resetStatus(queue, "")
		var src Source
		err := r.runInput(ctx, func(attempt context.Context) error {
			var err error
			src, err = r.next(attempt, previous)
			return err
		})
		if err != nil {
			r.unavailable(ctx, previous, err)
			return err
		}
		if err := r.runBroadcast(ctx, src, queue, broadcast); err != nil {
			return err
		}
		previous = src.Room()
		queue = newQueue(queue.config)
	}
	return ctx.Err()
}

func (r *Room) runBroadcast(ctx context.Context, src Source, queue *Queue, broadcast Broadcast) error {
	r.resetStatus(queue, src.Room())
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	inputDone := make(chan struct{})
	outputDone := make(chan error, 1)
	go func() {
		err := r.dispatch(ctx, src.Room(), queue, broadcast, inputDone)
		if err != nil {
			cancel()
		}
		outputDone <- err
	}()
	err := r.runInput(ctx, func(input context.Context) error {
		return r.runSource(input, src, queue)
	})
	if err != nil && r.options.Reconnect {
		r.unavailable(ctx, src.Room(), err)
		cancel()
	}
	close(inputDone)
	if outputErr := <-outputDone; outputErr != nil {
		return outputErr
	}
	r.unavailable(ctx, src.Room(), err)
	return err
}

func (r *Room) Stop() error {
	r.mu.Lock()
	done := r.done
	if done == nil {
		r.mu.Unlock()
		return nil
	}
	// Keep done set to block Start and clear cancel to block Refresh.
	// Workers need mu to publish their final status before closing done.
	if r.cancel != nil {
		r.cancel()
		r.cancel = nil
	}
	r.mu.Unlock()

	<-done
	r.mu.Lock()
	if r.done == done {
		r.done = nil
		r.status.State, r.status.Problem = "disconnected", ""
	}
	r.mu.Unlock()
	return nil
}

func (r *Room) runSource(ctx context.Context, src Source, queue *Queue) error {
	const initialBackoff = 5 * time.Second
	backoff := initialBackoff
	for ctx.Err() == nil {
		err := src.Run(ctx, func() {
			r.connection("connected", "")
			backoff = initialBackoff
			if r.lifecycle != nil {
				r.lifecycle.OnPlatformReady(r)
			}
		}, func(msg Message) {
			result := Blocked
			if _, allowed := r.options.Viewers[msg.ViewerID]; allowed || r.options.AllowAll {
				result = queue.Push(msg)
			}
			r.recordArrival(result)
		})
		if ctx.Err() != nil {
			if context.Cause(ctx) == errRefresh && r.lifecycle != nil {
				r.lifecycle.OnPlatformUnavailable(r, nil)
			}
			return ctx.Err()
		}
		var permanent permanentError
		if err == nil || !r.options.Reconnect || errors.As(err, &permanent) {
			r.connection("disconnected", r.problem(err))
			return err
		}
		r.unavailable(ctx, src.Room(), err)
		r.connection("connecting", r.problem(err))
		delay := backoff
		var retry retryError
		if errors.As(err, &retry) {
			delay = max(delay, retry.delay)
		}
		slog.Warn("livestream reconnecting", "platform", r.Name(), "room", src.Room(), "delay", delay)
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

func (r *Room) unavailable(ctx context.Context, room string, err error) {
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("livestream source unavailable", "platform", r.Name(), "room", room, "error", err)
	}
	if r.lifecycle != nil {
		r.lifecycle.OnPlatformUnavailable(r, err)
	}
}

func (r *Room) dispatch(ctx context.Context, room string, queue *Queue, broadcast Broadcast, inputDone <-chan struct{}) error {
	sessionKey := r.Name() + ":" + room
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
		pets := r.publicTargets(entry.Text)
		if len(pets) == 0 {
			r.mu.Lock()
			r.status.Dropped++
			r.mu.Unlock()
			continue
		}
		current := displayEntry(entry)
		r.mu.Lock()
		r.status.Current = &current
		r.mu.Unlock()
		turn, topic, finish := livestage.Turn(ctx, r.options.Model.Topic)
		err := broadcastTurn(turn, r.options, topic, entry, pets, broadcast)
		interrupted := turn.Err() != nil
		finish()
		r.finish(err, interrupted)
		if err != nil && !interrupted {
			// A failed model request or stage cue affects only this turn.
			if !r.stdinPreview || errors.Is(err, errPublicToolCall) {
				slog.Warn("livestream skipped a failed reply", "platform", r.Name(), "error", err)
				continue
			}
			r.unavailable(ctx, room, err)
			return err
		}
	}
}

// publicTargets selects addressed public characters in mention order, or the room default.
func (r *Room) publicTargets(text string) []string {
	if len(r.options.PublicPets) == 0 {
		return []string{""}
	}
	var targets []string
	mentioned := false
	for _, word := range strings.Fields(text) {
		if !strings.HasPrefix(word, "@") {
			continue
		}
		mentioned = true
		id := strings.TrimRight(strings.TrimPrefix(word, "@"), ",:，：.!?。！？")
		if slices.Contains(r.options.PublicPets, id) && !slices.Contains(targets, id) {
			targets = append(targets, id)
		}
	}
	if !mentioned {
		return r.options.PublicPets[:1]
	}
	return targets
}

func broadcastTurn(ctx context.Context, options Options, topic string, entry Entry, pets []string, broadcast Broadcast) error {
	model := options.Model
	if topic != model.Topic {
		model.Topic = topic
		if err := model.validate(); err != nil {
			return err
		}
	}
	var previous PublicReply
	for _, pet := range pets {
		turn := ""
		if options.Activity != nil {
			id := rand.Text()
			if err := options.Activity(ctx, SayCue{Type: "thinking", Pet: pet, Turn: id}); err == nil {
				turn = id
			} else {
				slog.Debug("livestream animation unavailable", "error", err)
			}
		}
		reply, err := model.answer(ctx, entry, pet, previous)
		if err == nil {
			err = ctx.Err()
		}
		if err == nil {
			reply.Pet, reply.Turn = pet, turn
			if sendErr := broadcast(ctx, reply); sendErr != nil {
				err = fmt.Errorf("livestream public broadcast: %w", sendErr)
			}
		}
		if err != nil {
			if turn != "" {
				// A cancelled model request still needs to release its own pose.
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
				if releaseErr := options.Activity(cleanup, SayCue{Type: "cancel", Pet: pet, Turn: turn}); releaseErr != nil {
					slog.Debug("livestream animation release failed", "error", releaseErr)
				}
				cancel()
			}
			return err
		}
		previous = reply
	}
	return nil
}
