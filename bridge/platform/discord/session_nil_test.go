package discord

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

// Sending before the Discord session exists must return an error, not panic.
func TestSendWithoutSessionReturnsError(t *testing.T) {
	p := &Platform{}
	rc := replyContext{channelID: "1"}
	if err := p.Send(context.Background(), rc, "hi"); err == nil {
		t.Fatal("Send without session succeeded")
	}
	if err := p.Reply(context.Background(), rc, "hi"); err == nil {
		t.Fatal("Reply without session succeeded")
	}
}

// Resolving a channel name before the Discord session exists must return
// platform-not-ready, not panic inside discordgo.
func TestResolveChannelNameWithoutSessionReturnsNotReady(t *testing.T) {
	p := &Platform{}
	name, err := p.ResolveChannelName("1")
	if !errors.Is(err, core.ErrPlatformNotReady) {
		t.Fatalf("ResolveChannelName error = %v, want ErrPlatformNotReady", err)
	}
	if name != "1" {
		t.Fatalf("ResolveChannelName name = %q, want the channel id", name)
	}
}

func TestResolveChannelNameWithSessionResolvesAndCaches(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/channels/123") {
			http.NotFound(w, r)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"123","name":"inbox"}`))
	}))
	defer server.Close()

	p := &Platform{session: newTestDiscordSession(t, server)}
	for range 2 {
		name, err := p.ResolveChannelName("123")
		if err != nil {
			t.Fatalf("ResolveChannelName error = %v", err)
		}
		if name != "inbox" {
			t.Fatalf("ResolveChannelName name = %q, want inbox", name)
		}
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("REST requests = %d, want 1 cached lookup", got)
	}
}
