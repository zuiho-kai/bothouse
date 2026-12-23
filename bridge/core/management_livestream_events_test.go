package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestLivestreamEventsUpdateAndReconnect(t *testing.T) {
	prev := checkYouTubeSetup
	RegisterYouTubeSetupCheck(func(context.Context, string, string, string, string) (YouTubeSetupStatus, string) {
		return YouTubeSetupStatus{}, ""
	})
	t.Cleanup(func() { RegisterYouTubeSetupCheck(prev) })
	m := NewManagementServer(0, "test-token", nil)
	var disabled atomic.Bool
	m.SetPlatformModules(func() map[string]PlatformModule {
		return map[string]PlatformModule{
			"discord": {Enabled: []string{"unrelated"}},
			"youtube": {LivestreamRooms: []LivestreamRoomConfig{
				{Project: "host", ID: "fixture", Kind: "youtube_video", Disabled: disabled.Load()},
			}},
		}
	})
	server := httptest.NewServer(m.buildHandler(http.NewServeMux()))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()

	url := server.URL + "/api/v1/livestreams/events"
	response, err := server.Client().Get(url)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated stream returned %d", response.StatusCode)
	}

	open := func() *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url+"?token=test-token", nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { res.Body.Close() })
		if res.StatusCode != http.StatusOK || res.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("invalid stream response: %s %v", res.Status, res.Header)
		}
		return res
	}
	snapshot := func(reader *bufio.Scanner, wantDisabled bool) {
		t.Helper()
		event, body := nextRoleSSE(t, reader)
		var rows []PlatformModule
		if err := json.Unmarshal(body, &rows); err != nil {
			t.Fatal(err)
		}
		if event != "snapshot" || len(rows) != 1 || rows[0].Name != "youtube" ||
			len(rows[0].LivestreamRooms) != 1 || rows[0].LivestreamRooms[0].Disabled != wantDisabled {
			t.Fatalf("unexpected %s: %s", event, body)
		}
	}
	stream := open()
	reader := bufio.NewScanner(stream.Body)
	snapshot(reader, false)
	disabled.Store(true)
	snapshot(reader, true)
	stream.Body.Close()
	snapshot(bufio.NewScanner(open().Body), true)
}
