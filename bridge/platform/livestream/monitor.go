package livestream

import (
	"context"
	"errors"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Filters returns editable settings, excluding viewer access and credentials.
func (cfg Config) Filters() *core.RoomFilters {
	rule := func(kind Kind) core.MessageRule {
		return core.MessageRule{
			Disabled: cfg.Disabled[kind],
			Priority: [...]string{"low", "normal", "high"}[cfg.priority(kind)],
			Cooldown: cfg.cooldown(kind).String(),
		}
	}
	return &core.RoomFilters{
		BlockedTerms:    append([]string{}, cfg.BlockedTerms...),
		DuplicateWindow: cfg.DuplicateWindow.String(),
		QueueCapacity:   cfg.Capacity,
		Chat:            rule(Chat), Paid: rule(PaidChat), Gift: rule(Gift),
	}
}

// ApplyLivestreamFilters updates the current and future broadcasts. The active
// reply has already left the queue and is allowed to finish.
func (r *Room) ApplyLivestreamFilters(f core.RoomFilters) {
	// The management handler validated the durations before saving.
	cfg := Config{Capacity: f.QueueCapacity, BlockedTerms: normalizedTerms(f.BlockedTerms)}
	cfg.DuplicateWindow, _ = time.ParseDuration(f.DuplicateWindow)
	cfg.ViewerCooldown, _ = time.ParseDuration(f.Chat.Cooldown)
	cfg.PaidCooldown, _ = time.ParseDuration(f.Paid.Cooldown)
	cfg.GiftCooldown, _ = time.ParseDuration(f.Gift.Cooldown)
	for k, rule := range [...]core.MessageRule{f.Chat, f.Paid, f.Gift} {
		cfg.Disabled[k], cfg.Priority[k] = rule.Disabled, rule.Priority
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.options.Queue = cfg
	r.status.Capacity = cfg.Capacity
	q := r.queue
	if q == nil {
		return
	}
	r.status.Dropped += q.applyFilters(cfg)
}

func (r *Room) LivestreamProfile() (string, string) {
	return r.options.ProfileKind, r.options.ProfileID
}

func (r *Room) LivestreamStatus() core.LivestreamStatus {
	// Polls can see a turn move between these reads. Never hold the room
	// lock while copying a queue or waiting for a producer.
	r.mu.Lock()
	s, q := r.status, r.queue
	r.mu.Unlock()
	if q != nil {
		s.Pending = q.snapshot()
	}
	return s
}

func (q *Queue) snapshot() []core.LivestreamEntry {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Match Pop's priority order without consuming entries.
	entries := make([]core.LivestreamEntry, 0, len(q.pending))
	for priority := 2; priority >= 0; priority-- {
		for _, item := range q.pending {
			if q.config.priority(item.entry.Kind) == priority {
				entries = append(entries, displayEntry(item.entry))
			}
		}
	}
	return entries
}

func displayEntry(e Entry) core.LivestreamEntry {
	return core.LivestreamEntry{Viewer: e.ViewerName, Text: e.Text, Kind: [...]string{"chat", "paid", "gift"}[e.Kind], Count: e.Count}
}

func (r *Room) resetStatus(queue *Queue, broadcast string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status = core.LivestreamStatus{Refreshes: r.status.Refreshes, State: "connecting", Capacity: queue.config.Capacity, Broadcast: broadcast}
	r.queue = queue
	r.ready = false
}

func (r *Room) connection(state, problem string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.State, r.status.Problem = state, problem
	r.ready = state == "connected"
}

func (r *Room) recordArrival(result EnqueueResult) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Received++
	r.status.LastEvent = time.Now().UnixMilli()
	switch result {
	case Queued:
	case Merged:
		r.status.Merged++
	default:
		// QueuedAfterEviction displaced one pending entry.
		r.status.Dropped++
	}
}

func (r *Room) finish(err error, interrupted bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.status.Current = nil
	if interrupted {
		return
	}
	if err != nil {
		r.status.Failed++
	} else {
		r.status.Replied++
	}
}

var errRefresh = errors.New("livestream refresh requested")

// A refresh replaces discovery or the entire source loop, including any
// backoff wait. The dispatcher stays on the parent context.
func (r *Room) runInput(ctx context.Context, run func(context.Context) error) error {
	for ctx.Err() == nil {
		input, cancel := context.WithCancelCause(ctx)
		r.mu.Lock()
		r.cancelInput = cancel
		r.mu.Unlock()

		err := run(input)
		r.mu.Lock()
		r.cancelInput = nil
		cancel(nil)
		r.mu.Unlock()
		if context.Cause(input) != errRefresh {
			return err
		}
	}
	return ctx.Err()
}

func (r *Room) RefreshLivestream() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil {
		return errors.New("Listener not started. Check public model and room settings, then restart Bothouse.")
	}
	select {
	case <-r.done:
		r.cancel, r.done = nil, nil
		if _, err := r.startLocked(context.Background(), r.options.Broadcast); err != nil {
			return err
		}
		r.status.Refreshes++
		return nil
	default:
	}
	if r.cancelInput == nil || r.status.Problem == "rateLimited" {
		return errors.New("Listener is finishing or waiting to retry. Try again later.")
	}
	r.status.Refreshes++
	r.cancelInput(errRefresh)
	r.cancelInput = nil
	r.ready = false
	r.status.State, r.status.Problem = "connecting", ""
	return nil
}

// ReportPollRetry reflects retries inside a source that keeps its chat cursor.
// Successful discovery alone does not mean the chat is ready.
func (r *Room) ReportPollRetry(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err != nil {
		r.status.Problem = r.problem(err)
		r.status.State = "connecting"
		return
	}
	r.status.Problem = ""
	if r.ready {
		r.status.State = "connected"
	}
}

// Adapters classify their own errors. Transport errors may contain private
// URLs or server responses, so only fixed reason codes reach the dashboard.
func (r *Room) problem(err error) string {
	if err == nil {
		return "ended"
	}
	if r.options.ConnectionProblem != nil {
		return r.options.ConnectionProblem(err)
	}
	return "network"
}
