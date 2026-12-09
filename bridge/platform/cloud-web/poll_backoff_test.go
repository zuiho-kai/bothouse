package cloudweb

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A rejected long poll (e.g. a revoked token) must be visible at the default log level.
func TestLongPollFailureWarnsAtDefaultLevel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == defaultRegister {
			_ = json.NewEncoder(w).Encode(wireRegisterAck{Type: "register_ack", OK: true, Capabilities: allCapabilities})
			return
		}
		http.Error(w, "invalid token", http.StatusUnauthorized)
	}))
	defer srv.Close()

	logs := &syncBuffer{}
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelInfo})))
	defer slog.SetDefault(prev)

	tp := newPollTransport(srv.URL, "bad", "bot", "", "", "", 1000)
	if err := tp.Start(context.Background(), func([]byte) {}); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tp.Stop() }()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if out := logs.String(); strings.Contains(out, "level=WARN") && strings.Contains(out, "401") {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no WARN for rejected long poll; logs:\n%s", logs.String())
}
