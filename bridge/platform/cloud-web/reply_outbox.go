package cloudweb

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	replyOutboxMaxEntries = 64
	replyOutboxTTL        = 24 * time.Hour
)

// pendingFinalReply is a turn's final answer waiting for a gateway preview_ack.
// The gateway deduplicates repeated reply frames by ref_id (dsh/collab/cloudweb.mjs)
// and commits ReplyInPlace idempotently (dsh/collab/hub.mjs), so replaying the
// exact same frame after a reconnect or restart delivers at most one row.
type pendingFinalReply struct {
	RefID         string    `json:"ref_id"`
	SessionKey    string    `json:"session_key"`
	ReplyCtx      string    `json:"reply_ctx"`
	PreviewHandle string    `json:"preview_handle,omitempty"`
	Content       string    `json:"content"`
	Agent         bool      `json:"agent,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func (r pendingFinalReply) wireFrame() map[string]any {
	frame := map[string]any{
		"type":        "reply",
		"session_key": r.SessionKey,
		"reply_ctx":   r.ReplyCtx,
		"content":     r.Content,
		"format":      "text",
		"ref_id":      r.RefID,
	}
	if r.PreviewHandle != "" {
		frame["preview_handle"] = r.PreviewHandle
	}
	if r.Agent {
		frame["agent"] = true
	}
	return frame
}

// replyOutbox persists unacknowledged final replies in FIFO order under the
// bridge data directory so a WebSocket drop or process restart never loses a
// completed turn's final answer.
type replyOutbox struct {
	path       string
	maxEntries int
	ttl        time.Duration
	now        func() time.Time

	mu    sync.Mutex
	items []pendingFinalReply
}

// replyOutboxPath names the file after project and platform, so two cloud_web platforms of
// one project (two gateways) never share or clear each other's queue (#2618, from #2666).
func replyOutboxPath(dataDir, name, project string) string {
	return filepath.Join(dataDir, "cloudweb-outbox", outboxFileKey(project, "default")+"-"+outboxFileKey(name, "cloud_web")+".json")
}

func outboxFileKey(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		s = fallback
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func newReplyOutbox(path string) *replyOutbox {
	o := &replyOutbox{
		path:       path,
		maxEntries: replyOutboxMaxEntries,
		ttl:        replyOutboxTTL,
		now:        time.Now,
	}
	o.load()
	return o
}

func (o *replyOutbox) load() {
	data, err := os.ReadFile(o.path)
	if err != nil {
		if !os.IsNotExist(err) {
			slog.Warn("cloud_web: failed to read reply outbox", "path", o.path, "error", err)
		}
		return
	}
	var items []pendingFinalReply
	if err := json.Unmarshal(data, &items); err != nil {
		slog.Warn("cloud_web: ignoring corrupt reply outbox", "path", o.path, "error", err)
		return
	}
	o.mu.Lock()
	o.items = items
	if o.pruneLocked() {
		_ = o.saveLocked()
	}
	n := len(o.items)
	o.mu.Unlock()
	if n > 0 {
		slog.Info("cloud_web: final replies waiting from before restart", "count", n, "path", o.path)
	}
}

func (o *replyOutbox) nowTime() time.Time {
	if o.now != nil {
		return o.now()
	}
	return time.Now()
}

func (o *replyOutbox) pruneLocked() bool {
	if len(o.items) == 0 {
		return false
	}
	ttl := o.ttl
	if ttl <= 0 {
		ttl = replyOutboxTTL
	}
	cutoff := o.nowTime().Add(-ttl)
	changed := false
	kept := o.items[:0]
	for _, it := range o.items {
		if it.RefID == "" || strings.TrimSpace(it.Content) == "" {
			changed = true
			continue
		}
		if !it.CreatedAt.IsZero() && it.CreatedAt.Before(cutoff) {
			changed = true
			continue
		}
		kept = append(kept, it)
	}
	o.items = kept
	maxN := o.maxEntries
	if maxN <= 0 {
		maxN = replyOutboxMaxEntries
	}
	if len(o.items) > maxN {
		evicted := len(o.items) - maxN
		slog.Warn("cloud_web: reply outbox full, dropping oldest entries", "evicted", evicted, "max", maxN)
		o.items = append([]pendingFinalReply(nil), o.items[evicted:]...)
		changed = true
	}
	return changed
}

func (o *replyOutbox) saveLocked() error {
	if len(o.items) == 0 {
		if err := os.Remove(o.path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	dir := filepath.Dir(o.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(o.items, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".reply-outbox-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	_ = tmp.Chmod(0o600)
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, o.path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Enqueue appends item and persists the outbox to disk before transmission.
func (o *replyOutbox) Enqueue(item pendingFinalReply) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if item.CreatedAt.IsZero() {
		item.CreatedAt = o.nowTime()
	}
	for _, existing := range o.items {
		if existing.RefID == item.RefID {
			return nil
		}
	}
	o.items = append(o.items, item)
	o.pruneLocked()
	return o.saveLocked()
}

// Ack removes the entry matching refID and updates disk state.
func (o *replyOutbox) Ack(refID string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	idx := -1
	for i, it := range o.items {
		if it.RefID == refID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	o.items = append(o.items[:idx], o.items[idx+1:]...)
	if err := o.saveLocked(); err != nil {
		slog.Warn("cloud_web: failed to persist reply outbox after ack", "ref_id", refID, "error", err)
	}
}

// Snapshot returns a FIFO copy of live pending entries, pruning expired ones.
func (o *replyOutbox) Snapshot() []pendingFinalReply {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.pruneLocked() {
		_ = o.saveLocked()
	}
	if len(o.items) == 0 {
		return nil
	}
	out := make([]pendingFinalReply, len(o.items))
	copy(out, o.items)
	return out
}

// Len returns the current number of queued entries.
func (o *replyOutbox) Len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.items)
}

func (p *Platform) isStopping() bool {
	p.mu.RLock()
	stopping := p.stopping
	p.mu.RUnlock()
	return stopping
}

func (p *Platform) outboxAckWait() time.Duration {
	if p.outboxAckTimeout > 0 {
		return p.outboxAckTimeout
	}
	return taskCardAckTimeout
}

// supportsReplyAck reports whether the current transport is expected to ack
// reply frames carrying ref_id with preview_ack.
func (p *Platform) supportsReplyAck() bool {
	if ws, ok := p.tp.(*wsTransport); ok {
		if !ws.CapabilitiesKnown() {
			return true
		}
		return ws.usesDSHChannels() || p.hasCap(capReplyInPlace)
	}
	return true
}

func (p *Platform) sendFinalReliable(ctx context.Context, rc replyContext, frame map[string]any) error {
	content, _ := frame["content"].(string)
	if strings.TrimSpace(content) == "" {
		return p.sendWire(ctx, frame)
	}
	refID := fmt.Sprintf("reply-%d-%d", replyRefEpoch, replyRefSeq.Add(1))
	previewHandle, _ := frame["preview_handle"].(string)
	entry := pendingFinalReply{
		RefID:         refID,
		SessionKey:    rc.SessionKey,
		ReplyCtx:      rc.ReplyCtx,
		PreviewHandle: previewHandle,
		Content:       content,
		Agent:         rc.Agent,
		CreatedAt:     p.outbox.nowTime(),
	}
	if err := p.outbox.Enqueue(entry); err != nil {
		slog.Warn("cloud_web: failed to persist final reply to outbox, falling back to direct send", "ref_id", refID, "error", err)
		frame["ref_id"] = refID
		return p.sendWire(ctx, frame)
	}
	if rc.recordSent != nil {
		p.outboxRecorders.Store(refID, rc.recordSent)
	}
	// Attempt immediate delivery in strict FIFO order; if the socket is down or
	// the ACK drops, the entry remains persisted and notifyReady() will flush it
	// on reconnect with the exact same ref_id.
	p.flushReplyOutboxCtx(ctx)
	return nil
}

func (p *Platform) flushReplyOutbox() {
	p.flushReplyOutboxCtx(context.Background())
}

func (p *Platform) flushReplyOutboxCtx(ctx context.Context) {
	if p.outbox == nil || p.isStopping() {
		return
	}
	waiter, ok := p.tp.(previewWaiter)
	if !ok {
		return
	}
	p.flushMu.Lock()
	defer p.flushMu.Unlock()

	pending := p.outbox.Snapshot()
	if len(pending) == 0 {
		return
	}
	// If we just connected to a non-DSH gateway that does not ack reply frames,
	// deliver once in FIFO order and clear the outbox instead of looping forever.
	expectAck := p.supportsReplyAck()
	for _, entry := range pending {
		if p.isStopping() {
			return
		}
		frame := entry.wireFrame()
		if !expectAck {
			if err := p.sendWire(ctx, frame); err != nil {
				slog.Debug("cloud_web: final reply deferred in outbox until reconnect", "ref_id", entry.RefID, "error", err)
				return
			}
			p.outbox.Ack(entry.RefID)
			p.outboxRecorders.Delete(entry.RefID)
			continue
		}
		wait := waiter.expectPreviewAck(entry.RefID)
		if err := p.sendWire(ctx, frame); err != nil {
			_, _ = wait(0)
			slog.Info("cloud_web: final reply queued in outbox for reconnect", "ref_id", entry.RefID, "error", err)
			return
		}
		id, err := wait(p.outboxAckWait())
		if err != nil {
			slog.Warn("cloud_web: final reply ack missed, keeping in outbox for reconnect", "ref_id", entry.RefID, "error", err)
			return
		}
		p.outbox.Ack(entry.RefID)
		if id == "" {
			// The gateway answered but stored nothing (room gone, empty text). Resending cannot
			// change that, and keeping it at the head would hold every later final reply back
			// until the TTL (from #2666).
			p.outboxRecorders.Delete(entry.RefID)
			slog.Warn("cloud_web: gateway did not store final reply, dropped from outbox", "ref_id", entry.RefID)
			continue
		}
		if v, ok := p.outboxRecorders.LoadAndDelete(entry.RefID); ok {
			if record, ok := v.(func(string)); ok && record != nil {
				record(id)
			}
		}
	}
}
