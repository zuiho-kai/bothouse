package youtube

import (
	"context"
	"fmt"
	"net/url"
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
	room := client.room("", channel, livestream.Options{
		Viewers: map[string]struct{}{viewer: {}},
		Queue:   livestream.Config{Capacity: 4, ViewerCooldown: time.Hour},
	})
	delivered := make(chan *core.Message, 4)
	if err := room.Start(func(_ core.Platform, msg *core.Message) { delivered <- msg }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Stop() })
	for _, want := range []struct{ id, text string }{{first, "first"}, {second, "second"}} {
		select {
		case got := <-delivered:
			if got.SessionKey != "youtube:"+want.id || got.ChannelID != want.id || got.Content != want.text || !got.Guest {
				t.Fatalf("got %+v, want guest message %q in video %s", got, want.text, want.id)
			}
		case <-time.After(4 * time.Second):
			t.Fatalf("no message from broadcast %s", want.id)
		}
	}
	select {
	case <-idle:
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
	room := client.room("test-video", "UCcccccccccccccccccccccc", livestream.Options{
		AllowAll: true,
		Queue:    livestream.Config{Capacity: 1},
	})
	delivered := make(chan *core.Message, 1)
	if err := room.Start(func(_ core.Platform, msg *core.Message) { delivered <- msg }); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = room.Stop() })
	select {
	case got := <-delivered:
		if got.SessionKey != "youtube:test-video" || got.Content != "explicit" {
			t.Fatalf("got %+v, want the explicit video's message", got)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("no message from the explicit video")
	}
}
