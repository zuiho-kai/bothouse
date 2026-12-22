package config

import (
	"fmt"
	"os"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

// SaveTwitchRefreshToken replaces only the configured refresh token. Matching
// the previous value prevents an in-flight refresh from undoing a user edit.
func SaveTwitchRefreshToken(projectName, previous, next string) error {
	return saveTwitchRefreshToken("projects", projectName, previous, next)
}

func SaveRoomRefreshToken(name, previous, next string) error {
	return saveTwitchRefreshToken("livestream_rooms", name, previous, next)
}

// Both tables use the same platform layout. Rotate a token in place so a
// background refresh never reformats the file or archives old credentials.
func saveTwitchRefreshToken(table, owner, previous, next string) error {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	raw, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	type entry struct {
		Name      string           `toml:"name"`
		Platforms []PlatformConfig `toml:"platforms"`
	}
	type owners struct {
		Projects []entry `toml:"projects"`
		Rooms    []entry `toml:"livestream_rooms"`
	}
	entries := func(cfg owners) []entry {
		if table == "projects" {
			return cfg.Projects
		}
		return cfg.Rooms
	}
	var cfg owners
	if err := toml.Unmarshal(raw, &cfg); err != nil {
		return fmt.Errorf("config is not valid TOML")
	}
	projectIndex, platformIndex := -1, -1
	alreadySaved := false
	for i, project := range entries(cfg) {
		if project.Name != owner {
			continue
		}
		for j, platform := range project.Platforms {
			token := strings.TrimSpace(stringOption(platform.Options["refresh_token"]))
			if platform.Type != "twitch" || platform.Disabled || (token != previous && token != next) {
				continue
			}
			if platformIndex >= 0 {
				return fmt.Errorf("multiple Twitch entries match the refresh token in %s %q", table, owner)
			}
			projectIndex, platformIndex, alreadySaved = i, j, token == next
		}
	}
	if platformIndex < 0 {
		return fmt.Errorf("Twitch refresh_token in %s %q changed on disk; restart bothouse to load the new setting", table, owner)
	}
	if alreadySaved {
		return nil
	}

	lines, _ := splitConfigLines(string(raw))
	spans := buildRawOwnerSpans(lines, table)
	if projectIndex < len(spans) && platformIndex < len(spans[projectIndex].platforms) {
		span := spans[projectIndex].platforms[platformIndex]
		for i := span.optionsStart + 1; span.optionsStart >= 0 && i <= span.optionsEnd; i++ {
			if !matchTomlStringKey(lines[i], "refresh_token") {
				continue
			}
			original := lines[i]
			lines[i] = replaceTomlStringKeyLine(strings.TrimSuffix(original, "\r"), "refresh_token", next)
			if strings.HasSuffix(original, "\r") {
				lines[i] += "\r"
			}
			content := strings.Join(lines, "\n")
			if strings.HasSuffix(string(raw), "\n") {
				content += "\n"
			}
			var check owners
			if err := toml.Unmarshal([]byte(content), &check); err != nil ||
				len(entries(check)) <= projectIndex || len(entries(check)[projectIndex].Platforms) <= platformIndex || entries(check)[projectIndex].Platforms[platformIndex].Options["refresh_token"] != next {
				return fmt.Errorf("could not safely replace the Twitch refresh_token field")
			}
			return core.AtomicWriteFile(ConfigPath, []byte(content), 0o600)
		}
	}
	return fmt.Errorf("write refresh_token as a single line under [%s.platforms.options]", table)
}
