package core

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

type stubCancelAndMidTurnSession struct {
	events    chan Event
	cancelErr error
	midErr    error
	closed    bool
}

func (s *stubCancelAndMidTurnSession) Send(string, string, []ImageAttachment, []FileAttachment) error {
	return nil
}
func (s *stubCancelAndMidTurnSession) RespondPermission(string, PermissionResult) error { return nil }
func (s *stubCancelAndMidTurnSession) Events() <-chan Event                             { return s.events }
func (s *stubCancelAndMidTurnSession) CurrentSessionID() string                         { return "sess-log-test" }
func (s *stubCancelAndMidTurnSession) Alive() bool                                      { return !s.closed }
func (s *stubCancelAndMidTurnSession) Close() error                                     { s.closed = true; return nil }
func (s *stubCancelAndMidTurnSession) CancelTurn() error                                { return s.cancelErr }
func (s *stubCancelAndMidTurnSession) SendMidTurn(string, string, []ImageAttachment, []FileAttachment) error {
	return s.midErr
}

func TestCancelTurnUnsupportedLogsInfoNotWarn(t *testing.T) {
	var warnBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)

	as := &stubCancelAndMidTurnSession{
		events:    make(chan Event, 4),
		cancelErr: fmt.Errorf("transport fallback: %w", ErrCancelTurnUnsupported),
	}
	key := "test:cancel-unsupported"
	e.interactiveMu.Lock()
	e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
	e.interactiveMu.Unlock()

	if !e.stopInteractiveSessionWithOptions(key, false) {
		t.Fatal("stopInteractiveSessionWithOptions returned false, want true")
	}
	if strings.Contains(warnBuf.String(), "CancelTurn") {
		t.Fatalf("expected ErrCancelTurnUnsupported fallback not to log WARN, got: %s", warnBuf.String())
	}
}

func TestMidTurnTurnEndingLogsDebugNotWarn(t *testing.T) {
	var warnBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	defer slog.SetDefault(prev)

	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangEnglish)
	t.Cleanup(e.cancel)

	as := &stubCancelAndMidTurnSession{
		events: make(chan Event, 4),
		midErr: fmt.Errorf("inbox closed: %w", ErrMidTurnTurnEnding),
	}
	key := "test:midturn-ending"
	e.interactiveMu.Lock()
	e.interactiveStates[key] = &interactiveState{agentSession: as, platform: p, replyCtx: "ctx"}
	e.interactiveMu.Unlock()

	res, err := injectWithReceipt(e, nil, key, preTurnInput{content: "follow-up", replyCtx: "ctx"})
	if res != injectFailed {
		t.Fatalf("injectWithReceipt result = %v, want injectFailed", res)
	}
	if err == nil {
		t.Fatal("expected non-nil error")
	}
	if strings.Contains(warnBuf.String(), "mid-turn inject") {
		t.Fatalf("expected ErrMidTurnTurnEnding not to log WARN, got: %s", warnBuf.String())
	}
}
