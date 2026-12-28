package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func roomFixture(t *testing.T, initial string) {
	t.Helper()
	previous := ConfigPath
	t.Cleanup(func() { ConfigPath = previous })
	ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(ConfigPath, []byte(initial), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLivestreamRoomMovesExactInputAndKeepsRawBackup(t *testing.T) {
	const raw = `# preserve this in the backup
[[projects]]
name = "host"
[projects.agent]
type = "codex"
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
broadcaster_id = "42"
refresh_token = "old"
client_secret = "${secret:fixture}"
allow_from = "7"
queue_capacity = 20
public_model = "local"
public_model_port = 11434
public_pet = "host"
public_pet_port = 4321
public_topic = "music"
`
	roomFixture(t, raw)
	move := core.RoomEdit{Action: "move", Name: "studio", Project: "host", Kind: "twitch_channel", ID: "41"}
	if UpdateLivestreamRoom(move, filepath.Dir(ConfigPath)) == nil {
		t.Fatal("moved a stale selection")
	}
	move.ID = "42"
	if err := UpdateLivestreamRoom(move, filepath.Dir(ConfigPath)); err != nil {
		t.Fatal(err)
	}
	move.Name = "second"
	if UpdateLivestreamRoom(move, filepath.Dir(ConfigPath)) == nil {
		t.Fatal("moved the same source twice")
	}
	backups, _ := filepath.Glob(ConfigPath + ".bak-*")
	if len(backups) != 1 {
		t.Fatalf("backups=%v", backups)
	}
	original, err := os.ReadFile(backups[0])
	if err != nil || string(original) != raw {
		t.Fatal("missing original config")
	}
	cfg, err := Load(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Projects) != 1 || len(cfg.Projects[0].Platforms) != 0 || len(cfg.LivestreamRooms) != 1 {
		t.Fatal("duplicate or lost connection")
	}
	room := cfg.LivestreamRooms[0]
	if room.Model != "local" || room.ModelPort != 11434 || room.Pet != "host" || room.PetPort != 4321 || room.Topic != "music" {
		t.Fatal("public settings lost")
	}
	if err := SaveRoomRefreshToken(room.Name, "old", "next"); err != nil {
		t.Fatal(err)
	}
	if SaveRoomRefreshToken(room.Name, "old", "stale") == nil {
		t.Fatal("overwrote newer credentials")
	}
	snap, err := (RoomStore{room.Name}).Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	opts := snap.Projects[0].Platforms["twitch"]
	if opts["client_secret"] != "${secret:fixture}" || opts["allow_from"] != "7" || opts["queue_capacity"] != int64(20) || opts["refresh_token"] != "next" || opts["public_model"] != nil {
		t.Fatal("input options were lost or expanded")
	}
}

func TestLivestreamRoomWithoutProject(t *testing.T) {
	roomFixture(t, "[management]\nenabled=true\n")
	for _, change := range []core.RoomEdit{{Action: "create", Name: "studio"}, {Action: "public", Name: "studio", Model: "local", ModelPort: 11434, Pet: "main", PetPort: 9876}} {
		if err := UpdateLivestreamRoom(change, filepath.Dir(ConfigPath)); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := os.ReadFile(ConfigPath)
	if err != nil || !strings.Contains(string(saved), "public_pet_port") {
		t.Fatal("manual port was lost")
	}
	if err := UpdateLivestreamRoom(core.RoomEdit{Action: "public", Name: "studio", Model: "local", ModelPort: 11434, Pet: "main"}, filepath.Dir(ConfigPath)); err != nil {
		t.Fatal(err)
	}
	saved, err = os.ReadFile(ConfigPath)
	if err != nil || strings.Contains(string(saved), "public_pet_port") {
		t.Fatal("managed stage must not pin a port")
	}
	store := RoomStore{"studio"}
	for _, platform := range []string{"twitch", "youtube", "twitch", "discord"} {
		_, err := store.ApplyProjects(func(s core.WizardSnapshot) ([]core.WizardProjectWrite, error) {
			return []core.WizardProjectWrite{{Name: core.RoomScope("studio"), PlatformType: platform, Options: map[string]any{"allow_from": "all"}}}, nil
		})
		if (err == nil) != (platform != "discord") {
			t.Fatalf("unexpected result %s: %v", platform, err)
		}
	}
	cfg, err := Load(ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Projects) != 0 || len(cfg.LivestreamRooms) != 1 || len(cfg.LivestreamRooms[0].Platforms) != 2 {
		t.Fatal("room writes created a project or duplicate input")
	}
	data, _ := os.ReadFile(ConfigPath)
	if strings.Contains(string(data), "livestream:studio") {
		t.Fatal("wizard scope leaked to TOML")
	}
}

func TestLivestreamRoomTokenRotationPreservesOtherTables(t *testing.T) {
	const input = `# Keep the operator's comments.
[[projects]]
name = "studio"
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
refresh_token = "old" # other input

[[livestream_rooms]]
name = "studio"
[[livestream_rooms.platforms]]
type = "twitch"
[livestream_rooms.platforms.options]
refresh_token = "old" # room
`
	roomFixture(t, input)
	if err := SaveRoomRefreshToken("studio", "old", "new"); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(ConfigPath)
	if string(got) != strings.Replace(input, `"old" # room`, `"new" # room`, 1) {
		t.Fatal("modified the wrong input or lost comments")
	}
}
