package core

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Unified event stream: one events.jsonl in the data dir collects what each
// project's bridge saw (message in, tool call, reply, poller hit) plus any
// event a local script posts to the /events socket route. It is a summary
// alongside the existing logs (turn journal, bothouse.log), not a replacement.

// Event stream kinds (StreamEvent.Type). External writers may use any string.
const (
	StreamEventMessage = "message"
	StreamEventTool    = "tool"
	StreamEventReply   = "reply"
	StreamEventPoll    = "poll"
	StreamEventQuota   = "quota"
)

const (
	streamEventMaxText  = 500      // runes kept per text field
	streamEventMaxBytes = 20 << 20 // rotate to events.jsonl.1 past this size
)

// StreamEvent is one line of events.jsonl.
type StreamEvent struct {
	Time          time.Time      `json:"time"`
	Type          string         `json:"type"`
	Project       string         `json:"project,omitempty"`
	SessionKey    string         `json:"session_key,omitempty"`
	Source        string         `json:"source,omitempty"`
	Text          string         `json:"text,omitempty"`
	RequestDigest string         `json:"request_digest,omitempty"`
	Data          map[string]any `json:"data,omitempty"`
}

var eventStreamMu sync.Mutex

// A person's queued message is written to the stream when the queue takes it (#3160): the same
// platform message must not land twice when the platform redelivers it inside the window in
// which MessageDedup already treats a repeated id as one delivery (source: dedup.go dedupTTL).
// Keys carry dataDir/project/chat/message id; an empty id is never deduplicated.
const streamEventDedupWindow = dedupTTL

var (
	streamEventDedupMu sync.Mutex
	streamEventDedupAt = map[string]time.Time{}
)

// appendStreamEventOnce writes ev unless key was written within streamEventDedupWindow. A failed
// append forgets the key so a retry can still write it. Callers treat a skipped write as "already
// on the stream": the earlier delivery wrote this message.
func appendStreamEventOnce(key string, dataDir string, ev StreamEvent) (bool, error) {
	now := time.Now()
	streamEventDedupMu.Lock()
	for k, at := range streamEventDedupAt {
		if now.Sub(at) > streamEventDedupWindow {
			delete(streamEventDedupAt, k)
		}
	}
	if at, ok := streamEventDedupAt[key]; ok && now.Sub(at) <= streamEventDedupWindow {
		streamEventDedupMu.Unlock()
		return false, nil
	}
	streamEventDedupAt[key] = now
	streamEventDedupMu.Unlock()
	if err := AppendStreamEvent(dataDir, ev); err != nil {
		streamEventDedupMu.Lock()
		delete(streamEventDedupAt, key)
		streamEventDedupMu.Unlock()
		return false, err
	}
	return true, nil
}

// EventStreamPath is the shared events.jsonl under dataDir.
func EventStreamPath(dataDir string) string {
	return filepath.Join(dataDir, "events.jsonl")
}

// AppendStreamEvent appends ev to dataDir/events.jsonl. Safe for concurrent
// use from every engine in the process.
func AppendStreamEvent(dataDir string, ev StreamEvent) error {
	if dataDir == "" {
		return nil
	}
	if strings.TrimSpace(ev.Type) == "" {
		return fmt.Errorf("event type is required")
	}
	if ev.Time.IsZero() {
		ev.Time = time.Now()
	}
	preview := truncateRunes(ev.Text, streamEventMaxText)
	if preview != ev.Text && ev.Type == StreamEventMessage && ev.Source == "bridge" && ev.Data["human"] == true && ev.Data["trigger"] == TurnTriggerUser && ev.Data["queued"] != true {
		ev.RequestDigest = taskRequestDigest(ev.Text)
	}
	ev.Text = preview
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	path := EventStreamPath(dataDir)
	eventStreamMu.Lock()
	defer eventStreamMu.Unlock()
	if st, err := os.Stat(path); err == nil && st.Size() > streamEventMaxBytes {
		_ = os.Rename(path, path+".1")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = f.Write(append(line, '\n'))
	return err
}

// emitStreamEvent records an event for this engine's project; failures only log.
func (e *Engine) emitStreamEvent(typ, sessionKey, text string, data map[string]any) {
	if e != nil && typ == StreamEventMessage {
		e.publishRoleEvent(sessionKey, "thinking", "")
	}
	if e == nil || e.dataDir == "" {
		return
	}
	err := AppendStreamEvent(e.dataDir, StreamEvent{
		Type:       typ,
		Project:    e.name,
		SessionKey: sessionKey,
		Source:     "bridge",
		Text:       text,
		Data:       data,
	})
	if err != nil {
		slog.Debug("event stream: append failed", "project", e.name, "error", err)
	}
}

// Paths a tool call names, kept on its stream event in full (#2845). The event text is cut to
// streamEventMaxText, which loses the file a long write or patch went to (the content comes
// first); th reads these to tell the next workspace which files the last one left behind
// (contrib/lead/_prev_leg.py). Read from the input as text, the same for every agent: absolute
// and home paths anywhere in it, and the value of any JSON key whose name has "path" or "file".
var (
	toolPathAbs = regexp.MustCompile("(?:^|[\\s\"'=:(\\[>,])((?:~/|/)[^\\s\"'<>|;&()\\\\,*?$`{}=\\[\\]]+)")
	toolPathKey = regexp.MustCompile(`(?i)"[a-z_]*(?:path|file)[a-z_]*"\s*:\s*("(?:[^"\\]|\\.){1,400}")`)
)

const toolEventMaxPaths = 30

func toolEventPaths(input string, raw map[string]any) []string {
	text := input
	if len(raw) > 0 {
		if b, err := json.Marshal(raw); err == nil {
			text += "\n" + string(b)
		}
	}
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimRight(strings.TrimSpace(p), ".:")
		if len(p) < 2 || p == "//" || seen[p] || len(out) >= toolEventMaxPaths {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, m := range toolPathKey.FindAllStringSubmatch(text, -1) {
		var v string
		if json.Unmarshal([]byte(m[1]), &v) == nil && !strings.ContainsAny(v, "\n\r") {
			add(v)
		}
	}
	for _, m := range toolPathAbs.FindAllStringSubmatch(text, -1) {
		add(m[1])
	}
	return out
}

// toolStreamData is the data of a tool call's stream event: the tool, the paths its input names
// and the directory the turn works in (relative paths are relative to it).
func toolStreamData(tool, input string, raw map[string]any, dir string) map[string]any {
	data := map[string]any{"tool": tool}
	if paths := toolEventPaths(input, raw); len(paths) > 0 {
		data["paths"] = paths
	}
	if dir != "" {
		data["dir"] = dir
	}
	return data
}
