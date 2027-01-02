package core

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupReviewOffEngine(t *testing.T, boardScript string) (*Engine, string) {
	t.Helper()
	SetTeamReviewDisabled(true)
	t.Cleanup(func() { SetTeamReviewDisabled(false) })
	e := NewEngine("lead", &stubAgent{}, reviewTestPlatforms(), "", LangChinese)
	e.recoverQuotaFor(e.quotaScopeFor(e.agent, modelOf(e.agent)))
	t.Cleanup(e.cancel)
	e.SetDataDir(t.TempDir())
	e.SetTeam(t.TempDir(), "lead", true)
	e.productPyBin.Store(t.TempDir())
	if boardScript != "" {
		leadDir := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
		if err := os.MkdirAll(leadDir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(leadDir, "board"), []byte(boardScript), 0o700); err != nil {
			t.Fatal(err)
		}
		return e, leadDir
	}
	gate, err := filepath.Abs(filepath.Join("..", "contrib", "gate"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(gate, filepath.Join(e.dataDir, "gate")); err != nil {
		t.Fatal(err)
	}
	return e, ""
}

func TestReviewOffProtectedItemSkipsBoardDoneAndAlertsLeadOnce(t *testing.T) {
	callsFile := filepath.Join(t.TempDir(), "board-calls.log")
	script := "#!/bin/sh\necho \"$@\" >> " + callsFile + "\nexit 1\n"
	e, _ := setupReviewOffEngine(t, script)

	var wakeMu sync.Mutex
	var wakes []string
	prevHook := leadAutowakeHook
	leadAutowakeHook = func(_ *Engine, chat, desc, prompt string, board int) bool {
		wakeMu.Lock()
		wakes = append(wakes, desc+"|"+prompt)
		wakeMu.Unlock()
		return true
	}
	t.Cleanup(func() { leadAutowakeHook = prevHook })

	bound := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	returned := time.Now().Add(-time.Minute)
	writeReviewBoard(t, e, teamTaskBoardItem{
		ID:              101,
		What:            "protected task without closure proof",
		Chat:            "room:chat",
		Dispatcher:      "lead",
		Bound:           bound,
		ReturnedAt:      returned,
		ClosureOriginal: "original requirement",
		GoalVersion:     1,
	})
	e.markExitReported(101)

	w := newHandoffWatch(e)
	now := time.Now()
	w.reconcileTaskReviews(now, false)
	w.reconcileTaskReviews(now.Add(time.Minute), false)
	w.reconcileTaskReviews(now.Add(2*time.Minute), false)

	if raw, err := os.ReadFile(callsFile); err == nil && strings.Contains(string(raw), "done") {
		t.Fatalf("protected item without closure proof must not fork board done; calls:\n%s", string(raw))
	}
	wakeMu.Lock()
	wakeCount := len(wakes)
	wakeMu.Unlock()
	if wakeCount != 1 {
		t.Fatalf("lead alerts for blocked protected item = %d, want 1", wakeCount)
	}
}

func TestReviewOffCloseFailureBacksOffAndCircuitBreaks(t *testing.T) {
	callsFile := filepath.Join(t.TempDir(), "board-calls.log")
	script := "#!/bin/sh\necho \"$@\" >> " + callsFile + "\necho \"closure precondition failed\" >&2\nexit 1\n"
	e, _ := setupReviewOffEngine(t, script)

	var wakeMu sync.Mutex
	var wakes []string
	prevHook := leadAutowakeHook
	leadAutowakeHook = func(_ *Engine, chat, desc, prompt string, board int) bool {
		wakeMu.Lock()
		wakes = append(wakes, desc+"|"+prompt)
		wakeMu.Unlock()
		return true
	}
	t.Cleanup(func() { leadAutowakeHook = prevHook })

	bound := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	returned := time.Now().Add(-time.Minute)
	writeReviewBoard(t, e, teamTaskBoardItem{
		ID:         202,
		What:       "unprotected item with failing board done",
		Chat:       "room:chat",
		Dispatcher: "lead",
		Bound:      bound,
		ReturnedAt: returned,
	})
	e.markExitReported(202)

	w := newHandoffWatch(e)
	base := time.Now()
	// Attempt 1 at t=0 -> fails, nextRetry = +1m.
	w.reconcileTaskReviews(base, false)
	// t=+30s is within backoff window -> must skip.
	w.reconcileTaskReviews(base.Add(30*time.Second), false)
	raw, err := os.ReadFile(callsFile)
	if err != nil {
		t.Fatalf("expected initial board done attempt: %v", err)
	}
	if lines := len(strings.Split(strings.TrimSpace(string(raw)), "\n")); lines != 1 {
		t.Fatalf("attempts during backoff = %d, want 1", lines)
	}

	// Drive past exponential backoff steps until circuit breaker trips (max 5 attempts).
	tCursor := base
	for step := 0; step < 12; step++ {
		tCursor = tCursor.Add(30 * time.Minute)
		w.reconcileTaskReviews(tCursor, false)
	}
	raw, _ = os.ReadFile(callsFile)
	attempts := len(strings.Split(strings.TrimSpace(string(raw)), "\n"))
	if attempts != 5 {
		t.Fatalf("total attempts after circuit break = %d, want 5", attempts)
	}
	wakeMu.Lock()
	wakeCount := len(wakes)
	wakeMu.Unlock()
	if wakeCount != 1 {
		t.Fatalf("lead alerts after circuit break = %d, want 1", wakeCount)
	}
}
