package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// The timer and cron adapter tests run with synctest's virtual time. The
// native-clock suite in next/test exercises the actual scheduler separately.
func newTestNextClock(t *testing.T) *NextClock {
	t.Helper()
	c := NewNextClock(&testClockRuntime{pending: map[string]int64{}})
	t.Cleanup(c.Close)
	return c
}

type testClockRuntime struct {
	pending map[string]int64
}

func (rt *testClockRuntime) Call(r NextRequest) (NextReply, error) {
	var req struct {
		Action, Key string
		At          int64
		Restore     map[string]int64
	}
	if err := json.Unmarshal([]byte(r.Text), &req); err != nil {
		return NextReply{}, err
	}
	var result clockReply
	if req.Restore != nil {
		rt.pending = req.Restore
	}
	switch req.Action {
	case "set":
		rt.pending[req.Key] = req.At
	case "remove":
		delete(rt.pending, req.Key)
	case "next":
		if at, ok := rt.pending[req.Key]; ok {
			result.At = &at
		}
	case "tick":
		result.Due = []string{}
		for key, at := range rt.pending {
			if at <= time.Now().UnixMilli() {
				result.Due = append(result.Due, key)
				delete(rt.pending, key)
			}
		}
	case "close":
		clear(rt.pending)
	}
	for _, at := range rt.pending {
		if result.Wake == nil || *result.Wake > at {
			result.Wake = &at
		}
	}
	rows, err := json.Marshal(result)
	return NextReply{OK: true, Rows: rows}, err
}

func TestNextClockOneTimerAndConcurrentRegistration(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestNextClock(t)
		start := time.Now()
		first := start.Add(time.Second + time.Nanosecond)
		const n = 55
		var calls [n]atomic.Int32
		var group sync.WaitGroup
		for i := range n {
			group.Go(func() {
				key := fmt.Sprint(i)
				if err := c.Set(key, start.Add(time.Minute), nil, func(time.Time) { t.Error("stale registration") }); err != nil {
					t.Error(err)
				}
				if err := c.Set(key, first, nil, func(at time.Time) {
					if !at.Equal(first) || time.Now().Before(at) {
						t.Error("early or wrong deadline")
					}
					calls[i].Add(1)
				}); err != nil {
					t.Error(err)
				}
				if i%2 == 0 && (!c.Remove(key) || c.Remove(key)) {
					t.Error("wrong cancellation result")
				}
			})
		}
		group.Wait()
		timer := c.timer
		if timer == nil || !c.Next("1").Equal(first) || !c.Next("0").IsZero() {
			t.Fatal("missing or stale registration")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		if calls[1].Load() != 0 {
			t.Fatal("sub-millisecond deadline fired early")
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		for range 5 {
			group.Go(c.tick)
		}
		group.Wait()
		synctest.Wait()
		for i := range n {
			if calls[i].Load() != int32(i%2) {
				t.Fatalf("key %d fired %d times", i, calls[i].Load())
			}
		}
		if c.timer != timer || len(c.entries) != 0 {
			t.Fatal("timer replaced or callbacks retained")
		}
	})
}

func TestNextClockRecurrenceAndReentry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestNextClock(t)
		start := time.Now()
		old := start.Add(-time.Hour)
		var count atomic.Int32
		err := c.Set("repeat", old, func(at time.Time) time.Time {
			_ = c.Next("other")
			return at.Add(time.Minute)
		}, func(at time.Time) {
			if count.Add(1) == 1 {
				if !at.Equal(old) || !c.Next("repeat").Equal(start.Add(time.Minute)) {
					t.Error("missed intervals replayed or scheduled time lost")
				}
			} else if !c.Remove("repeat") {
				t.Error("cannot cancel from callback")
			}
		})
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(3 * time.Minute)
		synctest.Wait()
		if count.Load() != 2 {
			t.Fatal("overdue callbacks", count.Load())
		}
	})
}

func TestNextClockCloseDuringRearm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestNextClock(t)
		busy, release := make(chan struct{}), make(chan struct{})
		run := func(time.Time) { t.Error("closed callback fired") }
		if err := c.Set("pending", time.Now(), func(at time.Time) time.Time {
			close(busy)
			<-release
			return at.Add(time.Second)
		}, run); err != nil {
			t.Fatal(err)
		}
		<-busy
		c.Close()
		close(release)
		c.Close()
		time.Sleep(time.Minute)
		synctest.Wait()
		if c.Set("after", time.Now(), nil, run) == nil || c.Remove("pending") || len(c.entries) != 0 {
			t.Fatal("closed clock rearmed")
		}
	})
}

// Suppress a due decision once, then lose the result of a successful tick.
// The bridge must never choose a callback from local deadlines alone.
type faultClockRuntime struct {
	testClockRuntime
	ticks atomic.Int32
}

func (r *faultClockRuntime) Call(req NextRequest) (NextReply, error) {
	if req.Op != "clock" || strings.Contains(req.Text, "private") {
		return NextReply{}, errors.New("unexpected payload")
	}
	if strings.Contains(req.Text, `"action":"tick"`) {
		switch r.ticks.Add(1) {
		case 1:
			return NextReply{OK: true, Rows: json.RawMessage(fmt.Sprintf(`{"wake":%d,"due":[]}`, time.Now().Add(time.Second).UnixMilli()))}, nil
		case 2:
			_, _ = r.testClockRuntime.Call(req)
			return NextReply{}, errors.New("lost tick")
		}
	}
	return r.testClockRuntime.Call(req)
}

func TestNextClockRequiresNextDecisionAndRecoversFailedTick(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := &faultClockRuntime{testClockRuntime: testClockRuntime{pending: map[string]int64{}}}
		c := NewNextClock(rt)
		defer c.Close()
		var calls atomic.Int32
		if err := c.Set("private", time.Now(), nil, func(time.Time) { calls.Add(1) }); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1500 * time.Millisecond)
		synctest.Wait()
		if calls.Load() != 0 || rt.ticks.Load() != 2 {
			t.Fatal("bridge acted without a decision")
		}
		time.Sleep(3 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 || rt.ticks.Load() != 3 {
			t.Fatalf("calls=%d ticks=%d", calls.Load(), rt.ticks.Load())
		}
	})
}

// The initial alarm was already consumed when its handler decided to defer
// delivery. A failed replacement must not leave the durable timer unarmed.
type failedPendingClock struct {
	NextRuntime
}

func (rt failedPendingClock) Call(req NextRequest) (NextReply, error) {
	if strings.Contains(req.Text, `"action":"set"`) {
		return NextReply{}, errors.New("temporary clock failure")
	}
	return rt.NextRuntime.Call(req)
}

func TestNextClockRestoresPendingOneShot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newTestNextClock(t)
		c.runtime = failedPendingClock{c.runtime}
		at := time.Now().Add(2 * time.Second)
		var calls atomic.Int32
		run := func(due time.Time) {
			if !due.Equal(at) || time.Now().Before(at) {
				t.Error("wrong deferred deadline")
			}
			calls.Add(1)
		}
		if err := c.Set("new", at, nil, run); err == nil {
			t.Fatal("failed new registration accepted")
		}
		if err := c.SetPending("pending", at, run); err != nil {
			t.Errorf("deferred registration lost: %v", err)
		}
		time.Sleep(4 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 || c.Remove("pending") {
			t.Fatalf("expected one deferred delivery, got %d", calls.Load())
		}
		if err := c.SetPending("cancel", time.Now(), run); err != nil || !c.Remove("cancel") {
			t.Fatal("failed to cancel during recovery")
		}
		c.Close()
		if c.SetPending("closed", time.Now(), run) == nil {
			t.Fatal("closed clock accepted pending timer")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if calls.Load() != 1 {
			t.Fatal("cancelled pending timer fired")
		}
	})
}
