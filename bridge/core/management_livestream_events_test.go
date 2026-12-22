package core

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

type testListener struct {
	stubPlatformEngine
	id        string
	refreshes int
}

func (p *testListener) LivestreamProfile() (string, string) { return "youtube_video", p.id }
func (p *testListener) LivestreamStatus() LivestreamStatus {
	return LivestreamStatus{State: "connected", Broadcast: p.id}
}
func (p *testListener) RefreshLivestream() error { p.refreshes++; return nil }

func TestLivestreamRefreshTargetsLoadedProfile(t *testing.T) {
	prev := checkYouTubeSetup
	RegisterYouTubeSetupCheck(func(context.Context, string, string, string, string) (YouTubeSetupStatus, string) {
		return YouTubeSetupStatus{}, ""
	})
	t.Cleanup(func() { RegisterYouTubeSetupCheck(prev) })
	m := NewManagementServer(0, "test-token", nil)
	one := &testListener{stubPlatformEngine: stubPlatformEngine{n: "youtube"}, id: "one"}
	two := &testListener{stubPlatformEngine: stubPlatformEngine{n: "youtube"}, id: "two"}
	m.RegisterEngine("host", &Engine{platforms: []Platform{one, two}})
	rooms := []LivestreamRoomConfig{{Project: "host", Kind: "youtube_video", ID: "one", Disabled: true}, {Project: "host", Kind: "youtube_video", ID: "two"}, {Project: "other", Kind: "youtube_video", ID: "two"}}
	m.SetPlatformModules(func() map[string]PlatformModule {
		return map[string]PlatformModule{"youtube": {LivestreamRooms: rooms}}
	})
	snapshot := m.livestreamRows()[0].LivestreamRooms
	if snapshot[0].Runtime != nil || snapshot[1].Runtime.Broadcast != "two" || snapshot[2].Runtime != nil || rooms[1].Runtime != nil {
		t.Fatal("status leaked across profiles or into config")
	}
	handler := m.buildHandler(http.NewServeMux())
	for _, tc := range []struct {
		method, token, id string
		code              int
	}{
		{"POST", "", "two", 401}, {"GET", "test-token", "two", 405}, {"POST", "test-token", "one", 409}, {"POST", "test-token", "stale", 409}, {"POST", "test-token", "two", 200},
	} {
		req := httptest.NewRequest(tc.method, "/api/v1/livestreams/refresh", strings.NewReader(`{"project":"host","kind":"youtube_video","id":"`+tc.id+`"}`))
		if tc.token != "" {
			req.Header.Set("Authorization", "Bearer "+tc.token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.code {
			t.Fatalf("%+v: %d %s", tc, w.Code, w.Body)
		}
	}
	if one.refreshes != 0 || two.refreshes != 1 {
		t.Fatalf("refreshes %d %d", one.refreshes, two.refreshes)
	}
}
