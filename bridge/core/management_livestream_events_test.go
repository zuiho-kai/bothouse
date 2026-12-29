package core

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type testListener struct {
	stubPlatformEngine
	id        string
	refreshes int
}

func (p *testListener) LivestreamProfile() (string, string) { return "youtube_video", p.id }
func (p *testListener) LivestreamStatus() LivestreamStatus {
	return LivestreamStatus{State: "connected", Broadcast: p.id, Refreshes: uint64(p.refreshes)}
}
func (p *testListener) RefreshLivestream() error { p.refreshes++; return nil }

func TestLivestreamStatusAndTargetedRefresh(t *testing.T) {
	prev := checkYouTubeSetup
	RegisterYouTubeSetupCheck(func(context.Context, string, string, string, string) (YouTubeSetupStatus, string) {
		return YouTubeSetupStatus{}, ""
	})
	t.Cleanup(func() { RegisterYouTubeSetupCheck(prev) })
	m := NewManagementServer(0, "test-token", nil)
	one := &testListener{stubPlatformEngine: stubPlatformEngine{n: "youtube"}, id: "one"}
	two := &testListener{stubPlatformEngine: stubPlatformEngine{n: "youtube"}, id: "two"}
	named := &testListener{id: "two"}
	inputs := []RoomInput{{Type: "youtube", Kind: "youtube_video", ID: "two"}}
	m.SetLivestreamRooms(RoomActions{
		StageStatus: func(_ context.Context, room RoomView, solo bool) LiveStage {
			if !solo || room.Name != "host" {
				t.Fatal("wrong room")
			}
			return LiveStage{State: "waiting", Port: 31380}
		},
		List: func() ([]RoomView, error) { return []RoomView{{Name: "host", Inputs: inputs}}, nil },
		Listeners: map[LivestreamTarget]LivestreamListener{
			{Project: "host", Kind: "youtube_video", ID: "one"}: one,
			{Project: "host", Kind: "youtube_video", ID: "two"}: two,
			{Room: "host", Kind: "youtube_video", ID: "two"}:    named,
		},
	})
	rooms := []LivestreamRoomConfig{
		{Project: "host", Kind: "youtube_video", ID: "one", Disabled: true},
		{Project: "host", Kind: "youtube_video", ID: "two"},
		{Project: "other", Kind: "youtube_video", ID: "two"},
	}
	m.SetPlatformModules(func() map[string]PlatformModule {
		return map[string]PlatformModule{"youtube": {LivestreamRooms: rooms}, "discord": {}}
	})
	handler := m.buildHandler(http.NewServeMux())
	request := func(method, path, token, id string, want int) []byte {
		t.Helper()
		body := `{"project":"host","kind":"youtube_video","id":"` + id + `"}`
		if strings.HasPrefix(id, "room/") {
			body = `{"room":"host","kind":"youtube_video","id":"` + strings.TrimPrefix(id, "room/") + `"}`
		}
		req := httptest.NewRequest(method, "/api/v1/livestreams/"+path, strings.NewReader(body))
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s %s %q: got %d, want %d", method, path, id, w.Code, want)
		}
		return w.Body.Bytes()
	}
	const token = "test-token"
	poll := func(want, roomWant uint64) {
		t.Helper()
		body := request("GET", "status", token, "", 200)
		var result struct {
			OK   bool
			Data livestreamDashboard
		}
		if err := json.Unmarshal(body, &result); err != nil || !result.OK || len(result.Data.Rooms) != 1 || len(result.Data.Rooms[0].Inputs) != 1 {
			t.Fatalf("unexpected response: %s", body)
		}
		if stage := result.Data.Rooms[0].Stage; stage == nil || stage.Port != 31380 || stage.State != "waiting" {
			t.Fatal("missing stage heartbeat")
		}
		if s := result.Data.Rooms[0].Inputs[0].Runtime; s == nil || s.Refreshes != roomWant || inputs[0].Runtime != nil {
			t.Fatalf("named room status leaked or missing: %s", body)
		}
		got := result.Data.Legacy
		if len(got) != 3 || !got[0].Disabled || got[0].Runtime != nil || got[2].Runtime != nil || rooms[1].Runtime != nil {
			t.Fatalf("status leaked across profiles or into config: %s", body)
		}
		if s := got[1].Runtime; s == nil || s.Broadcast != "two" || s.Refreshes != want {
			t.Fatalf("expected %d refreshes: %s", want, body)
		}
	}
	request("GET", "status", "", "", 401)
	request("POST", "status", token, "", 405)
	request("POST", "refresh", "", "two", 401)
	request("GET", "refresh", token, "", 405)
	request("POST", "refresh", token, "one", 409)
	request("POST", "refresh", token, "stale", 409)
	poll(0, 0)
	request("POST", "refresh", token, "two", 200)
	poll(1, 0)
	request("POST", "refresh", token, "room/two", 200)
	poll(1, 1)
	inputs[0].Disabled = true
	request("POST", "refresh", token, "room/two", 409)
	inputs[0].Disabled = false
	inputs[0].ID = "changed"
	request("POST", "refresh", token, "room/two", 409)
	if named.refreshes != 1 || two.refreshes != 1 {
		t.Fatal("wrong refresh target")
	}
	if one.refreshes != 0 {
		t.Fatal("refreshed an unrelated listener")
	}
}
