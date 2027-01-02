package antigravity

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/agent/antigravityhook"
	"github.com/chenhg5/cc-connect/core"
)

func TestStreamSessionCancelTurnWrapsErrCancelTurnUnsupported(t *testing.T) {
	err := (&streamSession{}).CancelTurn()
	if err == nil {
		t.Fatal("streamSession.CancelTurn() returned nil")
	}
	if !errors.Is(err, core.ErrCancelTurnUnsupported) {
		t.Fatalf("CancelTurn() = %v, want errors.Is(err, core.ErrCancelTurnUnsupported)", err)
	}
}

func TestPutMidTurnSkipsAttachmentsWhenInboxClosedAndWrapsErrMidTurnTurnEnding(t *testing.T) {
	if !antigravityhook.InboxSupported() {
		t.Skip("inbox hooks not supported on this platform")
	}
	workDir := t.TempDir()
	inbox, err := antigravityhook.NewInbox(filepath.Join(workDir, ".cc-connect", "agy-inbox"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _, _ = inbox.CloseAndDrain() }()

	// Simulate the Stop hook closing the inbox as the turn ends.
	var out strings.Builder
	if err := antigravityhook.RunInboxHook("Stop", strings.NewReader("{}"), &out, inbox.Dir); err != nil {
		t.Fatalf("RunInboxHook(Stop): %v", err)
	}
	if !inbox.IsClosed() {
		t.Fatal("expected inbox.IsClosed() == true after Stop hook")
	}

	as := &antigravitySession{
		workDir: workDir,
		inbox:   inbox,
	}
	err = as.putMidTurn("late follow-up", "msg-1",
		[]core.ImageAttachment{{MimeType: "image/png", Data: []byte("fake-png")}},
		[]core.FileAttachment{{FileName: "late.txt", Data: []byte("hello")}},
	)
	if !errors.Is(err, core.ErrMidTurnTurnEnding) {
		t.Fatalf("putMidTurn error = %v, want errors.Is(err, core.ErrMidTurnTurnEnding)", err)
	}
	if !errors.Is(err, antigravityhook.ErrTurnEnding) {
		t.Fatalf("putMidTurn error = %v, want errors.Is(err, antigravityhook.ErrTurnEnding)", err)
	}
	attachDir := filepath.Join(workDir, ".cc-connect", "attachments")
	if entries, err := os.ReadDir(attachDir); err == nil && len(entries) > 0 {
		t.Fatalf("closed inbox still wrote attachments to disk: %v", entries)
	}
}

func newNoToolStallTestSession(t *testing.T, handler http.HandlerFunc) (*streamSession, <-chan struct{}) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	stopped := make(chan struct{}, 1)
	base := &antigravitySession{
		ctx:    ctx,
		cancel: cancel,
		events: make(chan core.Event, 8),
	}
	base.alive.Store(true)
	base.chatID.Store("conv-notool-1")

	q := &nativeQuota{
		pid:     os.Getpid(),
		address: srv.URL,
		csrf:    "test-csrf",
	}
	s := &streamSession{
		antigravitySession: base,
		quota:              q,
		busy:               true,
		stallTimeout:       50 * time.Millisecond,
		turn: streamTurnEvidence{
			conversationID: "conv-notool-1",
			start:          0,
			last:           1,
			seen:           true,
		},
		cancelProcess: func() {
			select {
			case stopped <- struct{}{}:
			default:
			}
		},
	}
	s.mu.Lock()
	s.touchLocked()
	s.mu.Unlock()
	t.Cleanup(func() {
		s.mu.Lock()
		if s.stallTimer != nil {
			s.stallTimer.Stop()
		}
		s.mu.Unlock()
	})
	return s, stopped
}

func TestStreamSession_StallProbesTrajectoryWhenNoActiveTools(t *testing.T) {
	t.Run("waits while native trajectory advances without stream tool events", func(t *testing.T) {
		var n atomic.Int32
		n.Store(2)
		_, stopped := newNoToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			total := int(n.Add(1))
			steps := []string{
				`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"}`,
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`,
			}
			for len(steps) < total {
				steps = append(steps, `{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE"}`)
			}
			fmt.Fprintf(w, `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":%d,"trajectory":{"cascadeId":"conv-notool-1","steps":[%s]}}`,
				total, strings.Join(steps, ","))
		})
		select {
		case <-stopped:
			t.Fatal("actively advancing native trajectory without stream activeTools was killed as stalled")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("waits on unexpired schedule without stream activeTools", func(t *testing.T) {
		started := time.Now().UTC().Format(time.RFC3339Nano)
		body := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":3,"trajectory":{"cascadeId":"conv-notool-1","steps":[`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"startedAt":%q,"toolCall":{"name":"schedule","argumentsJson":"{\"DurationSeconds\":600,\"Prompt\":\"wake\"}"}}}`+
			`]}}`, started)
		_, stopped := newNoToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		})
		select {
		case <-stopped:
			t.Fatal("unexpired schedule without stream activeTools was killed as stalled")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("stops promptly when native trajectory is stuck with no progress", func(t *testing.T) {
		const stuck = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":2,"trajectory":{"cascadeId":"conv-notool-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		_, stopped := newNoToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, stuck)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("genuinely stuck model turn without activeTools was not stopped")
		}
	})

	t.Run("stops promptly when trajectory probe fails without activeTools", func(t *testing.T) {
		_, stopped := newNoToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusInternalServerError)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("failed trajectory probe without activeTools delayed stall stop")
		}
	})
}
