package youtube

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestChannelDiscoveryWaitsAndRoutesSuccessiveBroadcasts(t *testing.T) {
	const (
		channel = "UCcccccccccccccccccccccc"
		viewer  = "UCaaaaaaaaaaaaaaaaaaaaaa"
		first   = "aaaaaaaaaaa"
		second  = "bbbbbbbbbbb"
		private = "ccccccccccc"
		older   = "00000000000"
	)
	search := func(items string) youtubeResponse {
		return youtubeResponse{path: "/search", query: url.Values{
			"channelId": {channel}, "eventType": {"live"}, "type": {"video"},
		}, body: `{"items":[` + items + `]}`}
	}
	videos := func(ids, items string) youtubeResponse {
		return youtubeResponse{path: "/videos", query: url.Values{"id": {ids}}, body: `{"items":[` + items + `]}`}
	}
	item := func(video string) string { return fmt.Sprintf(`{"id":{"videoId":%q}}`, video) }
	details := func(video, chat, visibility, started string) string {
		return fmt.Sprintf(`{"id":%q,"snippet":{"channelId":%q},"status":{"privacyStatus":%q},"liveStreamingDetails":{"activeLiveChatId":%q,"actualStartTime":%q}}`, video, channel, visibility, chat, started)
	}
	message := func(id, user, text string) string {
		return fmt.Sprintf(`{"id":%q,"authorDetails":{"channelId":%q},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":%q}}}`, id, user, text)
	}
	page := func(chat, token, body string) youtubeResponse {
		return youtubeResponse{path: "/liveChat/messages", token: token, query: url.Values{"liveChatId": {chat}}, body: body}
	}
	client, _ := scriptedClient(t,
		search(""),
		search(item(second)+","+item(private)+","+item(older)+","+item(first)),
		videos(second+","+private+","+older+","+first,
			details(second, "second-chat", "public", "2026-12-01T10:00:00Z")+","+
				details(private, "private-chat", "unlisted", "2026-12-02T10:00:00Z")+","+
				details(older, "older-chat", "public", "2026-12-01T09:00:00Z")+","+
				details(first, "first-chat", "public", "2026-12-01T10:00:00Z")),
		page("first-chat", "", `{"nextPageToken":"next","items":[`+message("backlog", viewer, "old chat")+`]}`),
		page("first-chat", "next", `{"offlineAt":"ended","items":[`+message("blocked", channel, "not admitted")+","+message("new", viewer, "first")+`]}`),
		search(item(first)+","+item(second)),
		videos(second, details(second, "second-chat", "public", "2026-12-01T10:00:00Z")),
		page("second-chat", "", `{"nextPageToken":"next"}`),
		page("second-chat", "next", `{"offlineAt":"ended","items":[`+message("new", viewer, "second")+`]}`),
		search(""),
	)
	idle := make(chan struct{})
	offlineWaits := 0
	client.wait = func(ctx context.Context, delay time.Duration) error {
		if delay == discoveryInterval {
			offlineWaits++
			if offlineWaits == 2 {
				close(idle)
				return waitContext(ctx, delay)
			}
		}
		return ctx.Err()
	}
	delivered := make(chan string, 4)
	options := publicReplyOptions(t, delivered)
	options.Viewers = map[string]struct{}{viewer: {}}
	options.Queue = livestream.Config{Capacity: 4, ViewerCooldown: time.Hour}
	room := client.room("", channel, options)
	if err := room.Start(func(core.Platform, *core.Message) { t.Error("viewer message reached a project agent") }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Stop() })
	for _, want := range []struct{ id, text string }{{first, "first"}, {second, "second"}} {
		select {
		case got := <-delivered:
			if got != want.text {
				t.Fatalf("got %q, want public reply %q from video %s", got, want.text, want.id)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("no message from broadcast %s", want.id)
		}
	}
	select {
	case <-idle:
		if kind, id := room.LivestreamProfile(); kind != "youtube_channel" || id != channel {
			t.Fatalf("profile %s/%s", kind, id)
		}
		if s := room.LivestreamStatus(); s.State != "connecting" || s.Broadcast != "" || s.Received != 0 || s.LastEvent != 0 || len(s.Pending) != 0 {
			t.Fatalf("previous broadcast leaked: %+v", s)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("did not resume waiting after the second broadcast")
	}
	select {
	case unexpected := <-delivered:
		t.Fatalf("delivered backlog or disallowed viewer: %+v", unexpected)
	default:
	}
}

func TestExplicitVideoSkipsChannelDiscovery(t *testing.T) {
	client, _ := scriptedClient(t,
		youtubeResponse{path: "/videos", body: videoResponse},
		youtubeResponse{path: "/liveChat/messages", body: `{"nextPageToken":"next"}`},
		youtubeResponse{path: "/liveChat/messages", token: "next", body: `{"offlineAt":"ended","items":[{"id":"new","authorDetails":{"channelId":"viewer"},"snippet":{"type":"textMessageEvent","textMessageDetails":{"messageText":"explicit"}}}]}`},
	)
	delivered := make(chan string, 1)
	options := publicReplyOptions(t, delivered)
	options.AllowAll = true
	options.Queue = livestream.Config{Capacity: 1}
	room := client.room("test-video", "UCcccccccccccccccccccccc", options)
	if err := room.Start(func(core.Platform, *core.Message) { t.Error("viewer message reached a project agent") }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Stop() })
	select {
	case got := <-delivered:
		if got != "explicit" {
			t.Fatalf("got %q, want the explicit video's public reply", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no message from the explicit video")
	}
}

func publicReplyOptions(t *testing.T, delivered chan<- string) livestream.Options {
	t.Helper()
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var turn struct {
			ToolChoice string `json:"tool_choice"`
			Messages   []struct{ Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&turn); err != nil || turn.ToolChoice != "none" || len(turn.Messages) != 2 {
			t.Errorf("unexpected local model request: %v", err)
			http.Error(w, "bad public request", http.StatusBadRequest)
			return
		}
		fmt.Fprintf(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":%q}}]}`, turn.Messages[1].Content)
	}))
	t.Cleanup(model.Close)
	port, err := strconv.Atoi(model.URL[len("http://127.0.0.1:"):])
	if err != nil {
		t.Fatal(err)
	}
	return livestream.Options{
		Model: livestream.LocalModel{Name: "fixture", Port: port},
		Broadcast: func(ctx context.Context, reply livestream.PublicReply) error {
			select {
			case delivered <- reply.Text:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
}
