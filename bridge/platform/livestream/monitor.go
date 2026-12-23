package livestream

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Keep snapshot and source cancellation independent of Stop, which holds
// the room lifecycle lock while waiting for the source and dispatcher.
type monitor struct {
	sync.Mutex
	ready  bool
	status core.LivestreamStatus
	queue  *Queue
	cancel context.CancelCauseFunc
}

func (r *Room) LivestreamProfile() (string, string) {
	return r.options.ProfileKind, r.options.ProfileID
}

func (r *Room) LivestreamStatus() core.LivestreamStatus {
	m := &r.monitor
	m.Lock()
	defer m.Unlock()
	s := m.status
	if m.queue != nil {
		q := m.queue
		q.mu.Lock()
		defer q.mu.Unlock()
		// Same priority and FIFO order as Pop, without consuming the queue.
		for _, priority := range []bool{true, false} {
			for _, item := range q.pending {
				if (item.entry.Kind != Chat) == priority {
					s.Pending = append(s.Pending, displayEntry(item.entry))
				}
			}
		}
	}
	return s
}

func displayEntry(e Entry) core.LivestreamEntry {
	return core.LivestreamEntry{Viewer: e.ViewerName, Text: e.Text, Kind: [...]string{"chat", "paid", "gift"}[e.Kind], Count: e.Count}
}

func (m *monitor) reset(queue *Queue, broadcast string) {
	m.Lock()
	defer m.Unlock()
	m.status = core.LivestreamStatus{Refreshes: m.status.Refreshes, State: "connecting", Capacity: queue.config.Capacity, Broadcast: broadcast}
	m.queue = queue
	m.ready = false
}

func (m *monitor) connection(state, problem string) {
	m.Lock()
	defer m.Unlock()
	m.status.State, m.status.Problem = state, problem
	m.ready = state == "connected"
}

func (m *monitor) receive(q *Queue, msg Message, allowed bool) {
	m.Lock()
	defer m.Unlock()
	m.status.Received++
	m.status.LastEvent = time.Now().UnixMilli()
	if allowed {
		switch q.Push(msg) {
		case Queued:
			return
		case Merged:
			m.status.Merged++
			return
		}
	}
	// Includes the displaced ordinary entry on QueuedAfterEviction.
	m.status.Dropped++
}

func (m *monitor) pop(q *Queue) (Entry, bool) {
	m.Lock()
	defer m.Unlock()
	entry, ok := q.Pop()
	if ok {
		current := displayEntry(entry)
		m.status.Current = &current
	}
	return entry, ok
}

func (m *monitor) dropCurrent() {
	m.Lock()
	defer m.Unlock()
	m.status.Current = nil
	m.status.Dropped++
}

func (m *monitor) finish(err error, interrupted bool) {
	m.Lock()
	defer m.Unlock()
	m.status.Current = nil
	if !interrupted {
		if err != nil {
			m.status.Failed++
		} else {
			m.status.Replied++
		}
	}
}

var errRefresh = errors.New("livestream refresh requested")

// Only replace the input. A slow public reply and queued chat can continue.
func (m *monitor) attempt(ctx context.Context, run func(context.Context) error) error {
	ctx, cancel := context.WithCancelCause(ctx)
	m.Lock()
	m.cancel = cancel
	m.Unlock()
	err := run(ctx)
	m.Lock()
	m.cancel = nil
	cancel(nil)
	m.Unlock()
	if context.Cause(ctx) == errRefresh {
		return errRefresh
	}
	return err
}

func (r *Room) RefreshLivestream() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cancel == nil {
		return errors.New("Listener not started. Check public model and room settings, then restart Bothouse.")
	}
	select {
	case <-r.done:
		r.cancel = nil
		if _, err := r.startLocked(context.Background(), r.options.Broadcast); err != nil {
			return err
		}
		r.monitor.Lock()
		r.monitor.status.Refreshes++
		r.monitor.Unlock()
		return nil
	default:
	}
	m := &r.monitor
	m.Lock()
	defer m.Unlock()
	if m.cancel == nil || m.status.Problem == "rateLimited" {
		return errors.New("Listener is finishing or waiting to retry. Try again later.")
	}
	m.status.Refreshes++
	m.cancel(errRefresh)
	m.cancel = nil
	m.ready = false
	m.status.State, m.status.Problem = "connecting", ""
	return nil
}

// ReportPollRetry reflects retries inside a source that keeps its chat cursor.
// Successful discovery alone does not mean the chat is ready.
func (r *Room) ReportPollRetry(err error) {
	m := &r.monitor
	m.Lock()
	defer m.Unlock()
	if err != nil {
		m.status.Problem = r.problem(err)
		m.status.State = "connecting"
		return
	}
	m.status.Problem = ""
	if m.ready {
		m.status.State = "connected"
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
