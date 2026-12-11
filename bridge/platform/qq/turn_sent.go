package qq

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

// turnSentPerChat bounds how many agent-turn message IDs are kept per chat so
// channel backfill skips only messages produced by the agent's own turns.
// Source: mirrors platform/discord turn_sent.go turnSentPerChannel.
const turnSentPerChat = 500

type turnSentLog struct {
	mu    sync.Mutex
	path  string
	ids   map[string]struct{}
	order map[string][]string
}

func (l *turnSentLog) load(path string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.path = path
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var order map[string][]string
	if err := json.Unmarshal(raw, &order); err != nil {
		slog.Warn("qq: turn-sent log unreadable", "path", path, "error", err)
		return
	}
	l.order = order
	l.ids = make(map[string]struct{})
	for _, ids := range order {
		for _, id := range ids {
			l.ids[id] = struct{}{}
		}
	}
}

func (l *turnSentLog) add(chatKey, id string) {
	if id == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.ids == nil {
		l.ids = make(map[string]struct{})
		l.order = make(map[string][]string)
	}
	if _, ok := l.ids[id]; ok {
		return
	}
	l.ids[id] = struct{}{}
	o := append(l.order[chatKey], id)
	if len(o) > turnSentPerChat {
		delete(l.ids, o[0])
		o = o[1:]
	}
	l.order[chatKey] = o
	l.saveLocked()
}

func (l *turnSentLog) saveLocked() {
	if l.path == "" {
		return
	}
	raw, err := json.Marshal(l.order)
	if err != nil {
		return
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o755); err != nil {
		slog.Warn("qq: create turn-sent dir", "error", err)
		return
	}
	tmp := l.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err == nil {
		if err := os.Rename(tmp, l.path); err != nil {
			slog.Warn("qq: save turn-sent log", "error", err)
		}
	}
}

func (l *turnSentLog) has(id string) bool {
	if id == "" {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.ids[id]
	return ok
}

func cloneReplyContext(replyCtx any) (*replyContext, bool) {
	rc, ok := replyCtx.(*replyContext)
	if !ok || rc == nil {
		return nil, false
	}
	cp := *rc
	return &cp, true
}

// MarkAgentReply implements core.AgentReplyMarker.
func (p *Platform) MarkAgentReply(replyCtx any) any {
	rc, ok := cloneReplyContext(replyCtx)
	if !ok {
		return replyCtx
	}
	rc.agent = true
	return rc
}

// MarkSessionAgentReply implements core.SessionAgentReplyMarker.
func (p *Platform) MarkSessionAgentReply(replyCtx any, record func(string)) any {
	rc, ok := cloneReplyContext(replyCtx)
	if !ok {
		return replyCtx
	}
	rc.recordAgentReply = record
	return rc
}

// RecordSentMessages implements core.SentMessageRecorder.
func (p *Platform) RecordSentMessages(replyCtx any, record func(string)) any {
	rc, ok := cloneReplyContext(replyCtx)
	if !ok {
		return replyCtx
	}
	rc.recordSent = record
	return rc
}

var (
	_ core.AgentReplyMarker        = (*Platform)(nil)
	_ core.SessionAgentReplyMarker = (*Platform)(nil)
	_ core.SentMessageRecorder     = (*Platform)(nil)
)
