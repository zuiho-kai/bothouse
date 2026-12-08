package core

import (
	"context"
	"testing"
	"time"
)

type sealAheadAgent struct {
	stubAgent
	h *SessionHandoff
}

func (a *sealAheadAgent) ReadSessionHandoff(string) (*SessionHandoff, error) { return a.h, nil }

func TestSealWriteAheadIsUsedOnlyForTheSameInput(t *testing.T) {
	dir := t.TempDir()
	key := "discord:1"
	at := time.Now().Add(-2 * time.Hour)
	last := at.Add(10 * time.Minute)
	h := &SessionHandoff{LastActivity: last, Tail: []HistoryEntry{{Role: "user", Content: "把 #1011 做完", Timestamp: at}}}
	e := &Engine{dataDir: dir, name: "p", agent: &sealAheadAgent{h: h}}
	writeSealEvents(t, dir, key, at, 3)
	calls := 0
	old := sealDigestFn
	defer func() { sealDigestFn = old }()
	sealDigestFn = func(context.Context, string) (string, error) { calls++; return "目标：\n- 把 #1011 做完", nil }

	e.sealWriteAhead(key, "old", &Session{})
	e.sealWriteAhead(key, "old", &Session{}) // same input: not asked twice
	// the new turn's message is on the stream before the seal runs
	_ = AppendStreamEvent(dir, StreamEvent{Time: last.Add(time.Minute), Type: StreamEventMessage, Project: "p", SessionKey: key, Text: "新的话"})
	if r := e.sealOldContext(key, h); !r.ByModel || calls != 1 {
		t.Fatalf("by_model=%v calls=%d, want the minutes written ahead", r.ByModel, calls)
	}

	// more happened in the old context after the minutes were written: they are written again
	later := time.Now().Add(-30 * time.Minute)
	h.LastActivity = later.Add(10 * time.Minute)
	writeSealEvents(t, dir, key, later, 2)
	e.sealWriteAhead(key, "old", &Session{})
	writeSealEvents(t, dir, key, later.Add(3*time.Minute), 1)
	if r := e.sealOldContext(key, h); !r.ByModel || calls != 3 {
		t.Fatalf("by_model=%v calls=%d, want a new call for a changed input", r.ByModel, calls)
	}
}
