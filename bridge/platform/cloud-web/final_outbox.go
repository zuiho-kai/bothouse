package cloudweb

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// finalOutbox keeps a turn's final answer until the gateway confirms it was stored (#2618).
//
// Before, deliverTurnResult → Reply/ReplyInPlace → wsTransport.Send failed while the DSH
// websocket was reconnecting and the answer was gone for good. Now a final answer is written to
// <cc_data_dir>/cloudweb-outbox/<project>-<platform>.json before it is sent, under a ref_id that
// never repeats across restarts (replyRefEpoch), and removed only when preview_ack brings the
// stored row id. A failed send, a lost ack or a restart leaves it on disk; it is sent again, in
// order and with the same ref_id, when the websocket (re)connects. The DSH gateway stores a reply
// frame with ref_id under clientKey reply:<member>:<ref_id> (#2484) and commits a preview once,
// so a resend posts nothing new and wakes no teammate twice.
//
// Only final answers go through here; previews, progress cards and interim posts keep their wire
// format. TASK_TEXT_DELIVERY (bothouse send --task) is separate and unchanged.
type finalOutbox struct {
	path       string
	send       func(context.Context, map[string]any) error
	waiter     previewWaiter
	ackTimeout time.Duration // also how long Reply waits for its frame to reach the wire

	mu        sync.Mutex
	records   []outboxRecord
	recorders map[string]func(string) // ref_id → RecordSentMessages callback (this process only)
	wired     map[string]chan struct{}
	wake      chan struct{}
}

type outboxRecord struct {
	RefID   string         `json:"ref_id"`
	Frame   map[string]any `json:"frame"`
	Created time.Time      `json:"created"`
}

func newFinalOutbox(dataDir, project, name string, send func(context.Context, map[string]any) error, waiter previewWaiter) *finalOutbox {
	file := sanitizeOutboxName(project) + "-" + sanitizeOutboxName(name) + ".json"
	return &finalOutbox{
		path:       filepath.Join(dataDir, "cloudweb-outbox", file),
		send:       send,
		waiter:     waiter,
		ackTimeout: taskCardAckTimeout, // same wait as the other ref_id acks (public_progress.go)
		recorders:  map[string]func(string){},
		wired:      map[string]chan struct{}{},
		wake:       make(chan struct{}, 1),
	}
}

func sanitizeOutboxName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "default"
	}
	return strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == ':' || r == 0 {
			return '_'
		}
		return r
	}, s)
}

// load reads what an earlier process left unconfirmed.
func (o *finalOutbox) load() {
	data, err := os.ReadFile(o.path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cloud_web: final reply outbox unreadable", "path", o.path, "error", err)
		}
		return
	}
	var recs []outboxRecord
	if err := json.Unmarshal(data, &recs); err != nil {
		slog.Warn("cloud_web: final reply outbox corrupt; leaving it in place", "path", o.path, "error", err)
		return
	}
	o.mu.Lock()
	o.records = append(recs, o.records...)
	n := len(o.records)
	o.mu.Unlock()
	if n > 0 {
		slog.Info("cloud_web: final replies waiting from before restart", "count", n, "path", o.path)
	}
}

func (o *finalOutbox) persistLocked() {
	if len(o.records) == 0 {
		if err := os.Remove(o.path); err != nil && !errors.Is(err, os.ErrNotExist) {
			slog.Warn("cloud_web: final reply outbox cleanup failed", "path", o.path, "error", err)
		}
		return
	}
	data, err := json.Marshal(o.records)
	if err == nil {
		if err = os.MkdirAll(filepath.Dir(o.path), 0o700); err == nil {
			err = core.AtomicWriteFile(o.path, data, 0o600)
		}
	}
	if err != nil {
		// Still kept in memory: a reconnect resends it, only a restart would lose it.
		slog.Error("cloud_web: final reply outbox write failed", "path", o.path, "error", err)
	}
}

// enqueue stores frame and hands it to the sender. It returns once the frame is on the wire, or
// once it is safely queued because the connection is down, so the caller never sends it a second
// way (a fallback Send would post it twice).
func (o *finalOutbox) enqueue(ctx context.Context, frame map[string]any, record func(string)) error {
	refID := fmt.Sprintf("reply-%d-%d", replyRefEpoch, replyRefSeq.Add(1))
	frame["ref_id"] = refID
	done := make(chan struct{})
	o.mu.Lock()
	o.records = append(o.records, outboxRecord{RefID: refID, Frame: frame, Created: time.Now()})
	if record != nil {
		o.recorders[refID] = record
	}
	o.wired[refID] = done
	o.persistLocked()
	o.mu.Unlock()
	o.kick()
	if ctx == nil {
		ctx = context.Background()
	}
	t := time.NewTimer(o.ackTimeout)
	defer t.Stop()
	select {
	case <-done:
	case <-ctx.Done():
	case <-t.C:
	}
	return nil
}

func (o *finalOutbox) kick() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *finalOutbox) pending() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.records)
}

// run is the single sender: one frame at a time, the next only after the last one's ack, so
// replies keep their order and a ref_id never has two ack waiters. What is left after a failure
// waits for the next kick: a new final answer or the websocket connecting again.
func (o *finalOutbox) run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			o.releaseWaiters()
			return
		case <-o.wake:
		}
		o.drain(ctx)
	}
}

// drain sends what is queued, stopping at the first frame that fails or is not confirmed.
func (o *finalOutbox) drain(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		o.mu.Lock()
		if len(o.records) == 0 {
			o.mu.Unlock()
			return
		}
		rec := o.records[0]
		o.mu.Unlock()

		frame := make(map[string]any, len(rec.Frame))
		for k, v := range rec.Frame {
			frame[k] = v // sendWire rewrites content for display; the stored frame stays as written
		}
		wait := o.waiter.expectPreviewAck(rec.RefID)
		if err := o.send(ctx, frame); err != nil {
			_, _ = wait(0)
			o.releaseWaiters() // nothing behind it goes out before it; their Reply calls return now, still queued
			slog.Warn("cloud_web: final reply not sent, kept for resend on reconnect", "ref_id", rec.RefID, "pending", o.pending(), "error", err)
			return
		}
		o.markWired(rec.RefID)
		id, err := wait(o.ackTimeout)
		if err != nil {
			o.releaseWaiters()
			slog.Warn("cloud_web: final reply not confirmed, kept for resend on reconnect", "ref_id", rec.RefID, "pending", o.pending(), "error", err)
			return
		}
		record := o.remove(rec.RefID)
		if id == "" {
			slog.Warn("cloud_web: gateway did not store final reply (room gone?), dropped", "ref_id", rec.RefID)
			continue
		}
		if record != nil {
			record(id)
		}
	}
}

func (o *finalOutbox) markWired(refID string) {
	o.mu.Lock()
	ch := o.wired[refID]
	delete(o.wired, refID)
	o.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// releaseWaiters lets every waiting Reply return: their frames stay queued on disk.
func (o *finalOutbox) releaseWaiters() {
	o.mu.Lock()
	chs := o.wired
	o.wired = map[string]chan struct{}{}
	o.mu.Unlock()
	for _, ch := range chs {
		close(ch)
	}
}

func (o *finalOutbox) remove(refID string) func(string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for i, r := range o.records {
		if r.RefID == refID {
			o.records = append(o.records[:i], o.records[i+1:]...)
			break
		}
	}
	record := o.recorders[refID]
	delete(o.recorders, refID)
	o.persistLocked()
	return record
}
