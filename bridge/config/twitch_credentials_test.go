package config

import (
	"os"
	"strings"
	"testing"
)

func TestSaveTwitchRefreshTokenUpdatesOnlyMatchingField(t *testing.T) {
	input := `# Do not reformat this config.
[[projects]]
name = "fixture"
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
client_id    =  "fixture-app" # preserve spacing
refresh_token = "old+token/=" # keep this note
allow_from = "all"

[[projects]]
name = "another"
[[projects.platforms]]
type = "twitch"
[projects.platforms.options]
refresh_token = "old+token/=" # belongs to another role
`
	input = strings.ReplaceAll(input, "\n", "\r\n")
	path := writeConfigFixture(t, input)
	previousPath := ConfigPath
	ConfigPath = path
	t.Cleanup(func() { ConfigPath = previousPath })
	read := func() string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	want := strings.Replace(input, `"old+token/=" # keep this note`, `"new+token/=" # keep this note`, 1)
	if err := SaveTwitchRefreshToken("fixture", "old+token/=", "new+token/="); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != want {
		t.Fatal("rotation changed bytes outside the intended refresh_token field")
	}
	if err := SaveTwitchRefreshToken("fixture", "old+token/=", "new+token/="); err != nil {
		t.Fatalf("retrying the same save: %v", err)
	}
	if err := SaveTwitchRefreshToken("fixture", "old+token/=", "unexpected"); err == nil || read() != want {
		t.Fatal("a stale rotation overwrote a newer token")
	}
}
