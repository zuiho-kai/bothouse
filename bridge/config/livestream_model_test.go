package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLivestreamModel(t *testing.T) {
	original := ConfigPath
	ConfigPath = filepath.Join(t.TempDir(), "config.toml")
	t.Cleanup(func() { ConfigPath = original })
	const rooms = `[[projects]]
name = "host"
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
broadcaster_id = "42"
refresh_token = "fixture"
public_model = "keep"

[[projects.platforms]]
type = "youtube"
[projects.platforms.options]
video_id = "42"
public_model = "first"

[[projects.platforms]]
type = "youtube"
disabled = true
[projects.platforms.options]
channel_id = "42"
api_key = "${secret:fixture}"
allow_from = "guest"
blocked_terms = ["word"]
public_pet_port = 12345
public_model = "old" # selected
public_model_port = 8080 # local
[projects.platforms.options.extra]
unknown = true
[[projects]]
name = "other"
[[projects.platforms]]
type = "youtube"
[projects.platforms.options]
channel_id = "42"
`
	if err := os.WriteFile(ConfigPath, []byte(rooms), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		got, err := os.ReadFile(ConfigPath)
		if err != nil || string(got) != want {
			t.Fatalf("unexpected config (%v)\n%s", err, got)
		}
	}
	if err := SaveLivestreamModel("host", "youtube_channel", "42", "qwen2.5:1.5b", 11434); err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(strings.Replace(rooms, "old", "qwen2.5:1.5b", 1), "8080", "11434", 1)
	check(want)
	if err := SaveLivestreamModel("host", "twitch_channel", "42", "custom", 8081); err != nil {
		t.Fatal(err)
	}
	want = strings.Replace(want, `public_model = "keep"`, "public_model = \"custom\"\npublic_model_port = 8081", 1)
	check(want)
	if err := SaveLivestreamModel("host", "youtube_video", "changed", "other", 8082); err == nil {
		t.Fatal("accepted stale room")
	}
	check(want)
}
