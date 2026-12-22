package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

type fakeRoomInput struct {
	core.Platform
	started, stopped bool
}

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
	stop := startLivestreamInputs(livestreamInputs(cfg), func(kind string, opts map[string]any) (core.Platform, error) {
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
		f := &fakeRoomInput{}
		calls = append(calls, f)
		return f, nil
	})
	stop()
	if len(calls) != 2 {
		t.Fatal("incorrect startup count")
	}
	for _, c := range calls {
		if !c.started || !c.stopped {
			t.Fatal("unexpected handler or lifecycle")
		}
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
