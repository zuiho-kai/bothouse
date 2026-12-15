package core

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCLILoginManagerSucceedsWhenDetected(t *testing.T) {
	var logged atomic.Bool
	var refreshes atomic.Int32
	m := newCLILoginManager()
	m.poll = 10 * time.Millisecond
	m.findBin = func(context.Context, string) string { return "/usr/local/bin/codex" }
	m.isIn = func(context.Context, string) bool { return logged.Load() }
	m.run = func(ctx context.Context, bin string, args []string, sink io.Writer) error {
		if bin != "/usr/local/bin/codex" || strings.Join(args, " ") != "login" {
			t.Fatalf("unexpected command: %s %v", bin, args)
		}
		logged.Store(true)
		<-ctx.Done()
		return ctx.Err()
	}

	v := m.start("codex", func() { refreshes.Add(1) })
	if v.State != "running" {
		t.Fatalf("start = %+v, want running", v)
	}
	for i := 0; i < 50; i++ {
		v = m.view("codex")
		if v.State != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v.State != "logged_in" {
		t.Fatalf("final view = %+v, want logged_in", v)
	}
	if got := refreshes.Load(); got != 1 {
		t.Fatalf("login refreshes = %d, want 1", got)
	}
}

func TestCLILoginManagerReportsFailureAndTypedFallback(t *testing.T) {
	m := newCLILoginManager()
	m.poll = 10 * time.Millisecond
	m.findBin = func(context.Context, string) string { return "/usr/local/bin/claude" }
	m.isIn = func(context.Context, string) bool { return false }
	m.run = func(ctx context.Context, bin string, args []string, sink io.Writer) error {
		io.WriteString(sink, "Error: no browser available\n")
		return errors.New("exit status 1")
	}

	m.start("claudecode", func() { t.Error("failed login triggered refresh") })
	var v cliLoginView
	for i := 0; i < 50; i++ {
		v = m.view("claudecode")
		if v.State != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if v.State != "failed" || !strings.Contains(v.Error, "no browser") || v.Typed != "claude" {
		t.Fatalf("failed view = %+v", v)
	}
}

func TestSetupCLILoginEndpointValidation(t *testing.T) {
	s := &ManagementServer{}
	req := httptest.NewRequest(http.MethodGet, "/setup/cli/login?agent_type=unknown", nil)
	w := httptest.NewRecorder()
	s.handleSetupCLILogin(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("unknown cli status = %d", w.Code)
	}

	req = httptest.NewRequest(http.MethodGet, "/setup/cli/login?agent_type=codex", nil)
	w = httptest.NewRecorder()
	s.handleSetupCLILogin(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"state":"idle"`) {
		t.Fatalf("codex idle = %d %s", w.Code, w.Body.String())
	}
}
