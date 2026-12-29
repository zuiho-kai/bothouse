package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestLivestreamFilterEdit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	previous := config.ConfigPath
	config.ConfigPath = path
	t.Cleanup(func() { config.ConfigPath = previous })
	const raw = `[[livestream_rooms]]
name="studio"
[[livestream_rooms.platforms]]
type="twitch"
[livestream_rooms.platforms.options]
broadcaster_id="42"
allow_from="7"
access_token="${secret:fixture}"
[[livestream_rooms.platforms]]
type="youtube"
[livestream_rooms.platforms.options]
video_id="video"
allow_from="all"
`
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	before, err := listRooms(path)
	if err != nil {
		t.Fatal(err)
	}
	f := before[0].Inputs[0].Filters
	if f.QueueCapacity != 32 || f.Chat.Cooldown != "5s" || f.Gift.Priority != "high" || f.Paid.Cooldown != "0s" {
		t.Fatal(f)
	}
	f.BlockedTerms = []string{"spam"}
	f.Paid.Disabled = true
	f.Gift.Cooldown = "7s"
	f.Chat.Priority = "low"
	f.QueueCapacity = 3
	change := core.RoomEdit{Action: "filters", Name: "studio", Kind: "twitch_channel", ID: "41", Filters: f}
	if config.UpdateLivestreamRoom(change, "") == nil {
		t.Fatal("stale save")
	}
	change.ID = "42"
	if err := config.UpdateLivestreamRoom(change, ""); err != nil {
		t.Fatal(err)
	}
	after, err := listRooms(path)
	if err != nil {
		t.Fatal(err)
	}
	got := after[0].Inputs
	if got[0].Filters.QueueCapacity != 3 || got[0].Filters.Chat.Priority != "low" || !got[0].Filters.Paid.Disabled || got[0].Filters.Gift.Cooldown != "7s" || got[0].Filters.BlockedTerms[0] != "spam" || got[1].Filters.Paid.Disabled || got[1].Filters.Chat.Priority != "normal" {
		t.Fatal(got)
	}
	var saved config.Config
	if _, err := toml.DecodeFile(path, &saved); err != nil {
		t.Fatal(err)
	}
	opts := saved.LivestreamRooms[0].Platforms[0].Options
	if opts["access_token"] != "${secret:fixture}" || opts["allow_from"] != "7" {
		t.Fatal("changed access settings")
	}
	encoded, _ := json.Marshal(after)
	if strings.Contains(string(encoded), "fixture") {
		t.Fatal("leaked credentials")
	}
}

type fakeRoomInput struct {
	core.Platform
	kind             string
	started, stopped bool
}

func (f *fakeRoomInput) LivestreamProfile() (string, string)     { return f.kind, "same" }
func (f *fakeRoomInput) LivestreamStatus() core.LivestreamStatus { return core.LivestreamStatus{} }
func (f *fakeRoomInput) RefreshLivestream() error                { return nil }
func (f *fakeRoomInput) Start(handler core.MessageHandler) error {
	f.started = handler == nil
	return nil
}
func (f *fakeRoomInput) Stop() error { f.stopped = true; return nil }

func TestLivestreamRoomInputsAreIndependent(t *testing.T) {
	cfg := &config.Config{
		LivestreamRooms: []config.LivestreamRoom{{Name: "studio", Model: "qwen", ModelPort: 1234, Pet: "main", PetPort: 9876, Platforms: []config.PlatformConfig{
			{Type: "youtube", Options: map[string]any{"allow_from": "all", "public_model": "old"}}, {Type: "twitch", Disabled: true},
		}}},
		Projects: []config.ProjectConfig{{Name: "legacy", Platforms: []config.PlatformConfig{{Type: "twitch", Options: map[string]any{"public_model": "legacy", "public_pet_port": 1234}}, {Type: "discord"}}}},
	}
	if active := cfg.Projects[0].ActivePlatforms(); len(active) != 1 || active[0].Type != "discord" {
		t.Fatal("project still starts a livestream")
	}
	var calls []*fakeRoomInput
	listeners, stop := startLivestreamInputs(livestreamInputs(cfg), func(kind string, opts map[string]any) (core.Platform, error) {
		if opts["cc_project"] != nil || opts["cc_livestream_broadcast"] == nil {
			t.Fatal("missing stage or leaked project")
		}
		switch kind {
		case "youtube":
			if opts["public_model"] != "qwen" || opts["public_model_port"] != 1234 || opts["allow_from"] != "all" {
				t.Fatal("room settings not applied")
			}
		case "twitch":
			if opts["public_model"] != "legacy" || opts["cc_save_twitch_refresh_token"] == nil {
				t.Fatal("legacy input changed")
			}
		default:
			t.Fatal(kind)
		}
		f := &fakeRoomInput{kind: kind}
		calls = append(calls, f)
		return f, nil
	})
	stop()
	if len(calls) != 2 {
		t.Fatal("incorrect startup count")
	}
	if listeners[core.LivestreamTarget{Room: "studio", Kind: "youtube", ID: "same"}] != calls[0] ||
		listeners[core.LivestreamTarget{Project: "legacy", Kind: "twitch", ID: "same"}] != calls[1] {
		t.Fatal("running inputs missing from dashboard")
	}
	for _, c := range calls {
		if !c.started || !c.stopped {
			t.Fatal("unexpected handler or lifecycle")
		}
	}
}

func TestLivestreamRoomDashboardReportsStartupProblem(t *testing.T) {
	inputs := []roomInput{{room: "studio", platform: config.PlatformConfig{Type: "youtube"}}}
	listeners, stop := startLivestreamInputs(inputs, func(string, map[string]any) (core.Platform, error) {
		return livestream.NewFollowingRoom("youtube", nil, livestream.Options{ProfileKind: "youtube_channel", ProfileID: "fixture"}), nil
	})
	defer stop()
	listener := listeners[core.LivestreamTarget{Room: "studio", Kind: "youtube_channel", ID: "fixture"}]
	if listener == nil || listener.LivestreamStatus().Problem != "model" {
		t.Fatal("missing model must remain visible after the listener fails to start")
	}
}

func TestLivestreamRoomViewDoesNotExpandReferences(t *testing.T) {
	t.Setenv("ROOM_FIXTURE", "private-value")
	path := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(path, []byte(`[[livestream_rooms]]
name="studio"
public_topic="${ROOM_FIXTURE}"
[[livestream_rooms.platforms]]
type="youtube"
[livestream_rooms.platforms.options]
video_id="video"
api_key="private-value"
`), 0600); err != nil {
		t.Fatal(err)
	}
	rooms, err := listRooms(path)
	if err != nil || len(rooms) != 1 || len(rooms[0].Inputs) != 1 || rooms[0].Inputs[0].ID != "video" || strings.Contains(rooms[0].Topic, "private-value") {
		t.Fatal("unexpected room view", err)
	}
}

func TestLivestreamRoomModuleRequest(t *testing.T) {
	for _, kind := range []string{"twitch", "youtube"} {
		req, missing := moduleAddRequest(kind, moduleFlags{room: "studio", channelID: "fixture"}, "")
		if req.Room != "studio" || len(req.Roles) != 0 || req.AppendOnly || len(missing) > 0 {
			t.Fatalf("invalid room request for %s", kind)
		}
	}
}

func TestLivestreamRoomModelURLAndHeaderScope(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	old := config.ConfigPath
	config.ConfigPath = path
	t.Cleanup(func() { config.ConfigPath = old })
	initial := fmt.Sprintf("data_dir = %q\n", filepath.ToSlash(dir)) + `[[livestream_rooms]]
name="studio"
public_model_port=11434
[[livestream_rooms.platforms]]
type="youtube"
[livestream_rooms.platforms.options]
allow_from="all"
video_id="fixture"
`
	if err := os.WriteFile(path, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.RequestURI() {
		case "/custom?version=1":
			if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("X-Tenant") != "demo" || r.Header.Get("Content-Type") != "application/json" {
				t.Error("missing model headers")
			}
		case "/other":
			if r.Header.Get("Authorization") != "" || r.Header.Get("X-Tenant") != "" {
				t.Error("credentials followed changed endpoint")
			}
		case "/redirect":
			http.Redirect(w, r, "/unexpected", 307)
			return
		default:
			t.Error("unexpected path or redirect")
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Hello"}}]}`)
	}))
	defer server.Close()
	edit := core.RoomEdit{Action: "public", Name: "studio", Model: "chat", ModelURL: server.URL + "/custom?version=1", ModelHeaders: map[string]string{"Authorization": "Bearer fixture", "X-Tenant": "demo"}, Pet: "main", PetPort: 1234}
	if _, err := testRoomModel(t.Context(), path, edit); err != nil {
		t.Fatal(err)
	}
	if err := config.UpdateLivestreamRoom(edit, dir); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), "Bearer fixture") || !strings.Contains(string(raw), "${secret:") || strings.Contains(string(raw), "public_model_port") {
		t.Fatal("unexpected persisted settings", err)
	}
	rows, err := listRooms(path)
	if err != nil || len(rows) != 1 || !rows[0].HasModelHeaders || rows[0].ModelURL != edit.ModelURL {
		t.Fatal("incorrect room view", err)
	}
	view, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(view), "Bearer") || strings.Contains(string(view), "Authorization") {
		t.Fatal("room view leaked headers", err)
	}
	edit.ModelHeaders = nil
	edit.Topic = "music"
	if err := config.UpdateLivestreamRoom(edit, dir); err != nil {
		t.Fatal(err)
	}
	if _, err := testRoomModel(t.Context(), path, edit); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadPermissive(path)
	if err != nil {
		t.Fatal(err)
	}
	opts, err := livestream.ParseOptions("youtube", livestreamInputs(cfg)[0].platform.Options, nil)
	if err != nil || opts.Model.URL != edit.ModelURL || opts.Model.Headers["Authorization"] != "Bearer fixture" {
		t.Fatal("runtime lost settings", err)
	}
	if _, err := opts.Model.Test(t.Context()); err != nil {
		t.Fatal(err)
	}
	edit.ModelHeaders = map[string]string{}
	if err := config.UpdateLivestreamRoom(edit, dir); err != nil {
		t.Fatal(err)
	}
	rows, err = listRooms(path)
	if err != nil || rows[0].HasModelHeaders {
		t.Fatal("headers not cleared", err)
	}
	edit.ModelHeaders = map[string]string{"Authorization": "Bearer fixture", "X-Tenant": "demo"}
	if err := config.UpdateLivestreamRoom(edit, dir); err != nil {
		t.Fatal(err)
	}
	edit.ModelURL = server.URL + "/redirect"
	edit.ModelHeaders = map[string]string{"Authorization": "Bearer fixture"}
	if _, err := testRoomModel(t.Context(), path, edit); err == nil {
		t.Fatal("accepted redirect")
	}
	edit.ModelURL = server.URL + "/other"
	edit.ModelHeaders = nil
	if _, err := testRoomModel(t.Context(), path, edit); err != nil {
		t.Fatal(err)
	}
	if err := config.UpdateLivestreamRoom(edit, dir); err != nil {
		t.Fatal(err)
	}
	rows, err = listRooms(path)
	if err != nil || rows[0].HasModelHeaders {
		t.Fatal("changing URL retained credentials", err)
	}
}
