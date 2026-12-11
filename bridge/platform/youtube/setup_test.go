package youtube

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestParseBroadcast(t *testing.T) {
	const id = "dQw4w9WgXcQ"
	for input, want := range map[string]string{
		id: id,
		"https://www.youtube.com/watch?v=" + id + "&t=15": id,
		"https://youtube.com/live/" + id + "?si=test":     id,
		"https://youtu.be/" + id:                          id,
		"https://youtube.com.example.com/watch?v=" + id:   "",
		"https://www.youtube.com/@creator/live":           "",
	} {
		if got := parseBroadcast(input); got != want {
			t.Errorf("parseBroadcast(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestYouTubeSetupChecksPublicChatAndResolvesHandles(t *testing.T) {
	const id = "UCaaaaaaaaaaaaaaaaaaaaaa"
	wantPaths := []string{"/videos", "/liveChat/messages", "/channels"}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(calls.Add(1) - 1)
		if index >= len(wantPaths) || r.URL.Path != wantPaths[index] {
			t.Errorf("unexpected request %d: %s", index, r.URL.Path)
		}
		if r.Header.Get("X-Goog-Api-Key") != testKey || r.URL.Query().Has("key") {
			t.Error("API key must be carried only in the request header")
		}
		switch r.URL.Path {
		case "/videos":
			fmt.Fprint(w, `{"items":[{"snippet":{"title":"Test stream","channelTitle":"Test host","liveBroadcastContent":"live"},"liveStreamingDetails":{"activeLiveChatId":"test-chat"}}]}`)
		case "/liveChat/messages":
			if r.URL.Query().Get("liveChatId") != "test-chat" {
				t.Error("chat lookup did not use the broadcast's chat ID")
			}
			fmt.Fprint(w, `{"nextPageToken":"current"}`)
		case "/channels":
			if r.URL.Query().Get("forHandle") != "@host" {
				t.Error("channel lookup did not use the trusted handle")
			}
			fmt.Fprintf(w, `{"items":[{"id":%q}]}`, id)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()

	client, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	client.baseURL = server.URL
	status, allowed := client.checkBroadcast(context.Background(), core.YouTubeSetupStatus{VideoID: "dQw4w9WgXcQ"}, "@host, "+id)
	if status.Code != "ready" || status.Title != "Test stream" || status.Channel != "Test host" || allowed != id {
		t.Fatalf("status = %+v, allow_from = %q", status, allowed)
	}
	if calls.Load() != int32(len(wantPaths)) {
		t.Fatalf("sent %d requests, want %d", calls.Load(), len(wantPaths))
	}
}

func TestPollWaitsForScheduledBroadcast(t *testing.T) {
	client, waits := scriptedClient(t,
		youtubeResponse{path: "/videos", body: `{"items":[{"snippet":{"liveBroadcastContent":"upcoming"}}]}`},
		youtubeResponse{path: "/videos", body: videoResponse},
		youtubeResponse{path: "/liveChat/messages", body: `{"nextPageToken":"first","pollingIntervalMillis":1000}`},
		youtubeResponse{path: "/liveChat/messages", token: "first", body: `{"offlineAt":"2026-12-09T12:00:00Z"}`},
	)
	ready := 0
	err := client.poll(context.Background(), "test-video", func() { ready++ }, func(livestream.Message) {
		t.Error("unexpected message")
	})
	if err != nil || ready != 1 || !slices.Equal(*waits, []time.Duration{upcomingCheckInterval, time.Second}) {
		t.Fatalf("poll = %v, ready = %d, waits = %v", err, ready, *waits)
	}
}
