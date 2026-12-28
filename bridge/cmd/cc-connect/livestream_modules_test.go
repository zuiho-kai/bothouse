package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestLivestreamRoomModelRoundTrip(t *testing.T) {
	before := config.ConfigPath
	config.ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { config.ConfigPath = before })
	const fixture = `[[projects]]
name = "host"
[[projects.platforms]]
type = "youtube"
[projects.platforms.options]
channel_id = "first"
allow_from = "all"
[[projects.platforms]]
type = "youtube"
[projects.platforms.options]
video_id = "second"
allow_from = "all"
api_key = "private-fixture"
public_pet_port = 1234
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
broadcaster_id = "second"
refresh_token = "private-fixture"
public_model = "unchanged"
public_model_port = 8080
`
	if err := os.WriteFile(config.ConfigPath, []byte(fixture), 0600); err != nil {
		t.Fatal(err)
	}
	if err := config.SaveLivestreamModel("host", "youtube_video", "second", "qwen2.5:1.5b", 11434); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadForSetup(config.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]core.PlatformModule{}
	addLivestreamModuleRooms(rows, cfg.Projects)
	rooms := rows["youtube"].LivestreamRooms
	if len(rooms) != 2 || rooms[0].PublicModel != "" || rooms[1].PublicModel != "qwen2.5:1.5b" || rooms[1].PublicModelPort != 11434 || rows["twitch"].LivestreamRooms[0].PublicModel != "unchanged" {
		t.Fatalf("unexpected room snapshots: %+v", rows)
	}
	raw, err := json.Marshal(rows)
	if err != nil || strings.Contains(string(raw), "private-fixture") {
		t.Fatal("unsafe room snapshot")
	}
	options := cfg.Projects[0].Platforms[1].Options
	room, err := livestream.ParseOptions("youtube", options, func(string) bool { return true })
	broadcast, activity := configuredLivestreamStage(options)
	if err != nil || room.Model.Name != "qwen2.5:1.5b" || room.Model.Port != 11434 || broadcast == nil || activity == nil {
		t.Fatalf("model not usable after reload: %+v %v", room.Model, err)
	}
}
