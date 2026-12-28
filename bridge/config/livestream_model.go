package config

import (
	"errors"
	"fmt"
	"os"
	"reflect"

	"github.com/BurntSushi/toml"
)

// LivestreamRoomID gives the dashboard and the config writer the same room key.
func LivestreamRoomID(p PlatformConfig) (kind, id string) {
	switch p.Type {
	case "youtube":
		if video, _ := p.Options["video_id"].(string); video != "" {
			return "youtube_video", video
		}
		return "youtube_channel", stringOption(p.Options["channel_id"])
	case "twitch":
		return "twitch_channel", stringOption(p.Options["broadcaster_id"])
	}
	return "", ""
}

// SaveLivestreamModel matches the selected room against the latest file, including
// disabled platforms. Never fall back to the first room after a dashboard change.
func SaveLivestreamModel(project, kind, id, name string, port int) error {
	configMu.Lock()
	defer configMu.Unlock()
	raw, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read livestream configuration: %w", err)
	}
	var cfg Config
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("parse livestream configuration: %w", err)
	}
	pi, si := -1, -1
	for i, p := range cfg.Projects {
		if p.Name != project {
			continue
		}
		for j, platform := range p.Platforms {
			k, v := LivestreamRoomID(platform)
			if k == "" || v == "" || k != kind || v != id {
				continue
			}
			if si >= 0 {
				return errors.New("multiple matching livestream rooms")
			}
			pi, si = i, j
		}
	}
	if si < 0 {
		return errors.New("livestream room no longer exists")
	}
	text, err := patchPlatformOptionAt(string(raw), pi, si, "public_model", name)
	if err != nil {
		return fmt.Errorf("patch public model: %w", err)
	}
	text, err = patchPlatformOptionAt(text, pi, si, "public_model_port", port)
	if err != nil {
		return fmt.Errorf("patch public model port: %w", err)
	}
	opts := cfg.Projects[pi].Platforms[si].Options
	opts["public_model"] = name
	opts["public_model_port"] = int64(port)
	var check Config
	if err := toml.Unmarshal([]byte(text), &check); err != nil || !reflect.DeepEqual(cfg.Projects, check.Projects) {
		return errors.New("could not verify livestream model edit")
	}
	return writeConfigText(text)
}
