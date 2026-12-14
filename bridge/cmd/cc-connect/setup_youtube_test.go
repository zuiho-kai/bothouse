//go:build !no_youtube

package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

type youtubeSetupTransport func(*http.Request) (*http.Response, error)

func (f youtubeSetupTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestYouTubeModuleSavesAndReusesSecretReference(t *testing.T) {
	path := moduleTestConfig(t)
	const key = "example-private-youtube-key"
	const ref = "${secret:youtube-test-key}"
	dir := filepath.Dir(path)
	if _, err := core.PutSecret(core.SecretStorePath(dir), "youtube-test-key", core.SecretEntry{Value: key}); err != nil {
		t.Fatal(err)
	}
	fixture := fmt.Sprintf(`data_dir = %q
[[projects]]
name = "streamer"
[projects.agent]
type = "codex"
[projects.agent.options]
custom_option = "preserve agent settings"
[[projects.platforms]]
type = "local"
[projects.platforms.options]
custom_option = "preserve platform settings"
`, filepath.ToSlash(dir))
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}

	const channel = "UCcccccccccccccccccccccc"
	probes := 0
	oldTransport := http.DefaultTransport
	http.DefaultTransport = youtubeSetupTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "youtube.googleapis.com" {
			return nil, fmt.Errorf("unexpected connection check host %q", r.URL.Host)
		}
		if r.Header.Get("X-Goog-Api-Key") != key || r.URL.Query().Has("key") {
			return nil, fmt.Errorf("API key was not carried exclusively in the request header")
		}
		probes++
		var response string
		switch r.URL.Path {
		case "/youtube/v3/channels":
			if r.URL.Query().Get("id") != channel {
				t.Errorf("expected broadcaster channel %s", channel)
			}
			response = `{"items":[{"snippet":{"title":"Test channel"}}]}`
		case "/youtube/v3/videos":
			response = `{"items":[{"snippet":{"title":"Test broadcast","liveBroadcastContent":"upcoming"}}]}`
		default:
			return nil, fmt.Errorf("unexpected connection check path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = oldTransport })

	flags := moduleFlags{project: "streamer", broadcast: "tt7u8k19TAA", allowFrom: "all", apiKeySecret: "youtube-test-key", dryRun: true}
	check := func(wantSaved bool) {
		t.Helper()
		result, code := moduleAddConfigure("youtube", flags, path)
		r, ok := result.(*core.WizardResult)
		if !ok || code != 0 || !r.OK || r.Saved != wantSaved || r.YouTube.Code != "waiting_for_stream" {
			t.Fatalf("module add youtube returned (%+v, %d)", result, code)
		}
	}
	check(false)
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != fixture {
		t.Fatal("dry run modified the config")
	}
	flags.dryRun = false
	check(true)
	if _, _, err := config.SetModuleDisabled("youtube", true); err != nil {
		t.Fatal(err)
	}
	flags.apiKeySecret = ""
	flags.allowFrom = ""
	flags.broadcast = ""
	flags.channelID = channel
	check(true)
	auto, err := config.WizardSnapshot()
	if err != nil || len(auto) != 1 {
		t.Fatalf("could not read channel configuration: %v", err)
	}
	if opts := auto[0].Platforms["youtube"]; opts["channel_id"] != channel || opts["video_id"] != nil {
		t.Fatalf("channel setup must clear the old video ID: %+v", opts)
	}
	flags.broadcast = "fT2uTsAJ08s" // An explicit broadcast wins when both options are set.
	check(true)
	loaded, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if enabled := config.ModuleStates(loaded)["youtube"].Enabled; len(enabled) != 1 || enabled[0] != "streamer" {
		t.Fatal("saving a broadcast must re-enable the role's YouTube connection")
	}
	if probes != 4 {
		t.Fatalf("got %d video and channel probes, want 4", probes)
	}

	raw, err = os.ReadFile(path)
	if err != nil || strings.Contains(string(raw), key) || !strings.Contains(string(raw), ref) {
		t.Fatal("config must contain a secret reference")
	}
	snapshot, err := config.WizardSnapshot()
	if err != nil || len(snapshot) != 1 {
		t.Fatalf("unexpected role snapshot: %v", err)
	}
	p := snapshot[0]
	opts := p.Platforms["youtube"]
	if opts["video_id"] != flags.broadcast || opts["channel_id"] != nil || opts["allow_from"] != "all" || opts["api_key"] != ref || p.AgentType != "codex" ||
		p.Platforms["local"]["custom_option"] != "preserve platform settings" || !strings.Contains(string(raw), "preserve agent settings") {
		t.Fatal("switching broadcasts must preserve the key reference and existing settings")
	}
}
