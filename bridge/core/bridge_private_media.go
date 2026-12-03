package core

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image/jpeg"
	"image/png"
	"slices"
	"sync"
	"time"
	"unicode/utf8"
)

const bridgePrivateMediaV1 = "private_turn_media_v1"
const bridgeMediaMaxBytes = 4 << 20
const bridgeMediaMaxEncoded = 3 * ((bridgeMediaMaxBytes + 2) / 3 * 4)

type bridgeMediaRequest struct {
	Mode    string   `json:"mode"`
	Kinds   []string `json:"kinds"`
	Expires int64    `json:"expires_at_ms"`
}

func (m *bridgeMediaRequest) valid() bool {
	if m.Mode != bridgePrivateMediaV1 || m.Expires <= 0 || len(m.Kinds) == 0 || len(m.Kinds) > 2 {
		return false
	}
	return slices.IndexFunc(m.Kinds, func(k string) bool { return k != "audio" && k != "image" }) < 0 && (len(m.Kinds) == 1 || m.Kinds[0] != m.Kinds[1])
}

func (m *bridgeMediaRequest) turn(now time.Time) *bridgeTurnMedia {
	remaining := time.UnixMilli(m.Expires).Sub(now)
	if remaining > 5*time.Minute {
		remaining = 5 * time.Minute
	}
	return &bridgeTurnMedia{kinds: m.Kinds, deadline: now.Add(remaining)}
}

// All mutable fields use the text receipt's mutex. The pending snapshot and
// each item settlement therefore have the same ordering as the socket writes.
type bridgeTurnMedia struct {
	kinds          []string
	deadline       time.Time
	count, encoded int
	audioAccepted  bool
	open           [33]bool
}

func (m *bridgeTurnMedia) pendingIDs() []int {
	var ids []int
	if m != nil {
		for id := 1; id <= m.count; id++ {
			if m.open[id] {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

func (a *bridgeAdapter) writeMediaFrame(frame map[string]any) error {
	a.writeMu.Lock()
	defer a.writeMu.Unlock()
	if err := a.conn.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	defer a.conn.SetWriteDeadline(time.Time{})
	err := a.conn.WriteJSON(frame)
	if err != nil {
		_ = a.conn.Close()
	}
	return err
}

type bridgeMediaItem struct {
	receipt *bridgeTurnReceipt
	kind    string
	id      int
}

func (r *bridgeTurnReceipt) acceptMedia(ctx context.Context, kind string) *bridgeMediaItem {
	m := r.media
	if !slices.Contains(m.kinds, kind) {
		return nil
	}
	slots := r.adapter.server.mediaSlots
	select {
	case slots <- struct{}{}:
	default:
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.ended && m.count < 32 && !(kind == "audio" && m.audioAccepted) && time.Now().Before(m.deadline) && r.adapter.lifetime.Err() == nil {
		id := m.count + 1
		err := authorizedOutput(ctx, func() error {
			return r.write(map[string]any{"type": "private_turn_media", "event": "accepted", "media_id": id, "kind": kind})
		})
		if err == nil {
			m.count = id
			m.open[id] = true
			if kind == "audio" {
				m.audioAccepted = true
			}
			return &bridgeMediaItem{receipt: r, kind: kind, id: id}
		}
	}
	<-slots
	return nil
}

func (i *bridgeMediaItem) release() { <-i.receipt.adapter.server.mediaSlots }

// A successful payload is the terminal frame. Failures before payload delivery
// may still be reported with the original authority if the connection is live.
func (i *bridgeMediaItem) send(ctx context.Context, data []byte, attrs map[string]any) error {
	r := i.receipt
	r.mu.Lock()
	defer r.mu.Unlock()
	n := base64.StdEncoding.EncodedLen(len(data))
	if !r.media.open[i.id] || len(data) == 0 || len(data) > bridgeMediaMaxBytes || n > bridgeMediaMaxEncoded-r.media.encoded {
		return errors.New("bridge: media item exceeds turn budget")
	}
	if !time.Now().Before(r.media.deadline) || r.adapter.lifetime.Err() != nil {
		return context.Canceled
	}
	err := authorizedOutput(ctx, func() error {
		attrs["type"], attrs["media_id"], attrs["data"] = i.kind, i.id, base64.StdEncoding.EncodeToString(data)
		return r.write(attrs)
	})
	if err == nil {
		r.media.encoded += n
		r.media.open[i.id] = false
	}
	return err
}

func (i *bridgeMediaItem) fail(authority context.Context, outcome string) {
	r := i.receipt
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.media.open[i.id] {
		return
	}
	if time.Now().Before(r.media.deadline) && r.adapter.lifetime.Err() == nil {
		_ = authorizedOutput(authority, func() error {
			return r.write(map[string]any{"type": "private_turn_media", "event": "end", "kind": i.kind, "media_id": i.id, "outcome": outcome})
		})
	}
	r.media.open[i.id] = false
}

func (i *bridgeMediaItem) audio(ctx context.Context, b []byte, format string) error {
	if (format != "wav" && format != "audio/wav") || !privateTurnWAV(b) {
		return errors.New("bridge: expected 16 kHz mono PCM16 WAV")
	}
	return i.send(ctx, b, map[string]any{"format": "wav"})
}

// The negotiated player accepts the canonical 44-byte PCM header only.
func privateTurnWAV(b []byte) bool {
	if len(b) < 44+6400 || len(b) > 44+32000*120 || len(b)%2 != 0 {
		return false
	}
	le := binary.LittleEndian
	return string(b[:4]) == "RIFF" && int(le.Uint32(b[4:8])) == len(b)-8 &&
		string(b[8:16]) == "WAVEfmt " && le.Uint32(b[16:20]) == 16 && le.Uint16(b[20:22]) == 1 &&
		le.Uint16(b[22:24]) == 1 && le.Uint32(b[24:28]) == 16000 && le.Uint32(b[28:32]) == 32000 &&
		le.Uint16(b[32:34]) == 2 && le.Uint16(b[34:36]) == 16 && string(b[36:40]) == "data" && int(le.Uint32(b[40:44])) == len(b)-44
}

func scheduleBridgeAudio(e *Engine, t *interactiveTurn, p Platform, text string, r *bridgeTurnReceipt) {
	if !slices.Contains(r.media.kinds, "audio") || text == "" || (e.tts.MaxTextLen > 0 && utf8.RuneCountInString(text) > e.tts.MaxTextLen) {
		return
	}
	bp, ok := p.(*BridgePlatform)
	if !ok {
		return
	}
	state := t.state
	state.mu.Lock()
	stopped := state.stopped || state.turnCancelled || state.capacityFailed
	state.mu.Unlock()
	if stopped {
		return
	}
	ctx, cancel := context.WithDeadline(t.outputCtx, r.media.deadline)
	disconnect := context.AfterFunc(r.adapter.lifetime, cancel)
	item := r.acceptMedia(ctx, "audio")
	if item == nil {
		disconnect()
		cancel()
		return
	}
	state.mu.Lock()
	if state.stopped || state.turnCancelled || state.capacityFailed {
		cancel()
	}
	bp.mediaWorkers.track(r, bridgeMediaWorker{session: t.sessionKey, state: state, cancel: cancel})
	state.mu.Unlock()
	cleanup := func() {
		bp.mediaWorkers.remove(r)
		disconnect()
		cancel()
	}
	rc := *t.replyCtx.(*bridgeReplyCtx)
	rc.audioItem = item
	authority := t.outputCtx
	go func() {
		defer item.release()
		defer cleanup()
		if err := e.synthesizeAndSendTTSContext(ctx, p, &rc, text); err != nil {
			outcome := "failed"
			if ctx.Err() != nil {
				outcome = "cancelled"
			}
			item.fail(authority, outcome)
		}
	}()
}

// Speech admitted on a live Bridge socket outlives ordinary retirement of
// a resumable agent process. Keep explicit /stop addressable by session even
// once the idle agent state has been removed. The server's 12 slots bound it.
type bridgeMediaWorker struct {
	session string
	state   *interactiveState
	cancel  context.CancelFunc
}

type bridgeMediaWorkers struct {
	mu     sync.Mutex
	active map[*bridgeTurnReceipt]bridgeMediaWorker
}

func (w *bridgeMediaWorkers) track(r *bridgeTurnReceipt, worker bridgeMediaWorker) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.active == nil {
		w.active = make(map[*bridgeTurnReceipt]bridgeMediaWorker)
	}
	w.active[r] = worker
}
func (w *bridgeMediaWorkers) remove(r *bridgeTurnReceipt) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.active, r)
}
func (w *bridgeMediaWorkers) stop(session string, want *interactiveState) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	stopped := false
	for _, worker := range w.active {
		if worker.session == session && (want == nil || worker.state == want) {
			worker.cancel()
			stopped = true
		}
	}
	return stopped
}
func cancelBridgeSessionMedia(e *Engine, session string, want *interactiveState) bool {
	stopped := false
	for _, p := range e.platforms {
		if bp, ok := p.(*BridgePlatform); ok && bp.mediaWorkers.stop(session, want) {
			stopped = true
		}
	}
	return stopped
}

// Only images carried on this actual agent EventResult can enter this route.
func sendBridgeResultImages(e *Engine, t *interactiveTurn, p Platform, r *bridgeTurnReceipt, images []ImageAttachment) {
	if !e.attachmentSendEnabled || !slices.Contains(r.media.kinds, "image") {
		return
	}
	for _, img := range images {
		if !privateTurnImage(img) {
			continue
		}
		if err := e.waitOutgoing(p); err != nil {
			return
		}
		item := r.acceptMedia(t.outputCtx, "image")
		if item == nil {
			return
		}
		t.mediaAttempted = true
		err := item.send(t.outputCtx, img.Data, map[string]any{"mime_type": img.MimeType, "file_name": img.FileName})
		if err != nil {
			item.fail(t.outputCtx, "failed")
		}
		item.release()
		if err != nil {
			return
		}
		t.state.mu.Lock()
		t.state.turnSentNonText = true
		t.state.mu.Unlock()
		e.noteWorkspaceImages(t.sessionKey, []ImageAttachment{img})
	}
}

// Check the negotiated image profile without allocating a decoded bitmap.
func privateTurnImage(img ImageAttachment) bool {
	b := img.Data
	if len(b) > bridgeMediaMaxBytes {
		return false
	}
	switch img.MimeType {
	case "image/jpeg":
		_, err := jpeg.DecodeConfig(bytes.NewReader(b))
		return err == nil && bytes.HasSuffix(b, []byte{0xff, 0xd9})
	case "image/png":
		if _, err := png.DecodeConfig(bytes.NewReader(b)); err != nil {
			return false
		}
		for pos := 8; pos <= len(b)-12; {
			n := int64(binary.BigEndian.Uint32(b[pos:]))
			if n > int64(len(b)-pos-12) {
				return false
			}
			switch string(b[pos+4 : pos+8]) {
			case "acTL", "fcTL", "fdAT":
				return false
			case "IEND":
				return n == 0 && pos+12 == len(b)
			}
			pos += int(n) + 12
		}
	}
	return false
}
