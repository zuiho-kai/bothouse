package core

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// NextClock owns one wake-up timer for the entire bridge. Next selects the
// due registrations. Calendar parsing and task callbacks stay in the bridge.
type NextClock struct {
	mu            sync.Mutex
	runtime       NextRuntime
	name          string
	timer         *time.Timer
	entries       map[string]*nextClockEntry
	dirty, closed bool
	handoverPath  string
	deferred      map[string]int64
}

type nextClockEntry struct {
	at     time.Time
	next   func(time.Time) time.Time
	run    func(time.Time)
	firing bool
}

type clockReply struct {
	Wake *int64
	At   *int64
	Due  []string
}

func NewNextClock(runtime NextRuntime) *NextClock {
	return &NextClock{runtime: runtime, name: rand.Text(), entries: make(map[string]*nextClockEntry)}
}

// The installer pauses only the outgoing clock. An abandoned switch expires
// even if the installer dies. The successor restores the original deadlines
// for recurring jobs. Persisted one-shot timers already restore themselves.
type clockHandover struct {
	PID      int
	Until    int64
	Deferred map[string]int64
}

func (c *NextClock) handover() clockHandover {
	if c.handoverPath != "" {
		var h clockHandover
		b, err := os.ReadFile(c.handoverPath)
		if err == nil && json.Unmarshal(b, &h) == nil && h.Until > time.Now().Unix() {
			return h
		}
	}
	return clockHandover{}
}

// EnableMacHandover runs after the bundle probe and before registration.
func (c *NextClock) EnableMacHandover(dataDir string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.handoverPath = filepath.Join(dataDir, "run", "next-clock-hold")
	if h := c.handover(); h.PID != os.Getpid() {
		c.deferred = h.Deferred
	}
}

// A registration key may include a project or a channel. Neither is needed
// by the scheduler to choose a deadline.
func clockKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:16])
}

func clockMillis(at time.Time) int64 {
	// Never release a sub-millisecond deadline early.
	return at.Add(time.Millisecond - time.Nanosecond).UnixMilli()
}

// The previous operation might have failed after changing the schedule.
// Restore only unclaimed registrations before asking Next for another decision.
func (c *NextClock) update(action, key string, at time.Time) (clockReply, error) {
	req := map[string]any{"action": action, "name": c.name, "key": key}
	if action == "set" {
		req["at"] = clockMillis(at)
	}
	if c.dirty && !c.closed {
		pending := make(map[string]int64, len(c.entries))
		for id, e := range c.entries {
			if !e.firing {
				pending[id] = clockMillis(e.at)
			}
		}
		req["restore"] = pending
	}
	text, err := json.Marshal(req)
	if err != nil {
		return clockReply{}, err
	}
	out, err := c.runtime.Call(NextRequest{Op: "clock", Text: string(text)})
	var reply clockReply
	if err == nil && (!out.OK || json.Unmarshal(out.Rows, &reply) != nil ||
		(action == "set" && reply.Wake == nil) || (action == "tick" && reply.Due == nil)) {
		err = errNextUnavailable
	}
	c.dirty = err != nil
	if c.closed {
		return reply, err
	}
	switch {
	case c.dirty && len(c.entries) > 0:
		c.arm(time.Second)
	case !c.dirty && reply.Wake != nil:
		c.arm(time.Until(time.UnixMilli(*reply.Wake)))
	case c.timer != nil:
		c.timer.Stop()
	}
	return reply, err
}

func (c *NextClock) arm(delay time.Duration) {
	if c.timer == nil {
		c.timer = time.AfterFunc(delay, c.tick)
	} else {
		c.timer.Reset(delay)
	}
}

// Set replaces an existing registration only after Next accepts the change.
// A nil next means one-shot. Both calendar and task callbacks run unlocked.
func (c *NextClock) Set(key string, at time.Time, next func(time.Time) time.Time, run func(time.Time)) error {
	return c.set(key, at, next, run, false)
}

// SetPending re-arms a persisted one-shot after its original deadline was
// consumed. Its durable owner expects a retry even if this was the last key.
func (c *NextClock) SetPending(key string, at time.Time, run func(time.Time)) error {
	return c.set(key, at, nil, run, true)
}

func (c *NextClock) set(key string, at time.Time, next func(time.Time) time.Time, run func(time.Time), pending bool) error {
	if key == "" || at.IsZero() || run == nil {
		return errors.New("next: invalid clock registration")
	}
	id := clockKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.runtime == nil {
		return errNextUnavailable
	}
	if due, ok := c.deferred[id]; ok && next != nil {
		at = time.Unix(due, 0).In(at.Location())
		delete(c.deferred, id)
	}
	entry := &nextClockEntry{at: at, next: next, run: run}
	if pending {
		// update arms the same timer for recovery when entries is non-empty.
		c.entries[id] = entry
	}
	if _, err := c.update("set", id, at); err != nil {
		if !pending {
			return err
		}
		slog.Warn("next: pending deadline awaiting resync", "error", err)
	}
	c.entries[id] = entry
	return nil
}

// Remove revokes a pending registration even if the scheduler call fails.
func (c *NextClock) Remove(key string) bool {
	id := clockKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries[id] == nil {
		return false
	}
	delete(c.entries, id)
	if _, err := c.update("remove", id, time.Time{}); err != nil {
		slog.Warn("next: clock removal pending resync", "error", err)
	}
	return true
}

func (c *NextClock) Next(key string) time.Time {
	id := clockKey(key)
	c.mu.Lock()
	defer c.mu.Unlock()
	e := c.entries[id]
	if e == nil || e.firing {
		return time.Time{}
	}
	if reply, err := c.update("next", id, time.Time{}); err != nil {
		slog.Warn("next: using last registered deadline", "error", err)
	} else if reply.At == nil || *reply.At != clockMillis(e.at) {
		return time.Time{}
	}
	return e.at
}

func (c *NextClock) tick() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	if c.handover().PID == os.Getpid() {
		// Leave every deadline unclaimed so a cancelled switch can resume.
		c.arm(time.Second)
		c.mu.Unlock()
		return
	}
	reply, err := c.update("tick", "", time.Time{})
	if err != nil {
		c.mu.Unlock()
		slog.Warn("next: clock tick pending resync", "error", err)
		return
	}
	var ready []func()
	for _, id := range reply.Due {
		if e := c.entries[id]; e != nil && !e.firing {
			e.firing = true
			ready = append(ready, func() { c.dispatch(id, e) })
		}
	}
	c.mu.Unlock()
	for _, run := range ready {
		go run()
	}
}

func (c *NextClock) dispatch(id string, e *nextClockEntry) {
	at := e.at
	var next time.Time
	if e.next != nil {
		next = e.next(at)
		// Cron skips missed intervals after sleep instead of replaying them.
		if now := time.Now().In(at.Location()); next.After(at) && !next.After(now) {
			next = e.next(now)
			if !next.After(now) {
				next = time.Time{}
			}
		}
	}
	c.mu.Lock()
	if c.entries[id] != e { // cancelled, replaced or closed while computing the calendar
		c.mu.Unlock()
		return
	}
	if next.After(at) {
		e.at, e.firing = next, false
		if _, err := c.update("set", id, next); err != nil {
			slog.Warn("next: recurring deadline pending resync", "error", err)
		}
	} else {
		delete(c.entries, id)
	}
	c.mu.Unlock()
	e.run(at)
}

// Close disarms this clock only. The shared runtime belongs to the bridge.
func (c *NextClock) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}
	c.closed = true
	if c.timer != nil {
		c.timer.Stop()
	}
	clear(c.entries)
	if c.runtime != nil {
		if _, err := c.update("close", "", time.Time{}); err != nil {
			slog.Warn("next: closing clock", "error", err)
		}
	}
}
