package antigravity

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestStreamSession_ReusesProcessAndSeparatesThoughts(t *testing.T) {
	if os.Getenv("CC_AGY_STREAM_TEST") == "1" {
		streamTestProcess()
		os.Exit(0)
	}
	agent, err := New(map[string]any{
		"cmd":      []string{os.Args[0], "-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
		"work_dir": t.TempDir(), "mode": "default", "stream_json": true,
		"env": map[string]any{"CC_AGY_STREAM_TEST": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	s, err := agent.StartSession(context.Background(), "resume-123")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for turn := 1; turn <= 2; turn++ {
		if err := s.Send(fmt.Sprintf("prompt-%d", turn), "msg", nil, nil); err != nil {
			t.Fatal(err)
		}
		var answer strings.Builder
		for {
			select {
			case ev := <-s.Events():
				if ev.Type == core.EventError {
					t.Fatal(ev.Error)
				}
				if ev.Type == core.EventText || ev.Type == core.EventResult {
					answer.WriteString(ev.Content)
				}
				if ev.Type == core.EventResult {
					want := fmt.Sprintf("answer-%d", turn)
					if answer.String() != want {
						t.Fatalf("answer = %q, want %q without thoughts or duplicate result", answer.String(), want)
					}
					if ev.SessionID != "resume-123" || !s.Alive() {
						t.Fatal("conversation/process did not survive the turn")
					}
					goto nextTurn
				}
			case <-time.After(3 * time.Second):
				t.Fatal("stream turn did not finish")
			}
		}
	nextTurn:
	}
}

func streamTestProcess() {
	switch os.Getenv("CC_AGY_STREAM_STARTUP") {
	case "not-found":
		fmt.Println(`{"event":"result","result":{"conversation_id":"missing-123","status":"ERROR","response":"","error":"conversation \"missing-123\" not found"}}`)
		time.Sleep(200 * time.Millisecond)
		os.Exit(1)
	case "exit-before-init":
		os.Exit(1)
	case "hang-before-init":
		time.Sleep(time.Hour)
		os.Exit(0)
	case "idle-provider-error":
		fmt.Println(`{"event":"result","result":{"status":"ERROR","response":"","error":"provider token=secret-value"}}`)
		os.Exit(1)
	}
	args := strings.Join(os.Args, " ")
	if !strings.Contains(args, "--input-format stream-json") || !strings.Contains(args, "--conversation resume-123") || !strings.Contains(args, "--gemini_dir=") || strings.Contains(args, "--dangerously-skip-permissions") {
		fmt.Println(`{"event":"result","result":{"status":"ERROR","response":"missing stream/resume/permission arguments"}}`)
		return
	}
	fmt.Println(`{"event":"init","conversation_id":"resume-123"}`)
	scanner := bufio.NewScanner(os.Stdin)
	for turn := 1; scanner.Scan(); turn++ {
		switch os.Getenv("CC_AGY_STREAM_FAILURE") {
		case "exit":
			return
		case "malformed":
			fmt.Println("not-json")
			return
		case "timeout":
			time.Sleep(time.Hour)
			return
		}
		var input struct {
			Event   string `json:"event"`
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(scanner.Bytes(), &input) != nil || input.Event != "user" || !strings.Contains(input.Message.Content, fmt.Sprintf("prompt-%d", turn)) || strings.Contains(input.Message.Content, "model list --json") { // #1903: the engine sends the preamble once, not the session
			fmt.Println(`{"event":"result","result":{"status":"ERROR","response":"prompt or process continuity lost"}}`)
			return
		}
		switch os.Getenv("CC_AGY_STREAM_FAILURE") {
		case "stall":
			fmt.Println(`{"event":"step_update","step_update":{"step_type":"thinking","text_delta":"thinking"}}`)
			time.Sleep(time.Hour)
			return
		case "long-tool":
			fmt.Println(`{"event":"step_update","step_update":{"conversation_id":"resume-123","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"sleep 1"}}}}`)
			time.Sleep(600 * time.Millisecond)
			fmt.Println(`{"event":"step_update","step_update":{"conversation_id":"resume-123","step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"sleep 1"},"output":"secret-output"}}}`)
		}
		if os.Getenv("CC_AGY_STREAM_FAILURE") == "empty-first" && turn == 1 {
			fmt.Println("{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"\"}}")
			continue
		}
		fmt.Println(`{"event":"step_update","step_update":{"step_type":"thinking","text_delta":"private thought"}}`)
		fmt.Printf(`{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"answer-%d"}}`+"\n", turn)
		fmt.Printf(`{"event":"result","result":{"conversation_id":"resume-123","status":"SUCCESS","response":"answer-%d"}}`+"\n", turn)
	}
}

func TestStreamSession_ProcessFailureUnblocksTurn(t *testing.T) {
	for _, failure := range []string{"exit", "malformed", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			s, err := newStreamSession(context.Background(), os.Args[0],
				[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
				t.TempDir(), "", "default", "resume-123",
				[]string{"CC_AGY_STREAM_TEST=1", "CC_AGY_STREAM_FAILURE=" + failure}, 200*time.Millisecond, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer s.Close()
			if err := s.Send("prompt-1", "msg", nil, nil); err != nil {
				t.Fatal(err)
			}
			deadline := time.After(3 * time.Second)
			for {
				select {
				case ev := <-s.Events():
					if ev.Type == core.EventError {
						if s.Alive() || ev.Error == nil {
							t.Fatal("failed process is still usable")
						}
						return
					}
				case <-deadline:
					t.Fatal("failed stream left the user waiting")
				}
			}
		})
	}
}

func TestStreamSession_ResultFallbackAndError(t *testing.T) {
	base, err := newAntigravitySession(context.Background(), "echo", nil, t.TempDir(), "", "plan", "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	s := &streamSession{antigravitySession: base, busy: true}
	var ev agyStreamEvent
	_ = json.Unmarshal([]byte(`{"event":"result","result":{"status":"SUCCESS","response":"whole answer","conversation_id":"saved"}}`), &ev)
	s.handleStreamEvent(ev)
	got := <-s.Events()
	if got.Type != core.EventResult || got.Content != "whole answer" || got.SessionID != "saved" || s.busy {
		t.Fatalf("unexpected result: %+v", got)
	}
	s.busy = true
	ev.Result.Status = "ERROR"
	ev.Result.Response = "provider unavailable"
	s.handleStreamEvent(ev)
	got = <-s.Events()
	if got.Type != core.EventError || got.Error == nil || s.busy {
		t.Fatalf("error was not surfaced: %+v", got)
	}
}

func TestStreamSession_StallWatchdog(t *testing.T) {
	start := func(t *testing.T, mode string) *streamSession {
		s, err := newStreamSession(context.Background(), os.Args[0],
			[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			t.TempDir(), "", "default", "resume-123",
			[]string{"CC_AGY_STREAM_TEST=1", "CC_AGY_STREAM_FAILURE=" + mode}, 0, 200*time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		if err := s.Send("prompt-1", "msg", nil, nil); err != nil {
			t.Fatal(err)
		}
		return s
	}

	t.Run("silent model request is stopped", func(t *testing.T) {
		s := start(t, "stall")
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-s.Events():
				if ev.Type == core.EventError {
					if ev.Error == nil || !strings.Contains(ev.Error.Error(), "no progress") || s.Alive() {
						t.Fatalf("stall not reported clearly: %+v alive=%t", ev, s.Alive())
					}
					return
				}
			case <-deadline:
				t.Fatal("stalled turn kept the user waiting")
			}
		}
	})

	t.Run("running tool is progress, not a stall", func(t *testing.T) {
		s := start(t, "long-tool")
		sawTool := false
		sawResult := false
		var answer strings.Builder
		deadline := time.After(5 * time.Second)
		for {
			select {
			case ev := <-s.Events():
				switch ev.Type {
				case core.EventError:
					t.Fatalf("long tool was treated as a stall: %v", ev.Error)
				case core.EventToolUse:
					if ev.ToolName != "run_command" || ev.ToolInput != "sleep 1" {
						t.Fatalf("unexpected tool event: %+v", ev)
					}
					sawTool = true
				case core.EventToolResult:
					if !sawTool || ev.ToolName != "run_command" || ev.ToolSuccess == nil || !*ev.ToolSuccess || ev.ToolResult != "" || ev.Content != "" {
						t.Fatalf("finished tool must report success without output: %+v", ev)
					}
					sawResult = true
				case core.EventText:
					answer.WriteString(ev.Content)
				case core.EventResult:
					answer.WriteString(ev.Content)
					if !sawTool || !sawResult || answer.String() != "answer-1" {
						t.Fatalf("tool progress or answer missing: sawTool=%t sawResult=%t answer=%q", sawTool, sawResult, answer.String())
					}
					return
				}
			case <-deadline:
				t.Fatal("tool turn did not finish")
			}
		}
	})
}

func TestStreamSession_StallWaitsForPendingPermission(t *testing.T) {
	base, err := newAntigravitySession(context.Background(), "echo", nil, t.TempDir(), "", "default", "", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	if base.permissionBridge == nil {
		t.Fatal("default mode must use the permission bridge")
	}
	stopped := make(chan struct{}, 1)
	s := &streamSession{antigravitySession: base, busy: true, stallTimeout: 50 * time.Millisecond,
		cancelProcess: func() { stopped <- struct{}{} }}
	base.permissionBridge.pendingMu.Lock()
	base.permissionBridge.pending["agy-perm-test"] = make(chan core.PermissionResult, 1)
	base.permissionBridge.pendingMu.Unlock()
	s.mu.Lock()
	s.touchLocked()
	s.mu.Unlock()
	select {
	case <-stopped:
		t.Fatal("turn stopped while waiting for a human decision")
	case <-time.After(250 * time.Millisecond):
	}
	base.permissionBridge.pendingMu.Lock()
	delete(base.permissionBridge.pending, "agy-perm-test")
	base.permissionBridge.pendingMu.Unlock()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stall after the decision was not detected")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stalled {
		t.Fatal("stall flag not set")
	}
}

func TestStreamSession_ResumeStartupFailureReturnsStartError(t *testing.T) {
	t.Run("missing conversation", func(t *testing.T) {
		agent, err := New(map[string]any{
			"cmd":      []string{os.Args[0], "-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			"work_dir": t.TempDir(), "mode": "plan", "stream_json": true,
			"env": map[string]any{"CC_AGY_STREAM_TEST": "1", "CC_AGY_STREAM_STARTUP": "not-found"},
		})
		if err != nil {
			t.Fatal(err)
		}
		s, err := agent.StartSession(context.Background(), "missing-123")
		if err == nil {
			_ = s.Close()
			t.Fatal("StartSession succeeded for a missing conversation")
		}
		if !strings.Contains(err.Error(), "conversation not found") {
			t.Fatalf("error = %q, want conversation not found", err)
		}
	})

	t.Run("exit before init", func(t *testing.T) {
		s, err := newStreamSession(context.Background(), os.Args[0],
			[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			t.TempDir(), "", "plan", "missing-123",
			[]string{"CC_AGY_STREAM_TEST=1", "CC_AGY_STREAM_STARTUP=exit-before-init"}, 0, 0)
		if err == nil {
			_ = s.Close()
			t.Fatal("newStreamSession succeeded when process exited before init")
		}
	})

	t.Run("context canceled while waiting for init", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
		defer cancel()
		s, err := newStreamSession(ctx, os.Args[0],
			[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			t.TempDir(), "", "plan", "missing-123",
			[]string{"CC_AGY_STREAM_TEST=1", "CC_AGY_STREAM_STARTUP=hang-before-init"}, 0, 0)
		if err == nil {
			_ = s.Close()
			t.Fatal("newStreamSession succeeded despite canceled startup context")
		}
	})
}

func TestStreamSession_UnsolicitedResultErrorSurfacesSanitizedCause(t *testing.T) {
	s, err := newStreamSession(context.Background(), os.Args[0],
		[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
		t.TempDir(), "", "plan", "",
		[]string{"CC_AGY_STREAM_TEST=1", "CC_AGY_STREAM_STARTUP=idle-provider-error"}, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	select {
	case ev := <-s.Events():
		if ev.Type != core.EventError || ev.Error == nil {
			t.Fatalf("unexpected event: %+v", ev)
		}
		msg := ev.Error.Error()
		if !strings.Contains(msg, "stream session failed (ERROR)") {
			t.Fatalf("error = %q, want sanitized startup result error", msg)
		}
		if strings.Contains(msg, "secret-value") {
			t.Fatalf("error leaked raw provider text: %q", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("unsolicited result error was not surfaced")
	}
}

// #2168: streamSession keeps workspace attachments in .cc-connect/attachments across turns and
// only deletes fallback files written to os.TempDir().
func TestStreamSession_RetainsWorkspaceAttachmentsAfterTurn(t *testing.T) {
	t.Run("workspace attachments survive turn", func(t *testing.T) {
		dir := t.TempDir()
		s, err := newStreamSession(context.Background(), os.Args[0],
			[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			dir, "", "default", "resume-123",
			[]string{"CC_AGY_STREAM_TEST=1"}, 5*time.Second, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		err = s.Send("prompt-1", "msg",
			[]core.ImageAttachment{{MimeType: "image/png", Data: []byte("img-bytes")}},
			[]core.FileAttachment{{FileName: "stream-keep.txt", Data: []byte("doc-bytes")}},
		)
		if err != nil {
			t.Fatal(err)
		}
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev := <-s.Events():
				if ev.Type == core.EventError {
					t.Fatalf("unexpected error: %v", ev.Error)
				}
				if ev.Type == core.EventResult {
					attachDir := filepath.Join(dir, ".cc-connect", "attachments")
					if _, err := os.Stat(filepath.Join(attachDir, "stream-keep.txt")); err != nil {
						t.Fatalf("file attachment deleted after stream turn: %v", err)
					}
					entries, err := os.ReadDir(attachDir)
					if err != nil {
						t.Fatalf("read attachDir: %v", err)
					}
					hasImg := false
					for _, e := range entries {
						if strings.HasPrefix(e.Name(), "img_") && strings.HasSuffix(e.Name(), ".png") {
							hasImg = true
							break
						}
					}
					if !hasImg {
						t.Fatalf("image attachment deleted after stream turn; entries=%v", entries)
					}
					return
				}
			case <-deadline:
				t.Fatal("stream turn did not finish")
			}
		}
	})

	t.Run("tempdir fallback still cleans up", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".cc-connect"), []byte("blocker"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Keep TMPDIR unchanged so the sandbox child check in os.Args[0] passes; use a unique
		// filename in os.TempDir() and ensure cleanup even if the assertion fails.
		fname := fmt.Sprintf("stream-fallback-%d.txt", time.Now().UnixNano())
		fallbackPath := filepath.Join(os.TempDir(), fname)
		t.Cleanup(func() { _ = os.Remove(fallbackPath) })

		s, err := newStreamSession(context.Background(), os.Args[0],
			[]string{"-test.run=^TestStreamSession_ReusesProcessAndSeparatesThoughts$", "--"},
			dir, "", "default", "resume-123",
			[]string{"CC_AGY_STREAM_TEST=1"}, 5*time.Second, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()

		if err := s.Send("prompt-1", "msg", nil, []core.FileAttachment{{FileName: fname, Data: []byte("tmp")}}); err != nil {
			t.Fatal(err)
		}
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev := <-s.Events():
				if ev.Type == core.EventError {
					t.Fatalf("unexpected error: %v", ev.Error)
				}
				if ev.Type == core.EventResult {
					if _, err := os.Stat(fallbackPath); !os.IsNotExist(err) {
						t.Fatalf("fallback temp attachment should be removed after stream turn, got err=%v", err)
					}
					return
				}
			case <-deadline:
				t.Fatal("stream turn did not finish")
			}
		}
	})
}

func TestStreamSession_NeedsRecycleTracksFileBackedCredentialChange(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeQuotaAccount(t, home, "account-a")
	base, err := newAntigravitySession(context.Background(), "echo", nil, t.TempDir(), "", "plan", "resume-123", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	s := &streamSession{
		antigravitySession:        base,
		cancelProcess:             func() {},
		processCredentialIdentity: quotaTokenFileIdentity(""),
	}
	if s.processCredentialIdentity == "" {
		t.Fatal("fixture credential identity missing")
	}
	if !s.Alive() || s.NeedsRecycle() {
		t.Fatalf("same credential: alive=%v needsRecycle=%v, want true/false", s.Alive(), s.NeedsRecycle())
	}

	writeQuotaAccount(t, home, "account-b")
	if !s.NeedsRecycle() {
		t.Fatal("NeedsRecycle did not report file-backed credential change")
	}
	if !s.Alive() || !base.Alive() {
		t.Fatal("credential change must not mark session dead or close it from Alive()")
	}

	// Busy turns are also untouched by Alive(); NeedsRecycle still reports the change
	// without acquiring s.mu or interrupting the process.
	s.busy = true
	if !s.Alive() || !base.Alive() || !s.NeedsRecycle() {
		t.Fatalf("busy turn after credential change: alive=%v baseAlive=%v needsRecycle=%v", s.Alive(), base.Alive(), s.NeedsRecycle())
	}

	// Purging a temporary fallback token file (keyring save) must not trigger recycle.
	for _, p := range quotaTokenFiles(home) {
		_ = os.Remove(p)
	}
	if !s.Alive() || s.NeedsRecycle() {
		t.Fatalf("purged fallback token file: alive=%v needsRecycle=%v, want true/false", s.Alive(), s.NeedsRecycle())
	}
}

func TestStreamSession_AliveAndNeedsRecycleDoNotDeadlockWhenEventBufferFull(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeQuotaAccount(t, home, "account-a")

	dir := t.TempDir()
	base, err := newAntigravitySession(context.Background(), "echo", nil, dir, "", "plan", "resume-123", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer base.Close()
	inbox, _ := setupInbox(dir)
	if inbox != nil {
		defer func() { _ = inbox.Remove() }()
	}
	base.inbox = inbox

	s := &streamSession{
		antigravitySession:        base,
		cancelProcess:             func() {},
		processCredentialIdentity: quotaTokenFileIdentity(""),
		busy:                      true,
	}

	// Fill the 64-slot event channel completely so the next emit blocks.
	for i := 0; i < cap(base.events); i++ {
		base.events <- core.Event{Type: core.EventText, Content: "fill"}
	}

	// Trigger handleStreamEvent on a background goroutine; it will block in s.emit.
	ev := agyStreamEvent{Event: "step_update"}
	ev.Step.Type = "agent_response"
	ev.Step.TextDelta = "blocked-delta"
	handleDone := make(chan struct{})
	go func() {
		defer close(handleDone)
		s.handleStreamEvent(ev)
	}()

	// Switch the file-backed credential while handleStreamEvent is blocked on the full buffer.
	writeQuotaAccount(t, home, "account-b")

	// Alive(), NeedsRecycle(), and SendMidTurn() must all return promptly without deadlocking.
	done := make(chan error, 1)
	go func() {
		if !s.Alive() {
			done <- fmt.Errorf("Alive() returned false while process is alive")
			return
		}
		if !s.NeedsRecycle() {
			done <- fmt.Errorf("NeedsRecycle() returned false after credential change")
			return
		}
		if err := s.SendMidTurn("follow-up", "", nil, nil); err != nil {
			done <- fmt.Errorf("SendMidTurn failed while events buffer full: %w", err)
			return
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Alive/NeedsRecycle/SendMidTurn deadlocked while handleStreamEvent blocked on full event channel")
	}

	// Drain one event so handleStreamEvent finishes cleanly.
	<-base.events
	select {
	case <-handleDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleStreamEvent did not complete after draining event buffer")
	}
}

func TestStreamSession_DoesNotForceFileTokenStorageAndStaysAliveWithoutTokenFile(t *testing.T) {
	if os.Getenv("CC_AGY_STREAM_ENV_TEST") == "1" {
		if out := os.Getenv("CC_AGY_STREAM_ENV_OUT"); out != "" {
			val := "UNSET"
			if v, ok := os.LookupEnv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE"); ok {
				val = v
			}
			_ = os.WriteFile(out, []byte(val), 0o600)
		}
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			fmt.Println(`{"event":"init","conversation_id":"conv-keyring"}`)
			fmt.Println(`{"event":"step_update","step_update":{"step_type":"agent_response","text_delta":"ok"}}`)
			fmt.Println(`{"event":"result","result":{"conversation_id":"conv-keyring","status":"SUCCESS"}}`)
		}
		os.Exit(0)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE", "")
	_ = os.Unsetenv("AGY_CLI_FORCE_FILE_TOKEN_STORAGE")

	dir := t.TempDir()
	envOut := filepath.Join(dir, "stream-env.txt")
	extraArgs := []string{"-test.run=^TestStreamSession_DoesNotForceFileTokenStorageAndStaysAliveWithoutTokenFile$", "--"}
	extraEnv := []string{"CC_AGY_STREAM_ENV_TEST=1", "CC_AGY_STREAM_ENV_OUT=" + envOut}

	s, err := newStreamSession(context.Background(), os.Args[0], extraArgs, dir, "", "yolo", "", extraEnv, 5*time.Second, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()

	if !s.Alive() || s.NeedsRecycle() {
		t.Fatalf("stream session without token file: alive=%v needsRecycle=%v, want true/false", s.Alive(), s.NeedsRecycle())
	}
	if err := s.Send("ping", "", nil, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-s.Events():
			if ev.Type == core.EventError {
				t.Fatalf("unexpected error: %v", ev.Error)
			}
			if ev.Type == core.EventResult {
				got, err := os.ReadFile(envOut)
				if err != nil {
					t.Fatal(err)
				}
				if string(got) != "UNSET" {
					t.Fatalf("stream AGY_CLI_FORCE_FILE_TOKEN_STORAGE = %q, want UNSET", string(got))
				}
				return
			}
		case <-deadline:
			t.Fatal("stream turn did not finish")
		}
	}
}

func newToolStallTestSession(t *testing.T, handler http.HandlerFunc) (*streamSession, <-chan struct{}) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	base, err := newAntigravitySession(context.Background(), "echo", nil, t.TempDir(), "", "yolo", "conv-bg-1", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = base.Close() })
	stopped := make(chan struct{}, 1)
	s := &streamSession{
		antigravitySession: base,
		busy:               true,
		stallTimeout:       50 * time.Millisecond,
		activeTools:        map[int]bool{2: true},
		turn:               streamTurnEvidence{conversationID: "conv-bg-1", start: 0, last: 2, seen: true},
		quota:              &nativeQuota{pid: 123, address: server.URL, csrf: "test-csrf"},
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
		s.finishTurnLocked()
		s.mu.Unlock()
	})
	return s, stopped
}

func testFileURI(path string) string {
	slash := filepath.ToSlash(path)
	if !strings.HasPrefix(slash, "/") {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

func TestStreamSession_StallBehindBackgroundTool(t *testing.T) {
	t.Run("stops stagnant idle cascade behind silent background tool after full interval", func(t *testing.T) {
		taskLog := filepath.Join(t.TempDir(), "silent-task.log")
		if err := os.WriteFile(taskLog, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		idleBehindBgTool := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","taskDetails":{"logUri":%q}},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE","plannerResponse":{"response":"done","stopReason":"STOP_REASON_STOP_PATTERN"}}`+
			`]}}`, testFileURI(taskLog))
		var probes atomic.Int32
		s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			probes.Add(1)
			_, _ = io.WriteString(w, idleBehindBgTool)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("stagnant idle cascade blocked behind silent backgrounded tool was not stopped")
		}
		if probes.Load() < 2 {
			t.Fatalf("probes = %d, want at least 2 intervals before stopping idle cascade with active background tool", probes.Load())
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.stalled {
			t.Fatal("stall flag not set")
		}
	})

	t.Run("stops immediately when idle cascade has no running non-daemon steps", func(t *testing.T) {
		cases := []struct {
			name string
			body string
		}{
			{
				name: "all steps done",
				body: `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
					`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
					`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
					`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE"},` +
					`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}` +
					`]}}`,
			},
			{
				name: "only daemon step running",
				body: `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
					`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
					`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
					`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"toolCall":{"name":"run_command","argumentsJson":"{\"IsDaemon\":true}"}}},` +
					`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}` +
					`]}}`,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				var probes atomic.Int32
				s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
					probes.Add(1)
					_, _ = io.WriteString(w, tc.body)
				})
				select {
				case <-stopped:
				case <-time.After(time.Second):
					t.Fatal("idle cascade without running non-daemon steps was not stopped")
				}
				if got := probes.Load(); got != 1 {
					t.Fatalf("probes = %d, want 1", got)
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if !s.stalled {
					t.Fatal("stall flag not set")
				}
			})
		}
	})

	t.Run("waits while idle cascade has growing background task log and finishes cleanly", func(t *testing.T) {
		taskLog := filepath.Join(t.TempDir(), "active-task.log")
		if err := os.WriteFile(taskLog, []byte("init\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","taskDetails":{"logUri":%q}},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`+
			`]}}`, testFileURI(taskLog))
		var probes atomic.Int32
		s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			n := probes.Add(1)
			f, err := os.OpenFile(taskLog, os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = fmt.Fprintf(f, "line-%d\n", n)
				_ = f.Close()
			}
			_, _ = io.WriteString(w, body)
		})
		select {
		case <-stopped:
			t.Fatal("active background task with growing log was falsely stopped")
		case <-time.After(220 * time.Millisecond):
		}
		if probes.Load() < 3 {
			t.Fatalf("probes = %d, want at least 3 while task log grows", probes.Load())
		}
		// Simulate the background task finishing and the stream resuming to result.
		toolIdx := 2
		var doneEv agyStreamEvent
		doneEv.Event = "step_update"
		doneEv.ConversationID = "conv-bg-1"
		doneEv.Step.ConversationID = "conv-bg-1"
		doneEv.Step.Index = &toolIdx
		doneEv.Step.State = "DONE"
		doneEv.Step.Type = "tool"
		doneEv.Step.ToolName = "run_command"
		s.handleStreamEvent(doneEv)

		var resEv agyStreamEvent
		resEv.Event = "result"
		resEv.ConversationID = "conv-bg-1"
		resEv.Result.ConversationID = "conv-bg-1"
		resEv.Result.Status = "SUCCESS"
		resEv.Result.Response = "completed after background tool"
		s.handleStreamEvent(resEv)

		var gotToolDone, gotResult bool
		deadline := time.After(time.Second)
		for !gotToolDone || !gotResult {
			select {
			case ev := <-s.Events():
				if ev.Type == core.EventToolResult && ev.ToolSuccess != nil && *ev.ToolSuccess {
					gotToolDone = true
				}
				if ev.Type == core.EventResult && ev.Content == "completed after background tool" {
					gotResult = true
				}
			case <-deadline:
				t.Fatalf("did not receive completion events: toolDone=%v result=%v", gotToolDone, gotResult)
			}
		}
		if !s.Alive() {
			t.Fatal("session should remain alive after background tool turn completes")
		}
	})

	t.Run("waits while idle cascade advances steps behind background tool", func(t *testing.T) {
		var n atomic.Int32
		n.Store(3)
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			total := int(n.Add(1))
			steps := []string{
				`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"}`,
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`,
				`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}`,
			}
			for len(steps) < total {
				steps = append(steps, `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`)
			}
			fmt.Fprintf(w, `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":%d,"trajectory":{"cascadeId":"conv-bg-1","steps":[%s]}}`,
				total, strings.Join(steps, ","))
		})
		select {
		case <-stopped:
			t.Fatal("advancing idle cascade behind backgrounded tool was falsely stopped")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("waits for unexpired finite schedule timer and stops after expiry if stagnant", func(t *testing.T) {
		t.Run("unexpired", func(t *testing.T) {
			started := time.Now().Add(-10 * time.Second).UTC().Format(time.RFC3339Nano)
			body := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[`+
				`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
				`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"startedAt":%q,"toolCall":{"name":"schedule","argumentsJson":"{\"DurationSeconds\":60,\"Prompt\":\"check\"}"}}},`+
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`+
				`]}}`, started)
			_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.WriteString(w, body)
			})
			select {
			case <-stopped:
				t.Fatal("unexpired finite schedule timer was falsely stopped")
			case <-time.After(220 * time.Millisecond):
			}
		})

		t.Run("expired and stagnant", func(t *testing.T) {
			started := time.Now().Add(-2 * time.Minute).UTC().Format(time.RFC3339Nano)
			body := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[`+
				`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
				`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","metadata":{"startedAt":%q,"toolCall":{"name":"schedule","argumentsJson":"{\"DurationSeconds\":60,\"Prompt\":\"check\"}"}}},`+
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`+
				`]}}`, started)
			var probes atomic.Int32
			_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
				probes.Add(1)
				_, _ = io.WriteString(w, body)
			})
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("expired stagnant schedule timer was not stopped")
			}
			if probes.Load() < 2 {
				t.Fatalf("probes = %d, want at least 2 after expiry", probes.Load())
			}
		})
	})

	t.Run("does not stop on running to idle transition without a full stagnant interval", func(t *testing.T) {
		const runningModel = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		const idleAfterModel = `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}` +
			`]}}`
		var probes atomic.Int32
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			if probes.Add(1) == 1 {
				_, _ = io.WriteString(w, runningModel)
				return
			}
			_, _ = io.WriteString(w, idleAfterModel)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("stagnant cascade after running->idle transition was not stopped")
		}
		if got := probes.Load(); got < 3 {
			t.Fatalf("probes = %d, want at least 3 (transition itself must not stop)", got)
		}
	})

	t.Run("stops hung later planner step even when background task log keeps growing", func(t *testing.T) {
		taskLog := filepath.Join(t.TempDir(), "noisy-bg.log")
		if err := os.WriteFile(taskLog, []byte("init\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		body := fmt.Sprintf(`{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[`+
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},`+
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING","taskDetails":{"logUri":%q}},`+
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_RUNNING"}`+
			`]}}`, testFileURI(taskLog))
		var probes atomic.Int32
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			n := probes.Add(1)
			f, err := os.OpenFile(taskLog, os.O_APPEND|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = fmt.Fprintf(f, "bg-%d\n", n)
				_ = f.Close()
			}
			_, _ = io.WriteString(w, body)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("hung planner step was masked by noisy background task log")
		}
		if got := probes.Load(); got < 2 {
			t.Fatalf("probes = %d, want at least 2", got)
		}
	})

	t.Run("stops when later non-tool step stalls behind background tool", func(t *testing.T) {
		const hungLaterModel = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		var probes atomic.Int32
		s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			probes.Add(1)
			_, _ = io.WriteString(w, hungLaterModel)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("stalled later model step behind backgrounded tool was not stopped")
		}
		if probes.Load() < 2 {
			t.Fatalf("probes = %d, want at least 2 intervals before treating running cascade as stalled", probes.Load())
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if !s.stalled {
			t.Fatal("stall flag not set")
		}
	})

	t.Run("waits for foreground tool at frontier", func(t *testing.T) {
		const fgTool = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":3,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, fgTool)
		})
		select {
		case <-stopped:
			t.Fatal("foreground tool at frontier was treated as a stall")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("waits while cascade advances behind background tool", func(t *testing.T) {
		var n atomic.Int32
		n.Store(3)
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			total := int(n.Add(1))
			steps := []string{
				`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"}`,
				`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`,
				`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}`,
			}
			for len(steps) < total {
				steps = append(steps, `{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}`)
			}
			fmt.Fprintf(w, `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":%d,"trajectory":{"cascadeId":"conv-bg-1","steps":[%s]}}`,
				total, strings.Join(steps, ","))
		})
		select {
		case <-stopped:
			t.Fatal("advancing cascade behind backgrounded tool was treated as a stall")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("waits when a later foreground tool is running", func(t *testing.T) {
		const laterTool = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":5,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, laterTool)
		})
		select {
		case <-stopped:
			t.Fatal("later running tool behind backgrounded tool was treated as a stall")
		case <-time.After(220 * time.Millisecond):
		}
	})

	t.Run("keeps waiting when trajectory probe fails", func(t *testing.T) {
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "unavailable", http.StatusInternalServerError)
		})
		select {
		case <-stopped:
			t.Fatal("failed trajectory probe stopped a running tool")
		case <-time.After(220 * time.Millisecond):
		}
	})
}

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestStreamSession_StallHardening(t *testing.T) {
	const idleBehindBgTool = `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
		`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
		`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
		`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
		`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}` +
		`]}}`

	t.Run("marks session dead on stall stop before process exits", func(t *testing.T) {
		s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, idleBehindBgTool)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("stalled turn was not stopped")
		}
		if s.Alive() {
			t.Fatal("session stayed alive after stall stop committed")
		}
		// Simulate a late result clearing busy before readStream finishes.
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
		if err := s.Send("next", "", nil, nil); err == nil {
			t.Fatal("Send reused a session that was already marked stalled")
		}
	})

	t.Run("does not build stall baseline while later foreground tool is running", func(t *testing.T) {
		const runningLaterTool = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":5,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		const doneLaterTool = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":5,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE"}` +
			`]}}`
		var probes atomic.Int32
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			if probes.Add(1) == 1 {
				_, _ = io.WriteString(w, runningLaterTool)
				return
			}
			_, _ = io.WriteString(w, doneLaterTool)
		})
		select {
		case <-stopped:
		case <-time.After(time.Second):
			t.Fatal("stalled turn after later tool completion was not stopped")
		}
		if got := probes.Load(); got < 3 {
			t.Fatalf("probes = %d, want at least 3 (running tool must not seed baseline)", got)
		}
	})

	t.Run("logs content-free warning when trajectory probe fails", func(t *testing.T) {
		var logBuf lockedBuffer
		prev := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelWarn})))
		t.Cleanup(func() { slog.SetDefault(prev) })

		var probes atomic.Int32
		secondProbe := make(chan struct{})
		_, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			if probes.Add(1) == 2 {
				close(secondProbe)
			}
			http.Error(w, "sensitive-rpc-body", http.StatusInternalServerError)
		})
		select {
		case <-secondProbe:
		case <-time.After(time.Second):
			t.Fatal("did not observe retry probe after failure")
		}
		select {
		case <-stopped:
			t.Fatal("failed trajectory probe stopped a running tool")
		default:
		}
		got := logBuf.String()
		if !strings.Contains(got, "antigravity: stall trajectory probe failed") || !strings.Contains(got, "error=") {
			t.Fatalf("probe failure warning missing from log: %q", got)
		}
		if strings.Contains(got, "sensitive-rpc-body") {
			t.Fatalf("probe failure log leaked response body: %q", got)
		}
	})

	t.Run("ignores stale probe result after turn generation changes", func(t *testing.T) {
		const idleAllDone = `{"status":"CASCADE_RUN_STATUS_IDLE","numTotalSteps":4,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"}` +
			`]}}`
		const fgTool = `{"status":"CASCADE_RUN_STATUS_RUNNING","numTotalSteps":3,"trajectory":{"cascadeId":"conv-bg-1","steps":[` +
			`{"type":"CORTEX_STEP_TYPE_USER_INPUT","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_PLANNER_RESPONSE","status":"CORTEX_STEP_STATUS_DONE"},` +
			`{"type":"CORTEX_STEP_TYPE_GENERIC","status":"CORTEX_STEP_STATUS_RUNNING"}` +
			`]}}`
		var probes atomic.Int32
		inProbe := make(chan struct{})
		release := make(chan struct{})
		releaseProbe := sync.OnceFunc(func() { close(release) })
		defer releaseProbe()
		s, stopped := newToolStallTestSession(t, func(w http.ResponseWriter, r *http.Request) {
			if probes.Add(1) == 1 {
				close(inProbe)
				<-release
				_, _ = io.WriteString(w, idleAllDone)
				return
			}
			_, _ = io.WriteString(w, fgTool)
		})
		select {
		case <-inProbe:
		case <-time.After(time.Second):
			t.Fatal("initial trajectory probe did not start")
		}
		// Finish the old turn and start a new turn with a fresh stallTimer while
		// the first probe is still in flight.
		s.mu.Lock()
		s.finishTurnLocked()
		s.busy = true
		s.activeTools = map[int]bool{2: true}
		s.touchLocked()
		// Keep lastProgress past stallTimeout so the stale probe cannot exit via
		// rearmIfWaiting() and must be rejected by the s.stallTimer != timer guard.
		s.lastProgress = time.Now().Add(-time.Hour)
		s.mu.Unlock()
		releaseProbe()

		select {
		case <-stopped:
			t.Fatal("stale probe from previous turn stopped the new turn")
		case <-time.After(220 * time.Millisecond):
		}
		s.mu.Lock()
		stalled := s.stalled
		s.mu.Unlock()
		if stalled || !s.Alive() {
			t.Fatalf("new turn affected by stale probe: stalled=%v alive=%v", stalled, s.Alive())
		}
	})
}
