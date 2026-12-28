package livestream

import (
	"context"
	"errors"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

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
	for _, priority := range []bool{true, false} {
		for _, item := range q.pending {
			if (item.entry.Kind != Chat) == priority {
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
		// QueuedAfterEviction displaced one ordinary entry.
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
