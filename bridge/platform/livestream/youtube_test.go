package livestream

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type youtubeTransport func(*http.Request) (*http.Response, error)

func (transport youtubeTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func youtubeResponse(body string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
}

func TestYouTubeRoomSkipsHistoryAndAdmitsByChannel(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", "fixture-only")
	synctest.Test(t, func(t *testing.T) {
		const history = `{"id":"old","snippet":{"type":"textMessageEvent","authorChannelId":"UC_ok","textMessageDetails":{"messageText":"history"}}}`
		pages := []string{
			`{"nextPageToken":"one+&=","pollingIntervalMillis":3200,"items":[` + history + `]}`,
			`{"nextPageToken":"two","pollingIntervalMillis":5500,"items":[` + history + `,
				{"id":"other","authorDetails":{"displayName":"UC_ok"},"snippet":{"type":"textMessageEvent","authorChannelId":"UC_other","textMessageDetails":{"messageText":"unauthorized"}}},
				{"id":"paid","snippet":{"type":"superChatEvent","authorChannelId":"UC_ok","textMessageDetails":{"messageText":"paid"}}},
				{"id":"new","snippet":{"type":"textMessageEvent","authorChannelId":"UC_ok","displayMessage":"ignore","textMessageDetails":{"messageText":"hello"}}}]}`,
			`{"offlineAt":"2026-01-01T00:00:00Z"}`,
		}
		start := time.Now()
		calls := 0
		source := YouTubeSource{ChatID: "chat=", transport: youtubeTransport(func(request *http.Request) (*http.Response, error) {
			if calls >= len(pages) {
				t.Fatal("polled after offlineAt")
			}
			query := request.URL.Query()
			if request.Method != http.MethodGet || request.Body != nil || request.URL.Scheme != "https" ||
				request.URL.Host != "youtube.googleapis.com" || request.URL.Path != "/youtube/v3/liveChat/messages" ||
				query.Get("liveChatId") != "chat=" || query.Get("part") != "id,snippet" || query.Has("key") ||
				request.Header.Get("X-Goog-Api-Key") != "fixture-only" || request.Header.Get("Authorization") != "" {
				t.Fatal("unexpected request or credentials")
			}
			if query.Get("pageToken") != []string{"", "one+&=", "two"}[calls] || query.Has("pageToken") != (calls > 0) ||
				time.Since(start) < time.Duration([]int{0, 3200, 8700}[calls])*time.Millisecond {
				t.Fatal("incorrect cursor or early poll")
			}
			calls++
			return youtubeResponse(pages[calls-1]), nil
		})}
		options, err := ParseOptions(source.Name(), map[string]any{"allow_from": "UC_ok"}, validChannelID)
		if err != nil {
			t.Fatal(err)
		}
		queue, err := NewQueue(options.Queue)
		if err != nil {
			t.Fatal(err)
		}
		if err := NewRoom(source, options).runSource(t.Context(), source, queue); err != nil {
			t.Fatal(err)
		}
		entry, ok := queue.Pop()
		if calls != 3 || !ok || entry.Message != (Message{ID: "new", ViewerID: "UC_ok", Text: "hello"}) || !queue.empty() {
			t.Fatalf("unexpected queue result after %d calls: %+v", calls, entry)
		}
	})
}

func TestYouTubeStopsDuringWaitOrRequest(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", "")
	synctest.Test(t, func(t *testing.T) {
		for _, phase := range []string{"poll", "request", "backoff"} {
			ctx, cancel := context.WithCancel(t.Context())
			start := time.Now()
			time.AfterFunc(time.Second, cancel)
			calls, ready := 0, 0
			source := YouTubeSource{ChatID: "chat", transport: youtubeTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if request.Header.Get("X-Goog-Api-Key") != "" || request.URL.Query().Has("key") {
					t.Fatal("unexpected key")
				}
				switch phase {
				case "backoff":
					return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"60"}}, Body: http.NoBody}, nil
				case "request":
					<-request.Context().Done()
					return nil, request.Context().Err()
				}
				return youtubeResponse(`{"pollingIntervalMillis":60000,"nextPageToken":"later"}`), nil
			})}
			err := source.Run(ctx, func() { ready++ }, func(Message) { t.Fatal("unexpected chat") })
			cancel()
			if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != time.Second ||
				(phase != "poll" && ready != 0) || (phase == "poll" && ready != 1) {
				t.Fatalf("cancellation failed: calls=%d ready=%d err=%v", calls, ready, err)
			}
		}
	})
}

func TestYouTubeFailureCancelsPreviewWithoutLeakingDetails(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", "fixture-only")
	for _, failure := range []string{"redirect", "denied", "malformed", "no token", "no interval"} {
		t.Run(failure, func(t *testing.T) {
			calls := 0
			source := YouTubeSource{ChatID: "chat", transport: youtubeTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					t.Fatal("redirect or retry")
				}
				response := youtubeResponse("fixture-only")
				switch failure {
				case "redirect":
					response.StatusCode = http.StatusTemporaryRedirect
					response.Header = http.Header{"Location": {"https://example.invalid/"}}
				case "denied":
					response.StatusCode = http.StatusForbidden
				case "no token":
					return youtubeResponse(`{"pollingIntervalMillis":1}`), nil
				case "no interval":
					return youtubeResponse(`{"nextPageToken":"fixture-only"}`), nil
				}
				return response, nil
			})}
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			live := livePreviewSource{Source: source, cancel: cancel}
			err := live.Run(ctx, func() { t.Fatal("unexpected ready") }, func(Message) { t.Fatal("unexpected chat") })
			if err == nil || calls != 1 || context.Cause(ctx) != err || strings.Contains(err.Error(), "fixture-only") {
				t.Fatal("expected a sanitized failure and immediate cancellation")
			}
		})
	}
}

func TestYouTubeRetriesTransientFailuresAtCurrentCursor(t *testing.T) {
	t.Setenv("YOUTUBE_API_KEY", "fixture-only")
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		calls, ready := 0, 0
		source := YouTubeSource{ChatID: "chat", transport: youtubeTransport(func(request *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return youtubeResponse(`{"nextPageToken":"saved","pollingIntervalMillis":3000}`), nil
			}
			if request.URL.Query().Get("pageToken") != "saved" {
				t.Fatal("lost live chat cursor during retry")
			}
			switch calls {
			case 2:
				return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"7"}}, Body: http.NoBody}, nil
			case 3:
				if time.Since(start) < 10*time.Second {
					t.Fatal("retried before Retry-After")
				}
				return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
			case 4:
				return nil, errors.New("network unavailable")
			default:
				return youtubeResponse(`{"offlineAt":"2026-01-01T00:00:00Z"}`), nil
			}
		})}
		err := source.Run(t.Context(), func() { ready++ }, func(Message) { t.Fatal("unexpected chat") })
		if err != nil || calls != 5 || ready != 1 || time.Since(start) < 16*time.Second {
			t.Fatalf("calls=%d ready=%d elapsed=%v err=%v", calls, ready, time.Since(start), err)
		}
	})
}
