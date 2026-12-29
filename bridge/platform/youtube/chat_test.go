package youtube

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

const (
	videoResponse = `{"items":[{"liveStreamingDetails":{"activeLiveChatId":"test-chat"}}]}`
	testKey       = "test-api-key"
)

type youtubeResponse struct {
	path, token      string
	query            url.Values
	status           int
	retryAfter, body string
}

// scriptedClient checks the actual HTTP requests and returns fixture responses.
func scriptedClient(t *testing.T, script ...youtubeResponse) (*Client, *[]time.Duration) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		index := int(requests.Add(1) - 1)
		if index >= len(script) {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		step := script[index]
		query := r.URL.Query()
		if r.Method != http.MethodGet || r.URL.Path != step.path || query.Get("pageToken") != step.token {
			t.Errorf("request %d = %s %s with page token %q, want GET %s with %q", index, r.Method, r.URL.Path, query.Get("pageToken"), step.path, step.token)
		}
		if r.Header.Get("X-Goog-Api-Key") != testKey || query.Has("key") {
			t.Error("request should send the API key only in the header")
		}
		switch {
		case step.query != nil:
			for key, want := range step.query {
				if !slices.Equal(query[key], want) {
					t.Errorf("request %d: %s = %q, want %q", index, key, query[key], want)
				}
			}
		case step.path == "/videos":
			if query.Get("id") != "test-video" || query.Get("part") != "snippet,liveStreamingDetails" || !strings.Contains(query.Get("fields"), "liveBroadcastContent") {
				t.Errorf("video lookup query = %v", query)
			}
		case step.path == "/liveChat/messages":
			if query.Get("liveChatId") != "test-chat" || query.Get("part") != "snippet,authorDetails" {
				t.Errorf("chat query = %v", query)
			}
		}
		if step.retryAfter != "" {
			w.Header().Set("Retry-After", step.retryAfter)
		}
		if step.status != 0 {
			w.WriteHeader(step.status)
		}
		fmt.Fprint(w, step.body)
	}))
	t.Cleanup(func() {
		server.Close()
		if got := int(requests.Load()); got != len(script) {
			t.Errorf("sent %d requests, want %d", got, len(script))
		}
	})
	client, err := New(testKey)
	if err != nil {
		t.Fatal(err)
	}
	client.baseURL = server.URL
	var waits []time.Duration
	client.wait = func(ctx context.Context, delay time.Duration) error {
		waits = append(waits, delay)
		return ctx.Err()
	}
	return client, &waits
}

func TestPollPaginatesAndRetriesWithoutReplaying(t *testing.T) {
	client, waits := scriptedClient(t,
		youtubeResponse{path: "/videos", body: videoResponse},
		youtubeResponse{path: "/liveChat/messages", body: `{"nextPageToken":"first+/=","pollingIntervalMillis":1200,"items":[
			{"id":"old","authorDetails":{"channelId":"viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"before startup"}}}
		]}`},
		youtubeResponse{path: "/liveChat/messages", token: "first+/=", status: http.StatusForbidden, body: `{"error":{"errors":[{"reason":"rateLimitExceeded"}]}}`},
		youtubeResponse{path: "/liveChat/messages", token: "first+/=", status: http.StatusTooManyRequests, retryAfter: "7"},
		youtubeResponse{path: "/liveChat/messages", token: "first+/=", body: `{"nextPageToken":"second","pollingIntervalMillis":2400,"items":[
			{"id":"one","authorDetails":{"channelId":"viewer","displayName":"Viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"hello 🌏"}}},
			{"id":"moderation","authorDetails":{"channelId":"mod"},"snippet":{"type":"messageDeletedEvent","displayMessage":"deleted"}},
			{"id":"missing-author","snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"ignore me"}}},
			{"id":"two","authorDetails":{"channelId":"supporter","displayName":"Supporter"},"snippet":{"type":"superChatEvent","superChatDetails":{"userComment":"great stream"}}}
		]}`},
		youtubeResponse{path: "/liveChat/messages", token: "second", body: `{"offlineAt":"2026-12-09T12:00:00Z","items":[
			{"id":"one","authorDetails":{"channelId":"viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"hello 🌏"}}},
			{"id":"old","authorDetails":{"channelId":"viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"before startup"}}},
			{"id":"three","authorDetails":{"channelId":"viewer","displayName":"Viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"bye"}}}
		]}`},
	)
	var problems []string
	client.retry = func(err error) {
		if err == nil {
			problems = append(problems, "recovered")
			return
		}
		problems = append(problems, youtubeProblem(err))
	}
	var got []livestream.Message
	src := &source{client: client, videoID: "test-video"}
	ready := false
	if err := src.Run(t.Context(), func() {
		if ready {
			t.Error("reported readiness twice")
		}
		ready = true
	}, func(msg livestream.Message) {
		if !ready {
			t.Error("emitted before readiness")
		}
		got = append(got, msg)
	}); err != nil {
		t.Fatal(err)
	}
	want := []livestream.Message{
		{ID: "one", ViewerName: "Viewer", Kind: livestream.Chat, ViewerID: "viewer", Text: "hello 🌏"},
		{ID: "two", ViewerName: "Supporter", Kind: livestream.PaidChat, ViewerID: "supporter", Text: "great stream"},
		{ID: "three", ViewerName: "Viewer", Kind: livestream.Chat, ViewerID: "viewer", Text: "bye"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("messages = %+v, want %+v", got, want)
	}
	if !slices.Equal(problems, []string{"rateLimited", "rateLimited", "recovered"}) {
		t.Errorf("dashboard retry events = %q", problems)
	}
	wantWaits := []time.Duration{1200 * time.Millisecond, 1200 * time.Millisecond, 7 * time.Second, 2400 * time.Millisecond}
	if !slices.Equal(*waits, wantWaits) {
		t.Errorf("waits = %v, want %v", *waits, wantWaits)
	}
}

func TestSourceClassifiesInactiveChatAndAPIFailures(t *testing.T) {
	tests := []struct {
		name      string
		script    []youtubeResponse
		want      error
		wantText  string
		permanent bool
	}{
		{
			name:      "no active chat",
			script:    []youtubeResponse{{path: "/videos", body: `{"items":[{"liveStreamingDetails":{}}]}`}},
			want:      ErrNoActiveChat,
			permanent: true,
		},
		{
			name: "ended",
			script: []youtubeResponse{
				{path: "/videos", body: videoResponse},
				{path: "/liveChat/messages", status: http.StatusForbidden, body: `{"error":{"errors":[{"reason":"liveChatEnded"}]}}`},
			},
		},
		{
			name: "daily quota",
			script: []youtubeResponse{
				{path: "/videos", body: videoResponse},
				{path: "/liveChat/messages", status: http.StatusForbidden, body: `{"error":{"message":"test-api-key","errors":[{"reason":"quotaExceeded"}]}}`},
			},
			wantText:  "HTTP 403 (quotaExceeded)",
			permanent: true,
		},
		{
			name: "missing cursor",
			script: []youtubeResponse{
				{path: "/videos", body: videoResponse},
				{path: "/liveChat/messages", body: `{"pollingIntervalMillis":5000}`},
			},
			wantText: "missing its next page token",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			client, waits := scriptedClient(t, tt.script...)
			src := &source{client: client, videoID: "test-video"}
			err := src.Run(t.Context(), func() { t.Error("reported ready without an active page") }, func(msg livestream.Message) {
				t.Errorf("unexpected message: %+v", msg)
			})
			permanent := reflect.TypeOf(err) == reflect.TypeOf(livestream.Permanent(ErrNoActiveChat))
			if permanent != tt.permanent {
				t.Errorf("error = %v, permanent = %t, want %t", err, permanent, tt.permanent)
			}
			if tt.wantText == "" {
				if !errors.Is(err, tt.want) {
					t.Errorf("error = %v, want %v", err, tt.want)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.wantText) || strings.Contains(err.Error(), testKey) {
				t.Errorf("expected error containing %q with credentials omitted", tt.wantText)
			}
			if len(*waits) != 0 {
				t.Errorf("unexpected retry waits: %v", *waits)
			}
		})
	}
}

func TestPollCancellationInterruptsRetryAfterWait(t *testing.T) {
	client, _ := scriptedClient(t,
		youtubeResponse{path: "/videos", body: videoResponse},
		youtubeResponse{path: "/liveChat/messages", status: http.StatusTooManyRequests, retryAfter: "60"},
	)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	client.wait = func(ctx context.Context, delay time.Duration) error {
		if delay != time.Minute {
			t.Errorf("delay = %v, want 1m", delay)
		}
		cancel()
		return waitContext(ctx, delay)
	}
	if err := client.Poll(ctx, "test-video", func(livestream.Message) {}); !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
}

func TestYouTubeRegistersRoomWithChannelIDs(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", testKey)
	opts := map[string]any{"video_id": "test-video", "allow_from": "@viewer"}
	if _, err := core.CreatePlatform("youtube", opts); err == nil || !strings.Contains(err.Error(), "allow_from") {
		t.Fatalf("invalid channel ID: got %v", err)
	}
	for _, allowFrom := range []string{"UCaaaaaaaaaaaaaaaaaaaaaa", "all"} {
		opts["allow_from"] = allowFrom
		p, err := core.CreatePlatform("youtube", opts)
		if err != nil {
			t.Fatalf("allow_from = %q: %v", allowFrom, err)
		}
		if _, ok := p.(*livestream.Room); !ok {
			t.Fatalf("platform = %T, want shared room", p)
		}
	}
}
